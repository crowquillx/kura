package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/mapping"
	"github.com/crowquillx/kura/internal/store/db"
)

// The Radarr-compatible API (ADR 0034, docs/sonarr-compat.md): the part of
// Radarr's /api/v3 that request managers such as Seerr call for films,
// answered in Kura's terms. A "movie" is one TMDB movie, and its ID is the
// TMDB ID; a request becomes one Kura monitor per AniDB anime the datasets
// tie to it. Radarr's API has the same version path as Sonarr's, so it is
// served under a URL base, /radarr, which a client is told to use. The
// shapes were read from Seerr's Radarr client; no Radarr or Seerr code is
// copied.

// RadarrBase is the URL base of the Radarr-compatible API, and
// RadarrPrefix where its routes are served.
const (
	RadarrBase   = "/radarr"
	RadarrPrefix = RadarrBase + "/api/v3"
)

// radarrVersion is the version the facade reports: Radarr v5, whose API
// is v3.
const radarrVersion = "5.0.0.0"

func (s *Server) radarrRoutes() []Route {
	r := func(method, path string, h func(http.ResponseWriter, *http.Request) error) Route {
		return Route{Method: method, Path: RadarrPrefix + path, Access: Authenticated, Scopes: []string{ScopeSonarrCompat}, SonarrCompat: true, handler: h}
	}
	const get, post, put, del = http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete
	return []Route{
		r(get, "/system/status", s.handleRadarrStatus),
		r(get, "/qualityprofile", s.handleSonarrProfiles),
		r(get, "/rootfolder", s.handleSonarrRootFolders),
		r(get, "/tag", s.handleSonarrTags),
		r(post, "/tag", s.handleSonarrCreateTag),
		r(put, "/tag/{id}", s.handleSonarrUpdateTag),
		r(get, "/movie/lookup", s.handleRadarrLookup),
		r(get, "/movie/lookup/tmdb", s.handleRadarrLookupTMDB),
		r(get, "/movie", s.handleRadarrListMovies),
		r(post, "/movie", s.handleRadarrAddMovie),
		r(put, "/movie", s.handleRadarrUpdateMovie),
		r(get, "/movie/{id}", s.handleRadarrGetMovie),
		r(put, "/movie/{id}", s.handleRadarrUpdateMovie),
		r(del, "/movie/{id}", s.handleRadarrDeleteMovie),
		r(get, "/queue", s.handleRadarrQueue),
		r(get, "/queue/details", s.handleRadarrQueueDetails),
		r(get, "/config/downloadclient", s.handleSonarrDownloadClientConfig),
		r(post, "/command", s.handleRadarrCommand),
	}
}

func radarrError(status int, property, msg string, details any) *Error {
	return &Error{Status: status, Code: "radarr_compat", Message: msg, Details: M{"propertyName": property, "errorMessage": msg, "kura": details}}
}

func (s *Server) handleRadarrStatus(w http.ResponseWriter, _ *http.Request) error {
	// urlBase tells a client that fills its URL base from the status
	// (Seerr's connection test does) where the API is.
	return writeJSON(w, http.StatusOK, M{"appName": "Radarr", "instanceName": "Kura", "version": radarrVersion, "kuraVersion": s.cfg.Version,
		"urlBase": RadarrBase, "authentication": "apikey", "isProduction": true, "startTime": s.started.UTC().Format("2006-01-02T15:04:05Z")})
}

// movieState is what Kura holds for one TMDB movie.
type movieState struct {
	movie    app.TMDBMovie
	monitors map[int]db.Monitor // by AID
	have     map[domain.EpisodeRef]bool
	hasFile  bool
	titles   map[int]string
}

func (st movieState) inLibrary() bool { return len(st.monitors) > 0 }

func (st movieState) monitored() bool {
	for _, m := range st.monitors {
		if monitorOn(m) {
			return true
		}
	}
	return false
}

