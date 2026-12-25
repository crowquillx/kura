package api

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	openapi "github.com/crowquillx/kura/api"
	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/store"
)

func TestPasswordHash(t *testing.T) {
	p := Argon2Params{MemoryKiB: 64, Time: 1, Threads: 1}
	a, err := HashPassword("one two three", p)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := HashPassword("one two three", p)
	if a == b {
		t.Error("two hashes of one password are equal: no salt")
	}
	if !strings.HasPrefix(a, "$argon2id$v=19$m=64,t=1,p=1$") {
		t.Errorf("not a PHC argon2id string: %s", a)
	}
	if !VerifyPassword("one two three", a) || VerifyPassword("one two thre", a) {
		t.Error("verify is wrong")
	}
	for _, bad := range []string{"", "plain", "$argon2i$v=19$m=64,t=1,p=1$c2FsdA$aGFzaA", "$argon2id$v=19$m=999999999,t=1,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA"} {
		if VerifyPassword("x", bad) {
			t.Errorf("accepted %q", bad)
		}
	}
}

// TestEveryRouteNeedsAuth walks the route table: every route that is not
// public must refuse a request without a credential, and with a bad one.
func TestEveryRouteNeedsAuth(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	bare := &http.Client{Timeout: 10 * time.Second}
	public := 0
	for _, rt := range h.srv.Routes() {
		path := strings.NewReplacer("{id}", "1").Replace(rt.Path)
		if rt.Access == Public {
			public++
			continue
		}
		if r := h.doWith(bare, rt.Method, path, nil); r.Status != 401 || r.errCode() != "unauthenticated" {
			t.Errorf("%s %s without a credential: %d %s", rt.Method, rt.Path, r.Status, r.Raw)
		}
		if r := h.doWith(bare, rt.Method, path, nil, withHeader(apiKeyHeader, "kura_not-a-key")); r.Status != 401 || r.errCode() != "invalid_api_key" {
			t.Errorf("%s %s with a bad API key: %d %s", rt.Method, rt.Path, r.Status, r.Raw)
		}
		if r := h.doWith(bare, rt.Method, path, nil, withHeader("Cookie", sessionCookie+"=forged")); r.Status != 401 {
			t.Errorf("%s %s with a forged cookie: %d %s", rt.Method, rt.Path, r.Status, r.Raw)
		}
	}
	// The public set is small and fixed. A new public route must be added
	// here on purpose.
	if public != 5 {
		t.Errorf("%d public routes, want 5 (health, openapi.yaml, setup/status, setup, auth/login)", public)
	}
	if len(h.srv.Routes()) < 50 {
		t.Errorf("only %d routes in the table", len(h.srv.Routes()))
	}
}

func TestLoginRateLimit(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.want(h.do("POST", "/setup", M{"username": adminUser, "password": adminPass}), 201)
	for i := 0; i < 5; i++ {
		h.want(h.do("POST", "/auth/login", M{"username": adminUser, "password": "wrong password"}), 401)
	}
	// The sixth attempt is refused even with the right password.
	r := h.do("POST", "/auth/login", M{"username": adminUser, "password": adminPass})
	if r.Status != 429 || r.errCode() != "rate_limited" || r.Header.Get("Retry-After") == "" {
		t.Fatalf("after five failures: %d %s %v", r.Status, r.Raw, r.Header)
	}
	// Another username from the same address still works until the address
	// limit is reached.
	if r := h.do("POST", "/auth/login", M{"username": "nobody", "password": "wrong password"}); r.Status != 401 {
		t.Fatalf("other username: %d %s", r.Status, r.Raw)
	}
	for i := 0; i < 20; i++ {
		h.do("POST", "/auth/login", M{"username": fmt.Sprintf("user%d", i), "password": "wrong password"})
	}
	if r := h.do("POST", "/auth/login", M{"username": "fresh", "password": "wrong password"}); r.Status != 429 {
		t.Fatalf("address limit: %d %s", r.Status, r.Raw)
	}
	h.clock.Advance(11 * time.Minute)
	h.want(h.do("POST", "/auth/login", M{"username": adminUser, "password": adminPass}), 200)
}

