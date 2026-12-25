package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/store/db"
)

// The Sonarr-compatible API (ADR 0027, docs/sonarr-compat.md): the part of
// Sonarr's /api/v3 that request managers such as Seerr call, answered in
// Kura's terms. A "series" is one TVDB series, and its ID is the TVDB ID;
// a request becomes one Kura monitor per AniDB anime of the requested
// seasons. The shapes were read from Seerr's Sonarr client; no Sonarr or
// Seerr code is copied.

// SonarrPrefix is where the Sonarr-compatible API is served.
const SonarrPrefix = "/api/v3"

// sonarrVersion is the version the facade reports: a client tells Sonarr
// v3 from v4 by its major number, and v4 asks for no language profiles.
const sonarrVersion = "4.0.0.0"

func (s *Server) sonarrRoutes() []Route {
	r := func(method, path string, h func(http.ResponseWriter, *http.Request) error) Route {
		return Route{Method: method, Path: SonarrPrefix + path, Access: Authenticated, Scopes: []string{ScopeSonarrCompat}, SonarrCompat: true, handler: h}
	}
	const get, post, put, del = http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete
	return []Route{
		r(get, "/system/status", s.handleSonarrStatus),
		r(get, "/qualityprofile", s.handleSonarrProfiles),
		r(get, "/languageprofile", s.handleSonarrLanguages),
		r(get, "/rootfolder", s.handleSonarrRootFolders),
		r(get, "/tag", s.handleSonarrTags),
		r(post, "/tag", s.handleSonarrCreateTag),
		r(put, "/tag/{id}", s.handleSonarrUpdateTag),
		r(get, "/series/lookup", s.handleSonarrLookup),
		r(get, "/series", s.handleSonarrListSeries),
		r(post, "/series", s.handleSonarrAddSeries),
		r(put, "/series", s.handleSonarrUpdateSeries),
		r(get, "/series/{id}", s.handleSonarrGetSeries),
		r(put, "/series/{id}", s.handleSonarrUpdateSeries),
		r(del, "/series/{id}", s.handleSonarrDeleteSeries),
		r(get, "/episode", s.handleSonarrEpisodes),
		r(put, "/episode/monitor", s.handleSonarrEpisodeMonitor),
		r(get, "/queue", s.handleSonarrQueue),
		r(get, "/queue/details", s.handleSonarrQueueDetails),
		r(get, "/config/downloadclient", s.handleSonarrDownloadClientConfig),
		r(post, "/command", s.handleSonarrCommand),
	}
}

// sonarrError is an error in the shape Sonarr gives a failed validation:
// a list of {propertyName, errorMessage}. Kura adds its own code.
func sonarrError(status int, property, msg string, details any) *Error {
	return &Error{Status: status, Code: "sonarr_compat", Message: msg, Details: M{"propertyName": property, "errorMessage": msg, "kura": details}}
}

// decodeLenient reads a JSON body and ignores fields it does not know:
// clients send Sonarr's whole series object back.
func decodeLenient(r *http.Request, dst any) error { return decodeBody(r, dst, false) }

