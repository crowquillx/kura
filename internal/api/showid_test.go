package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// scopedRoutes are the routes the scope read:mapping may call. A route
// that joins the scope is added here on purpose.
var scopedRoutes = map[string]bool{
	"GET /health":                        true,
	"GET /episodes/resolve":              true,
	"GET /mapping/lookup":                true,
	"GET /presentations/resolve-episode": true,
	"GET /presentations/{id}/shows":      true,
}

// calendarRoutes are the routes the scope read:calendar may call.
var calendarRoutes = map[string]bool{"GET /calendar": true, "GET /calendar.ics": true}

// TestScopedKeyRouteTable walks the route table with a key limited to
// read:mapping: it is refused on every route outside the scope, public
// routes included, and reaches the handler on every route inside it.
func TestScopedKeyRouteTable(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.setupAndLogin()
	if r := h.do("POST", "/auth/api-keys", M{"name": "x", "scopes": []string{"write:everything"}}); r.Status != 422 {
		t.Fatalf("an unknown scope: %d %s", r.Status, r.Raw)
	}
	created := h.want(h.do("POST", "/auth/api-keys", M{"name": "plugin", "scopes": []string{ScopeReadMapping, ScopeReadMapping}}), 201)
	scoped := created.Body["key"].(string)
	if got := fmt.Sprint(created.Body["scopes"]); got != "[read:mapping]" {
		t.Fatalf("scopes of the new key: %s", got)
	}
	full := h.want(h.do("POST", "/auth/api-keys", M{"name": "script"}), 201)
	if got := fmt.Sprint(full.Body["scopes"]); got != "[]" {
		t.Fatalf("scopes of a key without limits: %s", got)
	}
	list := h.want(h.do("GET", "/auth/api-keys", nil), 200)
	if got := fmt.Sprint(items(list)[0]["scopes"]) + fmt.Sprint(items(list)[1]["scopes"]) + fmt.Sprint(list.Body["available_scopes"]); got != "[read:mapping][][read:mapping sonarr_compat read:calendar]" {
		t.Fatalf("listed scopes: %s", got)
	}
	var stored string
	h.must(h.rt.Store.ReadDB().QueryRow(`SELECT scopes FROM api_keys WHERE name = 'plugin'`).Scan(&stored))
	if stored != `["read:mapping"]` {
		t.Fatalf("stored scopes: %s", stored)
	}

	bare := &http.Client{Timeout: 10 * time.Second}
	allowed := 0
	for _, rt := range h.srv.Routes() {
		path := strings.NewReplacer("{id}", "1", "{show_id}", "1", "{season}", "1", "{anime_id}", "1", "{aid}", "1", "{name}", "x").Replace(rt.Path)
		name := rt.Method + " " + rt.Path
		if rt.Stream {
			// A stream that was let in would not end; the scope check runs
			// before the handler, so a refusal is an ordinary answer.
			if scopedRoutes[name] {
				t.Fatalf("%s is a stream inside the scope; this test cannot call it", name)
			}
		}
		r := h.doWith(bare, rt.Method, path, nil, withHeader(apiKeyHeader, scoped), noOrigin())
		refused := r.Status == 403 && r.errCode() == "insufficient_scope"
		switch {
		case scopedRoutes[name]:
			allowed++
			if refused || r.Status == 401 {
				t.Errorf("%s is in the scope and was refused: %d %s", name, r.Status, r.Raw)
			}
			if fmt.Sprint(rt.Scopes) != "[read:mapping]" {
				t.Errorf("%s: scopes %v", name, rt.Scopes)
			}
		case !refused:
			t.Errorf("%s is outside the scope and answered %d %s", name, r.Status, r.Raw)
		case rt.SonarrCompat:
			// Scoped to sonarr_compat; TestSonarrCompatAuth covers them.
		case slices.Contains(rt.Scopes, ScopeReadMapping):
			t.Errorf("%s names scopes %v and is not in this test's list", name, rt.Scopes)
		case len(rt.Scopes) != 0 && !calendarRoutes[name]:
			t.Errorf("%s names scopes %v and is not a calendar route", name, rt.Scopes)
		}
	}
	if allowed != len(scopedRoutes) {
		t.Errorf("%d routes of the scope are in the table, want %d", allowed, len(scopedRoutes))
	}
	// A route that does not exist is not a way around the scope either,
	// and nothing was changed by the walk.
	if r := h.doWith(bare, "PATCH", "/settings", M{"publish.auto": true}, withHeader(apiKeyHeader, scoped), noOrigin()); r.Status != 403 || h.rt.SettingBool(h.ctx, "publish.auto") {
		t.Errorf("a scoped key changed a setting: %d", r.Status)
	}
	if r := h.want(h.do("GET", "/auth/api-keys", nil), 200); r.Body["total"] != float64(2) {
		t.Errorf("the walk changed the keys: %s", r.Raw)
	}

	// A key without scopes keeps full access, and says so.
	me := h.want(h.doWith(bare, "GET", "/auth/me", nil, withHeader(apiKeyHeader, full.Body["key"].(string))), 200)
	if fmt.Sprint(me.Body["scopes"]) != "[]" {
		t.Errorf("me: %s", me.Raw)
	}
	h.want(h.doWith(bare, "PATCH", "/settings", M{"publish.auto": true}, withHeader(apiKeyHeader, full.Body["key"].(string)), noOrigin()), 200)

	// Scopes that cannot be read limit the key to nothing: they never
	// widen it.
	for raw, want := range map[string]string{"": "[]", "[]": "[]", `["read:mapping"]`: "[read:mapping]", "{}": "[invalid]", "nonsense": "[invalid]"} {
		if got := fmt.Sprint(store.ParseAPIKeyScopes(raw)); got != want {
			t.Errorf("ParseAPIKeyScopes(%q) = %s, want %s", raw, got, want)
		}
	}
	if scopeAllows([]string{"invalid"}, []string{ScopeReadMapping}) || scopeAllows([]string{ScopeReadMapping}, nil) {
		t.Error("a scope no route names was let in")
	}
}

