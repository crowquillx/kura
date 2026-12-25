package api

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/fsmeta"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".", "../../api", "../../web") }

// TestEndToEnd drives the whole server through HTTP: first-run setup, login,
// CSRF, storage roots, a scan, the dashboard, the review queue, a confirmed
// decision with a remembered rule, a plan, a publish to a temporary
// directory, the media-server notification, and a second publish that does
// nothing.
func TestEndToEnd(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.seed()
	silo := newFakeSilo(t)

	// Before setup: nothing but the public routes answers.
	if r := h.want(h.do("GET", "/setup/status", nil), 200); r.Body["needs_setup"] != true {
		t.Fatalf("setup status: %s", r.Raw)
	}
	h.want(h.do("GET", "/dashboard", nil), 401)
	if r := h.do("POST", "/setup", M{"username": adminUser, "password": ""}); r.Status != 422 {
		t.Fatalf("empty password accepted: %d %s", r.Status, r.Raw)
	}
	h.want(h.do("POST", "/setup", M{"username": adminUser, "password": adminPass}), 201)
	if r := h.do("POST", "/setup", M{"username": "second", "password": adminPass}); r.Status != 409 || r.errCode() != "already_set_up" {
		t.Fatalf("second setup: %d %s", r.Status, r.Raw)
	}
	if r := h.want(h.do("GET", "/setup/status", nil), 200); r.Body["needs_setup"] != false {
		t.Fatalf("setup status after setup: %s", r.Raw)
	}

	// Login.
	if r := h.do("POST", "/auth/login", M{"username": adminUser, "password": "wrong password"}); r.Status != 401 || r.errCode() != "invalid_credentials" {
		t.Fatalf("wrong password: %d %s", r.Status, r.Raw)
	}
	login := h.want(h.do("POST", "/auth/login", M{"username": adminUser, "password": adminPass}), 200)
	cookie := login.Header.Get("Set-Cookie")
	for _, attr := range []string{sessionCookie + "=", "HttpOnly", "SameSite=Lax", "Path=/"} {
		if !strings.Contains(cookie, attr) {
			t.Errorf("session cookie lacks %q: %s", attr, cookie)
		}
	}
	if strings.Contains(cookie, "Secure") {
		t.Errorf("cookie is Secure over plain HTTP from an untrusted peer: %s", cookie)
	}
	if me := h.want(h.do("GET", "/auth/me", nil), 200); me.Body["auth"] != "session" {
		t.Fatalf("me: %s", me.Raw)
	}

	// CSRF: a session request that changes state is refused when the
	// browser says it comes from another site (ADR 0025).
	root := M{"name": "reference", "kind": "library", "path": libRoot, "media_path": "/media/library"}
	for name, opt := range map[string]reqOpt{
		"cross-site":     withHeader("Sec-Fetch-Site", "cross-site"),
		"foreign origin": withHeader("Origin", "http://evil.example"),
	} {
		if r := h.do("POST", "/storage/roots", root, opt); r.Status != 403 || r.errCode() != "csrf" {
			t.Fatalf("CSRF %s: %d %s", name, r.Status, r.Raw)
		}
	}
	if r := h.want(h.do("GET", "/storage/roots", nil), 200); r.Body["total"] != float64(0) {
		t.Fatalf("a refused request created a root: %s", r.Raw)
	}

	// Storage roots, with path validation.
	for path, wantMsg := range map[string]string{"/": "filesystem root", "relative": "absolute", "/library/": "clean", "/library/../x": "clean", "/nope": "does not exist"} {
		r := h.do("POST", "/storage/roots", M{"name": "bad", "kind": "library", "path": path})
		if r.Status != 422 || !strings.Contains(string(r.Raw), wantMsg) {
			t.Errorf("path %q: %d %s", path, r.Status, r.Raw)
		}
	}
	libID, mountID := h.addRoots()
	if r := h.do("POST", "/storage/roots", root, withHeader("Sec-Fetch-Site", "same-origin"), noOrigin()); r.Status != 422 {
		t.Fatalf("duplicate root: %d %s", r.Status, r.Raw)
	}
	probe := h.want(h.do("POST", fmt.Sprintf("/storage/roots/%v/test", mountID), nil), 200)
	saw := probe.Body["saw"].(map[string]any)
	if probe.Body["health"] != "healthy" || saw["is_mountpoint"] != true || saw["sentinel_present"] != true || saw["entries"] != float64(1) {
		t.Fatalf("mount test: %s", probe.Raw)
	}
	if r := h.do("POST", fmt.Sprintf("/storage/roots/%v/scan", mountID), nil); r.Status != 409 {
		t.Fatalf("scan of a mount root: %d %s", r.Status, r.Raw)
	}

	// Scan.
	scan := h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	res := scan["result"].(map[string]any)
	if res["links"] != float64(3) || res["assets_new"] != float64(3) {
		t.Fatalf("scan result: %v", res)
	}

	// Dashboard.
	dash := h.want(h.do("GET", "/dashboard", nil), 200).Body
	assets := dash["assets"].(map[string]any)
	io := dash["io"].(map[string]any)
	review := dash["review"].(map[string]any)
	if dash["anime"] != float64(1) || assets["total"] != float64(3) || assets["by_state"].(map[string]any)["available"] != float64(3) ||
		review["count"] != float64(1) || io["content_opens"] != float64(0) || io["content_bytes_read"] != float64(0) || io["metadata_calls"].(float64) == 0 {
		t.Fatalf("dashboard: %v", dash)
	}
	if missing := dash["missing_episodes"].(map[string]any); missing["incomplete_anime"] != float64(1) || missing["missing_episodes"].(float64) < 100 {
		t.Errorf("missing episodes: %v", missing)
	}
	for _, sr := range dash["storage_roots"].([]any) {
		if sr.(map[string]any)["healthy"] != true {
			t.Errorf("storage root not healthy: %v", sr)
		}
	}

	// Review queue: the wrong link, with both readings.
	queue := h.want(h.do("GET", "/identifications?status=review&reason=positional_conflict", nil), 200)
	if queue.Body["total"] != float64(1) {
		t.Fatalf("review queue: %s", queue.Raw)
	}
	item := items(queue)[0]
	var labels []string
	for _, c := range item["candidates"].([]any) {
		labels = append(labels, c.(map[string]any)["label"].(string))
	}
	sort.Strings(labels)
	if got := strings.Join(labels, " | "); !strings.Contains(got, "aid 239 ep 103") || !strings.Contains(got, "aid 239 ep 3") || len(labels) != 2 {
		t.Fatalf("candidates: %q", got)
	}
	if h.want(h.do("GET", "/identifications?status=review&reason=no_such_reason", nil), 200).Body["total"] != float64(0) {
		t.Error("reason filter did not filter")
	}
	identID := item["id"].(float64)
	if folder := item["asset"].(map[string]any)["release_folder"]; folder != releaseDir {
		t.Fatalf("release folder: %v", folder)
	}
	detail := h.want(h.do("GET", fmt.Sprintf("/identifications/%v", identID), nil), 200)
	if len(detail.Body["evidence"].([]any)) < 2 || detail.Body["content_verified"] != false {
		t.Fatalf("identification detail: %s", detail.Raw)
	}
	cands := h.want(h.do("GET", fmt.Sprintf("/identifications/%v/candidates", identID), nil), 200)
	if len(items(cands)) != 1 || items(cands)[0]["aid"] != float64(239) || len(items(cands)[0]["episodes"].([]any)) < 200 {
		t.Fatalf("candidates endpoint: %.300s", cands.Raw)
	}
	if byTitle := h.want(h.do("GET", fmt.Sprintf("/identifications/%v/candidates?q=naruto", identID), nil), 200); len(items(byTitle)) == 0 {
		t.Fatalf("candidate search: %s", byTitle.Raw)
	}

	// Confirm, with validation, and remember the anime for the folder.
	confirm := fmt.Sprintf("/identifications/%v/confirm", identID)
	for _, bad := range []any{
		M{"episodes": []M{}},
		M{"episodes": []M{{"aid": 239, "kind": "X", "number": 1}}},
		M{"episodes": []M{{"aid": 239, "number": 99999}}},
		M{"episodes": []M{{"aid": 99999999, "number": 1}}},
		M{"episodes": []M{{"aid": 239, "number": 103, "percent_start": 50}}},
	} {
		if r := h.do("POST", confirm, bad); r.Status != 422 {
			t.Errorf("confirm %v: %d %s", bad, r.Status, r.Raw)
		}
	}
	if r := h.do("POST", confirm, `{"episodes":[{"aid":239,"number":103}],"surprise":1}`); r.Status != 400 {
		t.Errorf("unknown field accepted: %d %s", r.Status, r.Raw)
	}
	done := h.want(h.do("POST", confirm, M{"episodes": []M{{"aid": 239, "kind": "R", "number": 103}}, "note": "the file name is right", "remember": true}), 200)
	if done.Body["status"] != "confirmed" || done.Body["manual"] != true || done.Body["remembered"] != true {
		t.Fatalf("confirm: %s", done.Raw)
	}
	if r := h.do("POST", confirm, M{"episodes": []M{{"aid": 239, "number": 103}}}); r.Status != 409 || r.errCode() != "superseded" {
		t.Fatalf("confirm of a superseded identification: %d %s", r.Status, r.Raw)
	}
	rules, err := h.rt.Store.Q().ListMatchRules(h.ctx)
	h.must(err)
	if len(rules) != 1 || rules[0].ScopeKind != "release_folder" || rules[0].ScopeValue != releaseDir || rules[0].Action != "assign_anime" || rules[0].AnidbAid.Int64 != 239 {
		t.Fatalf("match rules: %+v", rules)
	}
	if h.want(h.do("GET", "/identifications?status=review", nil), 200).Body["total"] != float64(0) {
		t.Error("the review queue is not empty after the confirm")
	}

	// The rule applies on the next scan. This file's names carry no title
	// that the datasets know, so only the rule can name its anime.
	h.link("unsorted/NRT - 005.mkv", release+"/NRT - 005.mkv", 1005)
	scan = h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	if n := scan["result"].(map[string]any)["assets_new"]; n != float64(1) {
		t.Fatalf("second scan: %v", scan["result"])
	}
	ruled := items(h.want(h.do("GET", "/assets?q=NRT", nil), 200))
	if len(ruled) != 1 {
		t.Fatalf("assets?q=NRT: %v", ruled)
	}
	asset := h.want(h.do("GET", fmt.Sprintf("/assets/%v", ruled[0]["id"]), nil), 200)
	ident := asset.Body["identification"].(map[string]any)
	hasRule := false
	for _, ev := range ident["evidence"].([]any) {
		e := ev.(map[string]any)
		hasRule = hasRule || (e["kind"] == "match_rule" && e["detail"].(map[string]any)["aid"] == float64(239))
	}
	eps, _ := ident["episodes"].([]any)
	if !hasRule || ident["status"] != "auto" || len(eps) != 1 || eps[0].(map[string]any)["number"] != float64(5) || eps[0].(map[string]any)["aid"] != float64(239) {
		t.Fatalf("the remembered rule did not decide the new file: %s", asset.Raw)
	}
	if asset.Body["content_read"] != false || len(asset.Body["sources"].([]any)) != 1 {
		t.Errorf("asset detail: %s", asset.Raw)
	}
	if tokens := asset.Body["release"].(map[string]any)["parsed"].(map[string]any)["tokens"]; tokens == nil {
		t.Errorf("asset detail has no parse tokens: %s", asset.Raw)
	}

	// Media server: the key is write-only.
	pubRoot := filepath.Join(t.TempDir(), "published")
	h.must(os.Mkdir(pubRoot, 0o755))
	ms := h.want(h.do("PUT", "/settings/media-server", M{"enabled": true, "kind": "silo", "base_url": silo.ts.URL, "api_key": siloSecret,
		"library_id": "7", "path_map": []M{{"from": pubRoot, "to": "/silo/anime"}}}), 200)
	if ms.Body["api_key_set"] != true || strings.Contains(string(ms.Raw), siloSecret) {
		t.Fatalf("media-server settings leak or lose the key: %s", ms.Raw)
	}
	if got := h.want(h.do("GET", "/settings/media-server", nil), 200); strings.Contains(string(got.Raw), siloSecret) || got.Body["api_key_set"] != true {
		t.Fatalf("GET media-server: %s", got.Raw)
	}
	if got := h.want(h.do("GET", "/settings", nil), 200); strings.Contains(string(got.Raw), siloSecret) || strings.Contains(string(got.Raw), "media_server") {
		t.Fatalf("GET settings shows the media server: %s", got.Raw)
	}
	if test := h.want(h.do("POST", "/settings/media-server/test", nil), 200); test.Body["ok"] != true {
		t.Fatalf("media-server test: %s", test.Raw)
	}
	if r := h.do("PUT", "/settings/media-server", M{"enabled": true, "kind": "silo", "base_url": "ftp://x"}); r.Status != 422 {
		t.Fatalf("ftp base URL: %d %s", r.Status, r.Raw)
	}

	// Presentation, plan, publish.
	if r := h.do("POST", "/presentations", M{"name": "bad", "root_path": libRoot + "/inside"}); r.Status != 422 {
		t.Fatalf("presentation inside a storage root: %d %s", r.Status, r.Raw)
	}
	pres := h.want(h.do("POST", "/presentations", M{"name": "anidb", "root_path": pubRoot, "mode": "anidb"}), 201)
	presID := pres.Body["id"].(float64)
	// A storage root may not overlap a presentation either, compared in the
	// right namespace: its path where Kura writes, its media path where the
	// links point.
	for _, c := range []struct {
		name  string
		body  M
		field string
	}{
		{"path inside", M{"name": "in", "kind": "library", "path": pubRoot + "/inside"}, "path"},
		{"path above", M{"name": "above", "kind": "library", "path": filepath.Dir(pubRoot), "media_path": "/elsewhere"}, "path"},
		{"media path inside", M{"name": "media", "kind": "library", "path": libRoot, "media_path": pubRoot + "/x"}, "media_path"},
	} {
		r := h.do("POST", "/storage/roots", c.body)
		fields, _ := r.Body["error"].(map[string]any)["details"].(map[string]any)["fields"].(map[string]any)
		if msg, _ := fields[c.field].(string); r.Status != 422 || !strings.Contains(msg, "overlaps presentation") {
			t.Errorf("%s: %d %s", c.name, r.Status, r.Raw)
		}
	}
	if r := h.do("PATCH", fmt.Sprintf("/storage/roots/%v", mountID), M{"media_path": pubRoot}); r.Status != 422 {
		t.Errorf("a storage root changed to overlap a presentation: %d %s", r.Status, r.Raw)
	}
	plan := h.want(h.do("POST", fmt.Sprintf("/presentations/%v/plan", presID), nil), 200)
	// Episodes 1, 5, 103 and 104: four links.
	if plan.Body["op_counts"].(map[string]any)["create_link"] != float64(4) || plan.Body["dry_run"] != true || len(plan.Body["ops_sample"].([]any)) == 0 {
		t.Fatalf("plan: %s", plan.Raw)
	}
	if entries, _ := os.ReadDir(pubRoot); len(entries) != 0 {
		t.Fatalf("the plan wrote %d entries", len(entries))
	}
	if r := h.do("POST", fmt.Sprintf("/presentations/%v/publish", presID), M{"force": true}); r.Status != 422 {
		t.Fatalf("force without confirmation: %d %s", r.Status, r.Raw)
	}
	job := h.runJob(fmt.Sprintf("/presentations/%v/publish", presID), nil)
	pubRes := job["result"].(map[string]any)
	for name, target := range map[string]string{
		"Naruto - S01E001.mkv": "/media/remote/__all__/" + releaseDir + "/Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv",
		"Naruto - S01E005.mkv": "/media/remote/__all__/" + releaseDir + "/NRT - 005.mkv",
		"Naruto - S01E103.mkv": "/media/remote/__all__/" + releaseDir + "/Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv",
		"Naruto - S01E104.mkv": "/media/remote/__all__/" + releaseDir + "/Naruto.104.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv",
	} {
		got, err := os.Readlink(filepath.Join(pubRoot, "Naruto [anidb-239]", "Season 01", name))
		if err != nil || got != target {
			t.Errorf("published link %s: %q %v", name, got, err)
		}
	}

	// The notifier is called with exactly the changed directories, in the
	// media server's namespace.
	changed := pubRes["changed_dirs"].([]any)
	var want []string
	for _, d := range changed {
		want = append(want, "/silo/anime/"+d.(string))
	}
	sort.Strings(want)
	if len(want) == 0 {
		t.Fatalf("publish reported no changed directory: %v", pubRes)
	}
	h.eventually("the scan requests", func() bool { return len(silo.scans()) >= len(want) })
	notifyJobs := func() []map[string]any {
		return items(h.want(h.do("GET", "/jobs?kind=notify_media_server", nil), 200))
	}
	h.eventually("the notify job", func() bool { j := notifyJobs(); return len(j) == 1 && j[0]["state"] == "succeeded" })
	var got []string
	for _, req := range silo.scans() {
		if req.Method != "POST" || req.Auth != "Bearer "+siloSecret || req.Body["library_id"] != "7" || !strings.HasPrefix(req.ContentType, "application/json") {
			t.Errorf("scan request shape: %+v", req)
		}
		got = append(got, req.Body["path"].(string))
	}
	sort.Strings(got)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("scan requests:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	attempts := h.want(h.do("GET", "/events?kind=media_server.request", nil), 200)
	if attempts.Body["total"] != float64(len(want)) {
		t.Errorf("attempt events: %s", attempts.Raw)
	}

	// Anime detail: per-episode availability with the published link.
	animeList := h.want(h.do("GET", "/anime?q=naruto&incomplete=true", nil), 200)
	if animeList.Body["total"] != float64(1) || items(animeList)[0]["episodes_have"] != float64(4) {
		t.Fatalf("anime list: %s", animeList.Raw)
	}
	anime := h.want(h.do("GET", fmt.Sprintf("/anime/%v", items(animeList)[0]["id"]), nil), 200)
	var ep103 map[string]any
	for _, e := range anime.Body["episodes"].([]any) {
		if m := e.(map[string]any); m["kind"] == "R" && m["number"] == float64(103) {
			ep103 = m
		}
	}
	if ep103 == nil || ep103["available"] != true || len(ep103["published"].([]any)) != 1 ||
		ep103["published"].([]any)[0].(map[string]any)["rel_path"] != "Naruto [anidb-239]/Season 01/Naruto - S01E103.mkv" {
		t.Fatalf("episode 103 of the anime detail: %v", ep103)
	}
	if page := h.want(h.do("GET", fmt.Sprintf("/anime/%v/episodes?available=true&limit=2", items(animeList)[0]["id"]), nil), 200); page.Body["total"] != float64(4) || len(items(page)) != 2 {
		t.Errorf("episodes page: %s", page.Raw)
	}

	// Second publish: nothing to do, nothing sent.
	job = h.runJob(fmt.Sprintf("/presentations/%v/publish", presID), nil)
	second := job["result"].(map[string]any)
	if second["result"].(map[string]any)["Changed"] != float64(0) || len(second["changed_dirs"].([]any)) != 0 || len(second["planned_ops"].(map[string]any)) != 0 {
		t.Fatalf("second publish: %v", second)
	}
	h.rt.FlushNotifications()
	time.Sleep(150 * time.Millisecond)
	if n := len(silo.scans()); n != len(want) {
		t.Fatalf("the second publish sent %d more scan requests", n-len(want))
	}
	if n := len(notifyJobs()); n != 1 {
		t.Fatalf("the second publish queued a notify job (%d in total)", n)
	}

	// Metrics state the zero-read guarantee as numbers.
	metrics := h.want(h.do("GET", "/metrics", nil), 200)
	for _, line := range []string{"kura_media_content_opens_total 0\n", "kura_media_content_bytes_read_total 0\n", "Always 0 by construction",
		`kura_fsmeta_ops_total{root="reference",op="readdir"}`, `kura_jobs{kind="scan_root",state="succeeded"} 2`, `kura_outbound_requests_total{integration="silo",outcome="ok"}`,
		`kura_identifications{status="confirmed",tier="inferred"} 1`, `kura_http_requests_total{method="GET",route="GET /api/v1/dashboard",code="200"} 1`} {
		if !strings.Contains(string(metrics.Raw), line) {
			t.Errorf("metrics lack %q", line)
		}
	}

	// Nothing read content, and no secret reached a log or the event log.
	if v := h.mem.Violations(); len(v) != 0 {
		t.Fatalf("content access: %v", v)
	}
	events := h.want(h.do("GET", "/events?limit=500&order=asc", nil), 200)
	sessionValue := strings.TrimPrefix(strings.SplitN(cookie, ";", 2)[0], sessionCookie+"=")
	for name, text := range map[string]string{"log": h.logs.String(), "event log": string(events.Raw)} {
		for what, secret := range map[string]string{"the Silo key": siloSecret, "the password": adminPass, "the session token": sessionValue} {
			if strings.Contains(text, secret) {
				t.Errorf("the %s contains %s", name, what)
			}
		}
	}
	if !strings.Contains(h.logs.String(), `"route":"POST /api/v1/auth/login"`) || !strings.Contains(h.logs.String(), `"request_id"`) {
		t.Error("the request log lacks the route or the request ID")
	}
}

// TestAutoPublishAndNotifyRetry: with publish.auto on, a scan that changed
// something queues the publish itself; a media server that fails at first
// is retried, every attempt is an event, and each directory is accepted
// once.
func TestAutoPublishAndNotifyRetry(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.seed()
	silo := newFakeSilo(t)
	silo.fail = 4 // the client tries three times per job attempt
	h.setupAndLogin()
	libID, _ := h.addRoots()
	pubRoot := filepath.Join(t.TempDir(), "published")
	h.must(os.Mkdir(pubRoot, 0o755))
	h.want(h.do("PUT", "/settings/media-server", M{"enabled": true, "kind": "silo", "base_url": silo.ts.URL, "api_key": siloSecret}), 200)
	h.want(h.do("POST", "/presentations", M{"name": "anidb", "root_path": pubRoot, "mode": "anidb"}), 201)

	// Off by default: a scan publishes nothing.
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	time.Sleep(100 * time.Millisecond)
	if n := h.want(h.do("GET", "/jobs?kind=publish", nil), 200).Body["total"]; n != float64(0) {
		t.Fatalf("publish.auto is off, yet %v publish jobs exist", n)
	}

	h.want(h.do("PATCH", "/settings", M{"publish.auto": true}), 200)
	h.link(show+"/Season 01/Naruto (2002) - S01E02 - 002 - My Name is Konohamaru! [DVD v4]-JySzE.mkv", release+"/Naruto.002.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv", 1002)
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	h.eventually("the automatic publish", func() bool {
		return h.want(h.do("GET", "/jobs?kind=publish&state=succeeded", nil), 200).Body["total"] == float64(1)
	})
	if _, err := os.Readlink(filepath.Join(pubRoot, "Naruto [anidb-239]", "Season 01", "Naruto - S01E002.mkv")); err != nil {
		t.Fatal(err)
	}
	// An unchanged scan queues no publish.
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	time.Sleep(100 * time.Millisecond)
	if n := h.want(h.do("GET", "/jobs?kind=publish", nil), 200).Body["total"]; n != float64(1) {
		t.Fatalf("an unchanged scan queued a publish (%v in total)", n)
	}

	var notify map[string]any
	h.eventually("the notify job to succeed after its retry", func() bool {
		jobs := items(h.want(h.do("GET", "/jobs?kind=notify_media_server", nil), 200))
		if len(jobs) != 1 {
			return false
		}
		notify = jobs[0]
		return notify["state"] == "succeeded"
	})
	if notify["attempts"] != float64(2) {
		t.Errorf("notify job attempts: %v", notify["attempts"])
	}
	// No path map: the directory is sent as Kura sees it. No library ID:
	// the field is absent.
	scans := silo.scans()
	if len(scans) != 5 {
		t.Fatalf("%d scan requests, want 4 refused and 1 accepted", len(scans))
	}
	for _, s := range scans {
		if s.Body["path"] != filepath.Join(pubRoot, "Naruto [anidb-239]") {
			t.Errorf("scan path: %v", s.Body)
		}
		if _, has := s.Body["library_id"]; has {
			t.Errorf("library_id sent although none is configured: %v", s.Body)
		}
	}
	events := items(h.want(h.do("GET", "/events?kind=media_server.request&order=asc", nil), 200))
	ok := 0
	for _, e := range events {
		if e["payload"].(map[string]any)["ok"] == true {
			ok++
		}
	}
	if len(events) != 5 || ok != 1 {
		t.Errorf("%d attempt events, %d ok; want 5 and 1", len(events), ok)
	}

	// A refused credential is a permanent failure: one request, no retry.
	h.want(h.do("PUT", "/settings/media-server", M{"enabled": true, "kind": "silo", "base_url": silo.ts.URL, "api_key": "sa_wrong"}), 200)
	if test := h.want(h.do("POST", "/settings/media-server/test", nil), 200); test.Body["ok"] != false || test.Body["status"] != float64(401) {
		t.Fatalf("test with a wrong key: %s", test.Raw)
	}
	before := len(silo.scans())
	h.link(show+"/Season 01/Naruto (2002) - S01E06 - 006 - A Dangerous Mission! [DVD v4]-JySzE.mkv", release+"/Naruto.006.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv", 1006)
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	h.eventually("the refused notify job", func() bool {
		return h.want(h.do("GET", "/jobs?kind=notify_media_server&state=failed", nil), 200).Body["total"] == float64(1)
	})
	if n := len(silo.scans()) - before; n != 1 {
		t.Errorf("a refused credential was tried %d times", n)
	}
	failed := items(h.want(h.do("GET", "/jobs?kind=notify_media_server&state=failed", nil), 200))[0]
	if failed["attempts"] != float64(1) || strings.Contains(fmt.Sprint(failed), "sa_wrong") {
		t.Errorf("failed notify job: %v", failed)
	}
	if dash := h.want(h.do("GET", "/dashboard", nil), 200); dash.Body["jobs"].(map[string]any)["failed"] != float64(1) {
		t.Errorf("dashboard failed jobs: %v", dash.Body["jobs"])
	}
}

// TestReviewDecisionsPublish: with publish.auto on, a bulk confirm, a reject
// and an ignore each queue a publish; a dry run does not.
func TestReviewDecisionsPublish(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.seed()
	h.setupAndLogin()
	libID, mountID := h.addRoots()
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	pubRoot := filepath.Join(t.TempDir(), "published")
	h.must(os.Mkdir(pubRoot, 0o755))
	h.want(h.do("POST", "/presentations", M{"name": "anidb", "root_path": pubRoot, "mode": "anidb"}), 201)
	h.want(h.do("PATCH", "/settings", M{"publish.auto": true}), 200)
	published := func(what string, n float64) {
		t.Helper()
		h.eventually("the publish after "+what, func() bool {
			return h.want(h.do("GET", "/jobs?kind=publish&state=succeeded", nil), 200).Body["total"] == n
		})
	}

	body := M{"root_id": mountID, "release_folder": releaseDir, "aid": 239, "offset": 10, "dry_run": true}
	h.want(h.do("POST", "/identifications/bulk", body), 200)
	if n := h.want(h.do("GET", "/jobs?kind=publish", nil), 200).Body["total"]; n != float64(0) {
		t.Fatalf("the dry run queued %v publishes", n)
	}
	body["dry_run"] = false
	// One that fails at its second file publishes the first.
	raw, err := sql.Open("sqlite", h.rt.Store.Path())
	h.must(err)
	defer raw.Close()
	_, err = raw.Exec(`PRAGMA busy_timeout = 10000; CREATE TRIGGER fail_second BEFORE INSERT ON identifications
		WHEN NEW.status = 'confirmed' AND EXISTS (SELECT 1 FROM identifications WHERE status = 'confirmed')
		BEGIN SELECT RAISE(ABORT, 'no more'); END`)
	h.must(err)
	h.want(h.do("POST", "/identifications/bulk", body), 500)
	published("a bulk confirm that failed partway", 1)
	_, err = raw.Exec(`DROP TRIGGER fail_second`)
	h.must(err)
	h.want(h.do("POST", "/identifications/bulk", body), 200)
	published("a bulk confirm", 2)
	link := filepath.Join(pubRoot, "Naruto [anidb-239]", "Season 01", "Naruto - S01E011.mkv")
	if _, err := os.Readlink(link); err != nil {
		t.Fatal(err)
	}
	confirmed := items(h.want(h.do("GET", "/identifications?status=confirmed", nil), 200))
	h.want(h.do("POST", fmt.Sprintf("/identifications/%v/reject", confirmed[0]["id"]), nil), 200)
	published("a reject", 3)
	h.want(h.do("POST", fmt.Sprintf("/identifications/%v/ignore", confirmed[1]["id"]), nil), 200)
	published("an ignore", 4)

	// The confirms are stored, so a publish that cannot be queued does not
	// make the request fail.
	_, err = raw.Exec(`CREATE TRIGGER no_publish BEFORE INSERT ON jobs WHEN NEW.kind = 'publish' BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	h.must(err)
	if res := h.want(h.do("POST", "/identifications/bulk", body), 200); res.Body["confirmed"] == float64(0) {
		t.Fatalf("bulk confirm: %s", res.Raw)
	}
}
