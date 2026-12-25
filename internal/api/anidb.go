package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/store/db"
)

// tierLabel is the fixed wording a tier is shown with. A "verified" claim
// rests on a hash an index supplied, and says so wherever it appears.
func tierLabel(tier string) string {
	switch domain.Tier(tier) {
	case domain.TierVerified:
		return "Verified by AniDB file record (" + identify.LabelHashFromIndex + ")"
	case domain.TierMatched:
		return "Matched to an AniDB file record"
	case domain.TierInferred:
		return "Inferred from names and mappings"
	case domain.TierWeak:
		return "Unconfirmed guess"
	}
	return ""
}

func anidbSettingsDTO(c app.AniDBSettings) M {
	return M{"enabled": c.Enabled, "http_enabled": c.HTTPEnabled, "udp_enabled": c.UDPEnabled,
		"http_client": c.HTTPClient, "http_client_version": c.HTTPClientVersion, "udp_client": c.UDPClient, "udp_client_version": c.UDPClientVersion,
		"username": c.Username, "password_set": c.Password != "", "http_daily_budget": c.HTTPDailyBudget, "udp_daily_budget": c.UDPDailyBudget,
		"udp_local_port": c.UDPLocalPort, "udp_keepalive": c.UDPKeepAlive, "metadata_backfill": c.MetadataBackfill, "file_lookups": c.FileLookups,
		"http_configured": c.HTTPConfigured(), "udp_configured": c.UDPConfigured(),
		"limits": M{"http_daily_budget_max": app.MaxHTTPDailyBudget, "udp_daily_budget_max": app.MaxUDPDailyBudget}}
}

func (s *Server) handleGetAniDB(w http.ResponseWriter, r *http.Request) error {
	cfg, err := s.app.AniDBSettings(r.Context())
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, anidbSettingsDTO(cfg))
}

// anidbInput is the body of PUT /settings/anidb. A field that is absent
// keeps its stored value, so a client can flip one switch without knowing
// the rest. The password is write-only: absent or empty keeps the stored
// one, and clear_password removes it.
type anidbInput struct {
	Enabled           *bool   `json:"enabled"`
	HTTPEnabled       *bool   `json:"http_enabled"`
	UDPEnabled        *bool   `json:"udp_enabled"`
	HTTPClient        *string `json:"http_client"`
	HTTPClientVersion *int    `json:"http_client_version"`
	UDPClient         *string `json:"udp_client"`
	UDPClientVersion  *int    `json:"udp_client_version"`
	Username          *string `json:"username"`
	Password          string  `json:"password"`
	ClearPassword     bool    `json:"clear_password"`
	HTTPDailyBudget   *int    `json:"http_daily_budget"`
	UDPDailyBudget    *int    `json:"udp_daily_budget"`
	UDPLocalPort      *int    `json:"udp_local_port"`
	UDPKeepAlive      *bool   `json:"udp_keepalive"`
	MetadataBackfill  *bool   `json:"metadata_backfill"`
	FileLookups       *bool   `json:"file_lookups"`
}

func set[T any](dst *T, src *T) {
	if src != nil {
		*dst = *src
	}
}

// apply lays the fields the request carries over a configuration. The
// password is taken as given: empty means "keep the stored one" to the
// callers.
func (in anidbInput) apply(cfg *app.AniDBSettings) {
	cfg.Password = in.Password
	set(&cfg.Enabled, in.Enabled)
	set(&cfg.HTTPEnabled, in.HTTPEnabled)
	set(&cfg.UDPEnabled, in.UDPEnabled)
	set(&cfg.HTTPClient, in.HTTPClient)
	set(&cfg.HTTPClientVersion, in.HTTPClientVersion)
	set(&cfg.UDPClient, in.UDPClient)
	set(&cfg.UDPClientVersion, in.UDPClientVersion)
	set(&cfg.Username, in.Username)
	set(&cfg.HTTPDailyBudget, in.HTTPDailyBudget)
	set(&cfg.UDPDailyBudget, in.UDPDailyBudget)
	set(&cfg.UDPLocalPort, in.UDPLocalPort)
	set(&cfg.UDPKeepAlive, in.UDPKeepAlive)
	set(&cfg.MetadataBackfill, in.MetadataBackfill)
	set(&cfg.FileLookups, in.FileLookups)
}