func TestResolveEpisodeRoute(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.setupAndLogin()
	r := h.want(h.do("GET", "/episodes/resolve?aid=239&label=36", nil), 200)
	ep, _ := r.Body["episode"].(map[string]any)
	results, _ := r.Body["results"].([]any)
	if ep["aid"] != float64(239) || ep["kind"] != "R" || ep["number"] != float64(36) || ep["label"] != "36" || len(results) != 2 || r.Body["dataset_version"] == "" {
		t.Fatalf("resolve: %s", r.Raw)
	}
	tmdb, tvdb := results[0].(map[string]any), results[1].(map[string]any)
	// At TMDB the fixtures give Naruto an inherited default only: there is
	// a placement, and its state says how little it rests on.
	if at, _ := tmdb["series"].(map[string]any); tmdb["provider"] != "tmdb" || tmdb["state"] != "default" || tmdb["confidence"] != "default" || tmdb["shape"] != "one_to_one" ||
		at["external_id"] != "46260" || at["episode_id"] != nil || tmdb["movie"] != nil {
		t.Errorf("tmdb: %v", tmdb)
	}
	series, _ := tvdb["series"].(map[string]any)
	if tvdb["provider"] != "tvdb" || tvdb["state"] != "mapped" || tvdb["confidence"] != "agreed" || tvdb["shape"] != "one_to_one" ||
		series["external_id"] != "78857" || series["season"] != float64(2) || series["number"] != float64(1) || fmt.Sprint(tvdb["sources"]) != "[animap anime-lists]" {
		t.Errorf("tvdb: %v", tvdb)
	}
	// One AniDB episode over four TVDB episodes, and an episode that shares
	// its TVDB episode with it.
	r = h.want(h.do("GET", "/episodes/resolve?aid=9453&label=1&provider=tvdb", nil), 200)
	many := r.Body["results"].([]any)[0].(map[string]any)
	if many["shape"] != "one_to_many" || many["series"] != nil || len(many["episodes"].([]any)) != 4 || many["part_count"] != float64(4) {
		t.Errorf("one to many: %s", r.Raw)
	}
	r = h.want(h.do("GET", "/episodes/resolve?aid=9453&label=2&provider=tvdb", nil), 200)
	if shared := r.Body["results"].([]any)[0].(map[string]any); shared["shape"] != "many_to_one" || shared["series"] != nil {
		t.Errorf("many to one: %s", r.Raw)
	}
	// A special the provider is known not to have.
	r = h.want(h.do("GET", "/episodes/resolve?aid=6327&label=S5&provider=tvdb", nil), 200)
	if absent := r.Body["results"].([]any)[0].(map[string]any); absent["state"] != "absent" || absent["shape"] != "none" || r.Body["episode"].(map[string]any)["kind"] != "S" {
		t.Errorf("absent: %s", r.Raw)
	}
	for path, status := range map[string]int{
		"/episodes/resolve?aid=239":                                     422,
		"/episodes/resolve?label=1":                                     422,
		"/episodes/resolve?aid=239&label=X1":                            422,
		"/episodes/resolve?aid=239&label=1&provider=imdb":               422,
		"/episodes/resolve?aid=239&label=1&provider=tvdb&provider=tvdb": 422,
		"/episodes/resolve?aid=999999&label=1":                          404,
	} {
		if r := h.do("GET", path, nil); r.Status != status {
			t.Errorf("%s: %d, want %d: %s", path, r.Status, status, r.Raw)
		}
	}
}