func (s *Server) sonarrData(ctx context.Context) (*datasets.Loaded, error) {
	data, _, err := s.app.Data(ctx)
	if errors.Is(err, datasets.ErrNoActive) {
		return nil, &Error{Status: http.StatusServiceUnavailable, Code: "no_datasets", Message: "no mapping dataset is loaded; Kura cannot map a TVDB series to AniDB anime yet"}
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) handleSonarrStatus(w http.ResponseWriter, _ *http.Request) error {
	// appName is "Sonarr": Silo's Sonarr and Radarr request plugin refuses
	// any other (ADR 0030). instanceName and kuraVersion say it is Kura.
	return writeJSON(w, http.StatusOK, M{"appName": "Sonarr", "instanceName": "Kura", "version": sonarrVersion, "kuraVersion": s.cfg.Version,
		"urlBase": "", "authentication": "apikey", "isProduction": true, "startTime": s.started.UTC().Format("2006-01-02T15:04:05Z")})
}

func (s *Server) handleSonarrProfiles(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.app.Store.Q().ListQualityProfiles(r.Context())
	if err != nil {
		return err
	}
	out := make([]M, 0, len(rows))
	for _, p := range rows {
		out = append(out, M{"id": p.ID, "name": p.Name, "upgradeAllowed": true, "cutoff": 0, "items": []any{}, "formatItems": []any{}})
	}
	return writeJSON(w, http.StatusOK, out)
}

// handleSonarrLanguages answers for a client that thinks it talks to a v3:
// Kura has no language profiles, so there is one that means "any".
func (s *Server) handleSonarrLanguages(w http.ResponseWriter, _ *http.Request) error {
	return writeJSON(w, http.StatusOK, []M{{"id": 1, "name": "Any", "upgradeAllowed": true, "languages": []any{}}})
}

// rootFolderPath names a presentation as a root folder. It is a label, not
// a path on any disk.
func rootFolderPath(name string) string { return "/kura/" + name }

func (s *Server) handleSonarrRootFolders(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.app.Store.Q().ListPresentations(r.Context())
	if err != nil {
		return err
	}
	out := make([]M, 0, len(rows)+1)
	for _, p := range rows {
		out = append(out, M{"id": p.ID, "path": rootFolderPath(p.Name), "accessible": true, "freeSpace": 0, "totalSpace": 0, "unmappedFolders": []any{}})
	}
	if len(out) == 0 {
		out = append(out, M{"id": 1, "path": "/kura", "accessible": true, "freeSpace": 0, "totalSpace": 0, "unmappedFolders": []any{}})
	}
	return writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleSonarrTags(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.app.Store.Q().ListSonarrCompatTags(r.Context())
	if err != nil {
		return err
	}
	out := make([]M, 0, len(rows))
	for _, t := range rows {
		out = append(out, M{"id": t.ID, "label": t.Label})
	}
	return writeJSON(w, http.StatusOK, out)
}

func tagLabel(r *http.Request) (string, error) {
	var in struct {
		Label string `json:"label"`
	}
	if err := decodeLenient(r, &in); err != nil {
		return "", err
	}
	label := strings.TrimSpace(in.Label)
	if label == "" || utf8.RuneCountInString(label) > 100 {
		return "", sonarrError(http.StatusBadRequest, "Label", "a tag needs a label of 1 to 100 characters", nil)
	}
	return label, nil
}

// handleSonarrCreateTag stores a tag. A label that exists answers with the
// existing tag. Tags change nothing in Kura.
func (s *Server) handleSonarrCreateTag(w http.ResponseWriter, r *http.Request) error {
	label, err := tagLabel(r)
	if err != nil {
		return err
	}
	ctx, q := r.Context(), s.app.Store.Q()
	if t, err := q.GetSonarrCompatTagByLabel(ctx, label); err == nil {
		return writeJSON(w, http.StatusCreated, M{"id": t.ID, "label": t.Label})
	}
	id, err := q.InsertSonarrCompatTag(ctx, db.InsertSonarrCompatTagParams{Label: label, CreatedAt: s.app.Store.Now()})
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, M{"id": id, "label": label})
}

func (s *Server) handleSonarrUpdateTag(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	label, err := tagLabel(r)
	if err != nil {
		return err
	}
	n, err := s.app.Store.Q().UpdateSonarrCompatTag(r.Context(), db.UpdateSonarrCompatTagParams{Label: label, ID: id})
	if isUniqueErr(err) {
		return sonarrError(http.StatusBadRequest, "Label", "another tag has this label", nil)
	}
	if err != nil {
		return err
	}
	if n == 0 {
		return errNotFound("tag")
	}
	return writeJSON(w, http.StatusAccepted, M{"id": id, "label": label})
}

// compatEpisode is one AniDB episode as a facade episode: where it sits in
// TVDB's numbering of the series.
type compatEpisode struct {
	ref            domain.EpisodeRef
	season, number int
	hasFile        bool
	// statsOnly marks an episode counted under a season of the TMDB layout
	// that the TVDB layout lacks (TVDBSeries.TMDBOnlySeasons): it counts in
	// that season's statistics and is not listed, where the same AniDB
	// episode already is under its TVDB number.
	statsOnly bool
}

// episodeID encodes an AniDB episode as a facade episode ID, so that no
// table is needed to find it again. It stays far below 2^53.
func episodeID(ref domain.EpisodeRef) int64 {
	k := strings.Index("RSCTPO", string(ref.Kind))
	if k < 0 || ref.Number >= 100000 {
		return 0
	}
	return int64(ref.AID)*1_000_000 + int64(k)*100_000 + int64(ref.Number)
}

func episodeRef(id int64) (domain.EpisodeRef, bool) {
	if id <= 0 {
		return domain.EpisodeRef{}, false
	}
	aid, rest := id/1_000_000, id%1_000_000
	k, n := rest/100_000, rest%100_000
	if aid <= 0 || n <= 0 || k > 5 {
		return domain.EpisodeRef{}, false
	}
	return domain.EpisodeRef{AID: int(aid), Kind: domain.EpKind("RSCTPO"[k : k+1]), Number: int(n)}, true
}

// seriesState is what Kura holds for one TVDB series.
type seriesState struct {
	series   app.TVDBSeries
	monitors map[int]db.Monitor // by AID, for the anime of the series
	episodes []compatEpisode
	titles   map[int]string
}

func (st seriesState) inLibrary() bool { return len(st.monitors) > 0 }

// wholeAIDs are the anime of a series that has no aired season: they are
// shown as season 1.
func (st seriesState) wholeAIDs() []int {
	if len(st.series.Seasons) > 0 {
		return nil
	}
	return append(append([]int{}, st.series.Absolute...), st.series.Linked...)
}

func (s *Server) seriesState(ctx context.Context, data *datasets.Loaded, tvdbID int, withEpisodes bool) (seriesState, error) {
	st := seriesState{series: app.SeriesOfRequest(data.Index, tvdbID), monitors: map[int]db.Monitor{}, titles: map[int]string{}}
	q := s.app.Store.Q()
	for _, aid := range st.series.AIDs {
		st.titles[aid] = app.DatasetTitle(data, aid)
		m, err := q.GetMonitorByAID(ctx, int64(aid))
		if err == nil {
			st.monitors[aid] = m
		} else if !errors.Is(err, sql.ErrNoRows) {
			return st, err
		}
	}
	if !withEpisodes {
		return st, nil
	}
	whole := map[int]bool{}
	for _, aid := range st.wholeAIDs() {
		whole[aid] = true
	}
	ext := strconv.Itoa(tvdbID)
	tmdbOnly := map[int]bool{}
	for _, se := range st.series.TMDBOnlySeasons() {
		tmdbOnly[se.Number] = true
	}
	for _, aid := range st.series.AIDs {
		have := map[domain.EpisodeRef]bool{}
		rows, err := q.ListPublishableEpisodesOfAID(ctx, sql.NullInt64{Int64: int64(aid), Valid: true})
		if err != nil {
			return st, err
		}
		for _, row := range rows {
			have[domain.EpisodeRef{AID: aid, Kind: domain.EpKind(row.Kind), Number: int(row.Number)}] = true
		}
		rec, _ := data.Index.Anime(aid)
		last := min(rec.Last[domain.KindRegular], 5000)
		for n := 1; n <= last; n++ {
			ref := domain.EpisodeRef{AID: aid, Kind: domain.KindRegular, Number: n}
			e := compatEpisode{ref: ref, hasFile: have[ref]}
			for _, t := range data.Index.ToProvider(ref, "tvdb", mapping.OrderingAired) {
				if t.Segment.ExternalID == ext && t.Segment.ObjKind == mapping.ObjSeries && len(t.Episodes) > 0 {
					e.season, e.number = t.Episodes[0].Season, t.Episodes[0].Number
					break
				}
			}
			if e.number == 0 && whole[aid] {
				e.season, e.number = 1, n
			}
			if e.number > 0 {
				st.episodes = append(st.episodes, e)
			}
			if len(tmdbOnly) == 0 {
				continue
			}
			for _, t := range data.Index.ToProvider(ref, "tmdb", mapping.OrderingAired) {
				if t.Segment.ExternalID == st.series.TMDBID && t.Segment.ObjKind == mapping.ObjSeries && len(t.Episodes) > 0 && tmdbOnly[t.Episodes[0].Season] {
					st.episodes = append(st.episodes, compatEpisode{ref: ref, hasFile: have[ref], season: t.Episodes[0].Season, number: t.Episodes[0].Number, statsOnly: true})
					break
				}
			}
		}
	}
	sort.Slice(st.episodes, func(i, j int) bool {
		a, b := st.episodes[i], st.episodes[j]
		if a.season != b.season {
			return a.season < b.season
		}
		return a.number < b.number
	})
	return st, nil
}

func monitorOn(m db.Monitor) bool { return m.Enabled != 0 && m.Mode != "none" }

// seasonAIDs lists the anime of each facade season.
func (st seriesState) seasonAIDs() map[int][]int {
	out := map[int][]int{}
	for _, se := range st.series.Seasons {
		out[se.Number] = se.AIDs
	}
	if whole := st.wholeAIDs(); len(whole) > 0 {
		out[1] = whole
	}
	// TMDB's seasons that TVDB lacks are listed too: request managers send
	// TMDB's numbers, and a request for one is resolved by them.
	for _, se := range st.series.TMDBOnlySeasons() {
		out[se.Number] = se.AIDs
	}
	return out
}

func pct(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return float64(a) * 100 / float64(b)
}

// seriesView renders a series as Sonarr does, with Kura's own account of
// it under "kura". It has an id only when Kura holds a monitor for one of
// its anime: that is how a client tells "in the library" from "found".
func (s *Server) seriesView(ctx context.Context, st seriesState) M {
	type counts struct{ files, total int }
	bySeason := map[int]*counts{}
	all := counts{}
	for _, e := range st.episodes {
		c := bySeason[e.season]
		if c == nil {
			c = &counts{}
			bySeason[e.season] = c
		}
		c.total++
		all.total++
		if e.hasFile {
			c.files++
			all.files++
		}
	}
	seasonsOf := st.seasonAIDs()
	numbers := make([]int, 0, len(seasonsOf))
	for n := range seasonsOf {
		numbers = append(numbers, n)
	}
	sort.Ints(numbers)
	seasons := make([]M, 0, len(numbers))
	anyOn := false
	for _, n := range numbers {
		on := false
		for _, aid := range seasonsOf[n] {
			if m, ok := st.monitors[aid]; ok && monitorOn(m) {
				on = true
			}
		}
		anyOn = anyOn || on
		c := bySeason[n]
		if c == nil {
			c = &counts{}
		}
		seasons = append(seasons, M{"seasonNumber": n, "monitored": on, "statistics": M{"episodeFileCount": c.files, "episodeCount": c.total,
			"totalEpisodeCount": c.total, "sizeOnDisk": 0, "percentOfEpisodes": pct(c.files, c.total)}})
	}
	title, year := "", 0
	first := 0
	if len(st.series.Seasons) > 0 {
		first = st.series.Seasons[0].AIDs[0]
		for _, se := range st.series.Seasons {
			if se.Number > 0 {
				first = se.AIDs[0]
				break
			}
		}
	} else if len(st.series.AIDs) > 0 {
		first = st.series.AIDs[0]
	}
	if first != 0 {
		title = st.titles[first]
		if data, _, err := s.app.Data(ctx); err == nil {
			rec, _ := data.Index.Anime(first)
			year = rec.Year
		}
	}
	anime, profile, added := compatAnime(st.series.AIDs, st.titles, st.monitors)
	slug := fmt.Sprintf("tvdb-%d", st.series.TVDBID)
	out := M{"title": title, "sortTitle": strings.ToLower(title), "status": "continuing", "ended": false, "overview": "", "network": "", "airTime": "",
		"images": []any{}, "remotePoster": "", "seasons": seasons, "year": year, "path": "", "qualityProfileId": profile, "languageProfileId": 1,
		"seasonFolder": true, "monitored": anyOn, "monitorNewItems": "all", "useSceneNumbering": false, "runtime": 0, "tvdbId": st.series.TVDBID,
		"tvRageId": 0, "tvMazeId": 0, "imdbId": "", "firstAired": "", "seriesType": "anime", "cleanTitle": strings.ToLower(strings.Join(strings.Fields(title), "")),
		"titleSlug": slug, "certification": "", "genres": []any{}, "tags": []any{}, "ratings": M{"votes": 0, "value": 0},
		"statistics": M{"seasonCount": len(seasons), "episodeFileCount": all.files, "episodeCount": all.total, "totalEpisodeCount": all.total,
			"sizeOnDisk": 0, "releaseGroups": []any{}, "percentOfEpisodes": pct(all.files, all.total)},
		"kura": M{"anime": anime, "absolute": st.series.Absolute, "linked": st.series.Linked}}
	if st.inLibrary() {
		out["id"] = st.series.TVDBID
		out["added"] = added
		out["rootFolderPath"] = s.compatRootFolder(ctx)
	}
	return out
}

// compatAnime lists the anime of a series or movie with their monitors, and
// the first profile and the earliest creation time among the monitors.
func compatAnime(aids []int, titles map[int]string, monitors map[int]db.Monitor) (anime []M, profile int64, added string) {
	anime = make([]M, 0, len(aids))
	for _, aid := range aids {
		a := M{"aid": aid, "title": titles[aid], "monitor_id": nil, "mode": nil, "enabled": false, "origin": nil}
		if m, ok := monitors[aid]; ok {
			a["monitor_id"], a["mode"], a["enabled"], a["origin"] = m.ID, m.Mode, m.Enabled != 0, m.Origin
			if profile == 0 {
				profile = m.ProfileID
			}
			if added == "" || m.CreatedAt < added {
				added = m.CreatedAt
			}
		}
		anime = append(anime, a)
	}
	return anime, profile, added
}

// compatRootFolder is the root folder a series or movie is shown under: the
// first presentation.
func (s *Server) compatRootFolder(ctx context.Context) string {
	if rows, err := s.app.Store.Q().ListPresentations(ctx); err == nil && len(rows) > 0 {
		return rootFolderPath(rows[0].Name)
	}
	return "/kura"
}

// handleSonarrLookup finds series: "tvdb:<id>", "anidb:<aid>" (the TVDB
// series of an AniDB anime) or a title, searched in the titles Kura holds.
func (s *Server) handleSonarrLookup(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	data, err := s.sonarrData(ctx)
	if err != nil {
		return err
	}
	term := strings.TrimSpace(r.URL.Query().Get("term"))
	if term == "" {
		return sonarrError(http.StatusBadRequest, "Term", "term is required: tvdb:<id>, anidb:<id> or a title", nil)
	}
	var ids []int
	low := strings.ToLower(term)
	switch {
	case strings.HasPrefix(low, "tvdb:") || strings.HasPrefix(low, "tvdbid:"):
		_, v, _ := strings.Cut(low, ":")
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n <= 0 {
			return sonarrError(http.StatusBadRequest, "Term", "a TVDB ID is a positive whole number", nil)
		}
		if app.SeriesOfTVDB(data.Index, n).Known() {
			ids = []int{n}
		}
	case strings.HasPrefix(low, "anidb:"):
		n, err := strconv.Atoi(strings.TrimSpace(low[len("anidb:"):]))
		if err != nil || n <= 0 {
			return sonarrError(http.StatusBadRequest, "Term", "an AniDB ID is a positive whole number", nil)
		}
		ids = app.TVDBSeriesOf(data.Index, n)
	default:
		res, err := s.app.SearchCatalog(ctx, term, false, 25)
		if err != nil {
			return err
		}
		seen := map[int]bool{}
		for _, h := range res.Hits {
			for _, n := range app.TVDBSeriesOf(data.Index, h.AID) {
				if !seen[n] && len(ids) < 10 {
					ids, seen[n] = append(ids, n), true
				}
			}
		}
	}
	out := make([]M, 0, len(ids))
	for _, n := range ids {
		st, err := s.seriesState(ctx, data, n, true)
		if err != nil {
			return err
		}
		out = append(out, s.seriesView(ctx, st))
	}
	return writeJSON(w, http.StatusOK, out)
}

// librarySeries lists the TVDB series of the anime Kura holds monitors for.
func (s *Server) librarySeries(ctx context.Context, data *datasets.Loaded) ([]int, error) {
	rows, err := s.app.Store.Q().ListMonitors(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[int]bool{}
	var out []int
	for _, m := range rows {
		for _, n := range app.TVDBSeriesOf(data.Index, int(m.AnidbAid)) {
			if !seen[n] {
				out, seen[n] = append(out, n), true
			}
		}
	}
	sort.Ints(out)
	return out, nil
}

func (s *Server) handleSonarrListSeries(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	data, err := s.sonarrData(ctx)
	if err != nil {
		return err
	}
	ids, err := s.librarySeries(ctx, data)
	if err != nil {
		return err
	}
	if v := r.URL.Query().Get("tvdbId"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return sonarrError(http.StatusBadRequest, "TvdbId", "a TVDB ID is a positive whole number", nil)
		}
		ids = slices.DeleteFunc(ids, func(id int) bool { return id != n })
	}
	out := make([]M, 0, len(ids))
	for _, n := range ids {
		st, err := s.seriesState(ctx, data, n, true)
		if err != nil {
			return err
		}
		out = append(out, s.seriesView(ctx, st))
	}
	return writeJSON(w, http.StatusOK, out)
}

func (s *Server) seriesByPath(r *http.Request) (*datasets.Loaded, seriesState, error) {
	ctx := r.Context()
	id, err := pathID(r, "id")
	if err != nil {
		return nil, seriesState{}, err
	}
	data, err := s.sonarrData(ctx)
	if err != nil {
		return nil, seriesState{}, err
	}
	st, err := s.seriesState(ctx, data, int(id), true)
	if err != nil {
		return nil, st, err
	}
	if !st.inLibrary() {
		return nil, st, errNotFound("series")
	}
	return data, st, nil
}

func (s *Server) handleSonarrGetSeries(w http.ResponseWriter, r *http.Request) error {
	_, st, err := s.seriesByPath(r)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, s.seriesView(r.Context(), st))
}

