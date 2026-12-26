package api

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/store/db"
)

// TestSourceFindings: a file with a right and a wrong library link is
// identified, and the wrong link is listed as a finding until it is gone.
func TestSourceFindings(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.seed()
	wrongLink := show + "/Season 01/Naruto (2002) - S01E04 - 004 - Pass or Fail Survival Test [DVD v4]-JySzE.mkv"
	h.link(wrongLink, release+"/Naruto.104.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv", 1104)
	h.setupAndLogin()
	libID, mountID := h.addRoots()
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)

	list := h.want(h.do("GET", "/source-findings", nil), 200)
	if list.Body["total"] != float64(1) || list.Body["open"] != float64(1) {
		t.Fatalf("findings: %s", list.Raw)
	}
	f := items(list)[0]
	if f["kind"] != "wrong_link" || f["link_path"] != wrongLink || f["claims_label"] != "aid 239 ep 4" || f["is_label"] != "aid 239 ep 104" ||
		f["resolved"] != false || f["resolved_at"] != nil || f["link_present"] != true || f["storage_root"] != "reference" || f["detected_at"] == "" {
		t.Fatalf("finding: %v", f)
	}
	if claims := f["claims"].([]any); len(claims) != 1 || claims[0].(map[string]any)["number"] != float64(4) || claims[0].(map[string]any)["aid"] != float64(239) {
		t.Errorf("claims: %v", f["claims"])
	}
	for query, want := range map[string]float64{
		"?kind=wrong_link": 1, "?resolved=false": 1, "?resolved=true": 0,
		fmt.Sprintf("?root_id=%v", libID): 1, fmt.Sprintf("?root_id=%v", mountID): 0,
		fmt.Sprintf("?asset_id=%v", f["asset_id"]): 1, "?asset_id=99999": 0,
	} {
		if got := h.want(h.do("GET", "/source-findings"+query, nil), 200).Body["total"]; got != want {
			t.Errorf("source-findings%s: total %v, want %v", query, got, want)
		}
	}
	if r := h.do("GET", "/source-findings?kind=bogus", nil); r.Status != 422 {
		t.Errorf("unknown kind: %d %s", r.Status, r.Raw)
	}

	// The asset itself is identified; the finding rides along.
	asset := h.want(h.do("GET", fmt.Sprintf("/assets/%v", f["asset_id"]), nil), 200)
	ident := asset.Body["identification"].(map[string]any)
	if ident["status"] != "auto" || ident["reason"] != "source_link_conflict" || ident["confidence"] != 0.9 || len(asset.Body["source_findings"].([]any)) != 1 {
		t.Fatalf("asset with a wrong link: %s", asset.Raw)
	}
	dash := h.want(h.do("GET", "/dashboard", nil), 200).Body
	if sf := dash["source_findings"].(map[string]any); sf["open"] != float64(1) || len(sf["by_kind"].([]any)) != 1 {
		t.Errorf("dashboard source findings: %v", dash["source_findings"])
	}
	// Only the lone wrong link (file 103) is a review.
	if review := dash["review"].(map[string]any); review["count"] != float64(1) {
		t.Errorf("review count: %v", review)
	}

	// The link is removed from the library: the finding is resolved, kept.
	h.must(h.mem.Remove(filepath.Join(libRoot, wrongLink)))
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	if got := h.want(h.do("GET", "/source-findings?resolved=false", nil), 200); got.Body["total"] != float64(0) || got.Body["open"] != float64(0) {
		t.Fatalf("open findings after the link is gone: %s", got.Raw)
	}
	resolved := h.want(h.do("GET", "/source-findings?resolved=true", nil), 200)
	if resolved.Body["total"] != float64(1) || items(resolved)[0]["resolved_at"] == nil || items(resolved)[0]["link_present"] != false {
		t.Fatalf("resolved findings: %s", resolved.Raw)
	}
	asset = h.want(h.do("GET", fmt.Sprintf("/assets/%v", f["asset_id"]), nil), 200)
	if ident := asset.Body["identification"].(map[string]any); ident["confidence"] != 0.95 || ident["reason"] != "" {
		t.Errorf("after the wrong link is gone: %v", ident)
	}
}

// TestRememberedRuleKeepsToItsSeason: a pack folder holds the files of two
// seasons. Confirming a season 2 file with remember stores a rule for
// season 2: the other season 2 file follows it, and the season 1 files stay
// where they were instead of being put into the anime the rule names.
func TestRememberedRuleKeepsToItsSeason(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	const folder = "[Grp] NRT (Complete) [480p]"
	for _, n := range []string{"S1 - 05", "S1 - 06", "S2 - 05", "S2 - 06"} {
		h.link("unsorted/"+n+".mkv", mountRoot+"/__all__/"+folder+"/[Grp] "+n+" - Name [480p].mkv", 1000)
	}
	h.setupAndLogin()
	libID, _ := h.addRoots()
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	queue := h.want(h.do("GET", "/identifications?status=review&reason=unknown_anime", nil), 200)
	if queue.Body["total"] != float64(4) {
		t.Fatalf("four files with a title nothing knows: %s", queue.Raw)
	}
	var s2 map[string]any
	for _, it := range items(queue) {
		if strings.Contains(it["asset"].(map[string]any)["rel_path"].(string), "S2 - 05") {
			s2 = it
		}
	}
	done := h.want(h.do("POST", fmt.Sprintf("/identifications/%v/confirm", s2["id"]), M{"episodes": []M{{"aid": 239, "number": 5}}, "remember": true}), 200)
	h.waitJob(done.Body["rerun_job_id"].(float64))

	rule := items(h.want(h.do("GET", "/match-rules", nil), 200))[0]
	if rule["season"] != float64(2) || rule["aid"] != float64(239) {
		t.Fatalf("the rule must keep to season 2: %v", rule)
	}
	for _, a := range items(h.want(h.do("GET", "/assets?q=NRT&sort=path", nil), 200)) {
		name, ident := filepath.Base(a["rel_path"].(string)), a["identification"].(map[string]any)
		switch {
		case strings.Contains(name, "S2 - 06"):
			if !hasRuleEvidence(h, a["id"]) {
				t.Errorf("%s: the rule did not reach it: %v", name, ident)
			}
		case strings.Contains(name, "S1 - "):
			if ident["status"] != "review" || ident["reason"] != "unknown_anime" || hasRuleEvidence(h, a["id"]) {
				t.Errorf("%s: a season 2 rule changed a season 1 file: %v", name, ident)
			}
		}
	}
}

// hasRuleEvidence reports whether an asset's current identification read a
// match rule.
func hasRuleEvidence(h *harness, assetID any) bool {
	ident := h.want(h.do("GET", fmt.Sprintf("/assets/%v", assetID), nil), 200).Body["identification"].(map[string]any)
	for _, ev := range ident["evidence"].([]any) {
		if ev.(map[string]any)["kind"] == "match_rule" {
			return true
		}
	}
	return false
}