var syntheticID = regexp.MustCompile(`<uniqueid type="imdb" default="true">(tt9\d{9})</uniqueid>`)

// TestShowIDModeThroughTheAPI: a presentation is switched between the show
// ID modes. Each switch plans write_file operations only, the synthetic ID
// is assigned once and comes back unchanged, and the route a plugin asks
// translates it back to the AniDB episode.
func TestShowIDModeThroughTheAPI(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.seed()
	h.setupAndLogin()
	libID, _ := h.addRoots()
	pubRoot := filepath.Join(t.TempDir(), "published")
	h.must(os.Mkdir(pubRoot, 0o755))
	pres := h.want(h.do("POST", "/presentations", M{"name": "anime", "root_path": pubRoot}), 201)
	if pres.Body["show_id_mode"] != "none" {
		t.Fatalf("default show ID mode: %s", pres.Raw)
	}
	base := fmt.Sprintf("/presentations/%v", pres.Body["id"])
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	h.runJob(base+"/publish", nil)
	shows := items(h.want(h.do("GET", base+"/shows", nil), 200))
	if len(shows) != 1 {
		t.Fatalf("shows: %v", shows)
	}
	show := shows[0]
	folder := show["folder_name"].(string)
	nfoPath := filepath.Join(pubRoot, folder, "tvshow.nfo")
	readNFO := func() string {
		b, err := os.ReadFile(nfoPath)
		h.must(err)
		return string(b)
	}
	if show["effective_show_id_mode"] != "none" || show["synthetic_imdb_id"] != "" || show["nfo_id"] != nil || strings.Contains(readNFO(), "uniqueid") {
		t.Fatalf("mode none: %v\n%s", show, readNFO())
	}
	// planIsOneNFO: the plan rewrites the show's tvshow.nfo and does
	// nothing else.
	planIsOneNFO := func(what string) {
		t.Helper()
		plan := h.want(h.do("POST", base+"/plan", nil), 200)
		counts, _ := plan.Body["op_counts"].(map[string]any)
		ops, _ := plan.Body["ops_sample"].([]any)
		if len(counts) != 1 || counts["write_file"] != float64(1) || plan.Body["ops_total"] != float64(1) || len(ops) != 1 ||
			ops[0].(map[string]any)["rel_path"] != folder+"/tvshow.nfo" || plan.Body["removals"] != float64(0) {
			t.Fatalf("%s: the plan is not one write_file: %s", what, plan.Raw)
		}
	}
	noOps := func(what string) {
		t.Helper()
		if plan := h.want(h.do("POST", base+"/plan", nil), 200); plan.Body["ops_total"] != float64(0) {
			t.Fatalf("%s: %s", what, plan.Raw)
		}
	}

	if r := h.do("PATCH", base, M{"show_id_mode": "imdb"}); r.Status != 422 {
		t.Fatalf("an unknown mode: %d %s", r.Status, r.Raw)
	}
	if r := h.want(h.do("PATCH", base, M{"show_id_mode": "synthetic_imdb"}), 200); r.Body["show_id_mode"] != "synthetic_imdb" {
		t.Fatalf("patch: %s", r.Raw)
	}
	show = items(h.want(h.do("GET", base+"/shows", nil), 200))[0]
	id, _ := show["synthetic_imdb_id"].(string)
	var salt int
	found, err := h.rt.Store.Setting(h.ctx, "publish.show_id_salt", &salt)
	h.must(err)
	if want := fmt.Sprintf("tt9%03d%06d", salt, int64(show["id"].(float64))); !found || id != want || len(id) != 12 {
		t.Fatalf("synthetic ID %q, want %q (salt stored: %v)", id, want, found)
	}
	if nfo, _ := show["nfo_id"].(map[string]any); nfo["type"] != "imdb" || nfo["value"] != id || show["effective_show_id_mode"] != "synthetic_imdb" || show["show_id_mode"] != "" {
		t.Fatalf("show: %v", show)
	}
	planIsOneNFO("none to synthetic_imdb")
	h.runJob(base+"/publish", nil)
	if m := syntheticID.FindStringSubmatch(readNFO()); m == nil || m[1] != id {
		t.Fatalf("tvshow.nfo: %s", readNFO())
	}
	noOps("a second publish in the same mode")

	// What a plugin asks with the media server's numbers.
	ep := h.want(h.do("GET", "/presentations/resolve-episode?show_imdb="+id+"&season=1&episode=104", nil), 200)
	if ep.Body["aid"] != float64(239) || ep.Body["label"] != "104" || ep.Body["kind"] != "R" || ep.Body["number"] != float64(104) {
		t.Fatalf("resolve-episode: %s", ep.Raw)
	}
	ep = h.want(h.do("GET", "/presentations/resolve-episode?show_imdb="+id+"&season=0&episode=402", nil), 200)
	if ep.Body["aid"] != float64(239) || ep.Body["label"] != "C2" || ep.Body["kind"] != "C" || ep.Body["number"] != float64(2) {
		t.Fatalf("resolve-episode, Season 00: %s", ep.Raw)
	}
	other := "tt9" + fmt.Sprintf("%03d", (salt+1)%1000) + id[6:]
	for path, status := range map[string]int{
		"show_imdb=" + other + "&season=1&episode=1": 404, // another installation's show
		"show_imdb=" + id + "&season=2&episode=1":    404, // no such season
		"show_imdb=" + id + "&season=0&episode=1400": 404, // not a Season 00 number
		"show_imdb=" + id + "&season=0&episode=1001": 404, // a special of a season the show does not have
		"show_imdb=tt0409591&season=1&episode=1":     422, // a real IMDb ID is never looked up
		"show_imdb=" + id + "&season=1":              422,
		"show_imdb=" + id + "&episode=1":             422,
		"show_imdb=" + id + "&season=1&episode=0":    422,
		"show_imdb=" + id + "x&season=1&episode=1":   422,
	} {
		if r := h.do("GET", "/presentations/resolve-episode?"+path, nil); r.Status != status {
			t.Errorf("resolve-episode?%s: %d, want %d: %s", path, r.Status, status, r.Raw)
		}
	}

	// One show can leave the presentation's mode, and come back.
	showPath := fmt.Sprintf("%s/shows/%v/show-id", base, show["id"])
	if r := h.want(h.do("PUT", showPath, M{"mode": "none"}), 200); r.Body["show_id_mode"] != "none" || r.Body["effective_show_id_mode"] != "none" || r.Body["nfo_id"] != nil || r.Body["synthetic_imdb_id"] != id {
		t.Fatalf("override none: %s", r.Raw)
	}
	planIsOneNFO("the show's own mode none")
	if r := h.want(h.do("PUT", showPath, M{"mode": "inherit"}), 200); r.Body["show_id_mode"] != "" || r.Body["effective_show_id_mode"] != "synthetic_imdb" {
		t.Fatalf("inherit: %s", r.Raw)
	}
	noOps("back to the presentation's mode")
	// The fixtures tie Naruto to the TMDB series 46260.
	if r := h.want(h.do("PUT", showPath, M{"mode": "tmdb"}), 200); r.Body["tmdb_id"] != "46260" || r.Body["nfo_id"].(map[string]any)["type"] != "tmdb" || r.Body["show_id_error"] != "" {
		t.Fatalf("override tmdb: %s", r.Raw)
	}
	planIsOneNFO("the show's own mode tmdb")
	h.want(h.do("PUT", showPath, M{"mode": "inherit"}), 200)
	for body, status := range map[string]int{`{"mode":"imdb"}`: 422, `{}`: 422, `{"mode":"none","x":1}`: 400} {
		if r := h.do("PUT", showPath, body); r.Status != status {
			t.Errorf("show-id %s: %d, want %d", body, r.Status, status)
		}
	}
	h.want(h.do("PUT", fmt.Sprintf("%s/shows/999/show-id", base), M{"mode": "none"}), 404)

	// The presentation in mode tmdb: the synthetic ID goes, the TMDB
	// series of the show's first member comes.
	h.want(h.do("PATCH", base, M{"show_id_mode": "tmdb"}), 200)
	planIsOneNFO("synthetic_imdb to tmdb")
	if plan := h.want(h.do("POST", base+"/plan", nil), 200); len(plan.Body["show_id_errors"].([]any)) != 0 {
		t.Fatalf("show_id_errors: %s", plan.Raw)
	}
	h.runJob(base+"/publish", nil)
	if nfo := readNFO(); !strings.Contains(nfo, `<uniqueid type="tmdb" default="true">46260</uniqueid>`) || strings.Contains(nfo, "imdb") {
		t.Fatalf("mode tmdb: %s", nfo)
	}

	// Back to none and to synthetic_imdb again: the ID is the stored one.
	h.want(h.do("PATCH", base, M{"show_id_mode": "none"}), 200)
	planIsOneNFO("tmdb to none")
	h.runJob(base+"/publish", nil)
	if strings.Contains(readNFO(), "uniqueid") {
		t.Fatalf("mode none left an ID: %s", readNFO())
	}
	if again := items(h.want(h.do("GET", base+"/shows", nil), 200))[0]; again["synthetic_imdb_id"] != id || again["nfo_id"] != nil {
		t.Fatalf("the stored ID changed: %v", again)
	}
	h.must(h.rt.Store.SetSetting(h.ctx, "publish.show_id_salt", (salt+1)%1000))
	h.want(h.do("PATCH", base, M{"show_id_mode": "synthetic_imdb"}), 200)
	h.runJob(base+"/publish", nil)
	if m := syntheticID.FindStringSubmatch(readNFO()); m == nil || m[1] != id {
		t.Fatalf("the ID was built again: %s", readNFO())
	}

	// A presentation in mode anidb has no stored shows to carry an ID.
	flat := filepath.Join(t.TempDir(), "flat")
	h.must(os.Mkdir(flat, 0o755))
	other2 := h.want(h.do("POST", "/presentations", M{"name": "flat", "root_path": flat, "mode": "anidb"}), 201)
	if r := h.do("PATCH", fmt.Sprintf("/presentations/%v", other2.Body["id"]), M{"show_id_mode": "synthetic_imdb"}); r.Status != 409 || r.errCode() != "not_franchise" {
		t.Fatalf("show ID mode on an anidb presentation: %d %s", r.Status, r.Raw)
	}
}

