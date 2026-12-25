package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/arr"
	"github.com/crowquillx/kura/internal/quality"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/testfakes"
)

func arrHarness(t *testing.T) (*harness, *testfakes.Sonarr) {
	t.Helper()
	fake := testfakes.NewSonarr("sonarr-key-0123456789")
	t.Cleanup(fake.Close)
	h := newHarness(t, harnessOptions{appOptions: func(o *app.Options) {
		o.TuneArr = func(c *arr.Client) {
			c.HTTP().Sleep = func(context.Context, time.Duration) error { return nil }
		}
	}})
	t.Cleanup(h.close)
	h.setupAndLogin()
	return h, fake
}

func storedProfile(h *harness, id float64) quality.Profile {
	h.t.Helper()
	row, err := h.rt.Store.Q().GetQualityProfile(h.ctx, int64(id))
	h.must(err)
	p, err := quality.ParseProfile([]byte(row.Document))
	h.must(err)
	return p
}

// TestArrSyncFlow registers a Sonarr instance, makes a profile from its
// quality profile, and follows the profile through syncs that change it,
// find nothing new, and fail.
func TestArrSyncFlow(t *testing.T) {
	h, fake := arrHarness(t)

	// The source: the key is write-only and sealed.
	bad := h.do("POST", "/arr-sources", M{"name": "sonarr", "kind": "radarr", "base_url": fake.Server.URL, "api_key": fake.APIKey})
	if bad.Status != 422 || !strings.Contains(string(bad.Raw), "Radarr") {
		t.Fatalf("a radarr source: %d %s", bad.Status, bad.Raw)
	}
	src := h.want(h.do("POST", "/arr-sources", M{"name": "sonarr", "base_url": fake.Server.URL + "/", "api_key": fake.APIKey, "profile": "Anime Remux"}), 201)
	if strings.Contains(string(src.Raw), fake.APIKey) || src.Body["api_key_set"] != true || src.Body["base_url"] != fake.Server.URL {
		t.Fatalf("source: %s", src.Raw)
	}
	srcID := src.Body["id"].(float64)
	row, err := h.rt.Store.Q().GetArrSource(h.ctx, int64(srcID))
	h.must(err)
	if row.ApiKey == fake.APIKey || row.ApiKey == "" {
		t.Fatalf("the stored key is not sealed: %q", row.ApiKey)
	}
	test := h.want(h.do("POST", fmt.Sprintf("/arr-sources/%.0f/test", srcID), nil), 200)
	if test.Body["ok"] != true || test.Body["app_name"] != "Sonarr" || fmt.Sprint(test.Body["profiles"]) != "[Anime Remux]" {
		t.Fatalf("test: %s", test.Raw)
	}

	// A dry run stores nothing.
	dry := h.want(h.do("POST", "/quality-profiles/from-arr", M{"source": "sonarr", "dry_run": true}), 200)
	if dry.Body["profile"] != nil || len(items(h.want(h.do("GET", "/quality-profiles", nil), 200))) != 0 {
		t.Fatalf("dry run: %s", dry.Raw)
	}
	created := h.want(h.do("POST", "/quality-profiles/from-arr", M{"source": "sonarr"}), 201)
	prof := created.Body["profile"].(map[string]any)
	id := prof["id"].(float64)
	res := created.Body["result"].(map[string]any)
	diff := res["diff"].(map[string]any)
	if prof["name"] != "Anime Remux" || diff["first"] != true || diff["formats"] != float64(32) || len(diff["skipped"].([]any)) != 0 {
		t.Fatalf("created: %v / %v", prof["name"], diff)
	}
	sync := prof["arr_sync"].(map[string]any)
	if sync["source"] != "sonarr" || sync["state"] != "ok" || sync["last_success_at"] == nil {
		t.Fatalf("arr_sync: %v", sync)
	}
	p := storedProfile(h, id)
	if p.Arr == nil || p.Arr.MinFormatScore != 100 || p.Arr.CutoffFormatScore != 32000 || p.Arr.Source.Instance != "sonarr" || p.Arr.Source.ProfileID != 7 ||
		p.Arr.Source.URL != fake.Server.URL || len(p.Arr.Source.Hash) != 64 || !p.Arr.UpgradeAllowed {
		t.Fatalf("section: %+v", p.Arr.Source)
	}
	if doc, _ := json.Marshal(p); strings.Contains(string(doc), fake.APIKey) {
		t.Fatal("the profile document holds the API key")
	}
	// Kura's typed fields are the defaults.
	if len(p.Audio.RequiredLanguages) != 1 || p.ForeignRelease != quality.ForeignReject || p.SeaDex != quality.SeaDexPrefer {
		t.Fatalf("typed fields: %+v", p)
	}

	// The explanation names the formats and their scores.
	ex := h.want(h.do("POST", fmt.Sprintf("/quality-profiles/%.0f/explain", id), M{"title": "[sam] Kura no Shiro - 01 [BD 1080p] [Dual Audio]"}), 200)
	dec := ex.Body["decision"].(map[string]any)
	ad := dec["arr"].(map[string]any)
	if dec["accepted"] != true || ad["quality"] != "Bluray-1080p" || ad["format_score"] != float64(1700) || len(ad["formats"].([]any)) != 2 {
		t.Fatalf("explain: %v", ad)
	}
	ex = h.want(h.do("POST", fmt.Sprintf("/quality-profiles/%.0f/explain", id), M{"title": "[sam] Kura no Shiro - 01 [BD 1080p AV1]"}), 200)
	rej := ex.Body["decision"].(map[string]any)["rejections"].([]any)[0].(map[string]any)
	if rej["code"] != "format_rejected" || !strings.Contains(rej["detail"].(string), `"AV1"`) {
		t.Fatalf("explain AV1: %v", rej)
	}

	// Saving the typed fields from a client that does not send the section
	// keeps it.
	p.Arr = nil
	p.Size.MaxMBPerEpisode = 9000
	put := h.want(h.do("PUT", fmt.Sprintf("/quality-profiles/%.0f", id), M{"name": "Anime Remux", "document": p}), 200)
	if put.Body["arr_sync"] == nil {
		t.Fatalf("put: %s", put.Raw)
	}
	if p = storedProfile(h, id); p.Arr == nil || len(p.Arr.Formats) != 32 || p.Size.MaxMBPerEpisode != 9000 {
		t.Fatal("the section did not survive a save of the typed fields")
	}

	// Nothing changed at the instance: nothing is stored.
	again := h.want(h.do("POST", fmt.Sprintf("/quality-profiles/%.0f/sync-arr", id), nil), 200)
	res = again.Body["result"].(map[string]any)
	if res["stored"] != false || res["diff"].(map[string]any)["changed"] != false {
		t.Fatalf("second sync: %v", res)
	}

	// The instance changes: a score, the minimum, a new format, one that
	// does not compile, one Kura cannot evaluate, and one removed.
	fake.SetScore("Anime BD Tier 01", 1700)
	fake.SetProfile("minFormatScore", 150)
	fake.AddFormat(900, "Kura Test", `\bKuraTest\b`, 7)
	fake.AddFormat(901, "Broken", `(?<open`, -100000)
	fake.AddFormatSpec(902, "Sized", "SizeSpecification", 5, 50)
	fake.RemoveFormat("Multi-Sub")
	dry = h.want(h.do("POST", fmt.Sprintf("/quality-profiles/%.0f/sync-arr", id), M{"dry_run": true}), 200)
	if storedProfile(h, id).Arr.MinFormatScore != 100 || dry.Body["result"].(map[string]any)["stored"] != false {
		t.Fatal("a dry run stored the change")
	}
	changed := h.want(h.do("POST", fmt.Sprintf("/quality-profiles/%.0f/sync-arr", id), nil), 200)
	res = changed.Body["result"].(map[string]any)
	diff = res["diff"].(map[string]any)
	summary := fmt.Sprint(res["summary"])
	for _, want := range []string{"formats added (1): Kura Test", "formats removed (1): Multi-Sub", "score of Anime BD Tier 01: 1600 -> 1700", "min format score 100 -> 150",
		"skipped Broken (score -100000)", "does not compile", "skipped Sized (score 50)", "SizeSpecification"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary lacks %q:\n%s", want, strings.Join(strings.Split(summary, " skipped"), "\n skipped"))
		}
	}
	if res["stored"] != true || len(diff["skipped"].([]any)) != 2 {
		t.Fatalf("changed sync: %v", diff)
	}
	p = storedProfile(h, id)
	if p.Arr.MinFormatScore != 150 || len(p.Arr.Skipped) != 2 || p.Arr.Skipped[0].Name != "Broken" || p.Size.MaxMBPerEpisode != 9000 {
		t.Fatalf("after the change: min %d, skipped %+v", p.Arr.MinFormatScore, p.Arr.Skipped)
	}
	events := h.want(h.do("GET", "/events?kind=quality_profile.arr_synced", nil), 200)
	if n := len(items(events)); n != 2 {
		t.Fatalf("%d arr_synced events, want 2 (the creation and the change)", n)
	}

	// The scheduled job: a failing instance keeps the last good copy, is
	// visible in the profile and in health, and does not fail health.
	h.must(h.rt.SetSettingText(h.ctx, app.SettingArrSyncHours, "24"))
	schedules, err := h.rt.Schedules(h.ctx)
	h.must(err)
	found := false
	for _, s := range schedules {
		found = found || (s.Kind == app.KindArrSync && s.Every == 24*time.Hour)
	}
	if !found {
		t.Fatal("no arr_sync schedule while a profile is linked")
	}
	fake.Fail(500)
	jobID, _, err := h.rt.EnqueueArrSync(h.ctx)
	h.must(err)
	job := h.waitJob(float64(jobID))
	result := job["result"].(map[string]any)
	if job["state"] != "succeeded" || result["failed"] != float64(1) || !strings.Contains(fmt.Sprint(result["errors"]), "HTTP 500") {
		t.Fatalf("job: %v", job)
	}
	got := h.want(h.do("GET", fmt.Sprintf("/quality-profiles/%.0f", id), nil), 200)
	sync = got.Body["arr_sync"].(map[string]any)
	if sync["state"] != "failing" || !strings.Contains(sync["last_error"].(string), "HTTP 500") || sync["last_success_at"] == nil {
		t.Fatalf("arr_sync after a failure: %v", sync)
	}
	if after := storedProfile(h, id); after.Arr.Source.Hash != p.Arr.Source.Hash {
		t.Fatal("a failed sync changed the section")
	}
	health := h.want(h.do("GET", "/health", nil), 200)
	if a := health.Body["arr"].(map[string]any); health.Body["status"] != "ok" || a["failing"] != float64(1) || a["synced_profiles"] != float64(1) {
		t.Fatalf("health: %s", health.Raw)
	}
	if n := len(items(h.want(h.do("GET", "/events?kind=quality_profile.arr_sync_failed", nil), 200))); n != 1 {
		t.Fatalf("%d arr_sync_failed events", n)
	}
	fake.Fail(0)
	fake.SetScore("Anime BD Tier 01", 1600)
	jobID, _, err = h.rt.EnqueueArrSync(h.ctx)
	h.must(err)
	if result = h.waitJob(float64(jobID))["result"].(map[string]any); result["changed"] != float64(1) || result["failed"] != float64(0) {
		t.Fatalf("job after recovery: %v", result)
	}
	if s := h.want(h.do("GET", fmt.Sprintf("/quality-profiles/%.0f", id), nil), 200).Body["arr_sync"].(map[string]any); s["state"] != "ok" || s["last_error"] != "" {
		t.Fatalf("arr_sync after recovery: %v", s)
	}

	// A refused key is a 502 that says so, without the key.
	h.want(h.do("PATCH", fmt.Sprintf("/arr-sources/%.0f", srcID), M{"api_key": "wrong-key-wrong-key"}), 200)
	refused := h.do("POST", fmt.Sprintf("/quality-profiles/%.0f/sync-arr", id), nil)
	if refused.Status != 502 || refused.errCode() != "arr_auth" || strings.Contains(string(refused.Raw), "wrong-key") {
		t.Fatalf("refused key: %d %s", refused.Status, refused.Raw)
	}
	h.want(h.do("PATCH", fmt.Sprintf("/arr-sources/%.0f", srcID), M{"api_key": fake.APIKey}), 200)

	// A linked source cannot be deleted; unlinking with remove goes back
	// to Kura's own model.
	if r := h.do("DELETE", fmt.Sprintf("/arr-sources/%.0f", srcID), nil); r.Status != 409 || r.errCode() != "arr_source_in_use" {
		t.Fatalf("delete a linked source: %d %s", r.Status, r.Raw)
	}
	un := h.want(h.do("DELETE", fmt.Sprintf("/quality-profiles/%.0f/arr-link?remove=true", id), nil), 200)
	if un.Body["arr_sync"] != nil || storedProfile(h, id).Arr != nil {
		t.Fatalf("unlink: %s", un.Raw[:200])
	}
	h.want(h.do("DELETE", fmt.Sprintf("/arr-sources/%.0f", srcID), nil), 204)

	// Converting an existing profile keeps its typed fields.
	h.want(h.do("POST", "/arr-sources", M{"name": "sonarr", "base_url": fake.Server.URL, "api_key": fake.APIKey}), 201)
	conv := h.want(h.do("POST", fmt.Sprintf("/quality-profiles/%.0f/sync-arr", id), M{"source": "sonarr", "arr_profile": "7"}), 200)
	if conv.Body["result"].(map[string]any)["stored"] != true {
		t.Fatalf("convert: %s", conv.Raw[:300])
	}
	if p = storedProfile(h, id); p.Arr == nil || p.Size.MaxMBPerEpisode != 9000 {
		t.Fatal("the conversion lost a typed field or stored no section")
	}
	if r := h.do("POST", fmt.Sprintf("/quality-profiles/%.0f/sync-arr", id), M{"arr_profile": "No Such"}); r.Status != 502 || r.errCode() != "arr_not_found" ||
		!strings.Contains(string(r.Raw), "Anime Remux") {
		t.Fatalf("an unknown profile: %d %s", r.Status, r.Raw)
	}
	if fake.Calls("/api/v3/customformat") == 0 {
		t.Fatal("the fake was never asked for the custom formats")
	}
}

