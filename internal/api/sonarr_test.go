package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/store/db"
)

// sonarrHarness is a server with the synthetic datasets, a quality profile,
// a reference library that holds "Kura no Shiro" (800001), and a key with
// the scope sonarr_compat.
func sonarrHarness(t *testing.T) (h *harness, key string, profile float64) {
	mem := fsmeta.NewMemFS()
	for _, d := range []string{libRoot, "/shoko/Kura no Shiro {anidb-800001}"} {
		if err := mem.AddDir(d); err != nil {
			t.Fatal(err)
		}
	}
	if err := mem.Mount(mountRoot, 7); err != nil {
		t.Fatal(err)
	}
	h = newHarness(t, harnessOptions{mem: mem, datasets: syntheticDatasets(t)})
	h.setupAndLogin()
	ref := h.want(h.do("POST", "/storage/roots", M{"name": "shoko", "kind": "reference", "path": "/shoko"}), 201)
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", ref.Body["id"]), nil)
	def := h.want(h.do("GET", "/quality-profiles/default", nil), 200)
	profile = h.want(h.do("POST", "/quality-profiles", M{"name": "Anime", "document": def.Body["document"]}), 201).Body["id"].(float64)
	key = h.want(h.do("POST", "/auth/api-keys", M{"name": "seerr", "scopes": []string{ScopeSonarrCompat}}), 201).Body["key"].(string)
	return h, key, profile
}

// sonarr calls the facade with the key and decodes a list or an object.
func (h *harness) sonarr(method, path, key string, body any) response {
	h.t.Helper()
	return h.doWith(&http.Client{Timeout: 20 * time.Second}, method, path, body, withHeader(apiKeyHeader, key), noOrigin())
}

func (r response) list(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	if err := json.Unmarshal(r.Raw, &out); err != nil {
		t.Fatalf("not a list: %s", r.Raw)
	}
	return out
}

// TestSonarrCompatAuth: only a key with the scope sonarr_compat, in the
// header or the apikey query parameter; never a session or a full key; and
// such a key reaches nothing else.
func TestSonarrCompatAuth(t *testing.T) {
	h, key, _ := sonarrHarness(t)
	full := h.want(h.do("POST", "/auth/api-keys", M{"name": "script"}), 201).Body["key"].(string)
	bare := &http.Client{Timeout: 10 * time.Second}

	if r := h.do("GET", "/api/v3/system/status", nil); r.Status != 401 {
		t.Errorf("a session: %d %s", r.Status, r.Raw)
	}
	if r := h.sonarr("GET", "/api/v3/system/status", full, nil); r.Status != 403 || r.errCode() != "insufficient_scope" {
		t.Errorf("a key without the scope: %d %s", r.Status, r.Raw)
	}
	st := h.want(h.sonarr("GET", "/api/v3/system/status", key, nil), 200)
	// Silo's request plugin takes only a server that says it is Sonarr
	// (ADR 0030); the instance name says it is Kura.
	if st.Body["appName"] != "Sonarr" || st.Body["instanceName"] != "Kura" || st.Body["version"] != "4.0.0.0" {
		t.Errorf("status: %s", st.Raw)
	}
	// Sonarr v5's API is not there: a 404, not the web interface, which is
	// how a client tells v4 from v5.
	if r := h.sonarr("GET", "/api/v5/settings/metadata", key, nil); r.Status != 404 || !strings.HasPrefix(strings.TrimSpace(string(r.Raw)), "{") {
		t.Errorf("v5 metadata settings: %d %s", r.Status, r.Raw)
	}
	if c := h.want(h.sonarr("GET", "/api/v3/config/downloadclient", key, nil), 200); c.Body["autoRedownloadFailed"] != true {
		t.Errorf("download client config: %s", c.Raw)
	}
	if r := h.doWith(bare, "GET", "/api/v3/system/status?apikey="+key, nil); r.Status != 200 {
		t.Errorf("the key in the query: %d %s", r.Status, r.Raw)
	}
	if r := h.doWith(bare, "GET", "/api/v3/system/status?apikey=kura_wrong", nil); r.Status != 401 || r.errCode() != "invalid_api_key" {
		t.Errorf("a wrong key in the query: %d %s", r.Status, r.Raw)
	}
	// The query parameter is read on these routes only.
	if r := h.doWith(bare, "GET", "/dashboard?apikey="+key, nil); r.Status != 401 {
		t.Errorf("the query key on /api/v1: %d", r.Status)
	}
	if r := h.sonarr("GET", "/dashboard", key, nil); r.Status != 403 {
		t.Errorf("the scoped key on /api/v1: %d", r.Status)
	}
	if r := h.sonarr("GET", "/api/v3/nothing", key, nil); r.Status != 404 {
		t.Errorf("an unknown route: %d", r.Status)
	}
	// The access log never holds the query string.
	if strings.Contains(h.logs.String(), key) || strings.Contains(h.logs.String(), "apikey=") {
		t.Error("the log holds the key")
	}
}