// TestNewShowCarriesItsSyntheticID: with the mode set before the first
// publish, the first tvshow.nfo of a new show already carries the ID.
func TestNewShowCarriesItsSyntheticID(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.seed()
	h.setupAndLogin()
	libID, _ := h.addRoots()
	pubRoot := filepath.Join(t.TempDir(), "published")
	h.must(os.Mkdir(pubRoot, 0o755))
	pres := h.want(h.do("POST", "/presentations", M{"name": "anime", "root_path": pubRoot}), 201)
	base := fmt.Sprintf("/presentations/%v", pres.Body["id"])
	h.want(h.do("PATCH", base, M{"show_id_mode": "synthetic_imdb"}), 200)
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	job := h.runJob(base+"/publish", nil)
	shows := items(h.want(h.do("GET", base+"/shows", nil), 200))
	if len(shows) != 1 {
		t.Fatalf("shows: %v (job %v)", shows, job)
	}
	id, _ := shows[0]["synthetic_imdb_id"].(string)
	b, err := os.ReadFile(filepath.Join(pubRoot, shows[0]["folder_name"].(string), "tvshow.nfo"))
	h.must(err)
	if m := syntheticID.FindStringSubmatch(string(b)); m == nil || m[1] != id {
		t.Fatalf("the first tvshow.nfo: %s (stored %q)", b, id)
	}
	if plan := h.want(h.do("POST", base+"/plan", nil), 200); plan.Body["ops_total"] != float64(0) {
		t.Fatalf("the publish did not converge: %s", plan.Raw)
	}
}

