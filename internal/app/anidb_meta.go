package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/anidb"
	"github.com/crowquillx/kura/internal/anilist"
	"github.com/crowquillx/kura/internal/anizip"
	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/indexer"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/worker"
)

// Job kinds of the AniDB integration.
const (
	KindAniDBMetadata    = "anidb_metadata"
	KindAniDBFileLookups = "anidb_file_lookups"
	KindAniDBKeepAlive   = "anidb_keepalive"
)

// Intervals and batch sizes of the AniDB jobs. A job does a bounded batch
// and ends, so it never holds a worker slot for long: the worker has no
// priorities, and this is what keeps AniDB work behind everything else.
const (
	AniDBMetadataInterval = 15 * time.Minute
	AniDBLookupInterval   = 5 * time.Minute
	AniDBKeepAliveEvery   = 10 * time.Minute
	anidbMetadataBatch    = 8
	anidbLookupBatch      = 10
	// ProvenanceAniDBHTTP is the source recorded with stored metadata.
	ProvenanceAniDBHTTP = "anidb-http"
	// ProviderAniDBUDP is the provenance of an anidb_file evidence row.
	ProviderAniDBUDP = "anidb-udp"
)

// FileLookupSchedule is the wait before each further attempt for a file
// AniDB did not know: 1 hour, 6 hours, 1 day, 3 days, 1 week. After the
// last one the file is marked "no AniDB record" and never asked about
// again (docs/research/anidb-identification.md, section 6).
var FileLookupSchedule = []time.Duration{time.Hour, 6 * time.Hour, 24 * time.Hour, 72 * time.Hour, 168 * time.Hour}

type anidbMetadataPayload struct {
	// AIDs are the anime to refresh; empty means the scheduled backfill.
	AIDs  []int `json:"aids,omitempty"`
	Force bool  `json:"force,omitempty"`
}

// metadataCandidate is an anime whose metadata is due.
type metadataCandidate struct {
	AID int
	// Covered is true when ani.zip is read ahead of AniDB and already
	// covers the anime (anizipCovers): AniDB could add its title list, its
	// tags and its relations, and no episode data that is missing.
	Covered bool
}

// anizipCovers reports whether a stored ani.zip reply leaves AniDB nothing
// to fill in about an anime's episodes: it has a show title, at least one
// regular episode, and a title for every regular episode that has aired
// (an episode without an air date counts as aired). today is a date as
// YYYY-MM-DD.
func anizipCovers(z *anizip.Mapping, today string) bool {
	if z == nil {
		return false
	}
	titled := func(titles map[string]string) bool {
		for _, v := range titles {
			if strings.TrimSpace(v) != "" {
				return true
			}
		}
		return false
	}
	if !titled(z.Titles) {
		return false
	}
	regular := 0
	for _, e := range z.Episodes {
		if e.Kind != "R" {
			continue
		}
		regular++
		if (e.AirDate == "" || e.AirDate <= today) && !titled(e.Titles) {
			return false
		}
	}
	return regular > 0
}

// metadataCandidates lists the anime whose metadata would be requested
// now, in the order the backfill takes them: library anime first, never
// fetched before oldest fetch, then monitored anime that are not in the
// library yet. While ani.zip is read ahead of AniDB (metadata.source_order)
// and is enabled, the anime ani.zip already covers come after all the
// others, in the same order among themselves: the daily budget goes to the
// gaps first. They are not skipped, because AniDB alone has the full title
// list the identifier and the search planner read, the tags and AniDB's own
// relations.
func (a *App) metadataCandidates(ctx context.Context, c *anidbClients) ([]metadataCandidate, error) {
	out, err := a.dueAniDBMetadata(ctx, c)
	if err != nil || len(out) == 0 {
		return out, err
	}
	if _, az := a.MetadataSources(ctx); !az || !sourceAhead(a.sourceOrder(ctx), MetaSourceAniZip, MetaSourceAniDB) {
		return out, nil
	}
	today := a.Store.Clock().UTC().Format("2006-01-02")
	var gaps, covered []metadataCandidate
	for _, cand := range out {
		// One cached reply at a time: only the due anime are read.
		if e, ok, err := (anizipCache{a.Store}).Get(ctx, cand.AID); err == nil && ok && !e.NotFound {
			if z, err := anizip.Parse(e.Body); err == nil && anizipCovers(z, today) {
				cand.Covered = true
				covered = append(covered, cand)
				continue
			}
		}
		gaps = append(gaps, cand)
	}
	return append(gaps, covered...), nil
}

