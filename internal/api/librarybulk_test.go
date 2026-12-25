package api

import (
	"fmt"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/testfakes"
)

// TestAiringReadsPartialEndDates: an end date may be only a year, or a year
// and a month; the anime is finished once that whole period is past.
func TestAiringReadsPartialEndDates(t *testing.T) {
	for end, want := range map[string]string{
		"": "airing", "2026-12-24": "finished", "2026-12-26": "airing",
		"2026-11": "finished", "2026-12": "airing", "2025": "finished", "2026": "airing",
	} {
		x := libraryExtras{today: "2026-12-25", merged: map[int]*library.Meta{1: {StartDate: "2020-01-05", EndDate: end}}}
		if got := x.airing(1); got != want {
			t.Errorf("end date %q: %s, want %s", end, got, want)
		}
	}
}

// TestLibraryFiltersAndBulkMonitors: the library list says whether each
// anime is monitored, whether it airs and when next, filters by those,
// and one request monitors, changes or searches many anime with a result
// for each.
func TestLibraryFiltersAndBulkMonitors(t *testing.T) {
	h, dec := syntheticHarness(t)
	day := func(d int) string { return time.Now().AddDate(0, 0, d).Format(dateLayout) }
	for i, name := range []string{"[SubsPlease] Kura no Shiro - 01 (1080p) [ABCD1234].mkv", "[SubsPlease] Kura no Shiro Zoku - 01 (1080p) [ABCD1235].mkv"} {
		c := byte('c' + i)
		aid := []int{testfakes.AIDShiro, testfakes.AIDShiroZoku}[i]
		dec.Torrent(hx(c), name, true, testfakes.FakeFile{Name: name, Size: 700 << 20})
		id := h.want(h.do("POST", "/acquisitions/handoff", M{"aid": aid, "magnet": magnetFor(c, name)}), 201).Body["acquisition_id"]
		h.waitImported("the episode to be imported", id)
	}
	h.seedAniDB(testfakes.AIDShiro, day(-30), "", map[domain.EpisodeRef]string{{AID: testfakes.AIDShiro, Kind: domain.KindRegular, Number: 4}: day(5), {AID: testfakes.AIDShiro, Kind: domain.KindRegular, Number: 3}: day(12)})
	h.seedAniDB(testfakes.AIDShiroZoku, "2019-01-01", "2019-03-30", nil)
	prof := h.defaultProfile()
	other := h.want(h.do("POST", "/quality-profiles", M{"name": "other", "document": h.want(h.do("GET", "/quality-profiles/default", nil), 200).Body["document"]}), 201).Body["id"]

	byAID := func(r response) map[float64]map[string]any {
		out := map[float64]map[string]any{}
		for _, it := range items(r) {
			out[it["aid"].(float64)] = it
		}
		return out
	}
	whole := h.want(h.do("GET", "/anime", nil), 200)
	if fmt.Sprint(whole.Body["types"]) != "[TV]" {
		t.Fatalf("types: %v", whole.Body["types"])
	}
	list := byAID(whole)
	shiro, zoku := list[float64(testfakes.AIDShiro)], list[float64(testfakes.AIDShiroZoku)]
	if shiro["monitor"] != nil || shiro["airing"] != "airing" || shiro["next_air_date"] != day(5) || zoku["airing"] != "finished" || zoku["next_air_date"] != nil {
		t.Fatalf("extras: %v / %v", shiro, zoku)
	}

	// Monitor both, one of them unknown to the datasets.
	r := h.want(h.do("POST", "/monitors/bulk", M{"aids": []int{testfakes.AIDShiro, testfakes.AIDShiroZoku, 999999}, "action": "monitor", "profile_id": prof, "mode": "missing"}), 200)
	if r.Body["succeeded"] != float64(2) || r.Body["failed"] != float64(1) {
		t.Fatalf("monitor: %s", r.Raw)
	}
	res := r.Body["results"].([]any)
	if res[0].(map[string]any)["code"] != "created" || res[2].(map[string]any)["code"] != "validation_failed" || res[2].(map[string]any)["ok"] != false {
		t.Fatalf("results: %v", res)
	}
	if again := h.want(h.do("POST", "/monitors/bulk", M{"aids": []int{testfakes.AIDShiro}, "action": "monitor", "profile_id": prof}), 200); again.Body["results"].([]any)[0].(map[string]any)["code"] != "unchanged" {
		t.Fatalf("again: %s", again.Raw)
	}
	h.want(h.do("POST", "/monitors/bulk", M{"aids": []int{testfakes.AIDShiroZoku}, "action": "set_profile", "profile_id": other}), 200)
	h.want(h.do("POST", "/monitors/bulk", M{"aids": []int{testfakes.AIDShiroZoku}, "action": "set_mode", "mode": "all"}), 200)
	h.want(h.do("POST", "/monitors/bulk", M{"aids": []int{testfakes.AIDShiro}, "action": "unmonitor"}), 200)

	list = byAID(h.want(h.do("GET", "/anime", nil), 200))
	zm := list[float64(testfakes.AIDShiroZoku)]["monitor"].(map[string]any)
	if zm["profile_id"] != other || zm["mode"] != "all" || zm["enabled"] != true || list[float64(testfakes.AIDShiro)]["monitor"].(map[string]any)["enabled"] != false {
		t.Fatalf("after bulk: %v / %v", zm, list[float64(testfakes.AIDShiro)]["monitor"])
	}
	for q, want := range map[string][]int{
		"monitored=true":                    {testfakes.AIDShiroZoku},
		"monitored=false":                   {testfakes.AIDShiro},
		fmt.Sprintf("profile_id=%v", other): {testfakes.AIDShiroZoku},
		"airing=finished":                   {testfakes.AIDShiroZoku},
		"airing=airing&incomplete=true":     {testfakes.AIDShiro},
		"type=tv":                           {testfakes.AIDShiro, testfakes.AIDShiroZoku},
		"type=Movie":                        {},
	} {
		got := byAID(h.want(h.do("GET", "/anime?"+q, nil), 200))
		if len(got) != len(want) {
			t.Errorf("%s: %d anime, want %v", q, len(got), want)
		}
		for _, aid := range want {
			if got[float64(aid)] == nil {
				t.Errorf("%s: %d missing", q, aid)
			}
		}
	}

	// Search: queued for a monitor that is on, refused for one that is off
	// and for an anime without one.
	s := h.want(h.do("POST", "/monitors/bulk", M{"aids": []int{testfakes.AIDShiroZoku, testfakes.AIDShiro, testfakes.AIDNagai}, "action": "search"}), 200)
	codes := []any{}
	for _, x := range s.Body["results"].([]any) {
		codes = append(codes, x.(map[string]any)["code"])
	}
	if fmt.Sprint(codes) != "[queued monitor_disabled not_monitored]" {
		t.Fatalf("search: %v", codes)
	}
	for _, bad := range []M{{"aids": []int{}, "action": "monitor"}, {"aids": []int{1, 1}, "action": "unmonitor"}, {"aids": []int{1}, "action": "explode"},
		{"aids": []int{1}, "action": "monitor"}, {"aids": []int{1}, "action": "set_mode", "mode": "sometimes"}, {"aids": []int{1}, "action": "set_profile", "profile_id": 9999}} {
		if r := h.do("POST", "/monitors/bulk", bad); r.Status != 422 {
			t.Errorf("%v: %d", bad, r.Status)
		}
	}
	if r := h.do("GET", "/anime?airing=sometimes", nil); r.Status != 422 {
		t.Errorf("airing: %d", r.Status)
	}
}