// TestTMDBShowIDRefusedForAnOwnedFranchise: a show whose franchise a
// reference library holds cannot be put in mode tmdb.
func TestTMDBShowIDRefusedForAnOwnedFranchise(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.seed()
	h.must(h.mem.AddDir("/shoko/Naruto [AniDB Anime=239]/Season 1"))
	h.must(h.mem.AddSymlink("/shoko/Naruto [AniDB Anime=239]/Season 1/Naruto - 001.mkv", "/elsewhere/n001.mkv"))
	h.setupAndLogin()
	libID, _ := h.addRoots()
	ref := h.want(h.do("POST", "/storage/roots", M{"name": "shoko", "kind": "reference", "path": "/shoko"}), 201)
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", ref.Body["id"]), nil)
	pubRoot := filepath.Join(t.TempDir(), "published")
	h.must(os.Mkdir(pubRoot, 0o755))
	pres := h.want(h.do("POST", "/presentations", M{"name": "anime", "root_path": pubRoot}), 201)
	base := fmt.Sprintf("/presentations/%v", pres.Body["id"])
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	h.runJob(base+"/publish", nil)
	show := items(h.want(h.do("GET", base+"/shows", nil), 200))[0]
	if problem, _ := show["tmdb_problem"].(string); !strings.HasPrefix(problem, "refused") || !strings.Contains(problem, `"shoko"`) || show["tmdb_id"] != "" {
		t.Fatalf("show: %v", show)
	}
	r := h.do("PUT", fmt.Sprintf("%s/shows/%v/show-id", base, show["id"]), M{"mode": "tmdb"})
	if r.Status != 409 || r.errCode() != "show_id_refused" || !strings.Contains(string(r.Raw), "reference library") {
		t.Fatalf("tmdb for an owned franchise: %d %s", r.Status, r.Raw)
	}
	// For the whole presentation the mode is accepted and the plan refuses
	// it for this show: its tvshow.nfo stays without an ID.
	h.want(h.do("PATCH", base, M{"show_id_mode": "tmdb"}), 200)
	plan := h.want(h.do("POST", base+"/plan", nil), 200)
	errs, _ := plan.Body["show_id_errors"].([]any)
	if len(errs) != 1 || !strings.HasPrefix(fmt.Sprint(errs[0].(map[string]any)["error"]), "refused") || plan.Body["ops_total"] != float64(0) {
		t.Fatalf("plan: %s", plan.Raw)
	}
}