func (a *App) dueAniDBMetadata(ctx context.Context, c *anidbClients) ([]metadataCandidate, error) {
	q := a.Store.Q()
	rows, err := q.ListAniDBMetadataCandidates(ctx)
	if err != nil {
		return nil, err
	}
	var out []metadataCandidate
	for _, r := range rows {
		var e *anidb.CacheEntry
		if r.FetchedAt.Valid {
			at, err := store.ParseTime(r.FetchedAt.String)
			if err != nil {
				continue
			}
			e = &anidb.CacheEntry{FetchedAt: at, Finished: r.Finished.Int64 != 0, NotFound: r.NotFound.Int64 != 0}
		}
		if c.http.EntryDue(e, false) {
			out = append(out, metadataCandidate{AID: int(r.Aid.Int64)})
		}
	}
	monitored, err := q.ListMonitoredAIDsOutsideLibrary(ctx)
	if err != nil {
		return nil, err
	}
	for _, aid := range monitored {
		due, err := c.http.Due(ctx, int(aid), false)
		if err != nil {
			return nil, err
		}
		if due {
			out = append(out, metadataCandidate{AID: int(aid)})
		}
	}
	return out, nil
}

// MetadataRefresh is the outcome of refreshing one anime.
type MetadataRefresh struct {
	AID       int    `json:"aid"`
	FromCache bool   `json:"from_cache"`
	FetchedAt string `json:"fetched_at,omitempty"`
	// Changed is true when the stored metadata differs from before.
	Changed  bool `json:"changed"`
	Episodes int  `json:"episodes"`
	// EpisodesUpdated counts library episode rows that got an AniDB
	// episode ID or new titles.
	EpisodesUpdated int      `json:"episodes_updated"`
	Warnings        []string `json:"warnings,omitempty"`
}

