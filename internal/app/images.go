package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// imageIndexTTL is how long the image index is reused. A refresh and an
// image download drop it at once; the age bound covers every other change
// (a setting, AniDB metadata).
const imageIndexTTL = 15 * time.Second

// imageIndex says which image URL belongs to which anime and episode. It
// is what the image routes need from the merged metadata, kept so that a
// page of fifty stills does not merge the whole library fifty times.
type imageIndex struct {
	at time.Time
	// posters are an anime's poster URLs, preferred first.
	posters map[int][]string
	thumbs  map[int]map[library.EpisodeKey]string
	// seasons and specials are an anime's TMDB season poster and the
	// poster of its series' specials.
	seasons, specials map[int]string
}

func (a *App) imageIndex(ctx context.Context) (*imageIndex, error) {
	if idx := a.imgIdx.Load(); idx != nil && time.Since(idx.at) < imageIndexTTL {
		return idx, nil
	}
	meta, err := a.MergedMeta(ctx)
	if err != nil {
		return nil, err
	}
	idx := &imageIndex{at: time.Now(), posters: map[int][]string{}, thumbs: map[int]map[library.EpisodeKey]string{},
		seasons: map[int]string{}, specials: map[int]string{}}
	for aid, m := range meta {
		if m == nil {
			continue
		}
		if m.SeasonPosterURL != "" {
			idx.seasons[aid] = m.SeasonPosterURL
		}
		if m.SpecialsPosterURL != "" {
			idx.specials[aid] = m.SpecialsPosterURL
		}
		if urls := posterURLs(m); len(urls) > 0 {
			idx.posters[aid] = urls
		}
		for k, e := range m.Episodes {
			if e.ThumbURL == "" {
				continue
			}
			if idx.thumbs[aid] == nil {
				idx.thumbs[aid] = map[library.EpisodeKey]string{}
			}
			idx.thumbs[aid][k] = e.ThumbURL
		}
	}
	a.imgIdx.Store(idx)
	return idx, nil
}

// posterURLs lists an anime's poster URLs, preferred first.
func posterURLs(m *library.Meta) []string {
	if len(m.PosterURLs) > 0 {
		return m.PosterURLs
	}
	if m.PosterURL != "" {
		return []string{m.PosterURL}
	}
	return nil
}

// FirstCachedPoster returns the first of an anime's poster URLs that the
// image cache holds, or "". cached is CachedImages.
func FirstCachedPoster(m *library.Meta, cached map[string]bool) string {
	if m == nil {
		return ""
	}
	for _, u := range posterURLs(m) {
		if cached[u] {
			return u
		}
	}
	return ""
}

// cachedImage loads an image from the cache by its source URL. It never
// fetches: ok is false until the image job downloaded the file.
func (a *App) cachedImage(ctx context.Context, url string) (data []byte, ext string, ok bool) {
	if url == "" {
		return nil, "", false
	}
	row, err := a.Store.R().GetMetadataImage(ctx, url)
	if err != nil || row.State != "ok" {
		return nil, "", false
	}
	data, ok = a.metaClients(ctx).images.Load(row.Url, row.Ext)
	return data, row.Ext, ok
}

// ErrNoSuchEpisode reports an episode row that does not exist.
var ErrNoSuchEpisode = errors.New("no such episode")

// StillOf returns the cached still of an episode, by the episode's row ID.
// It never fetches anything.
func (a *App) StillOf(ctx context.Context, episodeID int64) (data []byte, ext string, ok bool, err error) {
	var (
		kind   string
		number int64
		aid    sql.NullInt64
	)
	err = a.Store.ReadDB().QueryRowContext(ctx, `SELECT e.kind, e.number, a.anidb_aid FROM episodes e JOIN anime a ON a.id = e.anime_id WHERE e.id = ?`, episodeID).Scan(&kind, &number, &aid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", false, ErrNoSuchEpisode
	}
	if err != nil {
		return nil, "", false, err
	}
	if !aid.Valid {
		return nil, "", false, nil
	}
	idx, err := a.imageIndex(ctx)
	if err != nil {
		return nil, "", false, err
	}
	data, ext, ok = a.cachedImage(ctx, idx.thumbs[int(aid.Int64)][library.EpisodeKey{Kind: domain.EpKind(kind), Number: int(number)}])
	return data, ext, ok, nil
}

// StillsOf reports which of an anime's episodes have a cached still, for
// the episode list.
func (a *App) StillsOf(ctx context.Context, aid int) map[library.EpisodeKey]bool {
	out := map[library.EpisodeKey]bool{}
	idx, err := a.imageIndex(ctx)
	if err != nil || len(idx.thumbs[aid]) == 0 {
		return out
	}
	cached, err := a.CachedImages(ctx)
	if err != nil {
		return out
	}
	for k, url := range idx.thumbs[aid] {
		if cached[url] {
			out[k] = true
		}
	}
	return out
}