// TestRememberedRuleTakesEffectAtOnce: confirming one file with remember
// stores a rule and queues a rerun of the release folder, which identifies
// the other files of the folder without another step. Then the rule is
// listed, a rerun never touches the manual decision, and deleting the rule
// undoes the automatic claims made through it.
func TestRememberedRuleTakesEffectAtOnce(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	const folder = "[Grp] NRT [480p]"
	for _, n := range []string{"005", "006", "007"} {
		h.link("unsorted/NRT - "+n+".mkv", mountRoot+"/__all__/"+folder+"/NRT - "+n+".mkv", 1000)
	}
	h.setupAndLogin()
	libID, _ := h.addRoots()
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	queue := h.want(h.do("GET", "/identifications?status=review&reason=unknown_anime", nil), 200)
	if queue.Body["total"] != float64(3) {
		t.Fatalf("three files with a title nothing knows: %s", queue.Raw)
	}
	byPath := func() map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, a := range items(h.want(h.do("GET", "/assets?q=NRT&sort=path", nil), 200)) {
			out[filepath.Base(a["rel_path"].(string))] = a
		}
		return out
	}
	first := items(queue)[0]
	if !strings.HasSuffix(first["asset"].(map[string]any)["rel_path"].(string), "NRT - 005.mkv") {
		t.Fatalf("queue order: %v", first["asset"])
	}
	done := h.want(h.do("POST", fmt.Sprintf("/identifications/%v/confirm", first["id"]), M{"episodes": []M{{"aid": 239, "number": 5}}, "remember": true}), 200)
	jobID, ok := done.Body["rerun_job_id"].(float64)
	if !ok || done.Body["remembered"] != true {
		t.Fatalf("confirm with remember must queue a rerun: %s", done.Raw)
	}
	job := h.waitJob(jobID)
	if job["state"] != "succeeded" || job["kind"] != "identify_rerun" || !strings.HasPrefix(job["dedupe_key"].(string), "identify_rerun:folder:") {
		t.Fatalf("rerun job: %v", job)
	}
	if res := job["result"].(map[string]any); res["considered"] != float64(3) || res["created"] != float64(2) || res["manual_kept"] != float64(1) {
		t.Fatalf("rerun result: %v", res)
	}
	for name, a := range byPath() {
		ident := a["identification"].(map[string]any)
		switch name {
		case "NRT - 005.mkv":
			if ident["status"] != "confirmed" || ident["manual"] != true {
				t.Errorf("%s: the manual decision changed: %v", name, ident)
			}
		default:
			if ident["status"] != "auto" || ident["manual"] != false {
				t.Errorf("%s: the rule did not take effect: %v", name, ident)
			}
		}
	}
	six := h.want(h.do("GET", fmt.Sprintf("/assets/%v", byPath()["NRT - 006.mkv"]["id"]), nil), 200).Body["identification"].(map[string]any)
	if eps := six["episodes"].([]any); !hasRuleEvidence(h, byPath()["NRT - 006.mkv"]["id"]) || len(eps) != 1 || eps[0].(map[string]any)["number"] != float64(6) || eps[0].(map[string]any)["aid"] != float64(239) {
		t.Fatalf("file 006 after the rerun: %v", six)
	}

	// The rule is listed.
	rules := h.want(h.do("GET", "/match-rules", nil), 200)
	if rules.Body["total"] != float64(1) {
		t.Fatalf("match rules: %s", rules.Raw)
	}
	rule := items(rules)[0]
	if rule["scope_kind"] != "release_folder" || rule["scope_value"] != folder || rule["action"] != "assign_anime" || rule["aid"] != float64(239) || rule["enabled"] != true || rule["season"] != nil {
		t.Fatalf("rule: %v", rule)
	}

	// Rerun requests: exactly one scope, validated.
	for body, status := range map[string]int{
		`{}`: 400, `{"all":true,"release_folder":"x"}`: 400, `{"all":false}`: 400,
		`{"asset_ids":[0]}`: 422, `{"release_folder":"a/b"}`: 422, `{"surprise":1}`: 400,
	} {
		if r := h.do("POST", "/identifications/rerun", body); r.Status != status {
			t.Errorf("rerun %s: %d, want %d: %s", body, r.Status, status, r.Raw)
		}
	}
	all := h.want(h.do("POST", "/identifications/rerun", M{"all": true}), 202)
	if all.Body["scope"] != "all" {
		t.Fatalf("rerun all: %s", all.Raw)
	}
	if j := h.waitJob(all.Body["job_id"].(float64)); j["state"] != "succeeded" || j["dedupe_key"] != "identify_rerun" || j["result"].(map[string]any)["created"] != float64(0) {
		t.Fatalf("a full rerun must change nothing here: %v", j)
	}
	one := h.want(h.do("POST", "/identifications/rerun", M{"asset_ids": []any{byPath()["NRT - 005.mkv"]["id"]}}), 202)
	if j := h.waitJob(one.Body["job_id"].(float64)); one.Body["scope"] != "assets" || j["result"].(map[string]any)["manual_kept"] != float64(1) {
		t.Fatalf("rerun of the manual asset: %v", j)
	}
	if ident := byPath()["NRT - 005.mkv"]["identification"].(map[string]any); ident["status"] != "confirmed" || ident["manual"] != true {
		t.Fatalf("a rerun replaced the manual decision: %v", ident)
	}

	// Deleting the rule queues a rerun: the automatic claims it made go
	// back to review; the manual decision stays.
	h.want(h.do("DELETE", fmt.Sprintf("/match-rules/%v", rule["id"]), nil), 204)
	h.want(h.do("DELETE", fmt.Sprintf("/match-rules/%v", rule["id"]), nil), 404)
	if h.want(h.do("GET", "/match-rules", nil), 200).Body["total"] != float64(0) {
		t.Error("the rule is still listed")
	}
	h.eventually("the files to go back to review", func() bool {
		return h.want(h.do("GET", "/identifications?status=review&reason=unknown_anime", nil), 200).Body["total"] == float64(2)
	})
	if ident := byPath()["NRT - 005.mkv"]["identification"].(map[string]any); ident["status"] != "confirmed" {
		t.Fatalf("deleting the rule changed the manual decision: %v", ident)
	}
	kinds := map[string]bool{}
	for _, e := range items(h.want(h.do("GET", "/events?limit=500", nil), 200)) {
		kinds[e["kind"].(string)] = true
	}
	if !kinds["match_rule.saved"] || !kinds["match_rule.deleted"] {
		t.Errorf("rule events missing: %v", kinds)
	}
}

func TestRerunDedupeKey(t *testing.T) {
	all := app.RerunDedupeKey(importer.Scope{})
	a := app.RerunDedupeKey(importer.Scope{AssetIDs: []int64{3, 1, 2}})
	b := app.RerunDedupeKey(importer.Scope{AssetIDs: []int64{1, 2, 3}})
	c := app.RerunDedupeKey(importer.Scope{AssetIDs: []int64{1, 2}})
	f := app.RerunDedupeKey(importer.Scope{ReleaseFolder: "X"})
	g := app.RerunDedupeKey(importer.Scope{ReleaseFolder: "Y"})
	if all != "identify_rerun" || a != b || a == c || f == g || f == a || !strings.HasPrefix(f, "identify_rerun:folder:") || !strings.HasPrefix(a, "identify_rerun:assets:") {
		t.Errorf("keys: all=%s a=%s b=%s c=%s f=%s g=%s", all, a, b, c, f, g)
	}
}

