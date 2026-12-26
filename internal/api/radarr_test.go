package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/testfakes"
)

// Invented films for the Radarr-compatible API: "Kura no Shiro
// Gekijouban" (aid 800004) is TMDB movie 990301, and "Nagai Tabi Zenpen
// Kouhen" (aid 800005) holds two TMDB movies, 990311 and 990312, one per
// regular episode (Anime-Lists reads a list of IDs positionally).
const radarrFilms = `  <anime anidbid="800004" tvdbid="movie" defaulttvdbseason="1" episodeoffset="" tmdbtv="" tmdbseason="" tmdboffset="" tmdbid="990301" imdbid="tt9903010">
    <name>Kura no Shiro Gekijouban</name>
  </anime>
  <anime anidbid="800005" tvdbid="movie" defaulttvdbseason="1" episodeoffset="" tmdbtv="" tmdbseason="" tmdboffset="" tmdbid="990311,990312" imdbid="">
    <name>Nagai Tabi Zenpen Kouhen</name>
  </anime>
</anime-list>`

// radarrHarness is a server with the synthetic datasets and the two films,
// a mount, a quality profile, and a key with the scope sonarr_compat.
func radarrHarness(t *testing.T) (h *harness, key string, profile float64) {
	mem := fsmeta.NewMemFS()
	if err := mem.AddDir(libRoot); err != nil {
		t.Fatal(err)
	}
	if err := mem.Mount(mountRoot, 7); err != nil {
		t.Fatal(err)
	}
	h = newHarness(t, harnessOptions{mem: mem, datasets: func(rt *app.App) error {
		dir := t.TempDir()
		_, animap, err := testfakes.WriteDatasets(dir)
		if err != nil {
			return err
		}
		lists := filepath.Join(dir, "anime-lists-films.xml")
		xml := strings.Replace(testfakes.AnimeListsXML, "</anime-list>", radarrFilms, 1)
		if err := os.WriteFile(lists, []byte(xml), 0o644); err != nil {
			return err
		}
		if _, err := rt.Datasets().ImportFile(context.Background(), "anime-lists", lists); err != nil {
			return err
		}
		_, err = rt.Datasets().ImportFile(context.Background(), "animap", animap)
		return err
	}})
	h.setupAndLogin()
	h.addRoots()
	def := h.want(h.do("GET", "/quality-profiles/default", nil), 200)
	profile = h.want(h.do("POST", "/quality-profiles", M{"name": "Anime", "document": def.Body["document"]}), 201).Body["id"].(float64)
	key = h.want(h.do("POST", "/auth/api-keys", M{"name": "seerr", "scopes": []string{ScopeSonarrCompat}}), 201).Body["key"].(string)
	return h, key, profile
}

// TestRadarrCompatAuth: the Radarr facade takes the same keys as the
// Sonarr one, under its URL base, and says it is Radarr.
func TestRadarrCompatAuth(t *testing.T) {
	h, key, _ := radarrHarness(t)
	full := h.want(h.do("POST", "/auth/api-keys", M{"name": "script"}), 201).Body["key"].(string)
	bare := &http.Client{Timeout: 10 * time.Second}

	if r := h.do("GET", "/radarr/api/v3/system/status", nil); r.Status != 401 {
		t.Errorf("a session: %d %s", r.Status, r.Raw)
	}
	if r := h.sonarr("GET", "/radarr/api/v3/system/status", full, nil); r.Status != 403 || r.errCode() != "insufficient_scope" {
		t.Errorf("a key without the scope: %d %s", r.Status, r.Raw)
	}
	st := h.want(h.sonarr("GET", "/radarr/api/v3/system/status", key, nil), 200)
	if st.Body["appName"] != "Radarr" || st.Body["instanceName"] != "Kura" || st.Body["urlBase"] != "/radarr" {
		t.Errorf("status: %s", st.Raw)
	}
	if r := h.doWith(bare, "GET", "/radarr/api/v3/system/status?apikey="+key, nil); r.Status != 200 {
		t.Errorf("the key in the query: %d %s", r.Status, r.Raw)
	}
	if r := h.sonarr("GET", "/radarr/api/v3/nothing", key, nil); r.Status != 404 || !strings.HasPrefix(strings.TrimSpace(string(r.Raw)), "{") {
		t.Errorf("an unknown route: %d %s", r.Status, r.Raw)
	}
	// The Sonarr facade is where it was.
	if st := h.want(h.sonarr("GET", "/api/v3/system/status", key, nil), 200); st.Body["appName"] != "Sonarr" {
		t.Errorf("sonarr status: %s", st.Raw)
	}
	if strings.Contains(h.logs.String(), key) {
		t.Error("the log holds the key")
	}
}