func animeHash(an *anidb.Anime) string {
	c := *an
	c.Warnings = nil
	b, _ := json.Marshal(c)
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func firstTitle(titles []anidb.EpisodeTitle, lang string) string {
	for _, t := range titles {
		if t.Lang == lang {
			return t.Value
		}
	}
	return ""
}

// storeAnimeMetadata writes what the HTTP API said about an anime, with
// its provenance, and fills in the library's episode rows: the AniDB
// episode ID and the English, romanised and Japanese titles. changed is
// false when the stored metadata was already the same.
func (a *App) storeAnimeMetadata(ctx context.Context, an *anidb.Anime, fetchedAt time.Time) (changed bool, epsUpdated int, err error) {
	hash := animeHash(an)
	at := store.FormatTime(fetchedAt)
	err = a.Store.Tx(ctx, func(q *db.Queries) error {
		cur, err := q.GetAniDBAnime(ctx, int64(an.AID))
		switch {
		case err == nil && cur.ContentHash == hash:
			if err := q.TouchAniDBAnime(ctx, db.TouchAniDBAnimeParams{FetchedAt: at, Aid: int64(an.AID)}); err != nil {
				return err
			}
		case err == nil || errors.Is(err, sql.ErrNoRows):
			changed = true
			ratings, _ := json.Marshal(an.Ratings)
			tags, _ := json.Marshal(an.Tags)
			if err := q.UpsertAniDBAnime(ctx, db.UpsertAniDBAnimeParams{Aid: int64(an.AID), Type: an.Type, EpisodeCount: int64(an.EpisodeCount),
				StartDate: an.StartDate, EndDate: an.EndDate, Description: an.Description, Picture: an.Picture, Restricted: store.Bool(an.Restricted),
				Ratings: string(ratings), Tags: string(tags), Source: ProvenanceAniDBHTTP, FetchedAt: at, ContentHash: hash, ChangedAt: at}); err != nil {
				return err
			}
			if err := q.DeleteAniDBTitles(ctx, int64(an.AID)); err != nil {
				return err
			}
			for _, t := range an.Titles {
				if err := q.InsertAniDBTitle(ctx, db.InsertAniDBTitleParams{Aid: int64(an.AID), Lang: t.Lang, Type: t.Type, Value: t.Value}); err != nil {
					return err
				}
			}
			if err := q.DeleteAniDBRelations(ctx, int64(an.AID)); err != nil {
				return err
			}
			for _, r := range an.Related {
				if err := q.InsertAniDBRelation(ctx, db.InsertAniDBRelationParams{Aid: int64(an.AID), RelatedAid: int64(r.AID), Type: r.Type, Title: r.Title}); err != nil {
					return err
				}
			}
			if err := q.DeleteAniDBEpisodes(ctx, int64(an.AID)); err != nil {
				return err
			}
			for _, e := range an.Episodes {
				// An episode ID that moved to this anime from another one
				// stored earlier: the newer document wins.
				old, err := q.GetAniDBEpisode(ctx, int64(e.EID))
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				if err == nil && old.Aid != int64(an.AID) {
					if old.FetchedAt > at {
						continue
					}
					if err := q.DeleteAniDBEpisode(ctx, old.Eid); err != nil {
						return err
					}
				}
				if err := q.InsertAniDBEpisode(ctx, db.InsertAniDBEpisodeParams{Eid: int64(e.EID), Aid: int64(an.AID), Kind: string(e.Kind), Number: int64(e.Number),
					LengthMinutes: int64(e.Length), AirDate: e.AirDate, Summary: e.Summary, Source: ProvenanceAniDBHTTP, FetchedAt: at}); err != nil {
					return fmt.Errorf("episode %d: %w", e.EID, err)
				}
				for _, t := range e.Titles {
					if err := q.InsertAniDBEpisodeTitle(ctx, db.InsertAniDBEpisodeTitleParams{Eid: int64(e.EID), Lang: t.Lang, Value: t.Value}); err != nil {
						return err
					}
				}
			}
		default:
			return err
		}
		// The library's own rows.
		row, err := q.GetAnimeByAID(ctx, sql.NullInt64{Int64: int64(an.AID), Valid: true})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, t := range an.Titles {
			if err := q.InsertAnimeTitle(ctx, db.InsertAnimeTitleParams{AnimeID: row.ID, Lang: t.Lang, Type: t.Type, Value: t.Value}); err != nil {
				return err
			}
		}
		byRef := map[library.EpisodeKey]anidb.Episode{}
		for _, e := range an.Episodes {
			byRef[library.EpisodeKey{Kind: e.Kind, Number: e.Number}] = e
		}
		eps, err := q.ListEpisodesOfAnime(ctx, row.ID)
		if err != nil {
			return err
		}
		for _, ep := range eps {
			e, ok := byRef[library.EpisodeKey{Kind: domain.EpKind(ep.Kind), Number: int(ep.Number)}]
			if !ok || (!changed && ep.AnidbEid.Valid && ep.AnidbEid.Int64 == int64(e.EID)) {
				continue
			}
			// The ID is unique among episode rows; a row that carries it
			// by a dataset's mistake gives it up.
			if err := q.ClearEpisodeEID(ctx, db.ClearEpisodeEIDParams{Eid: sql.NullInt64{Int64: int64(e.EID), Valid: true}, ID: ep.ID}); err != nil {
				return err
			}
			if err := q.SetEpisodeMetadata(ctx, db.SetEpisodeMetadataParams{AnidbEid: sql.NullInt64{Int64: int64(e.EID), Valid: true},
				Title: store.NullString(firstTitle(e.Titles, "en")), TitleRomaji: store.NullString(firstTitle(e.Titles, "x-jat")),
				TitleNative: store.NullString(firstTitle(e.Titles, "ja")), ID: ep.ID}); err != nil {
				return err
			}
			epsUpdated++
		}
		if changed || epsUpdated > 0 {
			return a.Store.Emit(ctx, q, "anidb.metadata_stored", map[string]any{"aid": an.AID, "changed": changed, "episodes": len(an.Episodes),
				"episodes_updated": epsUpdated, "source": ProvenanceAniDBHTTP, "fetched_at": at})
		}
		return nil
	})
	return changed, epsUpdated, err
}

// RefreshAnimeMetadata asks the HTTP API for one anime, within its rules,
// and stores the answer. It does not publish; the caller does, once, for
// everything it refreshed.
func (a *App) RefreshAnimeMetadata(ctx context.Context, aid int, force bool) (MetadataRefresh, error) {
	c := a.anidbClients(ctx)
	res := MetadataRefresh{AID: aid}
	an, info, err := c.http.Anime(ctx, aid, force)
	if !info.FetchedAt.IsZero() {
		res.FromCache, res.FetchedAt = info.FromCache, store.FormatTime(info.FetchedAt)
	}
	if err != nil {
		return res, err
	}
	res.Episodes, res.Warnings = len(an.Episodes), an.Warnings
	res.Changed, res.EpisodesUpdated, err = a.storeAnimeMetadata(ctx, an, info.FetchedAt)
	if err != nil {
		return res, fmt.Errorf("store metadata of anime %d: %w", aid, err)
	}
	if a.SettingBool(ctx, SettingAniDBImages) && an.Picture != "" {
		// The poster is a second request on its own limiter. A failure
		// costs the poster, not the metadata.
		if _, _, cached := c.images.Cached(an.Picture); !cached {
			if _, _, err := c.images.Poster(ctx, an.Picture); err != nil {
				a.Log.Info("AniDB poster not downloaded", "aid", aid, "error", err)
			} else {
				res.Changed = true
			}
		}
	}
	return res, nil
}

// anidbStop reports whether an error means "send nothing more now": the
// channel is off, unconfigured, out of budget or in back-off. A job that
// meets one ends quietly; retrying in a few seconds could only repeat it.
func anidbStop(err error) (string, bool) {
	var be *anidb.BackoffError
	switch {
	case errors.Is(err, anidb.ErrNotConfigured):
		return "not_configured", true
	case errors.Is(err, anidb.ErrDisabled):
		return "disabled", true
	case errors.Is(err, anidb.ErrBudget):
		return "daily_budget_used", true
	case errors.As(err, &be):
		return "backoff_" + be.Kind, true
	case errors.Is(err, anidb.ErrTimeout), errors.Is(err, anidb.ErrLoginFailed), errors.Is(err, anidb.ErrAccessDenied), errors.Is(err, anidb.ErrClientOutdated):
		// Each of these has put the channel into a back-off already.
		return "backoff", true
	}
	var se *anidb.ServerError
	if errors.As(err, &se) {
		return "server_error", true
	}
	return "", false
}

// AniDBMetadataJobResult is the stored result of an anidb_metadata job.
type AniDBMetadataJobResult struct {
	Refreshed []MetadataRefresh `json:"refreshed"`
	NotFound  []int             `json:"not_found,omitempty"`
	Failed    map[string]string `json:"failed,omitempty"`
	// Stopped names why the batch ended early; "" when it ran to its end.
	Stopped     string   `json:"stopped,omitempty"`
	Remaining   int      `json:"remaining"`
	Republished []string `json:"republished_dirs"`
}

func (a *App) runAniDBMetadata(ctx context.Context, j worker.Job) (any, error) {
	var p anidbMetadataPayload
	if err := decodePayload(j, &p); err != nil {
		return nil, err
	}
	c := a.anidbClients(ctx)
	res := AniDBMetadataJobResult{Refreshed: []MetadataRefresh{}, Failed: map[string]string{}, Republished: []string{}}
	aids := p.AIDs
	if len(aids) == 0 {
		if !c.cfg.HTTPConfigured() || !c.cfg.MetadataBackfill {
			res.Stopped = "not_configured"
			return res, nil
		}
		cands, err := a.metadataCandidates(ctx, c)
		if err != nil {
			return nil, err
		}
		for i, cand := range cands {
			if i == anidbMetadataBatch {
				res.Remaining = len(cands) - i
				break
			}
			aids = append(aids, cand.AID)
		}
	}
	var changed []int
	for i, aid := range aids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r, err := a.RefreshAnimeMetadata(ctx, aid, p.Force)
		if why, stop := anidbStop(err); stop {
			res.Stopped = why
			res.Remaining += len(aids) - i
			break
		}
		switch {
		case errors.Is(err, anidb.ErrNotFound):
			res.NotFound = append(res.NotFound, aid)
		case err != nil:
			res.Failed[fmt.Sprint(aid)] = err.Error()
		default:
			res.Refreshed = append(res.Refreshed, r)
			if r.Changed || r.EpisodesUpdated > 0 {
				changed = append(changed, aid)
			}
		}
		_ = j.Beat(ctx)
	}
	if len(changed) > 0 {
		a.RefreshTitles(ctx)
		dirs, err := a.PublishMetadata(ctx, changed)
		if err != nil {
			// The metadata is stored; the sidecars follow at the next
			// publish.
			a.Log.Warn("sidecars not rewritten after a metadata refresh", "error", err)
		}
		res.Republished = append(res.Republished, dirs...)
	}
	return res, nil
}

