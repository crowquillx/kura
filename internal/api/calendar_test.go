package api

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/testfakes"
)

// TestCalendarThroughTheAPI: episodes of the library's and the monitored
// anime with a stored air date in the range, with what the library has of
// each; the same as iCal for a key limited to read:calendar.
func TestCalendarThroughTheAPI(t *testing.T) {
	h, dec := syntheticHarness(t)
	day := func(d int) string { return time.Now().AddDate(0, 0, d).Format(dateLayout) }
	ep1 := "[SubsPlease] Kura no Shiro - 01 (1080p) [ABCD1234].mkv"
	dec.Torrent(hx('c'), ep1, true, testfakes.FakeFile{Name: ep1, Size: 700 << 20})
	id := h.want(h.do("POST", "/acquisitions/handoff", M{"aid": testfakes.AIDShiro, "magnet": magnetFor('c', ep1)}), 201).Body["acquisition_id"]
	h.waitImported("the episode to be imported", id)
	r := func(aid, n int) domain.EpisodeRef {
		return domain.EpisodeRef{AID: aid, Kind: domain.KindRegular, Number: n}
	}
	h.seedAirDates(testfakes.AIDShiro, map[domain.EpisodeRef]string{r(testfakes.AIDShiro, 1): day(-7), r(testfakes.AIDShiro, 2): day(-1), r(testfakes.AIDShiro, 3): day(7), r(testfakes.AIDShiro, 4): day(40)})
	h.seedAirDates(testfakes.AIDNagai, map[domain.EpisodeRef]string{r(testfakes.AIDNagai, 1): day(-2)})
	rng := "/calendar?start=" + day(-10) + "&end=" + day(10)

	// Nagai is neither in the library nor monitored: not on the calendar.
	got := h.want(h.do("GET", rng, nil), 200)
	status := map[string]string{}
	for _, it := range items(got) {
		status[fmt.Sprintf("%v:%v", it["aid"], it["number"])] = it["status"].(string)
		if it["air_time"] != nil || it["anime_id"] == nil || it["monitored"] != false {
			t.Fatalf("item: %v", it)
		}
	}
	want := map[string]string{"800001:1": "have", "800001:2": "missing", "800001:3": "not_aired"}
	if fmt.Sprint(status) != fmt.Sprint(want) || got.Body["today"] != day(0) {
		t.Fatalf("calendar: %v (today %v)", status, got.Body["today"])
	}
	if first := items(got)[0]; first["air_date"] != day(-7) || first["label"] != "1" {
		t.Fatalf("not oldest first: %v", first)
	}

	prof := h.defaultProfile()
	mon := h.want(h.do("POST", "/monitors", M{"aid": testfakes.AIDNagai, "mode": "missing", "profile_id": prof}), 201).Body["id"]
	only := h.want(h.do("GET", rng+"&monitored_only=true", nil), 200)
	if len(items(only)) != 1 || items(only)[0]["aid"] != float64(testfakes.AIDNagai) || items(only)[0]["monitored"] != true || items(only)[0]["anime_id"] != nil || items(only)[0]["status"] != "missing" {
		t.Fatalf("monitored only: %s", only.Raw)
	}
	if all := h.want(h.do("GET", rng, nil), 200); all.Body["total"] != float64(4) {
		t.Fatalf("after monitoring: %s", all.Raw)
	}
	h.want(h.do("PATCH", fmt.Sprintf("/monitors/%v", mon), M{"enabled": false}), 200)
	if r := h.want(h.do("GET", rng+"&monitored_only=true", nil), 200); len(items(r)) != 0 {
		t.Fatalf("monitored only, with the monitor switched off: %s", r.Raw)
	}
	h.want(h.do("PATCH", fmt.Sprintf("/monitors/%v", mon), M{"enabled": true}), 200)

	for _, bad := range []string{"/calendar", "/calendar?start=" + day(0), "/calendar?start=" + day(0) + "&end=" + day(-1), "/calendar?start=2026-01-01&end=2027-01-02", "/calendar?start=yesterday&end=" + day(0)} {
		if r := h.do("GET", bad, nil); r.Status != 422 {
			t.Errorf("%s: %d", bad, r.Status)
		}
	}

	// iCal: a key in the address only when it is limited to read:calendar.
	cal := h.want(h.do("POST", "/auth/api-keys", M{"name": "calendar", "scopes": []string{ScopeReadCalendar}}), 201).Body["key"].(string)
	full := h.want(h.do("POST", "/auth/api-keys", M{"name": "script"}), 201).Body["key"].(string)
	mapping := h.want(h.do("POST", "/auth/api-keys", M{"name": "plugin", "scopes": []string{ScopeReadMapping}}), 201).Body["key"].(string)
	bare := &http.Client{Timeout: 10 * time.Second}
	ics := h.doWith(bare, "GET", "/calendar.ics?api_key="+url.QueryEscape(cal), nil, noOrigin())
	if ics.Status != 200 || !strings.HasPrefix(ics.Header.Get("Content-Type"), "text/calendar") {
		t.Fatalf("ics: %d %s", ics.Status, ics.Raw)
	}
	body := string(ics.Raw)
	for _, s := range []string{"BEGIN:VCALENDAR\r\n", "UID:kura-anidb-800001-R-1\r\n", "DTSTART;VALUE=DATE:" + strings.ReplaceAll(day(-7), "-", "") + "\r\n", "DESCRIPTION:AniDB 800001\\, episode 1. In the library.\r\n", "END:VCALENDAR\r\n"} {
		if !strings.Contains(body, s) {
			t.Errorf("ics lacks %q:\n%s", s, body)
		}
	}
	// The default range, 30 days back and 120 ahead, holds all five.
	if strings.Count(body, "BEGIN:VEVENT") != 5 {
		t.Errorf("ics events: %d\n%s", strings.Count(body, "BEGIN:VEVENT"), body)
	}
	for name, key := range map[string]string{"full": full, "mapping": mapping} {
		if r := h.doWith(bare, "GET", "/calendar.ics?api_key="+url.QueryEscape(key), nil, noOrigin()); r.Status != 403 || r.errCode() != "key_not_for_address" {
			t.Errorf("%s key in the address: %d %s", name, r.Status, r.Raw)
		}
	}
	if r := h.doWith(bare, "GET", "/calendar.ics?api_key=kura_nonsense", nil, noOrigin()); r.Status != 401 {
		t.Errorf("a bad key: %d", r.Status)
	}
	// Only the route that allows it reads the address.
	if r := h.doWith(bare, "GET", rng+"&api_key="+url.QueryEscape(cal), nil, noOrigin()); r.Status != 401 {
		t.Errorf("key in the address of /calendar: %d", r.Status)
	}
	if r := h.doWith(bare, "GET", rng, nil, withHeader(apiKeyHeader, cal), noOrigin()); r.Status != 200 {
		t.Errorf("calendar key in the header: %d %s", r.Status, r.Raw)
	}
	if r := h.doWith(bare, "GET", "/wanted", nil, withHeader(apiKeyHeader, cal), noOrigin()); r.Status != 403 {
		t.Errorf("calendar key on /wanted: %d", r.Status)
	}
	if strings.Contains(h.logs.String(), cal) {
		t.Error("the access log holds the key")
	}
}

func TestFoldICS(t *testing.T) {
	long := "SUMMARY:" + strings.Repeat("蔵の城 ", 30)
	folded := foldICS(long)
	for _, l := range strings.Split(strings.TrimSuffix(folded, "\r\n"), "\r\n") {
		if len(l) > 75 {
			t.Fatalf("line of %d octets: %q", len(l), l)
		}
	}
	if strings.ReplaceAll(strings.TrimSuffix(folded, "\r\n"), "\r\n ", "") != long {
		t.Fatal("unfolding does not give the line back")
	}
	if got := escapeICS("a, b; c\\d\ne"); got != `a\, b\; c\\d\ne` {
		t.Fatalf("escape: %s", got)
	}
}