// TestRadarrCompatRequestFlow walks what Seerr does with a Radarr server:
// test the connection, look a movie up by TMDB ID, add it, read it back,
// search it, scan the library, and remove it.
func TestRadarrCompatRequestFlow(t *testing.T) {
	h, key, profile := radarrHarness(t)
	const base = "/radarr/api/v3"

	// The connection test, with Seerr's casing.
	if p := h.want(h.sonarr("GET", base+"/qualityProfile", key, nil), 200).list(t); len(p) != 1 || p[0]["id"] != profile {
		t.Fatalf("profiles: %v", p)
	}
	h.want(h.sonarr("GET", base+"/rootFolder", key, nil), 200)
	h.want(h.sonarr("GET", base+"/tag", key, nil), 200)

	// Lookup.
	found := h.want(h.sonarr("GET", base+"/movie/lookup?term=tmdb:990301", key, nil), 200).list(t)
	if len(found) != 1 || found[0]["id"] != nil || found[0]["tmdbId"] != float64(990301) || found[0]["hasFile"] != false || found[0]["title"] != "Kura no Shiro Gekijouban" {
		t.Fatalf("lookup: %v", found)
	}
	if none := h.want(h.sonarr("GET", base+"/movie/lookup?term=tmdb:12345", key, nil), 200).list(t); len(none) != 0 {
		t.Errorf("an unknown movie: %v", none)
	}
	if byIMDb := h.want(h.sonarr("GET", base+"/movie/lookup?term=imdb:tt9903010", key, nil), 200).list(t); len(byIMDb) != 1 || byIMDb[0]["tmdbId"] != float64(990301) {
		t.Errorf("lookup by IMDb: %v", byIMDb)
	}
	if byTitle := h.want(h.sonarr("GET", base+"/movie/lookup?term=Gekijouban", key, nil), 200).list(t); len(byTitle) != 1 || byTitle[0]["tmdbId"] != float64(990301) {
		t.Errorf("lookup by title: %v", byTitle)
	}
	if one := h.want(h.sonarr("GET", base+"/movie/lookup/tmdb?tmdbId=990312", key, nil), 200); one.Body["tmdbId"] != float64(990312) {
		t.Errorf("lookup/tmdb: %s", one.Raw)
	}
	h.want(h.sonarr("GET", base+"/movie/lookup/tmdb?tmdbId=12345", key, nil), 404)
	// The second film of a two-film anime is its second episode only.
	second := h.want(h.sonarr("GET", base+"/movie/lookup?term=tmdb:990312", key, nil), 200).list(t)
	eps := second[0]["kura"].(map[string]any)["episodes"].([]any)
	if len(eps) != 1 || eps[0].(map[string]any)["aid"] != float64(800005) || eps[0].(map[string]any)["number"] != float64(2) {
		t.Fatalf("the second film's episodes: %v", eps)
	}

	add := func(tmdb int, search bool) response {
		// The body Seerr sends; unknown fields are fine.
		return h.sonarr("POST", base+"/movie", key, M{"title": "x", "qualityProfileId": profile, "profileId": profile, "titleSlug": fmt.Sprint(tmdb),
			"minimumAvailability": "released", "tmdbId": tmdb, "year": 2020, "rootFolderPath": "/kura", "monitored": true, "tags": []int{},
			"addOptions": M{"searchForMovie": search}})
	}
	if r := add(12345, false); r.Status != 400 {
		t.Fatalf("an unknown movie: %d %s", r.Status, r.Raw)
	}
	made := h.want(add(990301, true), 201)
	if made.Body["id"] != float64(990301) || made.Body["monitored"] != true || made.Body["path"] != "" {
		t.Fatalf("added: %s", made.Raw)
	}
	mons := items(h.want(h.do("GET", "/monitors", nil), 200))
	if len(mons) != 1 || mons[0]["aid"] != float64(800004) || mons[0]["profile_id"] != profile {
		t.Fatalf("monitors: %v", mons)
	}
	if jobs := h.want(h.do("GET", "/jobs?kind=monitor_search", nil), 200); jobs.Body["total"] == float64(0) {
		t.Errorf("no search was queued: %s", jobs.Raw)
	}
	// Adding again is harmless.
	h.want(add(990301, false), 201)

	// Read back, as Seerr's library scan and availability sync do.
	lib := h.want(h.sonarr("GET", base+"/movie", key, nil), 200).list(t)
	if len(lib) != 1 || lib[0]["id"] != float64(990301) || lib[0]["hasFile"] != false || lib[0]["monitored"] != true {
		t.Fatalf("library: %v", lib)
	}
	if l := h.want(h.sonarr("GET", base+"/movie?tmdbId=990301", key, nil), 200).list(t); len(l) != 1 {
		t.Errorf("library by TMDB ID: %v", l)
	}
	if l := h.want(h.sonarr("GET", base+"/movie?tmdbId=990311", key, nil), 200).list(t); len(l) != 0 {
		t.Errorf("a movie not in the library: %v", l)
	}
	h.want(h.sonarr("GET", base+"/movie/990301", key, nil), 200)
	h.want(h.sonarr("GET", base+"/movie/990311", key, nil), 404)

	// Commands.
	cmd := h.want(h.sonarr("POST", base+"/command", key, M{"name": "MoviesSearch", "movieIds": []int{990301}}), 201)
	if jobs := cmd.Body["kura"].(map[string]any)["jobs"].([]any); len(jobs) != 1 {
		t.Errorf("MoviesSearch: %s", cmd.Raw)
	}
	h.want(h.sonarr("POST", base+"/command", key, M{"name": "RefreshMonitoredDownloads"}), 201)
	if r := h.sonarr("POST", base+"/command", key, M{"name": "SeriesSearch", "seriesId": 1}); r.Status != 400 {
		t.Errorf("a Sonarr command: %d", r.Status)
	}
	if q := h.want(h.sonarr("GET", base+"/queue?includeMovie=true", key, nil), 200); q.Body["totalRecords"] != float64(0) {
		t.Errorf("queue: %s", q.Raw)
	}
	h.want(h.sonarr("GET", base+"/queue/details?movieId=990301", key, nil), 200)

	// A file for the film: the movie has its file.
	var mountID any
	for _, r := range items(h.want(h.do("GET", "/storage/roots", nil), 200)) {
		if r["kind"] == "mount" {
			mountID = r["id"]
		}
	}
	folder := "__all__/[Grp] Kura no Shiro Gekijouban (BD 1080p)"
	name := "[Grp] Kura no Shiro Gekijouban (BD 1080p).mkv"
	h.must(h.mem.AddFile(mountRoot+"/"+folder+"/"+name, 4<<30))
	p := h.want(h.do("POST", fmt.Sprintf("/storage/roots/%v/import/preview", mountID), M{"path": folder}), 200).Body
	cp := p["files"].([]any)[0].(map[string]any)["content_path"]
	h.want(h.do("POST", fmt.Sprintf("/storage/roots/%v/import", mountID), M{"path": folder, "publish": false, "files": []M{
		{"content_path": cp, "episodes": []M{{"aid": 800004, "kind": "R", "number": 1}}}}}), 200)
	if got := h.want(h.sonarr("GET", base+"/movie/990301", key, nil), 200); got.Body["hasFile"] != true {
		t.Errorf("the film has a file: %s", got.Raw)
	}
	// Once that file is known to be missing, the film has none.
	held, err := h.rt.Store.Q().ListEpisodeAssets(h.ctx, sql.NullInt64{Int64: 800004, Valid: true})
	h.must(err)
	setState := func(state string) {
		now := h.rt.Store.Now()
		for _, a := range held {
			h.must(h.rt.Store.Q().SetAssetState(h.ctx, db.SetAssetStateParams{State: state, MissingSince: sql.NullString{String: now, Valid: state == "missing"}, LastSeenAt: now, ID: a.AssetID}))
		}
	}
	setState("missing")
	if got := h.want(h.sonarr("GET", base+"/movie/990301", key, nil), 200); got.Body["hasFile"] != false {
		t.Errorf("the film's only file is missing: %s", got.Raw)
	}
	setState("available")

	// Unmonitoring switches off the monitor this API made; monitoring
	// again switches it on.
	put := func(on bool) response {
		return h.sonarr("PUT", base+"/movie", key, M{"id": 990301, "tmdbId": 990301, "monitored": on, "qualityProfileId": profile})
	}
	if r := h.want(put(false), 202); r.Body["monitored"] != false {
		t.Errorf("unmonitored: %s", r.Raw)
	}
	if m := items(h.want(h.do("GET", "/monitors", nil), 200)); m[0]["enabled"] != false {
		t.Errorf("the monitor is still on: %v", m)
	}
	h.want(put(true), 202)
	if m := items(h.want(h.do("GET", "/monitors", nil), 200)); m[0]["enabled"] != true {
		t.Errorf("the monitor is still off: %v", m)
	}

	// A monitor a person made is listed, and never changed or deleted.
	h.want(h.do("POST", "/monitors", M{"aid": 800005, "mode": "missing", "profile_id": profile}), 201)
	if lib := h.want(h.sonarr("GET", base+"/movie", key, nil), 200).list(t); len(lib) != 3 {
		t.Errorf("library with a person's two-film monitor: %v", lib)
	}
	h.want(h.sonarr("PUT", base+"/movie/990311", key, M{"monitored": false}), 202)
	h.want(h.sonarr("DELETE", base+"/movie/990311?deleteFiles=true", key, nil), 200)
	person := items(h.want(h.do("GET", "/monitors", nil), 200))
	if len(person) != 2 || person[1]["aid"] != float64(800005) || person[1]["enabled"] != true {
		t.Fatalf("a person's monitor was changed: %v", person)
	}

	// Delete removes what the facade made, and no file.
	del := h.want(h.sonarr("DELETE", base+"/movie/990301?deleteFiles=true&addImportExclusion=false", key, nil), 200)
	if del.Body["kura"].(map[string]any)["monitors_deleted"] != float64(1) {
		t.Errorf("delete: %s", del.Raw)
	}
	h.want(h.sonarr("GET", base+"/movie/990301", key, nil), 404)
	if _, err := h.mem.Lstat(context.Background(), mountRoot+"/"+folder+"/"+name); err != nil {
		t.Error("a file was removed")
	}
}