// EnqueueMetadataRefresh queues a refresh of one anime's metadata. The
// 24-hour rule for the same anime still applies inside the job.
func (a *App) EnqueueMetadataRefresh(ctx context.Context, aid int, force bool) (int64, bool, error) {
	return a.enqueue(ctx, KindAniDBMetadata, fmt.Sprintf("%s:%d", KindAniDBMetadata, aid), anidbMetadataPayload{AIDs: []int{aid}, Force: force}, store.EnqueueOptions{})
}

// anidbTitles loads the stored AniDB titles by anime.
func (a *App) anidbTitles(ctx context.Context) (map[int][]domain.Title, error) {
	rows, err := a.Store.Q().ListAniDBTitles(ctx)
	if err != nil {
		return nil, err
	}
	out := map[int][]domain.Title{}
	for _, t := range rows {
		out[int(t.Aid)] = append(out[int(t.Aid)], domain.Title{Lang: t.Lang, Type: t.Type, Value: t.Value})
	}
	return out, nil
}

// titleIndex builds the title index over the dataset titles and every title
// Kura has stored for an anime, whatever the source: AniDB's title list, and
// the English, romanised and native titles and the synonyms of AniList and
// ani.zip. That covers every anime metadata was fetched for, in the library
// or not, which is how the candidates of a tie get their titles.
func (a *App) titleIndex(ctx context.Context, loaded *datasets.Loaded) *identify.TitleIndex {
	extra, err := a.anidbTitles(ctx)
	if err != nil {
		a.Log.Warn("AniDB titles not loaded; identification goes on without them", "error", err)
	}
	if extra == nil {
		extra = map[int][]domain.Title{}
	}
	years := map[int]int{}
	if ext, err := a.loadExternal(ctx); err != nil {
		a.Log.Warn("AniList and ani.zip titles not loaded; identification goes on without them", "error", err)
	} else {
		for aid, titles := range externalTitles(ext, loaded) {
			extra[aid] = append(extra[aid], titles...)
		}
		for aid, y := range externalYears(ext, loaded) {
			years[aid] = y
		}
		// ani.zip's episode list is per AniDB anime, so it is not subject
		// to the shared-record rule and wins over AniList.
		for aid, z := range ext.zip {
			if y := aniZipYear(z); y > 0 {
				years[aid] = y
			}
		}
	}
	// AniDB's own start date is the authority for an AniDB anime.
	if rows, err := a.Store.Q().ListAniDBAnime(ctx); err != nil {
		a.Log.Warn("AniDB anime not loaded; the year guard goes on without them", "error", err)
	} else {
		for _, r := range rows {
			if y := leadingYear(r.StartDate); y > 0 {
				years[int(r.Aid)] = y
			}
		}
	}
	return identify.NewTitleIndexMeta(loaded.Effective.Anime, extra, years)
}