func TestSessionExpiryAndLogout(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.setupAndLogin()
	h.want(h.do("GET", "/auth/me", nil), 200)

	// Idle expiry: 90 days without a request (ADR 0025).
	h.clock.Advance(89 * 24 * time.Hour)
	h.want(h.do("GET", "/auth/me", nil), 200) // a request renews the idle timer
	h.clock.Advance(89 * 24 * time.Hour)
	h.want(h.do("GET", "/auth/me", nil), 200)
	h.clock.Advance(91 * 24 * time.Hour)
	h.want(h.do("GET", "/auth/me", nil), 401)

	// Absolute expiry: 365 days after login, however active.
	h.want(h.do("POST", "/auth/login", M{"username": adminUser, "password": adminPass}), 200)
	for month := 0; month < 12; month++ {
		h.clock.Advance(30 * 24 * time.Hour)
		h.want(h.do("GET", "/auth/me", nil), 200)
	}
	h.clock.Advance(6 * 24 * time.Hour)
	h.want(h.do("GET", "/auth/me", nil), 401)
	var n int
	h.must(h.rt.Store.ReadDB().QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n))
	if n != 0 {
		t.Errorf("%d expired sessions are still stored", n)
	}

	// Logout ends the session on the server, not only in the browser.
	login := h.want(h.do("POST", "/auth/login", M{"username": adminUser, "password": adminPass}), 200)
	stolen := strings.SplitN(login.Header.Get("Set-Cookie"), ";", 2)[0]
	h.want(h.do("POST", "/auth/logout", nil), 204)
	h.want(h.do("GET", "/auth/me", nil), 401)
	if r := h.doWith(&http.Client{}, "GET", "/auth/me", nil, withHeader("Cookie", stolen)); r.Status != 401 {
		t.Fatalf("a logged-out session still works: %d", r.Status)
	}
	var stored string
	h.must(h.rt.Store.ReadDB().QueryRow(`SELECT password_hash FROM users`).Scan(&stored))
	if !strings.HasPrefix(stored, "$argon2id$") || strings.Contains(stored, adminPass) {
		t.Errorf("stored password: %s", stored)
	}
}

func TestAPIKeys(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.setupAndLogin()
	created := h.want(h.do("POST", "/auth/api-keys", M{"name": "script"}), 201)
	key := created.Body["key"].(string)
	if !strings.HasPrefix(key, store.APIKeyPrefix) || len(key) < 40 {
		t.Fatalf("key: %q", key)
	}
	list := h.want(h.do("GET", "/auth/api-keys", nil), 200)
	if list.Body["total"] != float64(1) || strings.Contains(string(list.Raw), key) {
		t.Fatalf("the list shows the key or is wrong: %s", list.Raw)
	}
	var stored string
	h.must(h.rt.Store.ReadDB().QueryRow(`SELECT key_hash FROM api_keys`).Scan(&stored))
	if stored == key || len(stored) != 64 {
		t.Fatalf("the key is not stored as a hash: %q", stored)
	}

	// A key works without a cookie and without Origin: it is exempt from CSRF.
	bare := &http.Client{Timeout: 10 * time.Second}
	me := h.want(h.doWith(bare, "GET", "/auth/me", nil, withHeader(apiKeyHeader, key)), 200)
	if me.Body["auth"] != "api_key" {
		t.Fatalf("me: %s", me.Raw)
	}
	h.want(h.doWith(bare, "PATCH", "/settings", M{"publish.auto": true}, withHeader(apiKeyHeader, key), noOrigin()), 200)
	if !h.rt.SettingBool(h.ctx, app.SettingPublishAuto) {
		t.Error("the setting was not stored")
	}

	h.want(h.do("DELETE", fmt.Sprintf("/auth/api-keys/%v", created.Body["id"]), nil), 204)
	if r := h.doWith(bare, "GET", "/auth/me", nil, withHeader(apiKeyHeader, key)); r.Status != 401 {
		t.Fatalf("a revoked key still works: %d", r.Status)
	}
	h.want(h.do("DELETE", fmt.Sprintf("/auth/api-keys/%v", created.Body["id"]), nil), 404)
}

func TestSecureCookieBehindTrustedProxy(t *testing.T) {
	for _, trusted := range []bool{false, true} {
		h := newHarness(t, harnessOptions{trusted: trusted})
		h.want(h.do("POST", "/setup", M{"username": adminUser, "password": adminPass}), 201)
		// The cookie jar would refuse a Secure cookie over HTTP; use a bare client.
		r := h.want(h.doWith(&http.Client{}, "POST", "/auth/login", M{"username": adminUser, "password": adminPass},
			withHeader("X-Forwarded-Proto", "https"), withHeader("X-Forwarded-For", "203.0.113.9")), 200)
		if got := strings.Contains(r.Header.Get("Set-Cookie"), "Secure"); got != trusted {
			t.Errorf("trusted proxy %v: Secure=%v (%s)", trusted, got, r.Header.Get("Set-Cookie"))
		}
		// The forwarded address is logged only when the proxy is trusted.
		if got := strings.Contains(h.logs.String(), `"remote":"203.0.113.9"`); got != trusted {
			t.Errorf("trusted proxy %v: forwarded address used=%v", trusted, got)
		}
		h.close()
	}
}

