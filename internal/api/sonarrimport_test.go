package api

import (
	"fmt"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/testfakes"
)

func importRows(t *testing.T, r response) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, row := range r.Body["rows"].([]any) {
		m := row.(map[string]any)
		out[m["key"].(string)] = m
	}
	return out
}

// TestSonarrImport previews and applies an import of the fake's synthetic
// series: the filters, a profile synced from Sonarr and one chosen for the
// import, the ownership guard, unmapped series, and an apply that creates
// only what is still new. Sonarr is only read.
func TestSonarrImport(t *testing.T) {
	h, _, profile := sonarrHarness(t)
	fake := testfakes.NewSonarr("sonarr-key-0123456789")
	t.Cleanup(fake.Close)
	src := h.want(h.do("POST", "/arr-sources", M{"name": "sonarr", "base_url": fake.Server.URL, "api_key": fake.APIKey}), 201).Body["id"].(float64)
	preview := func(body M) response {
		t.Helper()
		return h.do("POST", fmt.Sprintf("/arr-sources/%.0f/import/preview", src), body)
	}

	// No Kura profile is synced from Sonarr's yet.
	p := h.want(preview(nil), 200)
	rows := importRows(t, p)
	if p.Body["series"] != float64(4) || p.Body["considered"] != float64(3) || len(rows) != 4 {
		t.Fatalf("preview: %s", p.Raw)
	}
	for key, want := range map[string]string{"11:800001": "owned_elsewhere", "11:800002": "no_profile", "12:800003": "no_profile", "13:0": "unmapped"} {
		if rows[key]["status"] != want {
			t.Errorf("%s: %v, want %s", key, rows[key], want)
		}
	}
	if strings.Contains(string(p.Raw), fake.APIKey) || strings.Contains(string(p.Raw), "/tv/") {
		t.Fatalf("the preview holds the key or a Sonarr path: %s", p.Raw)
	}

	// A profile synced from the instance's profile is taken for its series.
	h.want(h.do("POST", "/quality-profiles/from-arr", M{"source": "sonarr"}), 201)
	rows = importRows(t, h.want(preview(nil), 200))
	shiro, nagai := rows["11:800002"], rows["12:800003"]
	if shiro["status"] != "new" || shiro["suggested"] != true || shiro["mode"] != "all" || shiro["profile_name"] != "Anime Remux" ||
		fmt.Sprint(shiro["seasons"]) != "[2]" || fmt.Sprint(shiro["monitored_seasons"]) != "[1 2]" {
		t.Errorf("a monitored season: %v", shiro)
	}
	if nagai["status"] != "new" || nagai["suggested"] != false || nagai["mode"] != "none" {
		t.Errorf("an unmonitored series: %v", nagai)
	}

	// A profile chosen for the import fills the rows no sync covers.
	fake.SetSeries(func() []map[string]any {
		s, _ := testfakes.SonarrSeries()
		s[1]["qualityProfileId"] = 99
		return s
	}())
	rows = importRows(t, h.want(preview(M{"profile_id": profile, "mode": "missing"}), 200))
	if rows["12:800003"]["profile_id"] != profile || rows["11:800002"]["mode"] != "missing" {
		t.Errorf("chosen profile and mode: %v / %v", rows["12:800003"], rows["11:800002"])
	}

	// Filters.
	if r := h.want(preview(M{"filter": "all"}), 200); r.Body["considered"] != float64(4) || importRows(t, r)["14:0"]["status"] != "unmapped" {
		t.Errorf("filter all: %s", r.Raw)
	}
	if r := h.want(preview(M{"tag": "ANIME"}), 200); r.Body["considered"] != float64(2) {
		t.Errorf("tag: %s", r.Raw)
	}
	if r := preview(M{"tag": "nope"}); r.Status != 422 {
		t.Errorf("an unknown tag: %d %s", r.Status, r.Raw)
	}
	if r := preview(M{"mode": "selected"}); r.Status != 422 {
		t.Errorf("mode selected: %d %s", r.Status, r.Raw)
	}
	if mons := items(h.want(h.do("GET", "/monitors", nil), 200)); len(mons) != 0 {
		t.Fatalf("a preview wrote monitors: %v", mons)
	}

	// Apply: only rows that are still new.
	apply := func(body M) response {
		t.Helper()
		return h.do("POST", fmt.Sprintf("/arr-sources/%.0f/import", src), body)
	}
	if r := apply(M{"keys": []string{}}); r.Status != 422 {
		t.Errorf("no keys: %d", r.Status)
	}
	res := h.want(apply(M{"profile_id": profile, "keys": []string{"11:800002", "11:800001", "12:800003", "13:0", "99:1"}}), 200)
	if res.Body["created"] != float64(2) || fmt.Sprint(res.Body["skipped"]) != "[11:800001 13:0 99:1]" {
		t.Fatalf("apply: %s", res.Raw)
	}
	mons, err := h.rt.Store.Q().ListMonitorsByOrigin(h.ctx, db.ListMonitorsByOriginParams{Origin: app.OriginSonarrImport, OriginRef: "sonarr:sonarr:11"})
	h.must(err)
	if len(mons) != 1 || mons[0].AnidbAid != 800002 || mons[0].Mode != "all" {
		t.Fatalf("monitors of series 11: %+v", mons)
	}
	m3, err := h.rt.Store.Q().GetMonitorByAID(h.ctx, 800003)
	h.must(err)
	if m3.Mode != "none" || m3.Origin != app.OriginSonarrImport || m3.ProfileID != int64(profile) {
		t.Fatalf("the unmonitored series' anime: %+v", m3)
	}
	rows = importRows(t, h.want(preview(nil), 200))
	if rows["11:800002"]["status"] != "already_monitored" {
		t.Errorf("after the apply: %v", rows["11:800002"])
	}
	// Applying again creates nothing.
	if again := h.want(apply(M{"keys": []string{"11:800002"}}), 200); again.Body["created"] != float64(0) {
		t.Errorf("a second apply: %s", again.Raw)
	}
	if fake.Calls("/api/v3/series") == 0 {
		t.Fatal("the fake was not read")
	}
}