// leadingYear reads the year a date starts with ("1998-04-03", "1998-04",
// "1998"); 0 when there is none.
func leadingYear(date string) int {
	if len(date) < 4 {
		return 0
	}
	y, err := strconv.Atoi(date[:4])
	if err != nil || y < 1900 || y > 2100 {
		return 0
	}
	return y
}

// aniZipYear is the year the first regular episode of an ani.zip record
// aired; 0 when no regular episode carries a date.
func aniZipYear(z *anizip.Mapping) int {
	first := ""
	for _, e := range z.Episodes {
		if e.Kind == "R" && e.AirDate != "" && (first == "" || e.AirDate < first) {
			first = e.AirDate
		}
	}
	return leadingYear(first)
}

// AnimeFacts returns the year an anime first aired and its number of
// regular episodes, from what is stored: the title index's year (datasets,
// AniDB, ani.zip, AniList) and AniDB's or ani.zip's episode list. It sends
// nothing. When no source gives a year and AniList or ani.zip may be asked,
// it queues the ordinary metadata refresh of the anime, so that a later
// search has one; the refresh obeys each source's own limits.
func (a *App) AnimeFacts(ctx context.Context, aid int) (year, episodes int) {
	if data, titles, err := a.Data(ctx); err == nil && data != nil {
		if rec, ok := data.Index.Anime(aid); ok {
			year, episodes = rec.Year, rec.Last[domain.KindRegular]
		}
		if year == 0 {
			year = titles.Year(aid)
		}
	}
	q := a.Store.Q()
	if row, err := q.GetAniDBAnime(ctx, int64(aid)); err == nil {
		if year == 0 {
			year = leadingYear(row.StartDate)
		}
		if episodes == 0 {
			episodes = int(row.EpisodeCount)
		}
	}
	if year == 0 || episodes == 0 {
		if row, err := q.GetAniZipCache(ctx, int64(aid)); err == nil {
			if z, err := anizip.Parse([]byte(row.Body)); err == nil {
				if year == 0 {
					year = aniZipYear(z)
				}
				if episodes == 0 {
					for _, e := range z.Episodes {
						if e.Kind == "R" && e.Number > episodes {
							episodes = e.Number
						}
					}
				}
			}
		}
	}
	if al, az := a.MetadataSources(ctx); year == 0 && (al || az) {
		if _, _, err := a.EnqueueMetadata(ctx, aid, false); err != nil {
			a.Log.Warn("metadata refresh not queued", "aid", aid, "error", err)
		}
	}
	return year, episodes
}