func TestRequestHandling(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.setupAndLogin()

	health := h.want(h.doWith(&http.Client{}, "GET", "/health", nil), 200)
	if health.Body["status"] != "ok" || health.Body["db"] != "ok" || health.Body["datasets"].(map[string]any)["loaded"] != true {
		t.Fatalf("health: %s", health.Raw)
	}
	if health.Body["version"] != "test" || health.Body["commit"] != "abc1234" || health.Body["build_date"] != "2026-12-01T00:00:00Z" {
		t.Errorf("health build fields: %s", health.Raw)
	}
	for name, want := range map[string]string{"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff", "Referrer-Policy": "same-origin", "X-Frame-Options": "DENY"} {
		if got := health.Header.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	csp := health.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "script-src 'self'") || strings.Contains(strings.SplitN(csp, "style-src", 2)[0], "unsafe-inline") {
		t.Errorf("CSP: %s", csp)
	}
	if health.Header.Get("X-Request-Id") == "" {
		t.Error("no request ID header")
	}

	// Strict decoding and limits.
	big := `{"name":"` + strings.Repeat("x", MaxBodyBytes) + `"}`
	if r := h.do("POST", "/auth/api-keys", big); r.Status != 413 || r.errCode() != "body_too_large" {
		t.Errorf("oversized body: %d %.200s", r.Status, r.Raw)
	}
	for body, want := range map[string]int{`{"name":"a","extra":1}`: 400, `{"name":"a"} {"name":"b"}`: 400, `not json`: 400, ``: 400, `{"name":""}`: 422} {
		if r := h.do("POST", "/auth/api-keys", body, withHeader("Content-Type", "application/json")); r.Status != want {
			t.Errorf("body %q: %d, want %d: %s", body, r.Status, want, r.Raw)
		}
	}
	if r := h.do("POST", "/auth/api-keys", `{"name":"a"}`, withHeader("Content-Type", "text/plain")); r.Status != 415 {
		t.Errorf("text/plain body: %d", r.Status)
	}
	if r := h.do("GET", "/assets?limit=0", nil); r.Status != 422 {
		t.Errorf("limit=0: %d", r.Status)
	}
	if r := h.do("GET", "/assets?sort=password_hash", nil); r.Status != 422 {
		t.Errorf("sort by an unlisted column: %d", r.Status)
	}
	if r := h.do("GET", "/jobs/abc", nil); r.Status != 400 {
		t.Errorf("non-numeric id: %d", r.Status)
	}
	if r := h.do("GET", "/nope", nil); r.Status != 404 || r.errCode() != "not_found" {
		t.Errorf("unknown API route: %d %s", r.Status, r.Raw)
	}
	page := h.want(h.do("GET", "/events?limit=2&order=asc", nil), 200)
	if page.Body["limit"] != float64(2) || page.Body["total"].(float64) < 1 {
		t.Errorf("events page: %s", page.Raw)
	}

	// Settings: typed, validated, all-or-nothing.
	if r := h.do("PATCH", "/settings", M{"scan.interval_minutes": 5, "no.such.key": 1}); r.Status != 422 {
		t.Fatalf("unknown setting: %d %s", r.Status, r.Raw)
	}
	if h.rt.SettingInt(h.ctx, app.SettingScanInterval) != 15 {
		t.Error("a refused PATCH stored a value")
	}
	for _, bad := range []M{{"scan.interval_minutes": -1}, {"scan.interval_minutes": 1.5}, {"publish.auto": "yes"}, {"identify.auto_threshold": 2}, {"import.path_map": []M{{"From": "relative", "To": "/x"}}}} {
		if r := h.do("PATCH", "/settings", bad); r.Status != 422 {
			t.Errorf("setting %v: %d %s", bad, r.Status, r.Raw)
		}
	}
	set := h.want(h.do("PATCH", "/settings", M{"scan.interval_minutes": 0, "metrics.public": true}), 200)
	if set.Body["settings"].(map[string]any)["scan.interval_minutes"].(map[string]any)["value"] != float64(0) {
		t.Fatalf("settings: %s", set.Raw)
	}
	// metrics.public opens the metrics endpoint and nothing else.
	h.want(h.doWith(&http.Client{}, "GET", "/metrics", nil), 200)
	h.want(h.doWith(&http.Client{}, "GET", "/settings", nil), 401)

	// Every path outside the API gets the web interface's entry page: the
	// built one when web/dist holds a build, a placeholder that says "not
	// built" when it does not. Which of the two depends on the tree the test
	// runs in, so both are accepted.
	for _, path := range []string{"/", "/library/anything"} {
		res, err := http.Get(h.ts.URL + path)
		h.must(err)
		body := make([]byte, 4096)
		n, _ := res.Body.Read(body)
		res.Body.Close()
		page := string(body[:n])
		if res.StatusCode != 200 || !(strings.Contains(page, "not built") || strings.Contains(page, `<div id="root">`)) || !strings.Contains(res.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Errorf("GET %s: %d %s", path, res.StatusCode, body[:n])
		}
	}
	doc := h.want(h.doWith(&http.Client{}, "GET", "/openapi.yaml", nil), 200)
	if string(doc.Raw) != string(openapi.Document) {
		t.Error("the served OpenAPI document differs from api/openapi.yaml")
	}

	// Mapping.
	to := h.want(h.do("GET", "/mapping/lookup?aid=239&kind=R&number=103&provider=tvdb&ordering=aired", nil), 200)
	targets := to.Body["targets"].([]any)
	if len(targets) != 1 {
		t.Fatalf("lookup to provider: %s", to.Raw)
	}
	ep := targets[0].(map[string]any)["episodes"].([]any)[0].(map[string]any)
	if ep["season"] != float64(3) || ep["number"] != float64(20) || len(targets[0].(map[string]any)["sources"].([]any)) == 0 || targets[0].(map[string]any)["confidence"] == "" {
		t.Fatalf("aid 239 episode 103 on TVDB: %s", to.Raw)
	}
	from := h.want(h.do("GET", "/mapping/lookup?provider=tvdb&external_id=78857&season=3&number=20", nil), 200)
	matches := from.Body["matches"].([]any)
	if len(matches) == 0 || matches[0].(map[string]any)["refs"].([]any)[0].(map[string]any)["number"] != float64(103) {
		t.Fatalf("lookup from provider: %s", from.Raw)
	}
	for query, field := range map[string]string{"": "aid", "?provider=tvdb&season=1&number=1": "external_id", "?external_id=78857&season=1&number=1": "provider"} {
		r := h.want(h.do("GET", "/mapping/lookup"+query, nil), 422)
		if fields, _ := r.Body["error"].(map[string]any)["details"].(map[string]any)["fields"].(map[string]any); fields[field] == nil {
			t.Errorf("lookup%s does not name %s: %s", query, field, r.Raw)
		}
	}
	h.want(h.do("GET", "/mapping/conflicts?aid=239", nil), 200)

	// An override changes the answer at once (the index is swapped) and
	// removing it restores the old one.
	version := to.Body["dataset_version"]
	ov := h.want(h.do("POST", "/mapping/overrides", M{"action": "replace", "aid": 239, "kind": "R", "src_start": 103, "src_end": 103, "provider": "tvdb", "reason": "test",
		"segments": []M{{"src_start": 103, "src_end": 103, "obj_kind": "series", "external_id": "78857", "ordering": "aired", "season": 9, "has_season": true, "tgt_start": 1, "tgt_end": 1}}}), 201)
	after := h.want(h.do("GET", "/mapping/lookup?aid=239&kind=R&number=103&provider=tvdb&ordering=aired", nil), 200)
	ep = after.Body["targets"].([]any)[0].(map[string]any)["episodes"].([]any)[0].(map[string]any)
	if ep["season"] != float64(9) || ep["number"] != float64(1) || after.Body["dataset_version"] == version {
		t.Fatalf("after the override: %s", after.Raw)
	}
	if r := h.do("POST", "/mapping/overrides", M{"action": "replace", "aid": 239, "provider": "tvdb", "segments": []M{{"src_start": 0}}}); r.Status != 422 {
		t.Errorf("bad override: %d %s", r.Status, r.Raw)
	}
	if list := h.want(h.do("GET", "/mapping/overrides?aid=239", nil), 200); list.Body["total"] != float64(1) {
		t.Errorf("overrides: %s", list.Raw)
	}
	h.want(h.do("DELETE", fmt.Sprintf("/mapping/overrides/%v", ov.Body["id"]), nil), 204)
	restored := h.want(h.do("GET", "/mapping/lookup?aid=239&kind=R&number=103&provider=tvdb&ordering=aired", nil), 200)
	if restored.Body["targets"].([]any)[0].(map[string]any)["episodes"].([]any)[0].(map[string]any)["season"] != float64(3) {
		t.Fatalf("after deleting the override: %s", restored.Raw)
	}
	// Both changes queued a re-identification.
	h.eventually("the identify_rerun job", func() bool {
		return h.want(h.do("GET", "/jobs?kind=identify_rerun&state=succeeded", nil), 200).Body["total"].(float64) >= 1
	})

	// Jobs: cancel a queued job, retry it.
	if _, _, err := h.rt.Store.EnqueueWith(h.ctx, "unhandled_kind", "manual:1", struct{}{}, store.EnqueueOptions{}); err != nil {
		t.Fatal(err)
	}
	queued := items(h.want(h.do("GET", "/jobs?kind=unhandled_kind&state=queued", nil), 200))
	if len(queued) != 1 {
		t.Fatalf("queued jobs: %v", queued)
	}
	id := queued[0]["id"]
	if r := h.do("POST", fmt.Sprintf("/jobs/%v/retry", id), nil); r.Status != 409 {
		t.Errorf("retry of a queued job: %d", r.Status)
	}
	if r := h.want(h.do("POST", fmt.Sprintf("/jobs/%v/cancel", id), nil), 200); r.Body["state"] != "cancelled" {
		t.Errorf("cancel: %s", r.Raw)
	}
	if r := h.do("POST", fmt.Sprintf("/jobs/%v/cancel", id), nil); r.Status != 409 {
		t.Errorf("second cancel: %d", r.Status)
	}
	if r := h.want(h.do("POST", fmt.Sprintf("/jobs/%v/retry", id), nil), 200); r.Body["state"] != "queued" || r.Body["attempts"] != float64(0) {
		t.Errorf("retry: %s", r.Raw)
	}
}