// TestSonarrCompatRequestFlow walks what Seerr does: test the connection,
// look a series up, request it, read it back; then what other clients do.
func TestSonarrCompatRequestFlow(t *testing.T) {
	h, key, profile := sonarrHarness(t)

	// The connection test, with Seerr's own casing.
	profiles := h.want(h.sonarr("GET", "/api/v3/qualityProfile", key, nil), 200).list(t)
	if len(profiles) != 1 || profiles[0]["name"] != "Anime" || profiles[0]["id"] != profile {
		t.Fatalf("profiles: %v", profiles)
	}
	if rf := h.want(h.sonarr("GET", "/api/v3/rootfolder", key, nil), 200).list(t); len(rf) != 1 || rf[0]["path"] != "/kura" {
		t.Errorf("root folders: %v", rf)
	}
	if lp := h.want(h.sonarr("GET", "/api/v3/languageprofile", key, nil), 200).list(t); len(lp) != 1 {
		t.Errorf("language profiles: %v", lp)
	}
	tag := h.want(h.sonarr("POST", "/api/v3/tag", key, M{"label": "1 - someone"}), 201)
	if again := h.want(h.sonarr("POST", "/api/v3/tag", key, M{"label": "1 - SOMEONE"}), 201); again.Body["id"] != tag.Body["id"] {
		t.Errorf("a tag made twice: %s", again.Raw)
	}
	h.want(h.sonarr("PUT", fmt.Sprintf("/api/v3/tag/%v", tag.Body["id"]), key, M{"id": tag.Body["id"], "label": "1 - renamed"}), 202)
	if tags := h.want(h.sonarr("GET", "/api/v3/tag", key, nil), 200).list(t); len(tags) != 1 || tags[0]["label"] != "1 - renamed" {
		t.Errorf("tags: %v", tags)
	}

	// Lookup: a series that is not in the library has no id.
	found := h.want(h.sonarr("GET", "/api/v3/series/lookup?term=tvdb:990001", key, nil), 200).list(t)
	if len(found) != 1 || found[0]["id"] != nil || found[0]["tvdbId"] != float64(990001) || found[0]["seriesType"] != "anime" {
		t.Fatalf("lookup: %v", found)
	}
	if seasons := found[0]["seasons"].([]any); len(seasons) != 2 {
		t.Fatalf("seasons: %v", seasons)
	}
	if byTitle := h.want(h.sonarr("GET", "/api/v3/series/lookup?term=Kura%20no%20Shiro", key, nil), 200).list(t); len(byTitle) == 0 || byTitle[0]["tvdbId"] != float64(990001) {
		t.Errorf("lookup by title: %v", byTitle)
	}
	if none := h.want(h.sonarr("GET", "/api/v3/series/lookup?term=tvdb:12345", key, nil), 200).list(t); len(none) != 0 {
		t.Errorf("unknown series: %v", none)
	}

	add := func(tvdb int, seasons map[int]bool, search bool) response {
		ss := []M{}
		for n, on := range seasons {
			ss = append(ss, M{"seasonNumber": n, "monitored": on})
		}
		// The whole object, as Seerr sends it; unknown fields are fine.
		return h.sonarr("POST", "/api/v3/series", key, M{"tvdbId": tvdb, "title": "x", "qualityProfileId": profile, "languageProfileId": 1,
			"seasons": ss, "tags": []int{1}, "seasonFolder": true, "monitored": true, "monitorNewItems": "all", "rootFolderPath": "/kura",
			"seriesType": "anime", "addOptions": M{"ignoreEpisodesWithFiles": true, "searchForMissingEpisodes": search}})
	}
	// Season 1 is the anime the reference library holds: nothing to do.
	if r := add(990001, map[int]bool{1: true, 2: false}, false); r.Status != 409 || !strings.Contains(string(r.Raw), "owned_elsewhere") {
		t.Fatalf("an owned season: %d %s", r.Status, r.Raw)
	}
	// A season the datasets do not place is not guessed.
	if r := add(990001, map[int]bool{7: true}, false); r.Status != 400 || !strings.Contains(string(r.Raw), "unmapped") {
		t.Fatalf("an unmapped season: %d %s", r.Status, r.Raw)
	}
	if r := add(12345, map[int]bool{1: true}, false); r.Status != 400 {
		t.Fatalf("an unknown series: %d %s", r.Status, r.Raw)
	}
	made := h.want(add(990001, map[int]bool{1: true, 2: true}, true), 201)
	if made.Body["id"] != float64(990001) {
		t.Fatalf("added: %s", made.Raw)
	}
	req := made.Body["kura"].(map[string]any)["request"].(map[string]any)
	actions := map[float64]string{}
	for _, a := range req["anime"].([]any) {
		m := a.(map[string]any)
		actions[m["aid"].(float64)] = m["action"].(string)
	}
	if actions[800001] != "owned_elsewhere" || actions[800002] != "created" {
		t.Fatalf("outcomes: %v", actions)
	}
	if strings.Contains(string(made.Raw), "/shoko") {
		t.Errorf("an absolute path left Kura: %s", made.Raw)
	}
	// The monitor is an ordinary Kura monitor, of the requested profile.
	mons := items(h.want(h.do("GET", "/monitors", nil), 200))
	if len(mons) != 1 || mons[0]["aid"] != float64(800002) || mons[0]["mode"] != "all" || mons[0]["profile_id"] != profile {
		t.Fatalf("monitors: %v", mons)
	}
	// searchForMissingEpisodes queued a search.
	if jobs := h.want(h.do("GET", "/jobs?kind=monitor_search", nil), 200); jobs.Body["total"] == float64(0) {
		t.Errorf("no search was queued: %s", jobs.Raw)
	}

	// Read back.
	if l := h.want(h.sonarr("GET", "/api/v3/series", key, nil), 200).list(t); len(l) != 1 || l[0]["id"] != float64(990001) {
		t.Fatalf("series: %v", l)
	}
	got := h.want(h.sonarr("GET", "/api/v3/series/990001", key, nil), 200)
	seasons := got.Body["seasons"].([]any)
	if seasons[0].(map[string]any)["monitored"] != false || seasons[1].(map[string]any)["monitored"] != true {
		t.Errorf("monitored seasons: %v", seasons)
	}
	h.want(h.sonarr("GET", "/api/v3/series/990002", key, nil), 404)
	eps := h.want(h.sonarr("GET", "/api/v3/episode?seriesId=990001", key, nil), 200).list(t)
	if len(eps) != 8 || eps[0]["seasonNumber"] != float64(1) || eps[7]["seasonNumber"] != float64(2) || eps[7]["monitored"] != true || eps[0]["monitored"] != false {
		t.Fatalf("episodes: %v", eps)
	}
	if ref, ok := episodeRef(int64(eps[7]["id"].(float64))); !ok || ref.AID != 800002 || ref.Number != 4 {
		t.Errorf("episode id: %v", eps[7]["id"])
	}
	h.want(h.sonarr("PUT", "/api/v3/episode/monitor", key, M{"episodeIds": []any{eps[7]["id"]}, "monitored": true}), 202)

	// Commands.
	cmd := h.want(h.sonarr("POST", "/api/v3/command", key, M{"name": "MissingEpisodeSearch", "seriesId": 990001}), 201)
	if jobs := cmd.Body["kura"].(map[string]any)["jobs"].([]any); len(jobs) != 1 {
		t.Errorf("command: %s", cmd.Raw)
	}
	h.want(h.sonarr("POST", "/api/v3/command", key, M{"name": "EpisodeSearch", "episodeIds": []any{eps[7]["id"]}}), 201)
	// SeasonSearch searches the anime of that season: season 2's is
	// monitored, season 1's is not.
	for season, want := range map[int]int{1: 0, 2: 1} {
		cmd := h.want(h.sonarr("POST", "/api/v3/command", key, M{"name": "SeasonSearch", "seriesId": 990001, "seasonNumber": season}), 201)
		if jobs := cmd.Body["kura"].(map[string]any)["jobs"].([]any); len(jobs) != want {
			t.Errorf("SeasonSearch of season %d: %s", season, cmd.Raw)
		}
	}
	if r := h.sonarr("POST", "/api/v3/command", key, M{"name": "SeasonSearch", "seriesId": 990001}); r.Status != 400 {
		t.Errorf("SeasonSearch without a season: %d", r.Status)
	}
	h.want(h.sonarr("POST", "/api/v3/command", key, M{"name": "RefreshMonitoredDownloads"}), 201)
	if r := h.sonarr("POST", "/api/v3/command", key, M{"name": "Backup"}); r.Status != 400 {
		t.Errorf("an unknown command: %d", r.Status)
	}
	if q := h.want(h.sonarr("GET", "/api/v3/queue?includeEpisode=true", key, nil), 200); q.Body["totalRecords"] != float64(0) {
		t.Errorf("queue: %s", q.Raw)
	}
	if q := h.want(h.sonarr("GET", "/api/v3/queue/details?seriesId=990001", key, nil), 200).list(t); len(q) != 0 {
		t.Errorf("queue details: %v", q)
	}
	if r := h.sonarr("GET", "/api/v3/queue/details?seriesId=x", key, nil); r.Status != 400 {
		t.Errorf("queue details of a bad series: %d", r.Status)
	}

	// Unmonitoring season 2 switches off the monitor this API made; asking
	// again switches it on.
	put := func(seasons map[int]bool) response {
		ss := []M{}
		for n, on := range seasons {
			ss = append(ss, M{"seasonNumber": n, "monitored": on})
		}
		return h.sonarr("PUT", "/api/v3/series", key, M{"id": 990001, "tvdbId": 990001, "monitored": true, "qualityProfileId": profile, "seasons": ss})
	}
	if r := h.want(put(map[int]bool{1: false, 2: false}), 202); r.Body["monitored"] != false {
		t.Errorf("unmonitored: %s", r.Raw)
	}
	if m := items(h.want(h.do("GET", "/monitors", nil), 200)); m[0]["enabled"] != false {
		t.Errorf("the monitor is still on: %v", m)
	}
	h.want(put(map[int]bool{2: true}), 202)
	if m := items(h.want(h.do("GET", "/monitors", nil), 200)); m[0]["enabled"] != true {
		t.Errorf("the monitor is still off: %v", m)
	}

	// A monitor a person made is never changed by the facade.
	h.want(h.do("POST", "/monitors", M{"aid": 800003, "mode": "missing", "profile_id": profile}), 201)
	h.want(h.sonarr("GET", "/api/v3/series/990002", key, nil), 200)
	h.want(h.sonarr("PUT", "/api/v3/series/990002", key, M{"id": 990002, "monitored": false, "seasons": []M{{"seasonNumber": 1, "monitored": false}}}), 202)
	h.want(h.sonarr("DELETE", "/api/v3/series/990002?deleteFiles=true", key, nil), 200)
	person := items(h.want(h.do("GET", "/monitors", nil), 200))
	if len(person) != 2 || person[1]["aid"] != float64(800003) || person[1]["enabled"] != true || person[1]["mode"] != "missing" {
		t.Fatalf("a person's monitor was changed: %v", person)
	}

	// Delete removes what the facade made, and nothing else.
	del := h.want(h.sonarr("DELETE", "/api/v3/series/990001", key, nil), 200)
	if del.Body["kura"].(map[string]any)["monitors_deleted"] != float64(1) {
		t.Errorf("delete: %s", del.Raw)
	}
	h.want(h.sonarr("GET", "/api/v3/series/990001", key, nil), 404)
	if m := items(h.want(h.do("GET", "/monitors", nil), 200)); len(m) != 1 || m[0]["aid"] != float64(800003) {
		t.Errorf("monitors after delete: %v", m)
	}
}