// seriesInput is what a client sends to add or update a series; every
// other field of Sonarr's series object is read and ignored.
type seriesInput struct {
	ID               int   `json:"id"`
	TVDBID           int   `json:"tvdbId"`
	QualityProfileID int64 `json:"qualityProfileId"`
	Monitored        *bool `json:"monitored"`
	Seasons          []struct {
		SeasonNumber int  `json:"seasonNumber"`
		Monitored    bool `json:"monitored"`
	} `json:"seasons"`
	AddOptions *struct {
		SearchForMissingEpisodes bool `json:"searchForMissingEpisodes"`
	} `json:"addOptions"`
}

func (in seriesInput) monitoredSeasons() []int {
	var on []int
	for _, se := range in.Seasons {
		if se.Monitored {
			on = append(on, se.SeasonNumber)
		}
	}
	return on
}

func originRef(tvdbID int) string { return "tvdb:" + strconv.Itoa(tvdbID) }

// requestSeries turns the monitored seasons of a request into monitors.
// It returns the outcomes and the season problems; it fails when nothing
// at all could be mapped or monitored.
func (s *Server) requestSeries(ctx context.Context, st seriesState, in seriesInput, search bool) ([]app.MonitorOutcome, []app.SeasonProblem, error) {
	on := in.monitoredSeasons()
	if in.Monitored != nil && !*in.Monitored {
		on = nil
	}
	// A series Kura shows without aired seasons may name none: the request is
	// for the series, which is its one anime or nothing.
	if len(on) == 0 && (len(st.series.Seasons) > 0 || (in.Monitored != nil && !*in.Monitored)) {
		return nil, nil, sonarrError(http.StatusBadRequest, "Seasons", "no season is monitored, so there is nothing to request", nil)
	}
	aids, problems := st.series.Resolve(on)
	if len(aids) == 0 {
		return nil, problems, sonarrError(http.StatusBadRequest, "Seasons", "none of the requested seasons maps to an AniDB anime; nothing was guessed", M{"problems": problems})
	}
	profile := in.QualityProfileID
	if profile == 0 {
		// The profile the series is shown with.
		_, profile, _ = compatAnime(st.series.AIDs, st.titles, st.monitors)
	}
	outcomes, err := s.app.RequestMonitors(ctx, app.MonitorRequest{AIDs: aids, Mode: s.app.SonarrCompatMode(ctx), ProfileID: profile,
		Origin: app.OriginSonarrCompat, OriginRef: originRef(st.series.TVDBID), Search: search})
	if errors.Is(err, app.ErrInvalidRequest) {
		return nil, problems, sonarrError(http.StatusBadRequest, "QualityProfileId", "qualityProfileId names no Kura quality profile", nil)
	}
	if err != nil {
		return nil, problems, err
	}
	usable := false
	for _, o := range outcomes {
		usable = usable || o.Action == "created" || o.Action == "enabled" || o.Action == "exists"
	}
	if !usable {
		return outcomes, problems, sonarrError(http.StatusConflict, "TvdbId", "no anime of the request could be monitored", M{"anime": outcomes, "problems": problems})
	}
	return outcomes, problems, nil
}