func TestPasswordRules(t *testing.T) {
	for _, c := range []struct {
		user, pw string
		ok       bool
	}{
		{"admin", "correct horse battery", true},
		{"admin", "short", true},
		{"admin", "1", true},
		{"admin", "admin", true}, // a home server: the owner decides (ADR 0025)
		{"admin", "", false},
		{"admin", strings.Repeat("x", 1025), false},
		{"admin", "é", true},
	} {
		if why := passwordProblem(c.user, c.pw); (why == "") != c.ok {
			t.Errorf("passwordProblem(%q, %q) = %q, want ok=%v", c.user, c.pw, why, c.ok)
		}
	}
}

// TestChangePassword: the current password is needed, the new one must pass
// the rules, and every other session ends.
func TestChangePassword(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.setupAndLogin()
	key := h.want(h.do("POST", "/auth/api-keys", M{"name": "plugin"}), 201).Body["key"].(string)
	// A second browser signs in.
	other := &http.Client{Jar: newJar(), Timeout: 30 * time.Second}
	h.want(h.doWith(other, "POST", "/auth/login", M{"username": adminUser, "password": adminPass}), 200)
	h.want(h.doWith(other, "GET", "/auth/me", nil), 200)

	const next = "a new and longer passphrase"
	if r := h.do("POST", "/auth/password", M{"current_password": "not the password", "new_password": next}); r.Status != 403 || r.errCode() != "wrong_password" {
		t.Fatalf("wrong current password: %d %s", r.Status, r.Raw)
	}
	for name, body := range map[string]M{
		"empty":               {"current_password": adminPass, "new_password": ""},
		"same as the current": {"current_password": adminPass, "new_password": adminPass},
		"no current password": {"new_password": next},
		"no new password":     {"current_password": adminPass},
		"unknown field":       {"current_password": adminPass, "new_password": next, "username": "x"},
	} {
		if r := h.do("POST", "/auth/password", body); r.Status != 422 && r.Status != 400 {
			t.Errorf("%s: %d %s", name, r.Status, r.Raw)
		}
	}
	// Still the old password.
	h.want(h.doWith(&http.Client{Jar: newJar()}, "POST", "/auth/login", M{"username": adminUser, "password": adminPass}), 200)

	h.want(h.do("POST", "/auth/password", M{"current_password": adminPass, "new_password": next}), 204)
	// The session that changed the password stays; the others are gone.
	h.want(h.do("GET", "/auth/me", nil), 200)
	h.want(h.doWith(other, "GET", "/auth/me", nil), 401)
	if r := h.doWith(&http.Client{Jar: newJar()}, "POST", "/auth/login", M{"username": adminUser, "password": adminPass}); r.Status != 401 {
		t.Fatalf("the old password still works: %d", r.Status)
	}
	h.want(h.doWith(&http.Client{Jar: newJar()}, "POST", "/auth/login", M{"username": adminUser, "password": next}), 200)
	// API keys are not revoked by a password change.
	h.want(h.doWith(&http.Client{}, "GET", "/auth/me", nil, withHeader("X-Api-Key", key)), 200)
	// Neither password reached the log or the event log.
	events := h.want(h.do("GET", "/events?limit=500", nil), 200)
	if !strings.Contains(string(events.Raw), "auth.password_changed") {
		t.Error("no auth.password_changed event")
	}
	for _, text := range []string{h.logs.String(), string(events.Raw)} {
		if strings.Contains(text, next) || strings.Contains(text, adminPass) {
			t.Error("a password reached a log")
		}
	}
	// Repeated wrong passwords are limited.
	for i := 0; i < 5; i++ {
		h.want(h.do("POST", "/auth/password", M{"current_password": "wrong again", "new_password": "yet another passphrase"}), 403)
	}
	if r := h.do("POST", "/auth/password", M{"current_password": next, "new_password": "yet another passphrase"}); r.Status != 429 {
		t.Errorf("sixth attempt: %d %s", r.Status, r.Raw)
	}
}

// TestSetupToken: first-run setup from outside the local network needs the
// one-time token; from loopback or the local network it does not.
func TestSetupToken(t *testing.T) {
	const token = "one-time-setup-code"
	creds := M{"username": adminUser, "password": adminPass}
	// A request passed on by a proxy that is not a trusted proxy is not
	// "from this machine", although the proxy connects from loopback.
	remote := withHeader("X-Forwarded-For", "203.0.113.9")

	h := newHarness(t, harnessOptions{setupToken: token})
	if r := h.want(h.do("GET", "/setup/status", nil), 200); r.Body["needs_setup"] != true || r.Body["token_required"] != false {
		t.Fatalf("status from loopback: %s", r.Raw)
	}
	if r := h.want(h.do("GET", "/setup/status", nil, remote), 200); r.Body["token_required"] != true {
		t.Fatalf("status from elsewhere: %s", r.Raw)
	}
	// A client on the home network needs no token (ADR 0025).
	for _, lan := range []string{"192.168.1.20", "10.0.0.7", "100.101.102.103", "fd00::5"} {
		if r := h.want(h.do("GET", "/setup/status", nil, withHeader("X-Forwarded-For", lan)), 200); r.Body["token_required"] != false {
			t.Fatalf("status from %s: %s", lan, r.Raw)
		}
	}
	// An address the client made up does not hide the one the proxy added.
	for name, opts := range map[string][]reqOpt{
		"appended":  {withHeader("X-Forwarded-For", "192.168.1.1, 203.0.113.9")},
		"X-Real-Ip": {withHeader("X-Forwarded-For", "192.168.1.1"), withHeader("X-Real-Ip", "203.0.113.9")},
		"Forwarded": {withHeader("X-Forwarded-For", "192.168.1.1"), withHeader("Forwarded", "for=203.0.113.9")},
		"two Forwarded headers": {func(r *http.Request) {
			r.Header["X-Forwarded-For"] = []string{"192.168.1.1"}
			r.Header["Forwarded"] = []string{"", "for=203.0.113.9"}
		}},
		"X-Forwarded-Host alone": {withHeader("X-Forwarded-Host", "kura.example.net")},
	} {
		if r := h.want(h.do("GET", "/setup/status", nil, opts...), 200); r.Body["token_required"] != true {
			t.Errorf("forged local address, %s: %s", name, r.Raw)
		}
	}
	if r := h.want(h.do("GET", "/setup/status", nil, withHeader("X-Forwarded-For", "192.168.1.20, 172.17.0.1"), withHeader("X-Real-Ip", "192.168.1.20")), 200); r.Body["token_required"] != false {
		t.Fatalf("status from the local network through two proxies: %s", r.Raw)
	}
	if r := h.do("POST", "/setup", creds, remote); r.Status != 403 || r.errCode() != "setup_token_required" {
		t.Fatalf("setup without the token: %d %s", r.Status, r.Raw)
	}
	withToken := M{"username": adminUser, "password": adminPass, "setup_token": "a guess"}
	if r := h.do("POST", "/setup", withToken, remote); r.Status != 403 || r.errCode() != "setup_token_invalid" {
		t.Fatalf("setup with a wrong token: %d %s", r.Status, r.Raw)
	}
	if r := h.do("POST", "/setup", creds, remote, withHeader("X-Setup-Token", "another guess")); r.Status != 403 {
		t.Fatalf("setup with a wrong token in the header: %d %s", r.Status, r.Raw)
	}
	if n, _ := h.rt.Store.Q().CountUsers(h.ctx); n != 0 || h.setupDone.Load() != 0 {
		t.Fatal("a refused setup created a user")
	}
	withToken["setup_token"] = token
	h.want(h.do("POST", "/setup", withToken, remote), 201)
	if h.setupDone.Load() != 1 {
		t.Error("OnSetup was not called")
	}
	if r := h.want(h.do("GET", "/setup/status", nil, remote), 200); r.Body["needs_setup"] != false || r.Body["token_required"] != false {
		t.Fatalf("status after setup: %s", r.Raw)
	}
	if r := h.do("POST", "/setup", withToken, remote); r.Status != 409 {
		t.Fatalf("second setup: %d %s", r.Status, r.Raw)
	}
	if strings.Contains(h.logs.String(), token) {
		t.Error("the request log holds the setup token")
	}

	// The header works too, and wrong tokens are rate-limited per client.
	h2 := newHarness(t, harnessOptions{setupToken: token})
	for i := 0; i < 20; i++ {
		h2.want(h2.do("POST", "/setup", creds, remote, withHeader("X-Setup-Token", fmt.Sprint("guess-", i))), 403)
	}
	if r := h2.do("POST", "/setup", creds, remote, withHeader("X-Setup-Token", token)); r.Status != 429 {
		t.Fatalf("after 20 wrong tokens: %d %s", r.Status, r.Raw)
	}
	// Loopback needs no token, whatever happened to remote callers.
	h2.want(h2.do("POST", "/setup", creds), 201)

	// A trusted proxy's word decides: it reports a remote client.
	h3 := newHarness(t, harnessOptions{setupToken: token, trusted: true})
	if r := h3.want(h3.do("GET", "/setup/status", nil, remote), 200); r.Body["token_required"] != true {
		t.Fatalf("behind a trusted proxy, remote client: %s", r.Raw)
	}
	if r := h3.want(h3.do("GET", "/setup/status", nil, withHeader("X-Forwarded-For", "127.0.0.1")), 200); r.Body["token_required"] != false {
		t.Fatalf("behind a trusted proxy, local client: %s", r.Raw)
	}
	h3.want(h3.do("POST", "/setup", creds, remote, withHeader("X-Setup-Token", token)), 201)

	// A short password, even one built from the username, is the owner's
	// choice on a home network (ADR 0025).
	h4 := newHarness(t, harnessOptions{})
	h4.want(h4.do("POST", "/setup", M{"username": "operator", "password": "op"}), 201)
}