// TestBulkRejectIgnore covers the rest of the review actions.
func TestBulkRejectIgnore(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.seed()
	h.setupAndLogin()
	libID, mountID := h.addRoots()
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)

	body := M{"root_id": mountID, "release_folder": releaseDir, "aid": 239, "offset": 10, "dry_run": true}
	preview := h.want(h.do("POST", "/identifications/bulk", body), 200)
	if preview.Body["would_confirm"] != float64(3) || preview.Body["confirmed"] != float64(0) || preview.Body["dry_run"] != true {
		t.Fatalf("preview: %s", preview.Raw)
	}
	if h.want(h.do("GET", "/identifications?status=confirmed", nil), 200).Body["total"] != float64(0) {
		t.Fatal("the dry run confirmed something")
	}
	if rules, _ := h.rt.Store.Q().ListMatchRules(h.ctx); len(rules) != 0 {
		t.Fatal("the dry run stored a rule")
	}
	// An offset that leaves the anime's range is reported, not applied.
	far := h.want(h.do("POST", "/identifications/bulk", M{"root_id": mountID, "release_folder": releaseDir, "aid": 239, "offset": 200, "dry_run": true}), 200)
	if far.Body["skipped"].(float64) == 0 {
		t.Fatalf("offset beyond the last episode: %s", far.Raw)
	}
	h.want(h.do("POST", "/identifications/bulk", M{"root_id": mountID, "release_folder": "no such folder", "aid": 239}), 404)
	h.want(h.do("POST", "/identifications/bulk", M{"root_id": mountID, "release_folder": "a/b", "aid": 0}), 422)

	body["dry_run"], body["remember"] = false, true
	applied := h.want(h.do("POST", "/identifications/bulk", body), 200)
	if applied.Body["confirmed"] != float64(3) || applied.Body["remembered"] != true {
		t.Fatalf("bulk: %s", applied.Raw)
	}
	confirmed := items(h.want(h.do("GET", "/identifications?status=confirmed", nil), 200))
	var numbers []string
	for _, c := range confirmed {
		d := h.want(h.do("GET", fmt.Sprintf("/identifications/%v", c["id"]), nil), 200)
		for _, e := range d.Body["episodes"].([]any) {
			numbers = append(numbers, fmt.Sprint(e.(map[string]any)["number"]))
		}
	}
	sort.Strings(numbers)
	if strings.Join(numbers, ",") != "11,113,114" {
		t.Fatalf("bulk confirmed episodes %v, want 11, 113 and 114", numbers)
	}
	rules, _ := h.rt.Store.Q().ListMatchRules(h.ctx)
	if len(rules) != 2 {
		t.Fatalf("rules: %+v", rules)
	}

	// Reject and ignore are manual decisions that leave no episode link.
	first, second := confirmed[0]["id"], confirmed[1]["id"]
	rej := h.want(h.do("POST", fmt.Sprintf("/identifications/%v/reject", first), M{"note": "wrong show"}), 200)
	if rej.Body["status"] != "rejected" || rej.Body["manual"] != true || len(rej.Body["episodes"].([]any)) != 0 {
		t.Fatalf("reject: %s", rej.Raw)
	}
	ign := h.want(h.do("POST", fmt.Sprintf("/identifications/%v/ignore", second), nil), 200)
	if ign.Body["status"] != "ignored" {
		t.Fatalf("ignore: %s", ign.Raw)
	}
	h.want(h.do("POST", fmt.Sprintf("/identifications/%v/reject", first), nil), 409) // superseded
	// A scan does not undo them.
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	if h.want(h.do("GET", "/identifications?status=rejected", nil), 200).Body["total"] != float64(1) ||
		h.want(h.do("GET", "/identifications?status=ignored", nil), 200).Body["total"] != float64(1) {
		t.Error("a scan replaced a manual decision")
	}

	// Storage roots: update, health, delete rules.
	if r := h.do("PATCH", fmt.Sprintf("/storage/roots/%v", mountID), M{"kind": "library"}); r.Status != 422 {
		t.Errorf("kind change: %d", r.Status)
	}
	up := h.want(h.do("PATCH", fmt.Sprintf("/storage/roots/%v", mountID), M{"media_path": "/media/other"}), 200)
	if up.Body["media_path"] != "/media/other" || up.Body["path"] != mountRoot {
		t.Errorf("patch: %s", up.Raw)
	}
	health := h.want(h.do("GET", fmt.Sprintf("/storage/roots/%v/health", mountID), nil), 200)
	if health.Body["healthy"] != true || health.Body["assets_by_state"].(map[string]any)["available"] != float64(3) {
		t.Errorf("health: %s", health.Raw)
	}
	if r := h.do("DELETE", fmt.Sprintf("/storage/roots/%v", mountID), nil); r.Status != 409 || r.errCode() != "root_in_use" {
		t.Errorf("delete of a root with assets: %d %s", r.Status, r.Raw)
	}
	h.must(h.mem.AddDir("/spare"))
	spare := h.want(h.do("POST", "/storage/roots", M{"name": "spare", "kind": "library", "path": "/spare"}), 201)
	h.want(h.do("DELETE", fmt.Sprintf("/storage/roots/%v", spare.Body["id"]), nil), 204)

	// A mount that goes away is reported, and nothing is marked missing.
	h.mem.SetDown(mountRoot, fsmeta.DownVanish)
	down := h.want(h.do("GET", fmt.Sprintf("/storage/roots/%v/health", mountID), nil), 200)
	if down.Body["healthy"] != false {
		t.Errorf("health of a mount that is down: %s", down.Raw)
	}
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	if n := h.want(h.do("GET", "/assets?state=missing", nil), 200).Body["total"]; n != float64(0) {
		t.Errorf("%v assets were marked missing while the mount was down", n)
	}
	if v := h.mem.Violations(); len(v) != 0 {
		t.Fatalf("content access: %v", v)
	}
}