// EpisodeRuntimes returns the length in minutes of the episodes of an anime
// from the stored AniDB record, and from ani.zip where that has none. It
// sends nothing.
func (a *App) EpisodeRuntimes(ctx context.Context, aid int) map[domain.EpisodeRef]int {
	out := map[domain.EpisodeRef]int{}
	q := a.Store.Q()
	if row, err := q.GetAniZipCache(ctx, int64(aid)); err == nil && row.NotFound == 0 {
		if z, err := anizip.Parse([]byte(row.Body)); err == nil {
			for _, e := range z.Episodes {
				if e.Runtime > 0 {
					out[domain.EpisodeRef{AID: aid, Kind: domain.EpKind(e.Kind), Number: e.Number}] = e.Runtime
				}
			}
		}
	}
	if eps, err := q.ListAniDBEpisodesOf(ctx, int64(aid)); err == nil {
		for _, e := range eps {
			if e.LengthMinutes > 0 {
				out[domain.EpisodeRef{AID: aid, Kind: domain.EpKind(e.Kind), Number: int(e.Number)}] = int(e.LengthMinutes)
			}
		}
	}
	return out
}

// singleRecords returns the AniList record of each AniDB anime that counts
// for it: only the anime's single record does. A record shared by several
// AniDB anime (one AniList entry for what AniDB splits) would give them all
// the same titles and make every title match among them ambiguous by
// construction.
func singleRecords(ext *externalMeta, data *datasets.Loaded) map[int]*anilist.Media {
	out := map[int]*anilist.Media{}
	shared := map[int]int{}
	for aid := range ext.states {
		for _, id := range ext.linksOf(data, aid) {
			shared[id]++
		}
	}
	for aid := range ext.states {
		ids := ext.linksOf(data, aid)
		if len(ids) != 1 || shared[ids[0]] != 1 {
			continue
		}
		if m := ext.media[ids[0]]; m != nil {
			out[aid] = m
		}
	}
	return out
}

// externalTitles lists the titles AniList (under the rule of singleRecords)
// and ani.zip supplied, per AniDB anime.
func externalTitles(ext *externalMeta, data *datasets.Loaded) map[int][]domain.Title {
	out := map[int][]domain.Title{}
	for aid, m := range singleRecords(ext, data) {
		add := func(lang, typ, v string) {
			if v != "" {
				out[aid] = append(out[aid], domain.Title{Lang: lang, Type: typ, Value: v})
			}
		}
		add("en", "official", m.Title.English)
		add("x-jat", "main", m.Title.Romaji)
		add("ja", "official", m.Title.Native)
		for _, syn := range m.Synonyms {
			// A synonym of two or three characters names too much, like
			// AniDB's short titles.
			if len([]rune(syn)) > 3 {
				add("", "synonym", syn)
			}
		}
	}
	for aid, z := range ext.zip {
		langs := make([]string, 0, len(z.Titles))
		for l := range z.Titles {
			langs = append(langs, l)
		}
		sort.Strings(langs)
		for _, l := range langs {
			if v := z.Titles[l]; v != "" {
				out[aid] = append(out[aid], domain.Title{Lang: l, Type: "official", Value: v})
			}
		}
	}
	return out
}