func TestHostPolicy(t *testing.T) {
	p := newHostPolicy(Config{AllowedHosts: []string{"Kura.Example", " nas ", "192.0.2.10", "[2001:db8::5]:8484"}, BaseURL: "https://media.example:8443"})
	for host, want := range map[string]bool{
		"localhost": true, "localhost:8484": true, "LOCALHOST": true, "app.localhost:1": true,
		"127.0.0.1:8484": true, "127.9.9.9": true, "[::1]:8484": true, "::1": true,
		"kura.example": true, "kura.example:8484": true, "KURA.example.": true, "nas": true, "media.example": true, "media.example:8443": true,
		"192.0.2.10:8484": true, "[2001:db8::5]": true,
		"evil.example": false, "kura.example.evil.example": false, "192.0.2.11": false, "[2001:db8::6]:8484": false,
		"": false, "localhost.evil.example": false, "notlocalhost": false,
	} {
		if got := p.allowed(host); got != want {
			t.Errorf("allowed(%q) = %v, want %v", host, got, want)
		}
	}
	anyIP := newHostPolicy(Config{AllowIPHosts: true})
	if !anyIP.allowed("192.0.2.11:8484") || !anyIP.allowed("[2001:db8::6]") || anyIP.allowed("evil.example") {
		t.Error("AllowIPHosts must accept address literals and nothing else")
	}
	if all := newHostPolicy(Config{AllowedHosts: []string{"*"}}); !all.allowed("evil.example") {
		t.Error(`"*" must accept every host`)
	}
}

// TestHostAllowList: a request whose Host the server was not started for is
// answered 421 before anything else looks at it. This is what stops a page
// that rebinds its own name to this server's address.
func TestHostAllowList(t *testing.T) {
	h := newHarness(t, harnessOptions{allowedHosts: []string{"kura.example"}})
	h.setupAndLogin()
	for _, path := range []string{"/health", "/dashboard", "/setup/status"} {
		r := h.do("GET", path, nil, withHost("attacker.example"))
		if r.Status != http.StatusMisdirectedRequest || r.errCode() != "misdirected_request" {
			t.Errorf("GET %s with a foreign Host: %d %s", path, r.Status, r.Raw)
		}
	}
	if r := h.do("POST", "/auth/login", M{"username": adminUser, "password": adminPass}, withHost("attacker.example:8484")); r.Status != 421 {
		t.Errorf("login with a foreign Host: %d", r.Status)
	}
	// An address literal is refused too unless the server listens on a
	// wildcard address (AllowIPHosts).
	if r := h.do("GET", "/health", nil, withHost("192.0.2.10:8484")); r.Status != 421 {
		t.Errorf("foreign address literal: %d", r.Status)
	}
	// The web interface is covered as well, not only the API.
	req, _ := http.NewRequest("GET", h.ts.URL+"/", nil)
	req.Host = "attacker.example"
	res, err := h.client.Do(req)
	h.must(err)
	res.Body.Close()
	if res.StatusCode != 421 {
		t.Errorf("GET / with a foreign Host: %d", res.StatusCode)
	}
	h.want(h.do("GET", "/health", nil, withHost("kura.example:8484")), 200)
	h.want(h.do("GET", "/health", nil, withHost("localhost:8484")), 200)
	h.want(h.do("GET", "/health", nil), 200)
	if !strings.Contains(h.logs.String(), `"route":"misdirected"`) {
		t.Error("a refused Host is not in the request log")
	}
}