// TestArrSyncKeepsAnEditMadeDuringTheFetch: a profile saved while the sync
// waits for Sonarr keeps its new name and fields, SeaDex mapping included.
func TestArrSyncKeepsAnEditMadeDuringTheFetch(t *testing.T) {
	h, fake := arrHarness(t)
	var during atomic.Pointer[func()]
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if edit := during.Swap(nil); edit != nil {
			(*edit)()
		}
		fake.Server.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(slow.Close)
	h.want(h.do("POST", "/arr-sources", M{"name": "sonarr", "base_url": slow.URL, "api_key": fake.APIKey, "profile": "Anime Remux"}), 201)
	id := h.want(h.do("POST", "/quality-profiles/from-arr", M{"source": "sonarr"}), 201).Body["profile"].(map[string]any)["id"].(float64)

	fake.SetProfile("minFormatScore", 150)
	p := storedProfile(h, id)
	p.Size.MaxMBPerEpisode = 9000
	p.Arr.SeaDex.Best = []string{"Kura Best"}
	doc, err := json.Marshal(p)
	h.must(err)
	edit := func() {
		if _, err := h.rt.Store.Q().UpdateQualityProfile(h.ctx, db.UpdateQualityProfileParams{Name: "Renamed", SchemaVersion: int64(p.SchemaVersion),
			Document: string(doc), UpdatedAt: h.rt.Store.Now(), ID: int64(id)}); err != nil {
			t.Error(err)
		}
	}
	during.Store(&edit)
	res := h.want(h.do("POST", fmt.Sprintf("/quality-profiles/%.0f/sync-arr", id), nil), 200).Body["result"].(map[string]any)
	if res["stored"] != true || res["profile"] != "Renamed" {
		t.Errorf("sync: %v", res)
	}
	row, err := h.rt.Store.Q().GetQualityProfile(h.ctx, int64(id))
	h.must(err)
	got := storedProfile(h, id)
	if row.Name != "Renamed" || got.Size.MaxMBPerEpisode != 9000 || strings.Join(got.Arr.SeaDex.Best, ",") != "Kura Best" || got.Arr.MinFormatScore != 150 {
		t.Fatalf("after the sync: name %q, max size %v, SeaDex %+v, min score %d", row.Name, got.Size.MaxMBPerEpisode, got.Arr.SeaDex, got.Arr.MinFormatScore)
	}
}