// TestEventStream checks delivery, the heartbeat and resumption.
func TestEventStream(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.setupAndLogin()
	key := h.want(h.do("POST", "/auth/api-keys", M{"name": "stream"}), 201).Body["key"].(string)

	type message struct{ id, event, data string }
	generic := make(chan message, 256)
	open := func(lastID string) (<-chan message, <-chan string, func()) {
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, "GET", h.ts.URL+Prefix+"/events/stream", nil)
		req.Header.Set(apiKeyHeader, key)
		if lastID != "" {
			req.Header.Set("Last-Event-ID", lastID)
		}
		res, err := (&http.Client{}).Do(req)
		h.must(err)
		if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
			t.Fatalf("stream: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
		}
		msgs, comments := make(chan message, 64), make(chan string, 64)
		go func() {
			defer res.Body.Close()
			defer close(msgs)
			sc := bufio.NewScanner(res.Body)
			var m message
			for sc.Scan() {
				line := sc.Text()
				switch {
				case line == "":
					// The stream sends every event under its kind and
					// again as a plain "message". This client listens by
					// kind; the plain copies are collected apart.
					switch {
					case m.event == "message":
						select {
						case generic <- m:
						default:
						}
					case m.id != "":
						msgs <- m
					}
					m = message{}
				case strings.HasPrefix(line, ":"):
					select {
					case comments <- line:
					default:
					}
				case strings.HasPrefix(line, "id: "):
					m.id = line[4:]
				case strings.HasPrefix(line, "event: "):
					m.event = line[7:]
				case strings.HasPrefix(line, "data: "):
					m.data = line[6:]
				}
			}
		}()
		return msgs, comments, cancel
	}
	next := func(msgs <-chan message) message {
		t.Helper()
		select {
		case m, ok := <-msgs:
			if !ok {
				t.Fatal("the stream closed")
			}
			return m
		case <-time.After(10 * time.Second):
			t.Fatal("no event arrived")
		}
		return message{}
	}

	msgs, comments, cancel := open("")
	select {
	case <-comments:
	case <-time.After(5 * time.Second):
		t.Fatal("no comment line arrived")
	}
	h.want(h.do("PATCH", "/settings", M{"scan.interval_minutes": 30}), 200)
	first := next(msgs)
	if first.event != "settings.changed" || !strings.Contains(first.data, `"scan.interval_minutes"`) || !strings.Contains(first.data, `"id":`+first.id) {
		t.Fatalf("first event: %+v", first)
	}
	// The same event also arrives as a plain message that names its kind in
	// the data: a client needs no list of kinds.
	select {
	case g := <-generic:
		if g.id != first.id || g.data != first.data || !strings.Contains(g.data, `"kind":"settings.changed"`) {
			t.Fatalf("the plain copy of the first event: %+v", g)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no plain message arrived")
	}
	// The heartbeat keeps coming while nothing happens (50 ms in tests).
	deadline := time.After(5 * time.Second)
	for beats := 0; beats < 2; {
		select {
		case c := <-comments:
			if strings.Contains(c, "heartbeat") {
				beats++
			}
		case <-deadline:
			t.Fatal("no heartbeat")
		}
	}
	cancel()

	// Two events happen while the client is away.
	h.want(h.do("PATCH", "/settings", M{"scan.interval_minutes": 31}), 200)
	h.want(h.do("PATCH", "/settings", M{"publish.auto": true}), 200)
	msgs, _, cancel = open(first.id)
	defer cancel()
	second, third := next(msgs), next(msgs)
	var a, b, c int
	fmt.Sscan(first.id, &a)
	fmt.Sscan(second.id, &b)
	fmt.Sscan(third.id, &c)
	if b != a+1 || c != a+2 || !strings.Contains(third.data, "publish.auto") {
		t.Fatalf("resume after %s gave %s and %s: %+v", first.id, second.id, third.id, third)
	}
	// And the resumed stream is live.
	h.want(h.do("PATCH", "/settings", M{"publish.auto": false}), 200)
	if live := next(msgs); live.event != "settings.changed" {
		t.Fatalf("live event after resume: %+v", live)
	}
	if r := h.doWith(&http.Client{}, "GET", "/events/stream", nil, withHeader(apiKeyHeader, key), withHeader("Last-Event-ID", "x")); r.Status != 400 {
		t.Errorf("bad Last-Event-ID: %d", r.Status)
	}
}

