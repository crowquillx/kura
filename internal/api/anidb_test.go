package api

import (
	"fmt"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/anidb"
	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/testfakes"
)

const anidbSecret = "kura&pass"

// anidbHarness is the API harness with the AniDB fakes behind it. The
// limiters run on a fake clock, so nothing waits four seconds.
func anidbHarness(t *testing.T) (*harness, *testfakes.AniDBUDP, *testfakes.AniDBHTTP, *testfakes.FakeClock) {
	t.Helper()
	udp, web, clock := testfakes.NewAniDBUDP(), testfakes.NewAniDBHTTP(), testfakes.NewFakeClock()
	t.Cleanup(udp.Close)
	t.Cleanup(web.Close)
	h := newHarness(t, harnessOptions{appOptions: func(o *app.Options) {
		o.TuneAniDB = func(hc *anidb.HTTPConfig, uc *anidb.UDPConfig, ic *anidb.ImagesConfig, d *anidb.Deps) {
			hc.BaseURL, uc.Addr, ic.BaseURL = web.URL(), udp.Addr(), web.ImageURL()
			d.Clock = clock
		}
	}})
	return h, udp, web, clock
}

// leaf is an invented document for the fixture's anime 239.
func leaf() testfakes.AniDBXMLAnime {
	return testfakes.AniDBXMLAnime{AID: 239, Type: "TV Series", EpisodeCount: 220, StartDate: "2002-10-03", EndDate: "2007-02-08",
		Titles:      [][3]string{{"x-jat", "main", "Naruto"}, {"en", "official", "Leaf Story"}, {"ja", "official", "葉の物語"}},
		Description: "An invented description.", Picture: "239.jpg",
		Related: [][3]string{{"4880", "Sequel", "Leaf Story Second"}, {"777", "Character", "Someone Else"}},
		Episodes: []testfakes.AniDBXMLEpisode{
			{EID: 5001, Type: 1, EpNo: "1", Length: 25, AirDate: "2002-10-03", Titles: map[string]string{"en": "Invented One", "x-jat": "Ichi"}, Summary: "It begins."},
			{EID: 5104, Type: 1, EpNo: "104", Length: 25, AirDate: "2004-10-06", Titles: map[string]string{"x-jat": "Hyakuyon"}},
		}}
}