// SeasonPosterOf returns the poster the published tree shows for one
// season of a stored show, as the sidecars have it: the anime's TMDB season
// poster, else the poster of the anime placed there; for season 0 (the
// specials) TMDB's specials poster of the show's first season, else that
// anime's poster. It never fetches anything.
func (a *App) SeasonPosterOf(ctx context.Context, pres db.Presentation, showID int64, season int) (data []byte, ext string, ok bool, err error) {
	if pres.Mode != library.ModeFranchise {
		return nil, "", false, ErrNotFranchise
	}
	rows, err := a.Store.R().ListPresentationSeasons(ctx, pres.ID)
	if err != nil {
		return nil, "", false, err
	}
	var pick *db.PresentationSeason
	found := false
	for i := range rows {
		r := &rows[i]
		if r.ShowID != showID {
			continue
		}
		found = true
		switch {
		case season == 0 && (pick == nil || r.Season < pick.Season):
			pick = r
		case season > 0 && int(r.Season) == season:
			pick = r
		}
	}
	if !found {
		return nil, "", false, ErrNoSuchShow
	}
	if pick == nil {
		return nil, "", false, ErrNoSuchSeason
	}
	var aid sql.NullInt64
	if err := a.Store.ReadDB().QueryRowContext(ctx, `SELECT anidb_aid FROM anime WHERE id = ?`, pick.AnimeID).Scan(&aid); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, "", false, err
	}
	if !aid.Valid {
		return nil, "", false, nil
	}
	if idx, err := a.imageIndex(ctx); err == nil {
		u := idx.seasons[int(aid.Int64)]
		if season == 0 {
			u = idx.specials[int(aid.Int64)]
		}
		if data, ext, ok = a.cachedImage(ctx, u); ok {
			return data, ext, true, nil
		}
	}
	data, ext, ok = a.PosterOf(ctx, int(aid.Int64))
	return data, ext, ok, nil
}

// LibraryRefresh is what EnqueueMetadataAll queued.
type LibraryRefresh struct {
	Anime   int      `json:"anime"`
	JobIDs  []int64  `json:"job_ids"`
	Created int      `json:"created"`
	Sources []string `json:"sources"`
	// AniDBJobID is the AniDB backfill job, when the AniDB HTTP API is
	// configured; 0 otherwise.
	AniDBJobID int64 `json:"anidb_job_id,omitempty"`
}

// ErrNoMetadataSource reports that no metadata source may be asked.
var ErrNoMetadataSource = errors.New("no metadata source can be asked")

// EnqueueMetadataAll queues a metadata refresh of every library anime. The
// anime are split into jobs of metadataBatch; each job keeps the time
// budget of a refresh and hands what it did not reach to a follow-up job,
// and every request still passes the AniList and ani.zip clients' own
// rate limits and caches. With AniDB's HTTP API configured, the AniDB
// backfill job is queued as well; its limiter and its 24-hour rule per
// anime decide what it asks.
func (a *App) EnqueueMetadataAll(ctx context.Context, force bool) (LibraryRefresh, error) {
	out := LibraryRefresh{JobIDs: []int64{}, Sources: []string{}}
	cfg, err := a.AniDBSettings(ctx)
	if err != nil {
		return out, err
	}
	al, az := a.MetadataSources(ctx)
	if !al && !az && !cfg.HTTPConfigured() {
		return out, ErrNoMetadataSource
	}
	aids, err := a.libraryAIDs(ctx)
	if err != nil {
		return out, err
	}
	out.Anime = len(aids)
	if al || az {
		if al {
			out.Sources = append(out.Sources, SourceAniList)
		}
		if az {
			out.Sources = append(out.Sources, SourceAniZip)
		}
		for i, n := 0, 0; i < len(aids); i, n = i+metadataBatch, n+1 {
			chunk := aids[i:min(i+metadataBatch, len(aids))]
			id, created, err := a.enqueue(ctx, KindMetadataRefresh, fmt.Sprintf("%s:all:%d", KindMetadataRefresh, n),
				metadataPayload{AIDs: chunk, Force: force, Continue: true}, store.EnqueueOptions{MaxAttempts: 1})
			if err != nil {
				return out, err
			}
			out.JobIDs = append(out.JobIDs, id)
			if created {
				out.Created++
			}
		}
	}
	if cfg.HTTPConfigured() {
		id, created, err := a.enqueue(ctx, KindAniDBMetadata, KindAniDBMetadata, anidbMetadataPayload{Force: force}, store.EnqueueOptions{MaxAttempts: 1})
		if err != nil {
			return out, err
		}
		out.AniDBJobID = id
		if created {
			out.Created++
		}
		out.Sources = append(out.Sources, SourceAniDB)
	}
	return out, nil
}