// TestSlowStreamIsDropped opens a stream and never reads it. Once the
// socket buffers are full a write cannot finish, and the server must end
// the stream instead of waiting for the client.
func TestSlowStreamIsDropped(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.setupAndLogin()
	key := h.want(h.do("POST", "/auth/api-keys", M{"name": "stream"}), 201).Body["key"].(string)
	conn, err := net.Dial("tcp", h.ts.Listener.Addr().String())
	h.must(err)
	defer conn.Close()
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetReadBuffer(4096)
	}
	_, err = fmt.Fprintf(conn, "GET %s/events/stream HTTP/1.1\r\nHost: %s\r\n%s: %s\r\n\r\n", Prefix, h.ts.Listener.Addr(), apiKeyHeader, key)
	h.must(err)
	h.eventually("the stream to open", func() bool { return h.srv.streams.Load() == 1 })

	// About 16 MB of events: more than the socket buffers hold.
	filler := strings.Repeat("x", 8000)
	for i := 0; i < 2000; i++ {
		h.must(h.rt.Store.Emit(h.ctx, h.rt.Store.Q(), "test.filler", M{"n": i, "filler": filler}))
	}
	h.srv.hub.poke()
	h.eventually("the unread stream to be dropped", func() bool { return h.srv.streams.Load() == 0 })

	// A client that reads is not affected and gets everything.
	res := h.doWith(&http.Client{Timeout: 20 * time.Second}, "GET", "/events?kind=test.filler&limit=1", nil, withHeader(apiKeyHeader, key))
	if h.want(res, 200).Body["total"] != float64(2000) {
		t.Fatalf("events: %.200s", res.Raw)
	}
}