func TestAniDBThroughTheAPI(t *testing.T) {
	h, udp, web, clock := anidbHarness(t)
	h.seed()
	h.setupAndLogin()
	libID, _ := h.addRoots()
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	list := h.want(h.do("GET", "/anime?q=Naruto", nil), 200)
	animeID := items(list)[0]["id"]
	path := fmt.Sprintf("/anime/%v", animeID)

	// Before anything is configured: off, and the new fields are there and
	// empty.
	cfg := h.want(h.do("GET", "/settings/anidb", nil), 200).Body
	if cfg["enabled"] != false || cfg["password_set"] != false || cfg["http_client"] != "" || cfg["http_daily_budget"] != float64(100) ||
		cfg["http_configured"] != false || cfg["udp_keepalive"] != false {
		t.Fatalf("default settings: %v", cfg)
	}
	if _, has := cfg["password"]; has {
		t.Fatal("the settings carry a password field")
	}
	health := h.want(h.do("GET", "/health", nil), 200).Body["anidb"].(map[string]any)
	if health["state"] != "disabled" || health["banned"] != false {
		t.Errorf("health: %v", health)
	}
	if r := h.do("POST", path+"/refresh-metadata", nil); r.Status != 409 || r.errCode() != "anidb_not_configured" {
		t.Errorf("refresh while unconfigured: %d %s", r.Status, r.Raw)
	}
	before := h.want(h.do("GET", path, nil), 200).Body
	for _, k := range []string{"preferred_title", "description", "start_date", "metadata"} {
		if v, has := before[k]; !has || v != nil {
			t.Errorf("%s before any metadata: %v (present %v)", k, v, has)
		}
	}
	if before["franchise_id"] != float64(239) {
		t.Errorf("franchise of an anime without relations: %v", before["franchise_id"])
	}
	if st := h.want(h.do("POST", "/settings/anidb/test", nil), 200).Body; st["ok"] != false || st["udp_ping"].(map[string]any)["outcome"] != "skipped" {
		t.Errorf("test while unconfigured: %v", st)
	}
	if len(udp.Packets()) != 0 || web.Count() != 0 {
		t.Fatal("something was sent before AniDB was configured")
	}

	// Validation.
	bad := h.do("PUT", "/settings/anidb", M{"http_client": "not a name", "udp_daily_budget": 99999})
	if bad.Status != 422 || !strings.Contains(string(bad.Raw), "http_client") || !strings.Contains(string(bad.Raw), "udp_daily_budget") {
		t.Errorf("invalid settings: %d %s", bad.Status, bad.Raw)
	}
	if r := h.do("PUT", "/settings/anidb", M{"password": "x", "clear_password": true}); r.Status != 422 {
		t.Errorf("password with clear_password: %d", r.Status)
	}
	if r := h.do("PUT", "/settings/anidb", M{"no_such_field": 1}); r.Status != 400 {
		t.Errorf("unknown field: %d", r.Status)
	}

	// Configure. The password goes in and never comes out.
	put := h.want(h.do("PUT", "/settings/anidb", M{"enabled": true, "http_client": web.Client, "http_client_version": web.ClientVer,
		"udp_client": udp.Client, "udp_client_version": udp.ClientVer, "username": udp.User, "password": anidbSecret}), 200)
	if strings.Contains(string(put.Raw), anidbSecret) || strings.Contains(string(put.Raw), "kura\\u0026pass") || put.Body["password_set"] != true ||
		put.Body["http_configured"] != true || put.Body["udp_configured"] != true {
		t.Fatalf("settings after the change: %s", put.Raw)
	}
	// A partial update keeps the rest, the password included.
	part := h.want(h.do("PUT", "/settings/anidb", M{"http_daily_budget": 60}), 200).Body
	if part["http_daily_budget"] != float64(60) || part["password_set"] != true || part["username"] != udp.User || part["enabled"] != true {
		t.Errorf("partial update: %v", part)
	}
	if all := h.want(h.do("GET", "/settings", nil), 200); strings.Contains(string(all.Raw), anidbSecret) || strings.Contains(string(all.Raw), `"anidb":`) {
		t.Error("GET /settings shows the AniDB configuration")
	}

	// The test: PING, AUTH and one HTTP request.
	web.Set(testfakes.AniDBXMLAnime{AID: app.AniDBTestAID, Type: "TV Series", Titles: [][3]string{{"x-jat", "main", "Test"}}})
	test := h.want(h.do("POST", "/settings/anidb/test", nil), 200).Body
	if test["ok"] != true || test["http_aid"] != float64(1) || test["udp_auth"].(map[string]any)["outcome"] != "ok" {
		t.Fatalf("test: %v", test)
	}
	st := h.want(h.do("GET", "/anidb/status", nil), 200).Body
	if st["state"] != "ok" || st["banned"] != false || st["udp_session"] != true || st["udp"].(map[string]any)["used_today"] != float64(2) ||
		st["http"].(map[string]any)["used_today"] != float64(1) || st["http"].(map[string]any)["daily_budget"] != float64(60) ||
		st["cache"].(map[string]any)["entries"] != float64(1) || st["metadata"].(map[string]any)["due"] != float64(1) || st["queue_length"] != float64(1) {
		t.Errorf("status: %v", st)
	}

	// Refresh the metadata of one anime.
	web.Set(leaf())
	job := h.runJob(path+"/refresh-metadata", nil)
	if res := job["result"].(map[string]any); len(res["refreshed"].([]any)) != 1 || res["stopped"] != nil {
		t.Fatalf("metadata job: %v", job["result"])
	}
	a := h.want(h.do("GET", path, nil), 200).Body
	meta, _ := a["metadata"].(map[string]any)
	if a["preferred_title"] != "Leaf Story" || a["description"] != "An invented description." || a["start_date"] != "2002-10-03" || a["end_date"] != "2007-02-08" ||
		a["picture"] != "239.jpg" || meta["source"] != "anidb-http" || meta["fetched_at"] == "" || a["franchise_id"] != float64(239) || a["title"] != "Naruto" {
		t.Errorf("anime with metadata: %v", a)
	}
	if got := items(h.want(h.do("GET", "/anime?q=Leaf", nil), 200)); len(got) != 1 || got[0]["preferred_title"] != "Leaf Story" {
		t.Errorf("search by the English title: %v", got)
	}
	eps := items(h.want(h.do("GET", path+"/episodes?limit=500", nil), 200))
	byNumber := map[float64]map[string]any{}
	for _, e := range eps {
		if e["kind"] == "R" {
			byNumber[e["number"].(float64)] = e
		}
	}
	if e := byNumber[1]; e["anidb_eid"] != float64(5001) || e["title"] != "Invented One" || e["preferred_title"] != "Invented One" || e["air_date"] != "2002-10-03" ||
		e["length_minutes"] != float64(25) || e["summary"] != "It begins." || e["titles"].(map[string]any)["x-jat"] != "Ichi" {
		t.Errorf("episode 1: %v", e)
	}
	if e := byNumber[104]; e["anidb_eid"] != float64(5104) || e["preferred_title"] != "Hyakuyon" || e["air_date"] != "2004-10-06" {
		t.Errorf("episode 104: %v", e)
	}
	if e := byNumber[2]; e["air_date"] != nil || e["preferred_title"] != nil {
		t.Errorf("an episode without metadata: %v", e)
	}
	// A second refresh inside a day asks AniDB for nothing.
	requests := web.Count()
	h.runJob(path+"/refresh-metadata", M{"force": true})
	if web.Count() != requests {
		t.Error("a forced refresh inside 24 hours reached AniDB")
	}

	// Relations and franchise.
	rel := h.want(h.do("GET", path+"/related", nil), 200).Body
	if rel["franchise_id"] != float64(239) || len(rel["related"].([]any)) != 2 || len(rel["franchise_members"].([]any)) != 2 || rel["franchise_override"] != false {
		t.Errorf("related: %v", rel)
	}
	first := rel["related"].([]any)[0].(map[string]any)
	if first["aid"] != float64(777) || first["type"] != "character" || first["in_franchise"] != false || first["direction"] != "outgoing" || first["anime_id"] != nil {
		t.Errorf("first relation: %v", first)
	}
	if f := h.want(h.do("PUT", path+"/franchise", M{"franchise_id": 12, "note": "by hand"}), 200).Body; f["franchise_id"] != float64(12) || f["franchise_override"] != true {
		t.Errorf("override: %v", f)
	}
	if got := h.want(h.do("GET", path, nil), 200).Body["franchise_id"]; got != float64(12) {
		t.Errorf("franchise after the override: %v", got)
	}
	if r := h.do("PUT", path+"/franchise", M{"franchise_id": 0}); r.Status != 422 {
		t.Errorf("franchise 0: %d", r.Status)
	}
	h.want(h.do("DELETE", path+"/franchise", nil), 204)
	if got := h.want(h.do("GET", path+"/related", nil), 200).Body["franchise_id"]; got != float64(239) {
		t.Errorf("franchise after the override was removed: %v", got)
	}
	if r := h.do("GET", "/anime/99999/related", nil); r.Status != 404 {
		t.Errorf("unknown anime: %d", r.Status)
	}

	// The tier label travels with every identification.
	ident := items(h.want(h.do("GET", "/identifications?status=auto", nil), 200))
	if len(ident) == 0 || ident[0]["tier_label"] != "Inferred from names and mappings" || ident[0]["content_verified"] != false {
		t.Errorf("identification: %v", ident)
	}
	if tierLabel("verified") != "Verified by AniDB file record (hash from index)" {
		t.Errorf("label of the verified tier: %q", tierLabel("verified"))
	}

	// Metrics.
	metrics := string(h.want(h.do("GET", "/metrics", nil), 200).Raw)
	for _, want := range []string{`kura_anidb_requests_total{channel="http",outcome="ok"} 2`, `kura_anidb_requests_total{channel="udp",outcome="ok"} 2`,
		`kura_anidb_cache_hits_total{channel="http"}`, `kura_anidb_banned{channel="udp"} 0`, `kura_anidb_budget_used{channel="http"} 2`, "kura_anidb_queue_length 0"} {
		if !strings.Contains(metrics, want) {
			t.Errorf("metrics lack %s", want)
		}
	}

	// A ban: reported by the test, by the status, by health and by the
	// metrics, and nothing more is sent.
	udp.ExpireSessions()
	clock.Advance(31 * 60 * 1e9)
	udp.Script("300 PONG", "555 BANNED - test")
	test = h.want(h.do("POST", "/settings/anidb/test", nil), 200).Body
	if test["ok"] != false || test["udp_auth"].(map[string]any)["outcome"] != "failed" {
		t.Fatalf("test at a ban: %v", test)
	}
	sent := len(udp.Packets())
	st = h.want(h.do("GET", "/anidb/status", nil), 200).Body
	if st["state"] != "backoff" || st["banned"] != true || st["udp"].(map[string]any)["backoff_kind"] != "banned" || st["udp"].(map[string]any)["backoff_until"] == nil {
		t.Errorf("status at a ban: %v", st["udp"])
	}
	health = h.want(h.do("GET", "/health", nil), 200).Body
	if health["status"] != "ok" || health["anidb"].(map[string]any)["banned"] != true || health["anidb"].(map[string]any)["backoff_until"] == nil {
		t.Errorf("health at a ban: %v", health)
	}
	if again := h.want(h.do("POST", "/settings/anidb/test", nil), 200).Body; again["udp_ping"].(map[string]any)["outcome"] != "failed" || len(udp.Packets()) != sent {
		t.Errorf("a second test during the ban sent %d packets", len(udp.Packets())-sent)
	}
	metrics = string(h.want(h.do("GET", "/metrics", nil), 200).Raw)
	for _, want := range []string{`kura_anidb_banned{channel="udp"} 1`, `kura_anidb_backoffs_total{channel="udp",kind="banned"} 1`, `kura_anidb_backoff_active{channel="udp"} 1`} {
		if !strings.Contains(metrics, want) {
			t.Errorf("metrics at a ban lack %s", want)
		}
	}
	// Changing the configuration does not lift a ban.
	h.want(h.do("PUT", "/settings/anidb", M{"password": "another", "udp_client_version": 2}), 200)
	if st := h.want(h.do("GET", "/anidb/status", nil), 200).Body; st["banned"] != true {
		t.Error("a configuration change lifted a ban")
	}

	// The password is in no log line and no event.
	events := string(h.want(h.do("GET", "/events?limit=500", nil), 200).Raw)
	for name, text := range map[string]string{"log": h.logs.String(), "events": events} {
		for _, secret := range []string{anidbSecret, "kura\\u0026pass", "kura%26pass", "kura&amp;pass", "another"} {
			if strings.Contains(text, secret) {
				t.Errorf("the %s holds the AniDB password (%q)", name, secret)
			}
		}
	}
	if !strings.Contains(events, "anidb.metadata_stored") {
		t.Error("no event records the stored metadata")
	}
}

func TestAniDBRoutesNeedAnAnimeWithAnID(t *testing.T) {
	h, _, _, _ := anidbHarness(t)
	h.setupAndLogin()
	for _, c := range []struct{ method, path string }{
		{"POST", "/anime/1/refresh-metadata"}, {"GET", "/anime/1/related"}, {"DELETE", "/anime/1/franchise"},
	} {
		if r := h.do(c.method, c.path, nil); r.Status != 404 {
			t.Errorf("%s %s without the anime: %d", c.method, c.path, r.Status)
		}
	}
	if r := h.do("GET", "/anime/x/related", nil); r.Status != 400 {
		t.Errorf("bad ID: %d", r.Status)
	}
}