// movieState reads a TMDB movie with its monitors and files. A movie has
// a file when every AniDB episode the datasets tie to it is in the
// library; one tied by a link alone, when every regular episode of its
// anime is.
func (s *Server) movieState(ctx context.Context, q *db.Queries, data *datasets.Loaded, tmdbID int) (movieState, error) {
	st := movieState{movie: app.MovieOfTMDB(data.Index, tmdbID), monitors: map[int]db.Monitor{}, have: map[domain.EpisodeRef]bool{}, titles: map[int]string{}}
	for _, aid := range st.movie.AIDs {
		st.titles[aid] = app.DatasetTitle(data, aid)
		m, err := q.GetMonitorByAID(ctx, int64(aid))
		if err == nil {
			st.monitors[aid] = m
		} else if !errors.Is(err, sql.ErrNoRows) {
			return st, err
		}
		rows, err := q.ListPublishableEpisodesOfAID(ctx, sql.NullInt64{Int64: int64(aid), Valid: true})
		if err != nil {
			return st, err
		}
		for _, row := range rows {
			st.have[domain.EpisodeRef{AID: aid, Kind: domain.EpKind(row.Kind), Number: int(row.Number)}] = true
		}
	}
	want := map[domain.EpisodeRef]bool{}
	for _, ref := range st.movie.Refs {
		want[ref] = true
	}
	listed := map[int]bool{}
	for _, ref := range st.movie.Refs {
		listed[ref.AID] = true
	}
	for _, aid := range st.movie.AIDs {
		if listed[aid] {
			continue
		}
		rec, _ := data.Index.Anime(aid)
		last := min(rec.Last[domain.KindRegular], 5000)
		if last == 0 {
			// Nothing says how many episodes it has: one, as a film.
			last = 1
		}
		for n := 1; n <= last; n++ {
			want[domain.EpisodeRef{AID: aid, Kind: domain.KindRegular, Number: n}] = true
		}
	}
	st.hasFile = len(want) > 0
	for ref := range want {
		if !st.have[ref] {
			st.hasFile = false
			break
		}
	}
	return st, nil
}