func (s *Server) handlePutAniDB(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in anidbInput
	if err := decode(r, &in); err != nil {
		return err
	}
	cfg, err := s.app.AniDBSettings(ctx)
	if err != nil {
		return err
	}
	in.apply(&cfg)
	if in.ClearPassword && in.Password != "" {
		return errField("clear_password", "cannot be combined with a new password")
	}
	err = s.app.SetAniDBSettings(ctx, cfg, in.ClearPassword)
	var bad *app.ErrInvalidAniDBSettings
	if errors.As(err, &bad) {
		return errInvalid(bad.Fields)
	}
	if err != nil {
		return err
	}
	if cfg, err = s.app.AniDBSettings(ctx); err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, anidbSettingsDTO(cfg))
}

// handleTestAniDB sends a UDP PING, a UDP AUTH and one HTTP request with
// the stored configuration. All three go through the limiters, so the call
// takes a few seconds and can be refused by a back-off or a budget.
func (s *Server) handleTestAniDB(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in anidbInput
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	if in == (anidbInput{}) {
		res, err := s.app.TestAniDB(ctx)
		if err != nil {
			return err
		}
		return writeJSON(w, http.StatusOK, res)
	}
	// A draft: the stored configuration with the fields of the body laid
	// over it, tested and not stored.
	cfg, err := s.app.AniDBSettings(ctx)
	if err != nil {
		return err
	}
	if in.ClearPassword && in.Password != "" {
		return errField("clear_password", "cannot be combined with a new password")
	}
	in.apply(&cfg)
	if in.ClearPassword {
		// Validation refuses a UDP channel without a password; a draft
		// that clears it tests the HTTP channel alone.
		cfg.Password, cfg.UDPEnabled = "", false
	}
	res, err := s.app.TestAniDBDraft(ctx, cfg)
	var bad *app.ErrInvalidAniDBSettings
	if errors.As(err, &bad) {
		return errInvalid(bad.Fields)
	}
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleAniDBStatus(w http.ResponseWriter, r *http.Request) error {
	st, err := s.app.AniDBStatus(r.Context())
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, st)
}

// animeRow reads the row of one anime: all a handler needs for the AniDB ID,
// or to know that the anime exists. animeByID also adds up the anime's
// episodes and reads the whole review queue, which is too much for a poster.
func (s *Server) animeRow(ctx context.Context, id int64) (db.Anime, error) {
	row, err := s.app.Store.R().GetAnime(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return db.Anime{}, errNotFound("anime")
	}
	return row, err
}

// animeAID returns the AniDB ID of the anime a request names. An unknown
// anime is 404, one without an AniDB ID 409.
func (s *Server) animeAID(r *http.Request) (int, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return 0, err
	}
	row, err := s.animeRow(r.Context(), id)
	if err != nil {
		return 0, err
	}
	if !row.AnidbAid.Valid {
		return 0, errConflict("provisional_anime", "the anime has no AniDB ID yet; promote it first")
	}
	return int(row.AnidbAid.Int64), nil
}

// handleRefreshMetadata queues a metadata refresh of one anime: from
// AniList and ani.zip when either is enabled, and from AniDB when its HTTP
// API is configured. The AniDB job asks AniDB only when the stored answer is
// at least a day old; force lowers the usual re-fetch age to that day and
// no further, and to twelve hours for the other two sources.
func (s *Server) handleRefreshMetadata(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in struct {
		Force bool `json:"force"`
	}
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	aid, err := s.animeAID(r)
	if err != nil {
		return err
	}
	cfg, err := s.app.AniDBSettings(ctx)
	if err != nil {
		return err
	}
	al, az := s.app.MetadataSources(ctx)
	if !cfg.HTTPConfigured() && !al && !az {
		return errConflict("anidb_not_configured", "no metadata source can be asked: the AniDB HTTP API is not enabled and configured, and AniList and ani.zip are switched off")
	}
	out := M{"aid": aid, "sources": []string{}}
	var sources []string
	if al || az {
		id, created, err := s.app.EnqueueMetadata(ctx, aid, in.Force)
		if err != nil {
			return err
		}
		out["job_id"], out["created"] = id, created
		if al {
			sources = append(sources, app.SourceAniList)
		}
		if az {
			sources = append(sources, app.SourceAniZip)
		}
	}
	if cfg.HTTPConfigured() {
		id, created, err := s.app.EnqueueMetadataRefresh(ctx, aid, in.Force)
		if err != nil {
			return err
		}
		// The AniDB job is the one reported when it is the only one.
		if _, ok := out["job_id"]; !ok {
			out["job_id"], out["created"] = id, created
		}
		out["anidb_job_id"] = id
		sources = append(sources, app.SourceAniDB)
	}
	out["sources"] = sources
	return writeJSON(w, http.StatusAccepted, out)
}