func (s *Server) handleSonarrAddSeries(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in seriesInput
	if err := decodeLenient(r, &in); err != nil {
		return err
	}
	if in.TVDBID <= 0 {
		return sonarrError(http.StatusBadRequest, "TvdbId", "tvdbId is required", nil)
	}
	data, err := s.sonarrData(ctx)
	if err != nil {
		return err
	}
	st, err := s.seriesState(ctx, data, in.TVDBID, false)
	if err != nil {
		return err
	}
	if !st.series.Known() {
		return sonarrError(http.StatusBadRequest, "TvdbId", "the mapping datasets tie no AniDB anime to this TVDB series", nil)
	}
	search := in.AddOptions != nil && in.AddOptions.SearchForMissingEpisodes
	outcomes, problems, err := s.requestSeries(ctx, st, in, search)
	if err != nil {
		return err
	}
	if st, err = s.seriesState(ctx, data, in.TVDBID, true); err != nil {
		return err
	}
	view := s.seriesView(ctx, st)
	view["kura"].(M)["request"] = M{"anime": outcomes, "problems": problems}
	return writeJSON(w, http.StatusCreated, view)
}

// handleSonarrUpdateSeries applies the monitored seasons of a series: an
// anime of a newly monitored season gets a monitor, and a monitor this API
// made is switched off when no monitored season holds its anime any more.
// A monitor of any other origin is never changed.
func (s *Server) handleSonarrUpdateSeries(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in seriesInput
	if err := decodeLenient(r, &in); err != nil {
		return err
	}
	id := in.ID
	if r.PathValue("id") != "" {
		pid, err := pathID(r, "id")
		if err != nil {
			return err
		}
		id = int(pid)
	}
	if id <= 0 {
		id = in.TVDBID
	}
	if id <= 0 {
		return sonarrError(http.StatusBadRequest, "Id", "the series needs its id", nil)
	}
	data, err := s.sonarrData(ctx)
	if err != nil {
		return err
	}
	st, err := s.seriesState(ctx, data, id, false)
	if err != nil {
		return err
	}
	if !st.inLibrary() {
		return errNotFound("series")
	}
	on := in.monitoredSeasons()
	var problems []app.SeasonProblem
	var outcomes []app.MonitorOutcome
	if (in.Monitored == nil || *in.Monitored) && (len(on) > 0 || len(st.series.Seasons) == 0) {
		if outcomes, problems, err = s.requestSeries(ctx, st, in, false); err != nil {
			return err
		}
	}
	// What stays monitored: the anime of the monitored seasons. A request
	// that names no season switches none off.
	keep := map[int]bool{}
	if in.Monitored == nil || *in.Monitored {
		if len(on) > 0 {
			for _, aid := range st.series.Holders(on) {
				keep[aid] = true
			}
		} else if len(st.series.Seasons) == 0 {
			for _, aid := range st.wholeAIDs() {
				keep[aid] = true
			}
		}
	}
	unnamed := len(in.Seasons) == 0 && (in.Monitored == nil || *in.Monitored)
	var off []int
	for _, aid := range st.series.AIDs {
		if !keep[aid] && !unnamed {
			off = append(off, aid)
		}
	}
	if len(off) > 0 {
		if _, err := s.app.SetOriginMonitorsEnabled(ctx, app.OriginSonarrCompat, originRef(id), off, false); err != nil {
			return err
		}
	}
	if st, err = s.seriesState(ctx, data, id, true); err != nil {
		return err
	}
	view := s.seriesView(ctx, st)
	if !st.inLibrary() {
		view["id"] = id
	}
	view["kura"].(M)["request"] = M{"anime": orEmpty(outcomes), "problems": orEmpty(problems)}
	return writeJSON(w, http.StatusAccepted, view)
}