// TestRetention: the prune job deletes old finished jobs and old events,
// never an event a connected stream has not been sent, and keeps the newest
// run of recurring work.
func TestRetention(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.seed()
	h.setupAndLogin()
	key := withHeader("X-Api-Key", h.want(h.do("POST", "/auth/api-keys", M{"name": "retention"}), 201).Body["key"].(string))
	libID, _ := h.addRoots()
	oldScan := h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	oldRerun := h.runJob("/identifications/rerun", M{"all": true})
	oldEvents := h.want(h.do("GET", "/events?limit=1", nil), 200).Body["total"].(float64)
	if oldEvents < 10 {
		t.Fatalf("only %v events to prune", oldEvents)
	}
	settings := h.want(h.do("GET", "/settings", nil), 200).Body["settings"].(map[string]any)
	if settings["retention.jobs_days"].(map[string]any)["value"] != float64(30) || settings["retention.events_days"].(map[string]any)["value"] != float64(90) {
		t.Fatalf("retention defaults: %v", settings)
	}

	// Three scans whose jobs are long gone left their counters behind.
	for range 3 {
		h.must(h.rt.Store.Q().InsertIOCounters(h.ctx, db.InsertIOCountersParams{StorageRootID: int64(libID), TakenAt: h.rt.Store.Now(), ReaddirCalls: 5, ReadlinkCalls: 40}))
	}
	ioBefore, err := h.rt.Store.Q().SumIOCounters(h.ctx)
	h.must(err)

	// 100 days pass. The session has expired by then; the API key has not.
	h.clock.Advance(100 * 24 * time.Hour)
	h.want(h.do("PATCH", "/settings", M{"scan.interval_minutes": 20}, key), 200) // a new event
	prune := func() map[string]any {
		t.Helper()
		id, created, err := h.rt.Store.Enqueue(h.ctx, app.KindPrune, app.KindPrune, struct{}{})
		h.must(err)
		if !created {
			t.Fatal("a prune job is already queued")
		}
		h.rt.Wake()
		var job map[string]any
		h.eventually("the prune job", func() bool {
			job = h.want(h.do("GET", fmt.Sprintf("/jobs/%d", id), nil, key), 200).Body
			return job["state"] == "succeeded" || job["state"] == "failed"
		})
		if job["state"] != "succeeded" {
			t.Fatalf("prune job: %v", job)
		}
		return job["result"].(map[string]any)
	}
	// A stream is connected that has been sent events 1 and 2 only.
	sub, _ := h.srv.hub.subscribe()
	sub.cursor.Store(2)
	res := prune()
	if res["events_deleted"] != float64(2) || res["events_pruned_before_id"] != float64(3) || res["held_by_event_stream"] != true {
		t.Fatalf("prune with a slow stream connected: %v", res)
	}
	first := items(h.want(h.do("GET", "/events?order=asc&limit=1", nil, key), 200))[0]
	if first["id"] != float64(3) {
		t.Fatalf("oldest event after the first prune: %v", first)
	}
	// Both old jobs are gone except the newest scan of the root, which the
	// scheduler needs to know when the root was last scanned.
	if res["jobs_deleted"] != float64(1) {
		t.Errorf("jobs deleted: %v", res["jobs_deleted"])
	}
	h.want(h.do("GET", fmt.Sprintf("/jobs/%v", oldRerun["id"]), nil, key), 404)
	h.want(h.do("GET", fmt.Sprintf("/jobs/%v", oldScan["id"]), nil, key), 200)
	// The three counter rows without a job are one row now, and every total
	// is what it was; the row of the scan that was kept is untouched.
	if res["io_counters_folded"] != float64(2) {
		t.Errorf("io counters folded: %v", res["io_counters_folded"])
	}
	if ioAfter, err := h.rt.Store.Q().SumIOCounters(h.ctx); err != nil || !reflect.DeepEqual(ioAfter, ioBefore) {
		t.Errorf("the I/O totals moved with the fold (%v):\n before %+v\n after  %+v", err, ioBefore, ioAfter)
	}

	// The stream disconnects: the rest of the old events go.
	h.srv.hub.unsubscribe(sub)
	res = prune()
	if res["events_deleted"].(float64) < oldEvents-3 || res["held_by_event_stream"] != false {
		t.Fatalf("second prune: %v", res)
	}
	left := items(h.want(h.do("GET", "/events?order=asc&limit=500", nil, key), 200))
	for _, e := range left {
		if ts, _ := time.Parse(time.RFC3339Nano, e["ts"].(string)); h.clock.Now().Sub(ts) > 24*time.Hour {
			t.Errorf("an old event survived: %v", e)
		}
	}
	if len(left) == 0 {
		t.Fatal("recent events were deleted")
	}
	// The metrics counters of the deleted jobs' scans are still there.
	if dash := h.want(h.do("GET", "/dashboard", nil, key), 200).Body; dash["io"].(map[string]any)["metadata_calls"].(float64) == 0 {
		t.Error("the I/O counters went with the jobs")
	}
	// A client that was last sent event 1 reconnects. The events after it
	// are gone: the stream says so first, then sends what is left.
	mark := res["events_pruned_before_id"].(float64)
	gap := firstStreamMessage(t, h, key, "1")
	var gapData struct {
		ID      *int64 `json:"id"`
		Kind    string `json:"kind"`
		Payload struct {
			Last   float64 `json:"last_event_id"`
			First  float64 `json:"first_retained_id"`
			Missed float64 `json:"missed"`
		} `json:"payload"`
	}
	h.must(json.Unmarshal([]byte(gap.data), &gapData))
	if gap.event != "stream.gap" || gap.id != "" || gapData.ID != nil || gapData.Kind != "stream.gap" ||
		gapData.Payload.Last != 1 || gapData.Payload.First != mark || gapData.Payload.Missed != mark-2 {
		t.Errorf("resuming behind the retained log (mark %v): %+v", mark, gap)
	}
	// A client that saw everything up to the cut is told nothing: its first
	// message is the oldest retained event.
	if m := firstStreamMessage(t, h, key, fmt.Sprint(int64(mark)-1)); m.event == "stream.gap" || m.id != fmt.Sprint(int64(mark)) {
		t.Errorf("resuming at the cut (mark %v): %+v", mark, m)
	}

	// Retention off: nothing is deleted.
	h.want(h.do("PATCH", "/settings", M{"retention.jobs_days": 0, "retention.events_days": 0}, key), 200)
	h.clock.Advance(400 * 24 * time.Hour)
	if res = prune(); res["events_deleted"] != float64(0) || res["jobs_deleted"] != float64(0) {
		t.Fatalf("prune with retention off: %v", res)
	}
}

type streamMessage struct{ id, event, data string }

// firstStreamMessage opens the event stream with an API key and a
// Last-Event-ID and returns the first message sent under its own kind.
func firstStreamMessage(t *testing.T, h *harness, key reqOpt, lastID string) streamMessage {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", h.ts.URL+Prefix+"/events/stream?format=named", nil)
	key(req)
	req.Header.Set("Last-Event-ID", lastID)
	res, err := (&http.Client{}).Do(req)
	h.must(err)
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("stream: %d", res.StatusCode)
	}
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	var m streamMessage
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "" && m.event != "":
			return m
		case strings.HasPrefix(line, "id: "):
			m.id = line[4:]
		case strings.HasPrefix(line, "event: "):
			m.event = line[7:]
		case strings.HasPrefix(line, "data: "):
			m.data = line[6:]
		}
	}
	t.Fatalf("the stream ended before a message: %v", sc.Err())
	return m
}