// movieView renders a movie as Radarr does, with Kura's own account of it
// under "kura". It has an id only when Kura holds a monitor for one of its
// anime: that is how a client tells "in the library" from "found". No path
// on any disk leaves Kura: path and folderName are empty.
func (s *Server) movieView(ctx context.Context, data *datasets.Loaded, st movieState) M {
	title, year := "", 0
	if len(st.movie.AIDs) > 0 {
		first := st.movie.AIDs[0]
		if len(st.movie.Refs) > 0 {
			first = st.movie.Refs[0].AID
		}
		title = st.titles[first]
		rec, _ := data.Index.Anime(first)
		year = rec.Year
	}
	anime := make([]M, 0, len(st.movie.AIDs))
	profile, added := int64(0), ""
	for _, aid := range st.movie.AIDs {
		a := M{"aid": aid, "title": st.titles[aid], "monitor_id": nil, "mode": nil, "enabled": false, "origin": nil}
		if m, ok := st.monitors[aid]; ok {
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
	episodes := make([]M, 0, len(st.movie.Refs))
	for _, ref := range st.movie.Refs {
		episodes = append(episodes, M{"aid": ref.AID, "kind": string(ref.Kind), "number": ref.Number, "has_file": st.have[ref]})
	}
	files := 0
	if st.hasFile {
		files = 1
	}
	out := M{"title": title, "originalTitle": title, "sortTitle": strings.ToLower(title), "year": year, "tmdbId": st.movie.TMDBID, "imdbId": "",
		"titleSlug": strconv.Itoa(st.movie.TMDBID), "cleanTitle": strings.ToLower(strings.Join(strings.Fields(title), "")), "folderName": "", "path": "",
		"qualityProfileId": profile, "profileId": profile, "monitored": st.monitored(), "hasFile": st.hasFile, "isAvailable": true,
		"status": "released", "minimumAvailability": "released", "overview": "", "runtime": 0, "images": []any{}, "genres": []any{}, "tags": []any{},
		"ratings": M{}, "sizeOnDisk": 0, "statistics": M{"movieFileCount": files, "sizeOnDisk": 0, "releaseGroups": []any{}},
		"kura": M{"anime": anime, "episodes": episodes, "conflict": st.movie.Conflict}}
	if st.inLibrary() {
		out["id"] = st.movie.TMDBID
		out["added"] = added
		if rows, err := s.app.Store.R().ListPresentations(ctx); err == nil && len(rows) > 0 {
			out["rootFolderPath"] = rootFolderPath(rows[0].Name)
		} else {
			out["rootFolderPath"] = "/kura"
		}
	}
	return out
}

func (s *Server) radarrData(ctx context.Context) (*datasets.Loaded, error) {
	data, _, err := s.app.Data(ctx)
	if err != nil {
		return nil, &Error{Status: http.StatusServiceUnavailable, Code: "no_datasets", Message: "no mapping dataset is loaded; Kura cannot map a TMDB movie to AniDB anime yet"}
	}
	return data, nil
}

// lookupMovies finds TMDB movies: "tmdb:<id>", "imdb:<tt…>", "anidb:<aid>"
// (the TMDB movies of an AniDB anime) or a title, searched in the titles
// Kura holds. Only movies the datasets tie to an AniDB anime are found.
func (s *Server) lookupMovies(ctx context.Context, data *datasets.Loaded, term string) ([]int, error) {
	low := strings.ToLower(term)
	positive := func(v, what string) (int, error) {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n <= 0 {
			return 0, radarrError(http.StatusBadRequest, "Term", "a "+what+" ID is a positive whole number", nil)
		}
		return n, nil
	}
	var ids []int
	switch {
	case strings.HasPrefix(low, "tmdb:") || strings.HasPrefix(low, "tmdbid:"):
		_, v, _ := strings.Cut(low, ":")
		n, err := positive(v, "TMDB")
		if err != nil {
			return nil, err
		}
		if app.MovieOfTMDB(data.Index, n).Known() {
			ids = []int{n}
		}
	case strings.HasPrefix(low, "imdb:"):
		v := strings.TrimSpace(low[len("imdb:"):])
		if len(v) < 3 || !strings.HasPrefix(v, "tt") {
			return nil, radarrError(http.StatusBadRequest, "Term", "an IMDb ID looks like tt0123456", nil)
		}
		seen := map[int]bool{}
		for _, aid := range data.Index.AnimeByExternalKind("imdb", mapping.ObjMovie, v) {
			for _, n := range app.TMDBMoviesOf(data.Index, aid) {
				if !seen[n] {
					ids, seen[n] = append(ids, n), true
				}
			}
		}
	case strings.HasPrefix(low, "anidb:"):
		n, err := positive(low[len("anidb:"):], "AniDB")
		if err != nil {
			return nil, err
		}
		ids = app.TMDBMoviesOf(data.Index, n)
	default:
		res, err := s.app.SearchCatalog(ctx, term, false, 25)
		if err != nil {
			return nil, err
		}
		seen := map[int]bool{}
		for _, h := range res.Hits {
			for _, n := range app.TMDBMoviesOf(data.Index, h.AID) {
				if !seen[n] && len(ids) < 10 {
					ids, seen[n] = append(ids, n), true
				}
			}
		}
	}
	return ids, nil
}

func (s *Server) handleRadarrLookup(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	data, err := s.radarrData(ctx)
	if err != nil {
		return err
	}
	term := strings.TrimSpace(r.URL.Query().Get("term"))
	if term == "" {
		return radarrError(http.StatusBadRequest, "Term", "term is required: tmdb:<id>, imdb:<id>, anidb:<id> or a title", nil)
	}
	ids, err := s.lookupMovies(ctx, data, term)
	if err != nil {
		return err
	}
	out := make([]M, 0, len(ids))
	for _, n := range ids {
		st, err := s.movieState(ctx, s.readQ(r), data, n)
		if err != nil {
			return err
		}
		out = append(out, s.movieView(ctx, data, st))
	}
	return writeJSON(w, http.StatusOK, out)
}

// handleRadarrLookupTMDB answers Radarr's lookup of one movie by TMDB ID
// (?tmdbId=), as an object.
func (s *Server) handleRadarrLookupTMDB(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	n, err := strconv.Atoi(r.URL.Query().Get("tmdbId"))
	if err != nil || n <= 0 {
		return radarrError(http.StatusBadRequest, "TmdbId", "tmdbId is required", nil)
	}
	data, err := s.radarrData(ctx)
	if err != nil {
		return err
	}
	st, err := s.movieState(ctx, s.readQ(r), data, n)
	if err != nil {
		return err
	}
	if !st.movie.Known() {
		return errNotFound("movie")
	}
	return writeJSON(w, http.StatusOK, s.movieView(ctx, data, st))
}

// libraryMovies lists the TMDB movies of the anime Kura holds monitors for,
// and every movie this API was asked for and still holds a monitor of.
func (s *Server) libraryMovies(ctx context.Context, data *datasets.Loaded) ([]int, error) {
	rows, err := s.app.Store.R().ListMonitors(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[int]bool{}
	var out []int
	for _, m := range rows {
		ids := app.TMDBMoviesOf(data.Index, int(m.AnidbAid))
		if v, ok := strings.CutPrefix(m.OriginRef, "tmdb_movie:"); ok && m.Origin == app.OriginRadarrCompat {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				ids = append(ids, n)
			}
		}
		for _, n := range ids {
			if !seen[n] {
				out, seen[n] = append(out, n), true
			}
		}
	}
	sort.Ints(out)
	return out, nil
}

func (s *Server) handleRadarrListMovies(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	data, err := s.radarrData(ctx)
	if err != nil {
		return err
	}
	ids, err := s.libraryMovies(ctx, data)
	if err != nil {
		return err
	}
	if v := r.URL.Query().Get("tmdbId"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return radarrError(http.StatusBadRequest, "TmdbId", "a TMDB ID is a positive whole number", nil)
		}
		ids = slices.DeleteFunc(ids, func(id int) bool { return id != n })
	}
	out := make([]M, 0, len(ids))
	for _, n := range ids {
		st, err := s.movieState(ctx, s.readQ(r), data, n)
		if err != nil {
			return err
		}
		if st.inLibrary() {
			out = append(out, s.movieView(ctx, data, st))
		}
	}
	return writeJSON(w, http.StatusOK, out)
}

func (s *Server) movieByPath(r *http.Request) (*datasets.Loaded, movieState, error) {
	ctx := r.Context()
	id, err := pathID(r, "id")
	if err != nil {
		return nil, movieState{}, err
	}
	data, err := s.radarrData(ctx)
	if err != nil {
		return nil, movieState{}, err
	}
	st, err := s.movieState(ctx, s.readQ(r), data, int(id))
	if err != nil {
		return nil, st, err
	}
	if !st.inLibrary() {
		return nil, st, errNotFound("movie")
	}
	return data, st, nil
}

func (s *Server) handleRadarrGetMovie(w http.ResponseWriter, r *http.Request) error {
	data, st, err := s.movieByPath(r)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, s.movieView(r.Context(), data, st))
}