// handleSonarrDeleteSeries deletes the monitors this API made for the
// series. It never deletes a file, whatever deleteFiles says, and never a
// monitor of another origin.
func (s *Server) handleSonarrDeleteSeries(w http.ResponseWriter, r *http.Request) error {
	_, st, err := s.seriesByPath(r)
	if err != nil {
		return err
	}
	n, err := s.app.DeleteOriginMonitors(r.Context(), app.OriginSonarrCompat, originRef(st.series.TVDBID))
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, M{"kura": M{"monitors_deleted": n}})
}

func (s *Server) handleSonarrEpisodes(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	v := r.URL.Query().Get("seriesId")
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return sonarrError(http.StatusBadRequest, "SeriesId", "seriesId is required", nil)
	}
	data, err := s.sonarrData(ctx)
	if err != nil {
		return err
	}
	st, err := s.seriesState(ctx, data, n, true)
	if err != nil {
		return err
	}
	if !st.series.Known() {
		return errNotFound("series")
	}
	out := make([]M, 0, len(st.episodes))
	for _, e := range st.episodes {
		if e.statsOnly {
			continue
		}
		m, ok := st.monitors[e.ref.AID]
		out = append(out, M{"id": episodeID(e.ref), "seriesId": n, "tvdbId": 0, "episodeFileId": 0, "seasonNumber": e.season, "episodeNumber": e.number,
			"absoluteEpisodeNumber": e.ref.Number, "title": "", "airDate": "", "airDateUtc": "", "overview": "", "hasFile": e.hasFile,
			"monitored": ok && monitorOn(m), "unverifiedSceneNumbering": false, "kura": M{"aid": e.ref.AID, "kind": string(e.ref.Kind), "number": e.ref.Number}})
	}
	return writeJSON(w, http.StatusOK, out)
}