func (s *Server) handleRelatedAnime(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	aid, err := s.animeAID(r)
	if err != nil {
		return err
	}
	related, err := s.app.Related(ctx, aid)
	if err != nil {
		return err
	}
	f, err := s.app.FranchiseOf(ctx, aid)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, M{"aid": aid, "franchise_id": f.ID, "franchise_members": f.Members, "franchise_override": f.Override,
		"related": related, "franchise_relations": franchiseRelationList()})
}

func franchiseRelationList() []string {
	return []string{"alternative_setting", "alternative_version", "full_story", "parent_story", "prequel", "sequel", "side_story", "summary"}
}

func (s *Server) handlePutFranchise(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in struct {
		FranchiseID int    `json:"franchise_id"`
		Note        string `json:"note"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.FranchiseID <= 0 || in.FranchiseID > 100_000_000 {
		return errField("franchise_id", "must be a positive AniDB anime ID")
	}
	if len(in.Note) > 500 {
		return errField("note", "at most 500 characters")
	}
	aid, err := s.animeAID(r)
	if err != nil {
		return err
	}
	if err := s.app.SetFranchiseOverride(ctx, aid, in.FranchiseID, in.Note); err != nil {
		return err
	}
	f, err := s.app.FranchiseOf(ctx, aid)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, M{"aid": aid, "franchise_id": f.ID, "franchise_members": f.Members, "franchise_override": f.Override})
}

func (s *Server) handleDeleteFranchise(w http.ResponseWriter, r *http.Request) error {
	aid, err := s.animeAID(r)
	if err != nil {
		return err
	}
	if err := s.app.SetFranchiseOverride(r.Context(), aid, 0, ""); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// animeMeta is the stored AniDB metadata of one anime as the API shows it.
type animeMeta struct {
	title, description, start, end, picture, typ, source, fetchedAt string
	episodeCount                                                    int64
	// poster is true when the anime's poster is in Kura's image cache.
	poster bool
	// sources says which source supplied which field.
	sources map[string]string
	// anidb is true when the row holds AniDB's own metadata.
	anidb bool
}

// animeMetaIndex loads the anime-level metadata of every anime, with the
// title chosen by the language preference.
func (s *Server) animeMetaIndex(ctx context.Context) (map[int64]animeMeta, map[int]int, error) {
	q := s.app.Store.R()
	rows, err := q.ListAniDBAnime(ctx)
	if err != nil {
		return nil, nil, err
	}
	out := map[int64]animeMeta{}
	if len(rows) > 0 {
		order, err := library.TitleOrder(ctx, s.app.Store)
		if err != nil {
			return nil, nil, err
		}
		titles := map[int64][]domain.Title{}
		trs, err := q.ListAniDBTitles(ctx)
		if err != nil {
			return nil, nil, err
		}
		for _, t := range trs {
			titles[t.Aid] = append(titles[t.Aid], domain.Title{Lang: t.Lang, Type: t.Type, Value: t.Value})
		}
		for _, r := range rows {
			out[r.Aid] = animeMeta{title: library.PreferredTitle(titles[r.Aid], order, ""), description: library.CleanDescription(r.Description),
				start: r.StartDate, end: r.EndDate, picture: r.Picture, typ: r.Type, source: r.Source, fetchedAt: r.FetchedAt, episodeCount: r.EpisodeCount, anidb: true}
		}
	}
	// What AniList and ani.zip supplied fills what AniDB did not: the
	// merge rule is the planner's own.
	merged, err := s.app.MergedMeta(ctx)
	if err != nil {
		return nil, nil, err
	}
	cached, err := s.app.CachedImages(ctx)
	if err != nil {
		return nil, nil, err
	}
	for aid, m := range merged {
		am := out[int64(aid)]
		if am.title == "" {
			am.title = m.Title
		}
		if am.description == "" {
			am.description = m.Plot
		}
		if am.start == "" {
			am.start = m.StartDate
		}
		if am.end == "" {
			am.end = m.EndDate
		}
		am.poster, am.sources = app.FirstCachedPoster(m, cached) != "", m.Sources
		out[int64(aid)] = am
	}
	franchises, err := s.app.FranchiseIDs(ctx)
	if err != nil {
		return nil, nil, err
	}
	return out, franchises, nil
}

func optStr(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// addAnimeMeta adds the optional metadata fields to an anime object. They
// are null until the anime's metadata was fetched.
func addAnimeMeta(out M, aid int64, hasAID bool, meta map[int64]animeMeta, franchises map[int]int) {
	out["preferred_title"], out["description"], out["start_date"], out["end_date"] = nil, nil, nil, nil
	out["picture"], out["metadata"], out["franchise_id"] = nil, nil, nil
	out["poster_url"], out["metadata_sources"] = nil, nil
	if !hasAID {
		return
	}
	out["franchise_id"] = int(aid)
	if f, ok := franchises[int(aid)]; ok {
		out["franchise_id"] = f
	}
	m, ok := meta[aid]
	if !ok {
		return
	}
	out["preferred_title"], out["description"] = optStr(m.title), optStr(m.description)
	out["start_date"], out["end_date"], out["picture"] = optStr(m.start), optStr(m.end), optStr(m.picture)
	if m.anidb {
		out["metadata"] = M{"source": m.source, "fetched_at": m.fetchedAt, "type": m.typ, "episode_count": m.episodeCount}
	}
	if m.sources != nil {
		out["metadata_sources"] = m.sources
	}
	// The poster is served from Kura's image cache by GET /anime/{id}/poster.
	if id, ok := out["id"].(int64); ok && m.poster {
		out["poster_url"] = Prefix + "/anime/" + strconv.FormatInt(id, 10) + "/poster"
	}
}

// episodeMeta is the stored AniDB metadata of one episode.
type episodeMeta struct {
	eid, length      int64
	airDate, summary string
	titles           map[string]string
}

func (s *Server) episodeMetaIndex(ctx context.Context, aid int64) (map[[2]any]episodeMeta, []string, error) {
	q := s.app.Store.R()
	eps, err := q.ListAniDBEpisodesOf(ctx, aid)
	if err != nil || len(eps) == 0 {
		return nil, nil, err
	}
	order, err := library.TitleOrder(ctx, s.app.Store)
	if err != nil {
		return nil, nil, err
	}
	titles := map[int64]map[string]string{}
	trs, err := q.ListAniDBEpisodeTitlesOf(ctx, aid)
	if err != nil {
		return nil, nil, err
	}
	for _, t := range trs {
		if titles[t.Eid] == nil {
			titles[t.Eid] = map[string]string{}
		}
		if titles[t.Eid][t.Lang] == "" {
			titles[t.Eid][t.Lang] = t.Value
		}
	}
	out := map[[2]any]episodeMeta{}
	for _, e := range eps {
		out[[2]any{e.Kind, e.Number}] = episodeMeta{eid: e.Eid, length: e.LengthMinutes, airDate: e.AirDate, summary: library.CleanDescription(e.Summary), titles: titles[e.Eid]}
	}
	return out, order, nil
}

// addEpisodeMeta adds the optional metadata fields to an episode object.
func addEpisodeMeta(ep M, m episodeMeta, ok bool, order []string) {
	ep["air_date"], ep["length_minutes"], ep["summary"], ep["titles"], ep["preferred_title"] = nil, nil, nil, M{}, nil
	if !ok {
		return
	}
	ep["air_date"], ep["summary"] = optStr(m.airDate), optStr(m.summary)
	if m.length > 0 {
		ep["length_minutes"] = m.length
	}
	if m.titles != nil {
		ep["titles"] = m.titles
		ep["preferred_title"] = optStr(library.PreferredEpisodeTitle(m.titles, order))
		if ep["title"] == nil {
			ep["title"] = ep["preferred_title"]
		}
	}
	if ep["anidb_eid"] == nil && m.eid > 0 {
		ep["anidb_eid"] = m.eid
	}
}