func TestEpisodeIDRoundTrip(t *testing.T) {
	for _, c := range []struct {
		aid  int
		kind string
		n    int
	}{{1, "R", 1}, {19999, "S", 12}, {800003, "O", 99999}, {239, "C", 3}} {
		ref := domain.EpisodeRef{AID: c.aid, Kind: domain.EpKind(c.kind), Number: c.n}
		back, ok := episodeRef(episodeID(ref))
		if !ok || back != ref {
			t.Errorf("%v: %v %v", ref, back, ok)
		}
	}
	for _, bad := range []int64{0, -1, 5, 1_000_000, 1_700_001} {
		if _, ok := episodeRef(bad); ok {
			t.Errorf("%d decoded", bad)
		}
	}
}

// TestSonarrUpdateWithoutSeasons: an update that names no season is not one
// that unmonitors them all.
func TestSonarrUpdateWithoutSeasons(t *testing.T) {
	h, key, profile := sonarrHarness(t)
	h.want(h.sonarr("POST", "/api/v3/series", key, M{"tvdbId": 990001, "qualityProfileId": profile, "monitored": true,
		"seasons": []M{{"seasonNumber": 2, "monitored": true}}}), 201)
	enabled := func() any { return items(h.want(h.do("GET", "/monitors", nil), 200))[0]["enabled"] }

	for _, body := range []M{{"monitored": true}, {}, {"monitored": true, "seasons": []M{}}} {
		h.want(h.sonarr("PUT", "/api/v3/series/990001", key, body), 202)
		if enabled() != true {
			t.Fatalf("%v switched the monitor off", body)
		}
	}
	h.want(h.sonarr("PUT", "/api/v3/series/990001", key, M{"monitored": false}), 202)
	if enabled() != false {
		t.Error("monitored: false left the monitor on")
	}
}