// handleSonarrEpisodeMonitor accepts per-episode monitoring and does
// nothing: a Kura monitor covers an anime, not an episode (ADR 0027).
func (s *Server) handleSonarrEpisodeMonitor(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		EpisodeIDs []int64 `json:"episodeIds"`
	}
	if err := decodeLenient(r, &in); err != nil {
		return err
	}
	return writeJSON(w, http.StatusAccepted, []any{})
}

// queueStatus maps an acquisition state to Sonarr's queue status.
func queueStatus(state string) (status, tracked string) {
	switch state {
	case "pending", "searching":
		return "queued", "downloading"
	case "submitted", "not_cached":
		return "downloading", "downloading"
	case "processing", "available":
		return "completed", "importPending"
	}
	return "unknown", "downloading"
}

// handleSonarrQueue lists the acquisitions that are under way. A record
// holds the release title, the state, the protocol and the backend's name:
// never a magnet, a download URL, a path or a secret.
func (s *Server) handleSonarrQueue(w http.ResponseWriter, r *http.Request) error {
	return writeCompatQueue(w, r, s.sonarrQueue)
}

// writeCompatQueue answers the paged queue of Sonarr and Radarr with the
// records of list.
func writeCompatQueue(w http.ResponseWriter, r *http.Request, list func(ctx context.Context, id int) ([]M, error)) error {
	pageSize, _, err := queryInt(r, "pageSize", 1, 1000)
	if err != nil {
		return err
	}
	if pageSize == 0 {
		pageSize = 1000
	}
	page, _, err := queryInt(r, "page", 0, 1_000_000)
	if err != nil {
		return err
	}
	page = max(page, 1)
	records, err := list(r.Context(), 0)
	if err != nil {
		return err
	}
	total := len(records)
	start := min((page-1)*pageSize, total)
	records = records[start:min(start+pageSize, total)]
	return writeJSON(w, http.StatusOK, M{"page": page, "pageSize": pageSize, "sortKey": "timeleft", "sortDirection": "ascending",
		"totalRecords": total, "records": records})
}