var pathLine = regexp.MustCompile(`^  (/[^:]*):\s*$`)
var methodLine = regexp.MustCompile(`^    (get|put|post|delete|patch|head|options):\s*$`)
var componentSection = regexp.MustCompile(`^  (\w+):$`)
var componentName = regexp.MustCompile(`^    (\w+):`)

// TestOpenAPIMatchesRoutes keeps api/openapi.yaml honest: every registered
// route is in the document and every operation in the document is
// registered. The document is hand-written in a fixed indentation, which
// this test reads directly; it compares methods and paths, not schemas.
func TestOpenAPIMatchesRoutes(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	documented := map[string]bool{}
	inPaths, current := false, ""
	for _, line := range strings.Split(string(openapi.Document), "\n") {
		switch {
		case line == "paths:":
			inPaths = true
		case inPaths && line != "" && !strings.HasPrefix(line, " "):
			inPaths = false
		case inPaths && pathLine.MatchString(line):
			current = pathLine.FindStringSubmatch(line)[1]
		case inPaths && methodLine.MatchString(line):
			documented[strings.ToUpper(methodLine.FindStringSubmatch(line)[1])+" "+current] = true
		}
	}
	registered := map[string]bool{}
	for _, rt := range h.srv.Routes() {
		registered[rt.Method+" "+rt.Path] = true
	}
	for r := range registered {
		if !documented[r] {
			t.Errorf("route %s is registered but not in api/openapi.yaml", r)
		}
	}
	for d := range documented {
		if !registered[d] {
			t.Errorf("operation %s is in api/openapi.yaml but not registered", d)
		}
	}
	if len(documented) != len(h.srv.Routes()) || len(documented) < 50 {
		t.Errorf("%d documented operations, %d routes", len(documented), len(h.srv.Routes()))
	}
	if !strings.HasPrefix(string(openapi.Document), "openapi: 3.1.") {
		t.Error("the document does not declare OpenAPI 3.1")
	}
	// Every $ref must resolve to a component that exists. The components are
	// collected in one pass: a search of the whole document per reference
	// took most of a minute under the race detector.
	defined, section := map[string]bool{}, ""
	for _, line := range strings.Split(string(openapi.Document), "\n") {
		switch {
		case componentSection.MatchString(line):
			section = componentSection.FindStringSubmatch(line)[1]
		case line != "" && !strings.HasPrefix(line, "    "):
			section = ""
		case section != "" && componentName.MatchString(line):
			defined[section+"/"+componentName.FindStringSubmatch(line)[1]] = true
		}
	}
	refs := regexp.MustCompile(`#/components/(\w+/\w+)`).FindAllStringSubmatch(string(openapi.Document), -1)
	if len(refs) == 0 || len(defined) == 0 {
		t.Fatalf("%d references, %d components: the document was not read as expected", len(refs), len(defined))
	}
	for _, ref := range refs {
		if !defined[ref[1]] {
			t.Errorf("unresolved reference %s", ref[0])
		}
	}
}