// TestRequestedShowTakesTMDB: a new show that holds an anime a request
// through the Sonarr-compatible API asked for is stored in mode tmdb by the
// publish that creates it, so its first tvshow.nfo carries the TMDB series,
// but only when its seasons are TMDB's (ADR 0031). Bakemonogatari's twelve
// episodes are TMDB's season 1; Naruto's 220 are one Kura season that TMDB
// numbers in absolute order, where Silo would show files as the wrong
// episodes. With sonarr_compat.show_id_mode inherit, or a monitor a person
// made, the show follows the presentation.
func TestRequestedShowTakesTMDB(t *testing.T) {
	const bake = "anime/Bakemonogatari (2009) [tvdbid-102261]"
	for _, tc := range []struct {
		name    string
		aid     int
		origin  string
		setting string
		want    string // the show's own mode after the first publish
		tmdb    string // the TMDB ID its tvshow.nfo carries in mode tmdb
	}{
		{"requested", 6327, "sonarr_compat", "", "tmdb", "46195"},
		{"requested, seasons not TMDB's", 239, "sonarr_compat", "", "", ""},
		{"a person's monitor", 6327, "", "", "", ""},
		{"setting inherit", 6327, "sonarr_compat", "inherit", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, harnessOptions{})
			if tc.aid == 239 {
				h.seed()
			} else {
				h.link(bake+"/Season 01/Bakemonogatari - S01E01.mkv", mountRoot+"/__all__/Bake/Bakemonogatari.01.mkv", 2001)
				h.link(bake+"/Season 01/Bakemonogatari - S01E02.mkv", mountRoot+"/__all__/Bake/Bakemonogatari.02.mkv", 2002)
			}
			h.setupAndLogin()
			libID, _ := h.addRoots()
			pubRoot := filepath.Join(t.TempDir(), "published")
			h.must(os.Mkdir(pubRoot, 0o755))
			pres := h.want(h.do("POST", "/presentations", M{"name": "anime", "root_path": pubRoot}), 201)
			base := fmt.Sprintf("/presentations/%v", pres.Body["id"])
			h.want(h.do("PATCH", base, M{"show_id_mode": "synthetic_imdb"}), 200)
			if tc.setting != "" {
				h.want(h.do("PATCH", "/settings", M{"sonarr_compat.show_id_mode": tc.setting}), 200)
			}
			def := h.want(h.do("GET", "/quality-profiles/default", nil), 200)
			profile := h.want(h.do("POST", "/quality-profiles", M{"name": "Anime", "document": def.Body["document"]}), 201).Body["id"]
			mon := h.want(h.do("POST", "/monitors", M{"aid": tc.aid, "mode": "all", "profile_id": profile}), 201)
			if tc.origin != "" {
				h.must(h.rt.Store.Q().SetMonitorOrigin(h.ctx, db.SetMonitorOriginParams{Origin: tc.origin, ID: int64(mon.Body["id"].(float64))}))
			}
			h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
			h.runJob(base+"/publish", nil)
			shows := items(h.want(h.do("GET", base+"/shows", nil), 200))
			if len(shows) != 1 {
				t.Fatalf("shows: %v", shows)
			}
			show := shows[0]
			b, err := os.ReadFile(filepath.Join(pubRoot, show["folder_name"].(string), "tvshow.nfo"))
			h.must(err)
			nfo := string(b)
			if show["show_id_mode"] != tc.want {
				t.Fatalf("show mode %q, want %q: %v", show["show_id_mode"], tc.want, show)
			}
			if layout, _ := show["tmdb_layout_problem"].(string); (layout == "") != (tc.aid != 239) {
				t.Fatalf("tmdb_layout_problem %q for AniDB anime %d", layout, tc.aid)
			}
			if tc.want == "tmdb" {
				if !strings.Contains(nfo, `<uniqueid type="tmdb" default="true">`+tc.tmdb+`</uniqueid>`) || strings.Contains(nfo, "imdb") || show["synthetic_imdb_id"] != "" {
					t.Fatalf("the first tvshow.nfo: %s (show %v)", nfo, show)
				}
			} else if m := syntheticID.FindStringSubmatch(nfo); m == nil || m[1] != show["synthetic_imdb_id"] {
				t.Fatalf("the first tvshow.nfo: %s (show %v)", nfo, show)
			}
			if plan := h.want(h.do("POST", base+"/plan", nil), 200); plan.Body["ops_total"] != float64(0) {
				t.Fatalf("the publish did not converge: %s", plan.Raw)
			}
		})
	}
}