// TestPendingNotificationSurvivesRestart: changed directories become a job
// row at publish time, later reports inside the debounce window join that
// row, and a process that dies inside the window loses nothing.
func TestPendingNotificationSurvivesRestart(t *testing.T) {
	silo := newFakeSilo(t)
	dir := t.TempDir()
	pubRoot := filepath.Join(t.TempDir(), "published")
	h := newHarness(t, harnessOptions{dir: dir, debounce: time.Hour})
	h.setupAndLogin()
	h.want(h.do("PUT", "/settings/media-server", M{"enabled": true, "kind": "silo", "base_url": silo.ts.URL, "api_key": siloSecret,
		"path_map": []M{{"from": pubRoot, "to": "/silo/anime"}}}), 200)

	const presID = 7
	first := h.rt.NotifyChanged(h.ctx, presID, []string{pubRoot + "/Show A/Season 01"})
	// A second publish of the same presentation, inside the window: its
	// directories join the pending row. A directory under one already
	// listed, or above one, is folded.
	h.rt.NotifyChanged(h.ctx, presID, []string{pubRoot + "/Show A", pubRoot + "/Show B/Season 01"})
	// Another presentation has its own row.
	h.rt.NotifyChanged(h.ctx, presID+1, []string{pubRoot + "/Other"})
	if len(first) != 1 || first[0] != "/silo/anime/Show A/Season 01" {
		t.Fatalf("mapped directories: %v", first)
	}
	jobs := items(h.want(h.do("GET", "/jobs?kind=notify_media_server", nil), 200))
	if len(jobs) != 2 {
		t.Fatalf("pending notify jobs: %v", jobs)
	}
	var pending map[string]any
	for _, j := range jobs {
		if j["dedupe_key"] == fmt.Sprintf("notify_media_server:%d", presID) {
			pending = j
		}
	}
	dirs, _ := json.Marshal(pending["payload"].(map[string]any)["dirs"])
	if pending["state"] != "queued" || string(dirs) != `["/silo/anime/Show A","/silo/anime/Show B/Season 01"]` {
		t.Fatalf("pending row: %v", pending)
	}
	time.Sleep(150 * time.Millisecond)
	if n := len(silo.scans()); n != 0 {
		t.Fatalf("%d scan requests inside the debounce window", n)
	}

	// The process dies inside the window. Nothing is flushed on the way out.
	h.close()
	if n := len(silo.scans()); n != 0 {
		t.Fatalf("closing sent %d scan requests", n)
	}

	h2 := newHarness(t, harnessOptions{dir: dir, debounce: time.Hour})
	h2.want(h2.do("POST", "/auth/login", M{"username": adminUser, "password": adminPass}), 200)
	if got := h2.want(h2.do("GET", "/jobs?kind=notify_media_server&state=queued", nil), 200); got.Body["total"] != float64(2) {
		t.Fatalf("the pending rows did not survive the restart: %s", got.Raw)
	}
	h2.rt.FlushNotifications()
	h2.eventually("the notify jobs", func() bool {
		return h2.want(h2.do("GET", "/jobs?kind=notify_media_server&state=succeeded", nil), 200).Body["total"] == float64(2)
	})
	var got []string
	for _, req := range silo.scans() {
		got = append(got, req.Body["path"].(string))
	}
	if len(got) != 3 {
		t.Fatalf("scan requests after the restart: %v", got)
	}
	want := map[string]bool{"/silo/anime/Show A": true, "/silo/anime/Show B/Season 01": true, "/silo/anime/Other": true}
	for _, p := range got {
		if !want[p] {
			t.Errorf("unexpected scan of %q", p)
		}
	}
}

// TestMissingCountsOnlyExpectedNumbers: an episode numbered above the count
// the datasets know is held, and fills no gap among the expected numbers.
func TestMissingCountsOnlyExpectedNumbers(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.seed()
	h.setupAndLogin()
	libID, _ := h.addRoots()
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	read := func() (have, expected, missing, dashMissing float64) {
		t.Helper()
		a := items(h.want(h.do("GET", "/anime", nil), 200))[0]
		one := h.want(h.do("GET", fmt.Sprintf("/anime/%v", a["id"]), nil), 200).Body
		if one["episodes_have"] != a["episodes_have"] || one["episodes_missing"] != a["episodes_missing"] {
			t.Fatalf("the list and the anime page disagree: %v/%v against %v/%v", a["episodes_have"], a["episodes_missing"], one["episodes_have"], one["episodes_missing"])
		}
		dash := h.want(h.do("GET", "/dashboard", nil), 200).Body["missing_episodes"].(map[string]any)
		return a["episodes_have"].(float64), a["episodes_expected"].(float64), a["episodes_missing"].(float64), dash["missing_episodes"].(float64)
	}
	have, expected, missing, dashMissing := read()
	if have < 1 || missing != expected-have || dashMissing != missing {
		t.Fatalf("before: have %v of %v, missing %v (dashboard %v)", have, expected, missing, dashMissing)
	}
	// One of the held files is also claimed for a number above the count.
	h.must(h.rt.Store.Tx(h.ctx, func(q *db.Queries) error {
		rows, err := q.ListAssetEpisodes(h.ctx)
		if err != nil || len(rows) == 0 {
			return fmt.Errorf("asset episodes: %d (%v)", len(rows), err)
		}
		ep, err := q.InsertEpisode(h.ctx, db.InsertEpisodeParams{AnimeID: rows[0].AnimeID, Kind: "R", Number: int64(expected) + 5})
		if err != nil {
			return err
		}
		return q.InsertAssetEpisode(h.ctx, db.InsertAssetEpisodeParams{AssetID: rows[0].AssetID, EpisodeID: ep, IdentificationID: rows[0].IdentificationID, PercentEnd: 100})
	}))
	have2, _, missing2, dashMissing2 := read()
	if have2 != have+1 || missing2 != missing || dashMissing2 != missing {
		t.Errorf("after: have %v (was %v), missing %v and %v on the dashboard, want %v", have2, have, missing2, dashMissing2, missing)
	}
}

// TestMissingFilesAreNotHeld: an episode whose only file is missing is not
// held. A file on a mount that is down still counts.
func TestMissingFilesAreNotHeld(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.seed()
	h.setupAndLogin()
	libID, _ := h.addRoots()
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	held, err := h.rt.Store.Q().ListEpisodeAssets(h.ctx, sql.NullInt64{Int64: 239, Valid: true})
	h.must(err)
	check := func(state string, holds bool) {
		t.Helper()
		now := h.rt.Store.Now()
		for _, a := range held {
			h.must(h.rt.Store.Q().SetAssetState(h.ctx, db.SetAssetStateParams{State: state, MissingSince: sql.NullString{String: now, Valid: state == "missing"}, LastSeenAt: now, ID: a.AssetID}))
		}
		a := items(h.want(h.do("GET", "/anime", nil), 200))[0]
		one := h.want(h.do("GET", fmt.Sprintf("/anime/%v", a["id"]), nil), 200).Body
		dash := h.want(h.do("GET", "/dashboard", nil), 200).Body["missing_episodes"].(map[string]any)
		have, expected, missing := a["episodes_have"].(float64), a["episodes_expected"].(float64), a["episodes_missing"].(float64)
		if (have > 0) != holds || missing != expected-have || dash["missing_episodes"] != missing || one["episodes_have"] != have || one["episodes_missing"] != missing {
			t.Errorf("%s: have %v of %v, missing %v (anime page %v and %v, dashboard %v)", state, have, expected, missing, one["episodes_have"], one["episodes_missing"], dash["missing_episodes"])
		}
	}
	check("available", true)
	check("mount_unavailable", true)
	check("missing", false)
}