// TestArrSyncDoesNotRelink: a profile unlinked while its sync waits for
// Sonarr stays unlinked and unchanged.
func TestArrSyncDoesNotRelink(t *testing.T) {
	h, fake := arrHarness(t)
	var during atomic.Pointer[func()]
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if act := during.Swap(nil); act != nil {
			(*act)()
		}
		fake.Server.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(slow.Close)
	h.want(h.do("POST", "/arr-sources", M{"name": "sonarr", "base_url": slow.URL, "api_key": fake.APIKey, "profile": "Anime Remux"}), 201)
	id := h.want(h.do("POST", "/quality-profiles/from-arr", M{"source": "sonarr"}), 201).Body["profile"].(map[string]any)["id"].(float64)

	fake.SetProfile("minFormatScore", 150)
	unlink := func() {
		if err := h.rt.UnlinkArrProfile(h.ctx, int64(id), true); err != nil {
			t.Error(err)
		}
	}
	during.Store(&unlink)
	if res := h.do("POST", fmt.Sprintf("/quality-profiles/%.0f/sync-arr", id), nil); res.Status != 409 {
		t.Errorf("a sync of a profile unlinked under it: %d %v", res.Status, res.Body)
	}
	links, err := h.rt.ArrLinks(h.ctx)
	h.must(err)
	if len(links) != 0 || storedProfile(h, id).Arr != nil {
		t.Fatalf("linked again: %+v", links)
	}
}