// handleSonarrQueueDetails answers Sonarr's unpaged queue, optionally of
// one series (?seriesId=): the records of /queue as a bare list. Silo's
// request plugin reads a request's progress from it.
func (s *Server) handleSonarrQueueDetails(w http.ResponseWriter, r *http.Request) error {
	series := 0
	if v := r.URL.Query().Get("seriesId"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return sonarrError(http.StatusBadRequest, "SeriesId", "seriesId must be a positive number", nil)
		}
		series = n
	}
	records, err := s.sonarrQueue(r.Context(), series)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, records)
}

// handleSonarrDownloadClientConfig answers the one setting of Sonarr's
// download-client configuration a request manager reads: whether a failed
// download is followed by a search for another release. Kura always goes
// on to the next candidate, so it is true.
func (s *Server) handleSonarrDownloadClientConfig(w http.ResponseWriter, _ *http.Request) error {
	return writeJSON(w, http.StatusOK, M{"id": 1, "enableCompletedDownloadHandling": true, "autoRedownloadFailed": true,
		"autoRedownloadFailedFromInteractiveSearch": true, "downloadClientWorkingFolders": ""})
}

// sonarrQueue lists the acquisitions under way as Sonarr queue records,
// of one TVDB series when seriesID is set.
func (s *Server) sonarrQueue(ctx context.Context, seriesID int) ([]M, error) {
	data, err := s.sonarrData(ctx)
	if err != nil {
		return nil, err
	}
	q := s.app.Store.Q()
	rows, err := q.ListActiveAcquisitions(ctx)
	if err != nil {
		return nil, err
	}
	backends := map[int64]string{}
	if bs, err := q.ListBackends(ctx); err == nil {
		for _, b := range bs {
			backends[b.ID] = b.Name
		}
	}
	records := []M{}
	for _, a := range rows {
		series := app.TVDBSeriesOf(data.Index, int(a.AnidbAid))
		if seriesID > 0 {
			series = slices.DeleteFunc(series, func(id int) bool { return id != seriesID })
		}
		if len(series) == 0 {
			continue
		}
		status, tracked := queueStatus(a.State)
		rec := M{"id": a.ID, "seriesId": series[0], "title": a.Title, "status": status, "trackedDownloadStatus": "ok", "trackedDownloadState": tracked,
			"protocol": a.Protocol, "downloadClient": backends[a.BackendID.Int64], "indexer": "", "size": 0, "sizeleft": 0, "timeleft": "",
			"estimatedCompletionTime": "", "downloadId": "", "kura": M{"acquisition_id": a.ID, "aid": a.AnidbAid, "state": a.State}}
		if eps, err := q.ListAcquisitionEpisodes(ctx, a.ID); err == nil && len(eps) > 0 {
			ref := domain.EpisodeRef{AID: int(eps[0].AnidbAid), Kind: domain.EpKind(eps[0].Kind), Number: int(eps[0].Number)}
			season, number := 0, ref.Number
			for _, t := range data.Index.ToProvider(ref, "tvdb", mapping.OrderingAired) {
				if t.Segment.ExternalID == strconv.Itoa(series[0]) && len(t.Episodes) > 0 {
					season, number = t.Episodes[0].Season, t.Episodes[0].Number
					break
				}
			}
			rec["episodeId"], rec["seasonNumber"] = episodeID(ref), season
			rec["episode"] = M{"id": episodeID(ref), "seriesId": series[0], "seasonNumber": season, "episodeNumber": number, "absoluteEpisodeNumber": ref.Number,
				"title": "", "hasFile": false, "monitored": true}
		}
		records = append(records, rec)
	}
	return records, nil
}