// movieInput is what a client sends to add or update a movie; every other
// field of Radarr's movie object is read and ignored.
type movieInput struct {
	ID               int   `json:"id"`
	TMDBID           int   `json:"tmdbId"`
	QualityProfileID int64 `json:"qualityProfileId"`
	Monitored        *bool `json:"monitored"`
	AddOptions       *struct {
		SearchForMovie bool `json:"searchForMovie"`
	} `json:"addOptions"`
}

// requestMovie turns a request for a movie into monitors of its anime. It
// fails when nothing at all could be monitored.
func (s *Server) requestMovie(ctx context.Context, st movieState, in movieInput, search bool) ([]app.MonitorOutcome, error) {
	profile := in.QualityProfileID
	if profile == 0 {
		for _, m := range st.monitors {
			profile = m.ProfileID
			break
		}
	}
	outcomes, err := s.app.RequestMonitors(ctx, app.MonitorRequest{AIDs: st.movie.AIDs, Mode: s.app.SonarrCompatMode(ctx), ProfileID: profile,
		Origin: app.OriginRadarrCompat, OriginRef: app.MovieOriginRef(st.movie.TMDBID), Search: search})
	if errors.Is(err, app.ErrInvalidRequest) {
		return nil, radarrError(http.StatusBadRequest, "QualityProfileId", "qualityProfileId names no Kura quality profile", nil)
	}
	if err != nil {
		return nil, err
	}
	usable := false
	for _, o := range outcomes {
		usable = usable || o.Action == "created" || o.Action == "enabled" || o.Action == "exists"
	}
	if !usable {
		return outcomes, radarrError(http.StatusConflict, "TmdbId", "no anime of the request could be monitored", M{"anime": outcomes})
	}
	return outcomes, nil
}