// TestCompatDefaultProfile: without a qualityProfileId a new monitor takes
// the profile the series or movie is shown with, the one of its first anime
// that has a monitor.
func TestCompatDefaultProfile(t *testing.T) {
	h, _, first := radarrHarness(t)
	def := h.want(h.do("GET", "/quality-profiles/default", nil), 200)
	second := h.want(h.do("POST", "/quality-profiles", M{"name": "Other", "document": def.Body["document"]}), 201).Body["id"].(float64)
	monitors := map[int]db.Monitor{800001: {ProfileID: int64(first)}, 800002: {ProfileID: int64(second)}}
	data, err := h.srv.sonarrData(h.ctx)
	h.must(err)

	series, err := h.srv.seriesState(h.ctx, data, 990002, false)
	h.must(err)
	series.series.AIDs, series.monitors = []int{800001, 800002, 800003}, monitors
	movie, err := h.srv.movieState(h.ctx, data, 990301)
	h.must(err)
	movie.movie.AIDs, movie.monitors = []int{800001, 800002, 800004}, monitors

	check := func(what string, aid int64) {
		t.Helper()
		m, err := h.rt.Store.Q().GetMonitorByAID(h.ctx, aid)
		h.must(err)
		if m.ProfileID != int64(first) {
			t.Fatalf("%s: the new monitor has profile %d, want %v", what, m.ProfileID, first)
		}
		_, err = h.rt.Store.Q().DeleteMonitor(h.ctx, m.ID)
		h.must(err)
	}
	// Many times: the order of a map differs from run to run.
	for range 20 {
		in := seriesInput{}
		h.must(json.Unmarshal([]byte(`{"seasons":[{"seasonNumber":1,"monitored":true}]}`), &in))
		_, _, err := h.srv.requestSeries(h.ctx, series, in, false)
		h.must(err)
		check("series", 800003)
		_, err = h.srv.requestMovie(h.ctx, movie, movieInput{}, false)
		h.must(err)
		check("movie", 800004)
		for _, aid := range []int64{800001, 800002} {
			m, err := h.rt.Store.Q().GetMonitorByAID(h.ctx, aid)
			h.must(err)
			_, err = h.rt.Store.Q().DeleteMonitor(h.ctx, m.ID)
			h.must(err)
		}
	}
}

