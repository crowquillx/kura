package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/anilist"
	"github.com/crowquillx/kura/internal/anizip"
	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/artwork"
	"github.com/crowquillx/kura/internal/testfakes"
)

// TestAniListThroughTheAPI: the settings, the OAuth round trip as a
// browser makes it, a dry run, the sync job, the stored entries, the
// suggestions and the disconnect, against a fake AniList. The client
// secret, the code and the token never appear in an answer, the log or
// the event log.
func TestAniListThroughTheAPI(t *testing.T) {
	const base, secret, token = "https://kura.example", "anilist-client-secret-value", "anilist-access-token-value"
	const redirect = base + "/api/v1/anilist/oauth/callback"
	al := testfakes.NewAniList()
	t.Cleanup(al.Close)
	al.ClientID, al.ClientSecret, al.RedirectURI = "4242", secret, redirect
	al.Accounts[token] = testfakes.AniListAccount{ID: 7, Name: "viewer"}
	// Anime 239 of the fixture datasets, under an AniList ID they hold.
	naruto := testfakes.AniListMedia(20, "Naruto", "NARUTO", [3]int{2002, 10, 3}, "FINISHED")
	lost := testfakes.AniListMedia(990009, "Nowhere", "Doko ni mo", [3]int{2024, 1, 1}, "FINISHED")
	al.Media[20] = naruto
	al.Lists[7] = []map[string]any{testfakes.AniListList("Watching", "CURRENT", false, testfakes.AniListEntry(naruto, "CURRENT", 3), testfakes.AniListEntry(lost, "CURRENT", 0))}
	h := newHarness(t, harnessOptions{baseURL: base, appOptions: func(o *app.Options) {
		o.Metadata = app.MetadataServices{AniListEndpoint: al.URL, AniListAuthorizeURL: "https://anilist.example/api/v2/oauth/authorize", AniListTokenURL: al.URL + "/oauth/token",
			Tune: func(a *anilist.Client, _ *anizip.Client, _ *artwork.Cache) {
				a.HTTP.Sleep = func(context.Context, time.Duration) error { return nil }
			}}
	}})
	h.setupAndLogin()
	doc := h.want(h.do("GET", "/quality-profiles/default", nil), 200)
	profile := h.want(h.do("POST", "/quality-profiles", M{"name": "default", "document": doc.Body["document"]}), 201).Body["id"]

	// Before anything is configured.
	st := h.want(h.do("GET", "/settings/anilist", nil), 200)
	out, _ := st.Body["outbound"].(map[string]any)
	if st.Body["available"] != true || st.Body["connected"] != false || st.Body["client_secret_set"] != false || st.Body["redirect_uri"] != redirect ||
		out["enabled"] != false || out["available"] != false || out["reason"] == "" || st.Body["auto_monitor_sequels"] != false || st.Body["sync_interval_hours"] != float64(6) {
		t.Fatalf("initial settings: %s", st.Raw)
	}
	if r := h.do("POST", "/settings/anilist/connect", nil); r.Status != 409 || r.errCode() != "anilist_not_configured" {
		t.Errorf("connect without a client: %d %s", r.Status, r.Raw)
	}
	if r := h.do("POST", "/anilist/sync", M{"dry_run": true}); r.Status != 409 || r.errCode() != "anilist_not_connected" {
		t.Errorf("dry run without an account: %d %s", r.Status, r.Raw)
	}
	if r := h.do("POST", "/anilist/sync", nil); r.Status != 409 || r.errCode() != "anilist_not_connected" {
		t.Errorf("sync without an account: %d %s", r.Status, r.Raw)
	}
	// Outbound cannot be switched on, and says why.
	if r := h.do("PUT", "/settings/anilist", M{"outbound_enabled": true}); r.Status != 409 || r.errCode() != "outbound_unavailable" || !strings.Contains(string(r.Raw), "watch data") {
		t.Errorf("outbound: %d %s", r.Status, r.Raw)
	}
	if r := h.do("PUT", "/settings/anilist", M{"rules": M{"CURRENT": M{"action": "monitor"}}}); r.Status != 422 || !strings.Contains(string(r.Raw), "rules.CURRENT") {
		t.Errorf("a monitor rule without a profile: %d %s", r.Status, r.Raw)
	}
	put := h.want(h.do("PUT", "/settings/anilist", M{"client_id": "4242", "client_secret": secret,
		"rules": M{"CURRENT": M{"action": "monitor", "profile_id": profile, "mode": "all"}}}), 200)
	if put.Body["client_secret_set"] != true || put.Body["client_id"] != "4242" || strings.Contains(string(put.Raw), secret) {
		t.Fatalf("settings after the change: %s", put.Raw)
	}

	// The browser's round trip.
	start := h.want(h.do("POST", "/settings/anilist/connect", nil), 200)
	link, _ := url.Parse(start.Body["authorize_url"].(string))
	state := link.Query().Get("state")
	if link.Host != "anilist.example" || link.Query().Get("redirect_uri") != redirect || len(state) != 64 || start.Body["redirect_uri"] != redirect || strings.Contains(string(start.Raw), secret) {
		t.Fatalf("connect: %s", start.Raw)
	}
	noFollow := &http.Client{Jar: h.client.Jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	callback := func(c *http.Client, query url.Values) (int, string) {
		t.Helper()
		res, err := c.Get(h.ts.URL + Prefix + "/anilist/oauth/callback?" + query.Encode())
		h.must(err)
		res.Body.Close()
		return res.StatusCode, res.Header.Get("Location")
	}
	al.Codes["the-code"] = token
	// Without the administrator's session the callback is refused, state
	// or no state.
	if code, _ := callback(&http.Client{CheckRedirect: noFollow.CheckRedirect}, url.Values{"state": {state}, "code": {"the-code"}}); code != 401 {
		t.Fatalf("callback without a session: %d", code)
	}
	// A state this server did not issue.
	if code, loc := callback(noFollow, url.Values{"state": {strings.Repeat("a", 64)}, "code": {"the-code"}}); code != 303 || loc != "/settings/anilist?anilist=bad_state" {
		t.Fatalf("callback with a forged state: %d %s", code, loc)
	}
	if al.TokenRequests != 0 {
		t.Fatal("a refused callback reached the token endpoint")
	}
	if code, loc := callback(noFollow, url.Values{"error": {"access_denied"}}); code != 303 || loc != "/settings/anilist?anilist=denied" {
		t.Errorf("a declined authorization: %d %s", code, loc)
	}
	code, loc := callback(noFollow, url.Values{"state": {state}, "code": {"the-code"}})
	if code != 303 || loc != "/settings/anilist?anilist=connected" || strings.Contains(loc, "the-code") {
		t.Fatalf("callback: %d %s", code, loc)
	}
	if code, loc := callback(noFollow, url.Values{"state": {state}, "code": {"the-code"}}); code != 303 || loc != "/settings/anilist?anilist=bad_state" {
		t.Errorf("the same callback twice: %d %s", code, loc)
	}
	st = h.want(h.do("GET", "/settings/anilist", nil), 200)
	if st.Body["connected"] != true || st.Body["user"] != "viewer" || st.Body["inbound_enabled"] != true || st.Body["token_expires_at"] == "" ||
		strings.Contains(string(st.Raw), token) || strings.Contains(string(st.Raw), secret) || strings.Contains(string(st.Raw), "oauth_state") {
		t.Fatalf("settings once connected: %s", st.Raw)
	}

	// The dry run says what the sync would do, and does none of it.
	dry := h.want(h.do("POST", "/anilist/sync", M{"dry_run": true}), 200)
	create, _ := dry.Body["create"].([]any)
	unmapped, _ := dry.Body["unmapped"].([]any)
	if dry.Body["dry_run"] != true || len(create) != 1 || create[0].(map[string]any)["aid"] != float64(239) || create[0].(map[string]any)["mode"] != "all" ||
		len(unmapped) != 1 || unmapped[0].(map[string]any)["anilist_id"] != float64(990009) || dry.Body["stop"] == nil || dry.Body["skipped"] == nil {
		t.Fatalf("dry run: %s", dry.Raw)
	}
	if got := h.want(h.do("GET", "/monitors", nil), 200); got.Body["total"] != float64(0) {
		t.Fatal("the dry run created a monitor")
	}
	if got := h.want(h.do("GET", "/anilist/entries", nil), 200); got.Body["total"] != float64(0) {
		t.Error("the dry run stored entries")
	}
	job := h.want(h.do("POST", "/anilist/sync", nil), 202)
	if j := h.waitJob(job.Body["job_id"].(float64)); j["state"] != "succeeded" || j["kind"] != "anilist_sync" {
		t.Fatalf("sync job: %v", j)
	}
	monitors := items(h.want(h.do("GET", "/monitors", nil), 200))
	if len(monitors) != 1 || monitors[0]["aid"] != float64(239) || monitors[0]["mode"] != "all" {
		t.Fatalf("monitors after the sync: %v", monitors)
	}
	entries := h.want(h.do("GET", "/anilist/entries?mapped=false", nil), 200)
	if entries.Body["total"] != float64(1) || items(entries)[0]["title"] != "Nowhere" || len(items(entries)[0]["aids"].([]any)) != 0 {
		t.Errorf("unmapped entries: %s", entries.Raw)
	}
	if r := h.want(h.do("GET", "/anilist/entries?list=CURRENT&mapped=true", nil), 200); r.Body["total"] != float64(1) || items(r)[0]["mapped_by"] != "anilist" {
		t.Errorf("mapped entries: %s", r.Raw)
	}
	if r := h.do("GET", "/anilist/entries?list=watching", nil); r.Status != 422 {
		t.Errorf("an unknown list: %d", r.Status)
	}
	st = h.want(h.do("GET", "/settings/anilist", nil), 200)
	last, _ := st.Body["last_sync"].(map[string]any)
	if last["ok"] != true || last["created"] != float64(1) || last["unmapped"] != float64(1) || st.Body["rule_monitors"] != float64(1) {
		t.Errorf("last sync: %s", st.Raw)
	}
	sug := h.want(h.do("GET", "/anilist/suggestions", nil), 200)
	if sug.Body["items"] == nil || sug.Body["auto_monitor_sequels"] != false {
		t.Errorf("suggestions: %s", sug.Raw)
	}

	// Disconnecting keeps the monitor.
	off := h.want(h.do("POST", "/settings/anilist/disconnect", nil), 200)
	if off.Body["connected"] != false || off.Body["client_secret_set"] != true {
		t.Errorf("disconnect: %s", off.Raw)
	}
	if r := h.do("POST", "/settings/anilist/disconnect", nil); r.Status != 409 {
		t.Errorf("disconnecting twice: %d", r.Status)
	}
	if got := h.want(h.do("GET", "/monitors", nil), 200); got.Body["total"] != float64(1) {
		t.Error("disconnecting removed a monitor")
	}
	events := h.want(h.do("GET", "/events?limit=500", nil), 200)
	kinds := fmt.Sprint(events.Body["items"])
	for _, want := range []string{"anilist.connected", "anilist.synced", "anilist.disconnected"} {
		if !strings.Contains(kinds, want) {
			t.Errorf("no %s event", want)
		}
	}
	for _, leak := range []string{secret, token, "the-code", state} {
		if strings.Contains(string(events.Raw), leak) || strings.Contains(h.logs.String(), leak) {
			t.Errorf("%q is in the event log or the server log", leak)
		}
	}
}

// TestAniListNeedsBaseURL: without --base-url there is no address to send
// the browser back to.
func TestAniListNeedsBaseURL(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.setupAndLogin()
	st := h.want(h.do("GET", "/settings/anilist", nil), 200)
	if st.Body["redirect_uri"] != nil || st.Body["available"] != false {
		t.Errorf("settings without a base URL: %s", st.Raw)
	}
	if r := h.do("POST", "/settings/anilist/connect", nil); r.Status != 409 || r.errCode() != "base_url_required" {
		t.Errorf("connect without a base URL: %d %s", r.Status, r.Raw)
	}
}