// TestRestartRecovery kills a publish between a journal begin and its
// commit, restarts the application on the same data directory and checks
// that start-up recovery settles the journal and that the next publish
// converges.
func TestRestartRecovery(t *testing.T) {
	dir := t.TempDir()
	h := newHarness(t, harnessOptions{dir: dir})
	h.seed()
	h.setupAndLogin()
	libID, _ := h.addRoots()
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	pubRoot := filepath.Join(t.TempDir(), "published")
	h.must(os.Mkdir(pubRoot, 0o755))
	presID := h.want(h.do("POST", "/presentations", M{"name": "anidb", "root_path": pubRoot, "mode": "anidb"}), 201).Body["id"].(float64)
	pres, err := h.rt.Store.Q().GetPresentation(h.ctx, int64(presID))
	h.must(err)

	// Crash after the first symlink exists on disk and before its commit.
	// Commits are written in batches, so the crash leaves the whole batch
	// pending: links on disk whose commit was waiting, and links begun ahead
	// that were never made.
	linked := false
	_, err = h.rt.Publish(h.ctx, pres, app.PublishOptions{StepHook: func(s publish.Step) error {
		if s.Kind == publish.StepSymlink {
			linked = true
		}
		if linked && s.Kind == publish.StepJournalCommit {
			return fmt.Errorf("simulated crash")
		}
		return nil
	}})
	if err == nil || !linked {
		t.Fatalf("the injected crash did not happen: %v", err)
	}
	pending, err := h.rt.Store.Journal(h.ctx, pres.ID).Pending()
	h.must(err)
	owned, _ := h.rt.Store.Owned(h.ctx, pres.ID)
	onDisk := map[string]bool{} // pending link -> its link was made
	for _, op := range pending {
		if op.Kind != publish.OpCreateLink {
			continue
		}
		_, err := os.Readlink(filepath.Join(pubRoot, op.RelPath))
		onDisk[op.RelPath] = err == nil
		if _, ok := owned.Links[op.RelPath]; ok {
			t.Fatalf("the manifest already holds the uncommitted link %q", op.RelPath)
		}
	}
	made := 0
	for _, ok := range onDisk {
		if ok {
			made++
		}
	}
	if made == 0 {
		t.Fatalf("no pending link is on disk: %+v", pending)
	}
	// The process "dies" here: pending entries, some of their links on disk.
	h.close()

	h2 := newHarness(t, harnessOptions{dir: dir, mem: h.mem, clock: h.clock})
	// Start-up ran RecoverAll before any job.
	pending, err = h2.rt.Store.Journal(h2.ctx, pres.ID).Pending()
	h2.must(err)
	if len(pending) != 0 {
		t.Fatalf("%d journal entries are still pending after the restart", len(pending))
	}
	owned, err = h2.rt.Store.Owned(h2.ctx, pres.ID)
	h2.must(err)
	for rel, made := range onDisk {
		if _, ok := owned.Links[rel]; ok != made {
			t.Fatalf("link %q: on disk %v, recorded by recovery %v", rel, made, ok)
		}
	}
	jar, _ := cookiejar.New(nil)
	h2.client.Jar = jar
	h2.want(h2.do("POST", "/auth/login", M{"username": adminUser, "password": adminPass}), 200)
	job := h2.runJob(fmt.Sprintf("/presentations/%v/publish", presID), nil)
	if failed := job["result"].(map[string]any)["result"].(map[string]any)["Failed"]; failed != float64(0) {
		t.Fatalf("publish after recovery: %v", job["result"])
	}
	plan := h2.want(h2.do("POST", fmt.Sprintf("/presentations/%v/plan", presID), nil), 200)
	if plan.Body["ops_total"] != float64(0) || plan.Body["drifted_total"] != float64(0) || plan.Body["foreign_total"] != float64(0) {
		t.Fatalf("the tree did not converge: %s", plan.Raw)
	}
	for _, name := range []string{"Naruto - S01E001.mkv", "Naruto - S01E104.mkv"} {
		if _, err := os.Readlink(filepath.Join(pubRoot, "Naruto [anidb-239]", "Season 01", name)); err != nil {
			t.Error(err)
		}
	}
	var leftovers []string
	_ = filepath.Walk(pubRoot, func(p string, _ os.FileInfo, _ error) error {
		if strings.Contains(filepath.Base(p), publish.TempPrefix) {
			leftovers = append(leftovers, p)
		}
		return nil
	})
	if len(leftovers) != 0 {
		t.Errorf("temporary entries left behind: %v", leftovers)
	}
}