// handleSonarrCommand runs the commands a request manager sends: a search
// of a series (SeriesSearch, MissingEpisodeSearch), of the anime of some
// episodes (EpisodeSearch; Kura searches the whole anime), and the refresh
// commands, which have nothing to do in Kura and are accepted.
func (s *Server) handleSonarrCommand(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in struct {
		Name         string  `json:"name"`
		SeriesID     int     `json:"seriesId"`
		SeriesIDs    []int   `json:"seriesIds"`
		SeasonNumber *int    `json:"seasonNumber"`
		EpisodeIDs   []int64 `json:"episodeIds"`
	}
	if err := decodeLenient(r, &in); err != nil {
		return err
	}
	var aids []int
	switch strings.ToLower(in.Name) {
	case "seriessearch", "missingepisodesearch":
		data, err := s.sonarrData(ctx)
		if err != nil {
			return err
		}
		ids := in.SeriesIDs
		if in.SeriesID > 0 {
			ids = append(ids, in.SeriesID)
		}
		if len(ids) == 0 {
			return sonarrError(http.StatusBadRequest, "SeriesId", "seriesId is required", nil)
		}
		for _, id := range ids {
			aids = append(aids, app.SeriesOfTVDB(data.Index, id).AIDs...)
		}
	case "seasonsearch":
		// The anime the datasets place in that season of the series.
		data, err := s.sonarrData(ctx)
		if err != nil {
			return err
		}
		if in.SeriesID <= 0 || in.SeasonNumber == nil {
			return sonarrError(http.StatusBadRequest, "SeasonNumber", "seriesId and seasonNumber are required", nil)
		}
		aids, _ = app.SeriesOfRequest(data.Index, in.SeriesID).Resolve([]int{*in.SeasonNumber})
	case "episodesearch":
		seen := map[int]bool{}
		for _, id := range in.EpisodeIDs {
			if ref, ok := episodeRef(id); ok && !seen[ref.AID] {
				aids, seen[ref.AID] = append(aids, ref.AID), true
			}
		}
		if len(aids) == 0 {
			return sonarrError(http.StatusBadRequest, "EpisodeIds", "episodeIds names no episode Kura knows", nil)
		}
	case "refreshmonitoreddownloads", "refreshseries", "rescanseries":
	default:
		return sonarrError(http.StatusBadRequest, "Name", "Kura runs SeriesSearch, MissingEpisodeSearch, SeasonSearch and EpisodeSearch; it accepts RefreshMonitoredDownloads, RefreshSeries and RescanSeries", nil)
	}
	return s.runSearchCommand(ctx, w, in.Name, aids)
}

// runSearchCommand queues a search for every anime with a monitor that is
// on, and answers with the command object of Sonarr and Radarr.
func (s *Server) runSearchCommand(ctx context.Context, w http.ResponseWriter, name string, aids []int) error {
	var jobs []int64
	for _, aid := range aids {
		m, err := s.app.Store.Q().GetMonitorByAID(ctx, int64(aid))
		if errors.Is(err, sql.ErrNoRows) || (err == nil && !monitorOn(m)) {
			continue
		}
		if err != nil {
			return err
		}
		id, _, err := s.app.EnqueueMonitorSearch(ctx, m.ID, true)
		if err != nil {
			return err
		}
		jobs = append(jobs, id)
	}
	var first int64
	if len(jobs) > 0 {
		first = jobs[0]
	}
	now := s.app.Store.Now()
	return writeJSON(w, http.StatusCreated, M{"id": first, "name": name, "commandName": name, "status": "queued", "queued": now, "trigger": "manual",
		"kura": M{"jobs": orEmpty(jobs)}})
}