// TestNotifyRetrySendsOnlyWhatIsLeft: a notify job whose attempt the media
// server accepted in part records the accepted directories in its own row.
// The retry sends the refused directory alone, also after a restart, and a
// directory that was accepted and then changed again while the job waited
// for its retry is reported a second time.
func TestNotifyRetrySendsOnlyWhatIsLeft(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%v", restart), func(t *testing.T) {
			silo := newFakeSilo(t)
			dir := t.TempDir()
			pubRoot := filepath.Join(t.TempDir(), "published")
			// The retry waits for FlushNotifications below: with a short backoff
			// it could start before Show A changes again.
			opts := harnessOptions{dir: dir, debounce: time.Hour, backoff: time.Hour}
			h := newHarness(t, opts)
			h.setupAndLogin()
			h.want(h.do("PUT", "/settings/media-server", M{"enabled": true, "kind": "silo", "base_url": silo.ts.URL, "api_key": siloSecret,
				"path_map": []M{{"from": pubRoot, "to": "/silo/anime"}}}), 200)
			const presID = 7
			h.rt.NotifyChanged(h.ctx, presID, []string{pubRoot + "/Show A", pubRoot + "/Show B", pubRoot + "/Show C"})
			silo.mu.Lock()
			silo.failPath = "/silo/anime/Show B"
			silo.mu.Unlock()
			h.rt.FlushNotifications()
			job := func(h *harness) map[string]any {
				t.Helper()
				jobs := items(h.want(h.do("GET", "/jobs?kind=notify_media_server", nil), 200))
				if len(jobs) != 1 {
					t.Fatalf("notify jobs: %v", jobs)
				}
				return jobs[0]
			}
			payload := func(j map[string]any) (dirs string, accepted int) {
				p := j["payload"].(map[string]any)
				b, _ := json.Marshal(p["dirs"])
				list, _ := p["accepted"].([]any)
				return string(b), len(list)
			}
			// The first attempt: A and C are taken, B is not. The row says so.
			h.eventually("the first attempt", func() bool {
				j := job(h)
				return j["state"] == "queued" && j["attempts"] == float64(1)
			})
			if dirs, accepted := payload(job(h)); dirs != `["/silo/anime/Show B"]` || accepted != 2 {
				t.Fatalf("after the first attempt: dirs %s, %d accepted", dirs, accepted)
			}
			// Show A changes again while the job waits for its retry.
			h.rt.NotifyChanged(h.ctx, presID, []string{pubRoot + "/Show A"})
			if dirs, accepted := payload(job(h)); dirs != `["/silo/anime/Show A","/silo/anime/Show B"]` || accepted != 2 {
				t.Fatalf("after the merge: dirs %s, %d accepted", dirs, accepted)
			}
			silo.mu.Lock()
			silo.failPath = ""
			silo.mu.Unlock()
			if restart {
				h.close()
				h = newHarness(t, opts)
				h.want(h.do("POST", "/auth/login", M{"username": adminUser, "password": adminPass}), 200)
			}
			h.rt.FlushNotifications()
			h.eventually("the retry", func() bool { return job(h)["state"] == "succeeded" })
			sent := map[string]int{}
			for _, req := range silo.scans() {
				sent[req.Body["path"].(string)]++
			}
			// B: three tries of the client in the first attempt, then one.
			if want := map[string]int{"/silo/anime/Show A": 2, "/silo/anime/Show B": 4, "/silo/anime/Show C": 1}; !reflect.DeepEqual(sent, want) {
				t.Errorf("scan requests: %v, want %v", sent, want)
			}
			done := job(h)
			if dirs, accepted := payload(done); dirs != `[]` || accepted != 4 {
				t.Errorf("the finished row: dirs %s, %d accepted", dirs, accepted)
			}
			if got, _ := done["result"].(map[string]any)["accepted"].([]any); len(got) != 4 {
				t.Errorf("the result lists %d accepted directories, want 4: %v", len(got), done["result"])
			}
		})
	}
}