// externalYears lists the year each anime first aired according to AniList,
// under the rule of singleRecords.
func externalYears(ext *externalMeta, data *datasets.Loaded) map[int]int {
	out := map[int]int{}
	for aid, m := range singleRecords(ext, data) {
		switch {
		case m.StartDate.Year > 0:
			out[aid] = m.StartDate.Year
		case m.SeasonYear > 0:
			out[aid] = m.SeasonYear
		}
	}
	return out
}

// RefreshTitles rebuilds the title index after AniDB titles changed. The
// mapping data itself is kept.
func (a *App) RefreshTitles(ctx context.Context) {
	a.loadMu.Lock()
	defer a.loadMu.Unlock()
	st := a.data.Load()
	if st == nil || st.loaded == nil {
		return
	}
	a.data.Store(&dataState{loaded: st.loaded, titles: a.titleIndex(ctx, st.loaded), err: st.err, loadedAt: st.loadedAt})
}

// SearchTitles is the title source of the search planner: the dataset
// titles followed by the AniDB titles Kura has stored for the anime.
func (a *App) SearchTitles(ctx context.Context, data *datasets.Loaded) indexer.TitleSource {
	return indexer.MergedTitles{Base: indexer.IndexTitles{Index: data.Index}, Extra: func(aid int) []domain.Title {
		rows, err := a.Store.Q().ListAniDBTitlesOf(ctx, int64(aid))
		if err != nil {
			return nil
		}
		// The planner takes titles of one rank in the order given:
		// English before romanised before the rest.
		rank := map[string]int{"en": 0, "x-jat": 1}
		sort.SliceStable(rows, func(i, j int) bool {
			ri, ok := rank[rows[i].Lang]
			if !ok {
				ri = 2
			}
			rj, ok := rank[rows[j].Lang]
			if !ok {
				rj = 2
			}
			return ri < rj
		})
		out := make([]domain.Title, 0, len(rows))
		for _, t := range rows {
			out = append(out, domain.Title{Lang: t.Lang, Type: t.Type, Value: t.Value})
		}
		return out
	}}
}

// addPosters attaches the cached poster of each anime to the planner's
// inputs. Only files already in Kura's own cache are read; nothing is
// downloaded here.
func (a *App) addPosters(ctx context.Context, in *library.Inputs) {
	if !a.SettingBool(ctx, SettingAniDBImages) {
		return
	}
	rows, err := a.Store.Q().ListAniDBAnime(ctx)
	if err != nil {
		return
	}
	pic := map[int]string{}
	for _, r := range rows {
		pic[int(r.Aid)] = r.Picture
	}
	c := a.anidbClients(ctx)
	for i := range in.Anime {
		m := in.Anime[i].Meta
		if m == nil || pic[in.Anime[i].AID] == "" {
			continue
		}
		if data, ext, ok := c.images.Cached(pic[in.Anime[i].AID]); ok {
			m.Poster, m.PosterExt = data, ext
		}
	}
}

// PublishMetadata rewrites the sidecar files of the given anime in every
// presentation and reports the changed show directories to the media
// server. It applies write_file operations only, and only inside show
// folders that are already published: a metadata refresh never creates,
// moves, retargets or removes a link, whatever else a full publish would
// have to do. It returns the directories reported, in the media server's
// namespace.
func (a *App) PublishMetadata(ctx context.Context, aids []int) ([]string, error) {
	want := map[int]bool{}
	for _, aid := range aids {
		want[aid] = true
	}
	pres, err := a.Store.Q().ListPresentations(ctx)
	if err != nil {
		return nil, err
	}
	var reported []string
	for _, p := range pres {
		dirs, err := a.publishMetadata(ctx, p, want)
		if err != nil {
			return reported, fmt.Errorf("presentation %s: %w", p.Name, err)
		}
		reported = append(reported, dirs...)
	}
	return reported, nil
}