func (s *Server) handleRadarrAddMovie(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in movieInput
	if err := decodeLenient(r, &in); err != nil {
		return err
	}
	if in.TMDBID <= 0 {
		return radarrError(http.StatusBadRequest, "TmdbId", "tmdbId is required", nil)
	}
	data, err := s.radarrData(ctx)
	if err != nil {
		return err
	}
	st, err := s.movieState(ctx, s.readQ(r), data, in.TMDBID)
	if err != nil {
		return err
	}
	if !st.movie.Known() {
		return radarrError(http.StatusBadRequest, "TmdbId", "the mapping datasets tie no AniDB anime to this TMDB movie", nil)
	}
	if in.Monitored != nil && !*in.Monitored {
		return radarrError(http.StatusBadRequest, "Monitored", "the movie is not monitored, so there is nothing to request", nil)
	}
	search := in.AddOptions != nil && in.AddOptions.SearchForMovie
	outcomes, err := s.requestMovie(ctx, st, in, search)
	if err != nil {
		return err
	}
	if st, err = s.movieState(ctx, s.readQ(r), data, in.TMDBID); err != nil {
		return err
	}
	view := s.movieView(ctx, data, st)
	view["kura"].(M)["request"] = M{"anime": outcomes}
	return writeJSON(w, http.StatusCreated, view)
}

// handleRadarrUpdateMovie applies monitored: true asks for monitors of the
// movie's anime, as a new request does; false switches off the monitors
// this API made for the movie. A monitor of any other origin is never
// changed.
func (s *Server) handleRadarrUpdateMovie(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in movieInput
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
		id = in.TMDBID
	}
	if id <= 0 {
		return radarrError(http.StatusBadRequest, "Id", "the movie needs its id", nil)
	}
	data, err := s.radarrData(ctx)
	if err != nil {
		return err
	}
	st, err := s.movieState(ctx, s.readQ(r), data, id)
	if err != nil {
		return err
	}
	if !st.inLibrary() {
		return errNotFound("movie")
	}
	var outcomes []app.MonitorOutcome
	if in.Monitored == nil || *in.Monitored {
		search := in.AddOptions != nil && in.AddOptions.SearchForMovie
		if outcomes, err = s.requestMovie(ctx, st, in, search); err != nil {
			return err
		}
	} else if _, err := s.app.SetOriginMonitorsEnabled(ctx, app.OriginRadarrCompat, app.MovieOriginRef(id), nil, false); err != nil {
		return err
	}
	if st, err = s.movieState(ctx, s.readQ(r), data, id); err != nil {
		return err
	}
	view := s.movieView(ctx, data, st)
	if !st.inLibrary() {
		view["id"] = id
	}
	view["kura"].(M)["request"] = M{"anime": orEmpty(outcomes)}
	return writeJSON(w, http.StatusAccepted, view)
}

// handleRadarrDeleteMovie deletes the monitors this API made for the
// movie. It never deletes a file, whatever deleteFiles says, and never a
// monitor of another origin.
func (s *Server) handleRadarrDeleteMovie(w http.ResponseWriter, r *http.Request) error {
	_, st, err := s.movieByPath(r)
	if err != nil {
		return err
	}
	n, err := s.app.DeleteOriginMonitors(r.Context(), app.OriginRadarrCompat, app.MovieOriginRef(st.movie.TMDBID))
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, M{"kura": M{"monitors_deleted": n}})
}

// handleRadarrQueue lists the acquisitions of films that are under way.
// A record holds the release title, the state, the protocol and the
// backend's name: never a magnet, a download URL, a path or a secret.
func (s *Server) handleRadarrQueue(w http.ResponseWriter, r *http.Request) error {
	pageSize, _, err := queryInt(r, "pageSize", 1, 1000)
	if err != nil {
		return err
	}
	if pageSize == 0 {
		pageSize = 1000
	}
	records, err := s.radarrQueue(r.Context(), 0, pageSize)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, M{"page": 1, "pageSize": pageSize, "sortKey": "timeleft", "sortDirection": "ascending",
		"totalRecords": len(records), "records": records})
}