// TestProvisionalAnimeFlow: a show the datasets do not know is confirmed as
// a provisional anime, published, then bound to an AniDB anime. The
// published tree does not move: the next plan rewrites the NFO and nothing
// else.
func TestProvisionalAnimeFlow(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	const folder = "[Grp] Brand New Show [1080p]"
	h.link("unsorted/[Grp] Brand New Show - 03 [1080p].mkv", mountRoot+"/__all__/"+folder+"/[Grp] Brand New Show - 03 [1080p].mkv", 300<<20)
	h.seed()
	h.setupAndLogin()
	libID, _ := h.addRoots()
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)

	queue := h.want(h.do("GET", "/identifications?status=review&reason=unknown_anime", nil), 200)
	if queue.Body["total"] != float64(1) {
		t.Fatalf("unknown_anime queue: %s", queue.Raw)
	}
	confirm := fmt.Sprintf("/identifications/%v/confirm", items(queue)[0]["id"])
	for name, body := range map[string]M{
		"unknown type":          {"provisional": M{"title": "Brand New Show", "type": "Series"}},
		"no title":              {"provisional": M{"title": " ", "type": "TV"}},
		"with an AniDB ID":      {"provisional": M{"title": "Brand New Show", "type": "TV"}, "episodes": []M{{"aid": 239, "number": 3}}},
		"above the count":       {"provisional": M{"title": "Brand New Show", "type": "TV", "episode_count": 2}},
		"with remember":         {"provisional": M{"title": "Brand New Show", "type": "TV"}, "remember": true},
		"neither refs nor show": {},
	} {
		if r := h.do("POST", confirm, body); r.Status != 422 {
			t.Errorf("confirm %s: %d %s", name, r.Status, r.Raw)
		}
	}
	// No episode list: the number in the release name, 3, is used.
	done := h.want(h.do("POST", confirm, M{"provisional": M{"title": "Brand New Show", "type": "ONA", "episode_count": 12}, "note": "newer than the datasets"}), 200)
	animeID, ok := done.Body["provisional_anime_id"].(float64)
	eps := done.Body["episodes"].([]any)
	if !ok || done.Body["status"] != "confirmed" || done.Body["manual"] != true || len(eps) != 1 ||
		eps[0].(map[string]any)["number"] != float64(3) || eps[0].(map[string]any)["aid"] != nil || eps[0].(map[string]any)["anime_id"] != animeID {
		t.Fatalf("confirm as provisional: %s", done.Raw)
	}
	anime := h.want(h.do("GET", fmt.Sprintf("/anime/%v", animeID), nil), 200)
	if anime.Body["provisional"] != true || anime.Body["aid"] != nil || anime.Body["title"] != "Brand New Show" || anime.Body["type"] != "ONA" ||
		anime.Body["episode_count"] != float64(12) || anime.Body["folder_name"] != nil {
		t.Fatalf("provisional anime: %s", anime.Raw)
	}

	// Publish.
	pubRoot := filepath.Join(t.TempDir(), "published")
	h.must(os.Mkdir(pubRoot, 0o755))
	presID := h.want(h.do("POST", "/presentations", M{"name": "anidb", "root_path": pubRoot, "mode": "anidb"}), 201).Body["id"]
	h.runJob(fmt.Sprintf("/presentations/%v/publish", presID), nil)
	link := filepath.Join(pubRoot, "Brand New Show", "Season 01", "Brand New Show - S01E03.mkv")
	target, err := os.Readlink(link)
	if err != nil || target != "/media/remote/__all__/"+folder+"/[Grp] Brand New Show - 03 [1080p].mkv" {
		t.Fatalf("published link of the provisional anime: %q %v", target, err)
	}
	nfoPath := filepath.Join(pubRoot, "Brand New Show", "tvshow.nfo")
	readNFO := func() string {
		b, err := os.ReadFile(nfoPath)
		h.must(err)
		return string(b)
	}
	if nfo := readNFO(); strings.Contains(nfo, "uniqueid") || !strings.Contains(nfo, "<title>Brand New Show</title>") {
		t.Fatalf("NFO of a provisional anime:\n%s", nfo)
	}
	published := func() []any {
		for _, e := range h.want(h.do("GET", fmt.Sprintf("/anime/%v", animeID), nil), 200).Body["episodes"].([]any) {
			if m := e.(map[string]any); m["kind"] == "R" && m["number"] == float64(3) {
				return m["published"].([]any)
			}
		}
		return nil
	}
	if p := published(); len(p) != 1 || p[0].(map[string]any)["rel_path"] != "Brand New Show/Season 01/Brand New Show - S01E03.mkv" {
		t.Fatalf("the anime detail does not show the published link: %v", p)
	}
	plan := func() map[string]any {
		return h.want(h.do("POST", fmt.Sprintf("/presentations/%v/plan", presID), nil), 200).Body["op_counts"].(map[string]any)
	}
	if ops := plan(); len(ops) != 0 {
		t.Fatalf("plan before the promotion: %v", ops)
	}

	// Promote.
	promote := fmt.Sprintf("/anime/%v/promote", animeID)
	if r := h.do("POST", promote, M{"aid": 0}); r.Status != 422 {
		t.Errorf("promote without an AniDB ID: %d %s", r.Status, r.Raw)
	}
	if r := h.do("POST", promote, M{"aid": 123456789}); r.Status != 422 {
		t.Errorf("promote to an anime the datasets do not know: %d %s", r.Status, r.Raw)
	}
	if r := h.do("POST", promote, M{"aid": 239}); r.Status != 409 || r.errCode() != "aid_in_use" {
		t.Errorf("promote to an AniDB ID in use: %d %s", r.Status, r.Raw)
	}
	// aid 13033 has two regular episodes; the provisional anime has episode 3.
	if r := h.do("POST", promote, M{"aid": 13033}); r.Status != 409 || r.errCode() != "episode_out_of_range" {
		t.Errorf("promote to an anime that has no episode 3: %d %s", r.Status, r.Raw)
	}
	h.want(h.do("POST", "/anime/99999/promote", M{"aid": 11827}), 404)
	promoted := h.want(h.do("POST", promote, M{"aid": 11827}), 200)
	if promoted.Body["aid"] != float64(11827) || promoted.Body["provisional"] != false || promoted.Body["title"] != "Koyomimonogatari" ||
		promoted.Body["folder_name"] != "Brand New Show" || promoted.Body["id"] != animeID {
		t.Fatalf("promoted anime: %s", promoted.Raw)
	}
	if r := h.do("POST", promote, M{"aid": 11827}); r.Status != 409 || r.errCode() != "not_provisional" {
		t.Errorf("promote twice: %d %s", r.Status, r.Raw)
	}

	// Re-plan: the NFO, which now states the AniDB ID, and nothing else.
	if ops := plan(); len(ops) != 1 || ops["write_file"] != float64(1) {
		t.Fatalf("plan after the promotion must only rewrite the NFO: %v", ops)
	}
	job := h.runJob(fmt.Sprintf("/presentations/%v/publish", presID), nil)
	if changed := job["result"].(map[string]any)["changed_dirs"].([]any); len(changed) != 1 || changed[0] != "Brand New Show" {
		t.Errorf("changed directories of the publish after the promotion: %v", changed)
	}
	if again, err := os.Readlink(link); err != nil || again != target {
		t.Fatalf("the published link moved at promotion: %q %v", again, err)
	}
	if nfo := readNFO(); !strings.Contains(nfo, `<uniqueid type="anidb" default="true">11827</uniqueid>`) {
		t.Fatalf("NFO after the promotion:\n%s", nfo)
	}
	if entries, _ := os.ReadDir(pubRoot); len(entries) != 2 {
		t.Errorf("show folders after the promotion: %d, want Naruto and Brand New Show", len(entries))
	}
	if ops := plan(); len(ops) != 0 {
		t.Fatalf("plan after the publish: %v", ops)
	}
	if p := published(); len(p) != 1 {
		t.Fatalf("the anime detail lost the published link at promotion: %v", p)
	}
	if v := h.mem.Violations(); len(v) != 0 {
		t.Fatalf("content access: %v", v)
	}
}

// TestRelaxedCSRF: only a positive cross-site signal is refused (ADR 0025).
func TestRelaxedCSRF(t *testing.T) {
	s := &Server{hosts: newHostPolicy(Config{BaseURL: "https://kura.example.org"})}
	session := &principal{Via: "session"}
	for _, c := range []struct {
		name    string
		host    string
		headers map[string]string
		ok      bool
	}{
		{"no headers", "kura", nil, true},
		{"same-origin", "kura", map[string]string{"Sec-Fetch-Site": "same-origin"}, true},
		{"same-site", "kura.lan", map[string]string{"Sec-Fetch-Site": "same-site"}, true},
		{"cross-site", "kura", map[string]string{"Sec-Fetch-Site": "cross-site"}, false},
		{"plain http by short name", "kura", map[string]string{"Origin": "http://kura"}, true},
		{"port rewritten by a proxy", "kura:8484", map[string]string{"Origin": "http://kura"}, true},
		{"host rewritten by a proxy", "127.0.0.1:8484", map[string]string{"Origin": "http://kura"}, true},
		{"LAN address", "192.168.1.5:8484", map[string]string{"Origin": "http://192.168.1.5:8484"}, true},
		{"Tailscale name", "kura", map[string]string{"Origin": "https://kura.tail1234.ts.net"}, true},
		{"Tailscale address", "kura", map[string]string{"Origin": "http://100.90.1.2"}, true},
		{"base URL", "10.0.0.2", map[string]string{"Origin": "https://kura.example.org"}, true},
		{"forwarded host", "10.0.0.2", map[string]string{"Origin": "https://media.example.net", "X-Forwarded-Host": "media.example.net"}, true},
		{"foreign public site", "kura", map[string]string{"Origin": "https://evil.example"}, false},
		{"foreign public address", "kura", map[string]string{"Origin": "http://203.0.113.9"}, false},
		{"null origin from a no-referrer page over plain http", "kura", map[string]string{"Origin": "null"}, true},
		{"null origin with same-origin fetch metadata", "kura", map[string]string{"Origin": "null", "Sec-Fetch-Site": "same-origin"}, true},
		{"null origin reported cross-site", "kura", map[string]string{"Origin": "null", "Sec-Fetch-Site": "cross-site"}, false},
		{"unparsable origin", "kura", map[string]string{"Origin": "::"}, false},
	} {
		r := httptest.NewRequest("POST", "http://"+c.host+"/api/v1/monitors", nil)
		r.Host = c.host
		for k, v := range c.headers {
			r.Header.Set(k, v)
		}
		if err := s.checkCSRF(r, session); (err == nil) != c.ok {
			t.Errorf("%s: %v, want ok=%v", c.name, err, c.ok)
		}
	}
	// An API key is never asked.
	r := httptest.NewRequest("POST", "http://kura/api/v1/monitors", nil)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	if err := s.checkCSRF(r, &principal{Via: "api_key"}); err != nil {
		t.Errorf("API key: %v", err)
	}
}