func (a *App) publishMetadata(ctx context.Context, pres db.Presentation, want map[int]bool) ([]string, error) {
	l := a.pubLock(pres.ID)
	l.Lock()
	defer l.Unlock()
	in, err := a.libraryInputs(ctx, pres)
	if err != nil {
		return nil, err
	}
	// The show folders these anime are published in: their own in mode
	// "anidb", the folder of their show in mode "franchise".
	folders := map[string]bool{}
	if pres.Mode == library.ModeFranchise {
		showFolder := map[int64]string{}
		for _, s := range in.Layout.Shows {
			showFolder[s.ID] = s.Folder
		}
		placed := map[int64]int64{}
		for _, s := range in.Layout.Seasons {
			placed[s.AnimeID] = s.ShowID
		}
		for _, an := range in.Anime {
			if show, ok := placed[an.ID]; ok && want[an.AID] {
				folders[showFolder[show]] = true
			}
		}
	} else {
		for _, an := range in.Anime {
			if want[an.AID] && an.FolderName != "" {
				folders[an.FolderName] = true
			}
		}
	}
	if len(folders) == 0 {
		return nil, nil // nothing of these anime is published yet
	}
	// The sidecars follow the stored layout. Dates that arrived may call
	// for a renumber into release order (ADR 0026), which moves links and
	// stores numbers: that is a full publish's, which is queued when
	// publish.auto is on, and not done here.
	release := in.SeasonOrder != library.SeasonOrderFrozen
	in.SeasonOrder = library.SeasonOrderFrozen
	desired, rep := library.Plan(in)
	if release && len(rep.OutOfOrder) > 0 {
		if err := a.AutoPublish(ctx); err != nil {
			return nil, err
		}
	}
	pub, _, err := a.publisher(ctx, pres)
	if errors.Is(err, ErrNoTargets) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	journal := a.Store.Journal(ctx, pres.ID)
	owned, err := a.Store.Owned(ctx, pres.ID)
	if err != nil {
		return nil, err
	}
	plan, err := pub.Plan(ctx, desired, owned)
	if err != nil {
		return nil, err
	}
	// An episode's .nfo is written only beside a link that is already
	// published; one whose link a full publish has yet to create waits for
	// that publish.
	stems := map[string]bool{}
	for rel := range owned.Links {
		if i := strings.LastIndexByte(rel, '.'); i > strings.LastIndexByte(rel, '/') {
			rel = rel[:i]
		}
		stems[rel] = true
	}
	var ops []publish.Op
	for _, op := range plan.Ops {
		if op.Kind != publish.OpWriteFile {
			continue
		}
		top, _, _ := strings.Cut(op.RelPath, "/")
		slash := strings.LastIndexByte(op.RelPath, '/')
		if slash < 0 || !folders[top] {
			continue
		}
		if _, ok := owned.Dirs[op.RelPath[:slash]]; !ok {
			continue
		}
		base := op.RelPath[slash+1:]
		if strings.HasSuffix(base, ".nfo") && base != "tvshow.nfo" && base != "season.nfo" && !stems[strings.TrimSuffix(op.RelPath, ".nfo")] {
			continue
		}
		// A still, like an episode's .nfo, goes only beside a link that is
		// already published.
		if i := strings.LastIndex(op.RelPath, "-thumb."); i > slash && !stems[op.RelPath[:i]] {
			continue
		}
		ops = append(ops, op)
	}
	if len(ops) == 0 {
		return nil, nil
	}
	plan.Ops = ops
	res, err := pub.Apply(ctx, plan, journal, publish.Options{})
	if res.Counts.Changed > 0 {
		counts := map[string]int{string(publish.OpWriteFile): len(ops)}
		if eerr := a.Store.Emit(ctx, a.Store.Q(), "publish.applied", map[string]any{"presentation": pres.Name, "ops": counts,
			"result": res.Counts, "changed_dirs": ChangedRel(res), "cause": "metadata"}); eerr != nil && err == nil {
			err = eerr
		}
	}
	var reported []string
	if len(res.ChangedDirs) > 0 {
		reported = a.NotifyChanged(ctx, pres.ID, a.ScanDirs(ctx, pres.RootPath, res))
	}
	return reported, err
}