// handleRadarrQueueDetails answers Radarr's unpaged queue, optionally of
// one movie (?movieId=).
func (s *Server) handleRadarrQueueDetails(w http.ResponseWriter, r *http.Request) error {
	movie := 0
	if v := r.URL.Query().Get("movieId"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return radarrError(http.StatusBadRequest, "MovieId", "movieId must be a positive number", nil)
		}
		movie = n
	}
	records, err := s.radarrQueue(r.Context(), movie, 0)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, records)
}

// radarrQueue lists the acquisitions under way as Radarr queue records,
// of one TMDB movie when movieID is set, at most limit of them (0: all).
// An acquisition belongs to the movie whose episodes it covers, or to the
// first movie of its anime.
func (s *Server) radarrQueue(ctx context.Context, movieID, limit int) ([]M, error) {
	data, err := s.radarrData(ctx)
	if err != nil {
		return nil, err
	}
	q := s.app.Store.R()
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
		movies := app.TMDBMoviesOf(data.Index, int(a.AnidbAid))
		if len(movies) == 0 {
			continue
		}
		if len(movies) > 1 {
			if eps, err := q.ListAcquisitionEpisodes(ctx, a.ID); err == nil && len(eps) > 0 {
				ref := domain.EpisodeRef{AID: int(eps[0].AnidbAid), Kind: domain.EpKind(eps[0].Kind), Number: int(eps[0].Number)}
				for _, n := range movies {
					if slices.Contains(app.MovieOfTMDB(data.Index, n).Refs, ref) {
						movies = []int{n}
						break
					}
				}
			}
		}
		if movieID > 0 && !slices.Contains(movies, movieID) {
			continue
		}
		if limit > 0 && len(records) >= limit {
			break
		}
		movie := movies[0]
		if movieID > 0 {
			movie = movieID
		}
		status, tracked := queueStatus(a.State)
		records = append(records, M{"id": a.ID, "movieId": movie, "title": a.Title, "status": status, "trackedDownloadStatus": "ok",
			"trackedDownloadState": tracked, "protocol": a.Protocol, "downloadClient": backends[a.BackendID.Int64], "indexer": "", "size": 0,
			"sizeleft": 0, "timeleft": "", "estimatedCompletionTime": "", "downloadId": "",
			"kura": M{"acquisition_id": a.ID, "aid": a.AnidbAid, "state": a.State}})
	}
	return records, nil
}

// handleRadarrCommand runs the commands a request manager sends: a search
// of movies (MoviesSearch), and the refresh commands, which have nothing
// to do in Kura and are accepted.
func (s *Server) handleRadarrCommand(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in struct {
		Name     string `json:"name"`
		MovieIDs []int  `json:"movieIds"`
	}
	if err := decodeLenient(r, &in); err != nil {
		return err
	}
	var aids []int
	switch strings.ToLower(in.Name) {
	case "moviessearch":
		if len(in.MovieIDs) == 0 {
			return radarrError(http.StatusBadRequest, "MovieIds", "movieIds is required", nil)
		}
		data, err := s.radarrData(ctx)
		if err != nil {
			return err
		}
		seen := map[int]bool{}
		for _, id := range in.MovieIDs {
			for _, aid := range app.MovieOfTMDB(data.Index, id).AIDs {
				if !seen[aid] {
					aids, seen[aid] = append(aids, aid), true
				}
			}
		}
	case "refreshmonitoreddownloads", "refreshmovie", "rescanmovie":
	default:
		return radarrError(http.StatusBadRequest, "Name", "Kura runs MoviesSearch; it accepts RefreshMonitoredDownloads, RefreshMovie and RescanMovie", nil)
	}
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
	return writeJSON(w, http.StatusCreated, M{"id": first, "name": in.Name, "commandName": in.Name, "status": "queued", "queued": s.app.Store.Now(),
		"trigger": "manual", "kura": M{"jobs": orEmpty(jobs)}})
}