// TestCompatQueuePages: totalRecords counts every record, and page selects
// among them.
func TestCompatQueuePages(t *testing.T) {
	h, key, _ := radarrHarness(t)
	now := h.rt.Store.Now()
	for i := range 3 {
		for _, aid := range []int64{800001, 800004} {
			_, err := h.rt.Store.Q().InsertAcquisition(h.ctx, db.InsertAcquisitionParams{AnidbAid: aid, Ownership: "managed", State: "searching", Action: "grab",
				Protocol: "torrent", Title: fmt.Sprint("release ", i), Candidates: "[]", CreatedAt: now, UpdatedAt: now})
			h.must(err)
		}
	}
	for _, base := range []string{"/api/v3", "/radarr/api/v3"} {
		for _, c := range []struct {
			query  string
			page   float64
			titles string
		}{
			{"", 1, "release 0,release 1,release 2"},
			{"?pageSize=2", 1, "release 0,release 1"},
			{"?pageSize=2&page=0", 1, "release 0,release 1"},
			{"?pageSize=2&page=2", 2, "release 2"},
			{"?pageSize=2&page=3", 3, ""},
		} {
			q := h.want(h.sonarr("GET", base+"/queue"+c.query, key, nil), 200)
			var titles []string
			for _, r := range q.Body["records"].([]any) {
				titles = append(titles, r.(map[string]any)["title"].(string))
			}
			if strings.Join(titles, ",") != c.titles || q.Body["totalRecords"] != float64(3) || q.Body["page"] != c.page {
				t.Errorf("%s/queue%s: %s", base, c.query, q.Raw)
			}
		}
	}
}
