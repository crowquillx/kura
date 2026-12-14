package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/anilist"
	"github.com/crowquillx/kura/internal/anizip"
	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/artwork"
	"github.com/crowquillx/kura/internal/testfakes"
)

// get fetches a path with the harness session and returns the raw answer.
func (h *harness) get(path string, opts ...reqOpt) (*http.Response, []byte) {
	h.t.Helper()
	req, err := http.NewRequest("GET", h.ts.URL+path, nil)
	h.must(err)
	for _, o := range opts {
		o(req)
	}
	res, err := h.client.Do(req)
	h.must(err)
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	h.must(err)
	return res, body
}

// TestUIGaps3 covers the routes the web interface asked for after the
// 2026-12-01 screens: stills and season posters from the image cache, the
// library-wide metadata refresh, previews of the layout actions, and the
// list of event kinds.
func TestUIGaps3(t *testing.T) {
	al, az, img := testfakes.NewAniList(), testfakes.NewAniZip(), testfakes.NewImageHost()
	t.Cleanup(al.Close)
	t.Cleanup(az.Close)
	t.Cleanup(img.Close)
	host, _ := url.Parse(img.URL)
	naruto := testfakes.AniListMedia(20, "Naruto", "NARUTO", [3]int{2002, 10, 3}, "FINISHED")
	naruto["coverImage"] = map[string]any{"extraLarge": img.Put("/cover/20.jpg", testfakes.TinyJPEG), "large": nil}
	al.Media[20] = naruto
	az.Replies[239] = testfakes.AniZipReply(239, 20, "Naruto", nil,
		testfakes.AniZipEpisode{Label: "1", Title: "Enter: Naruto Uzumaki!", AirDate: "2002-10-03", Overview: "A boy.", Image: img.Put("/ep/1.jpg", testfakes.TinyJPEG)})
	h := newHarness(t, harnessOptions{appOptions: func(o *app.Options) {
		o.Metadata = app.MetadataServices{AniListEndpoint: al.URL, AniZipURL: az.URL, ImageHosts: []string{host.Hostname()},
			Tune: func(a *anilist.Client, z *anizip.Client, images *artwork.Cache) {
				nowait := func(context.Context, time.Duration) error { return nil }
				a.HTTP.Sleep, z.HTTP.Sleep, images.HTTP.Sleep = nowait, nowait, nowait
				images.HTTP.HTTP = img.Client()
			}}
	}})
	h.seed()
	h.setupAndLogin()
	libID, _ := h.addRoots()
	pubRoot := filepath.Join(t.TempDir(), "published")
	h.must(os.Mkdir(pubRoot, 0o755))
	pres := h.want(h.do("POST", "/presentations", M{"name": "anime", "root_path": pubRoot}), 201)
	base := fmt.Sprintf("/presentations/%v", pres.Body["id"])
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	h.eventually("the image download", func() bool {
		images, _ := h.want(h.do("GET", "/metadata/status", nil), 200).Body["images"].(map[string]any)
		return images["ok"] == float64(2) && images["pending"] == nil
	})
	h.runJob(base+"/publish", nil)
	animeID := items(h.want(h.do("GET", "/anime", nil), 200))[0]["id"].(float64)

	// Episode stills: the list names the route for the one episode whose
	// still is cached, and for no other.
	eps := items(h.want(h.do("GET", fmt.Sprintf("/anime/%v/episodes?limit=500", animeID), nil), 200))
	var stillURL string
	var without float64
	for _, e := range eps {
		if _, has := e["still_url"]; !has {
			t.Fatalf("an episode without the still_url field: %v", e)
		}
		switch u, _ := e["still_url"].(string); {
		case u != "" && e["number"] == float64(1):
			stillURL = u
		case u != "":
			t.Errorf("episode %v has a still nobody downloaded: %s", e["number"], u)
		case e["episode_id"] != nil:
			without = e["episode_id"].(float64)
		}
	}
	if stillURL == "" || without == 0 {
		t.Fatalf("stills in the episode list: %q, an episode row without one: %v", stillURL, without)
	}
	res, body := h.get(stillURL)
	etag := res.Header.Get("ETag")
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/jpeg" || string(body) != string(testfakes.TinyJPEG) || etag == "" ||
		res.Header.Get("Cache-Control") != "private, max-age=86400" || res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("still: %d %v", res.StatusCode, res.Header)
	}
	if res, body := h.get(stillURL, withHeader("If-None-Match", etag)); res.StatusCode != 304 || len(body) != 0 {
		t.Errorf("still with a current entity tag: %d, %d bytes", res.StatusCode, len(body))
	}
	if res, err := http.Get(h.ts.URL + stillURL); err != nil || res.StatusCode != 401 {
		t.Errorf("still without a session: %v %v", res.StatusCode, err)
	}
	if r := h.do("GET", fmt.Sprintf("/episodes/%v/still", without), nil); r.Status != 404 || r.errCode() != "not_found" {
		t.Errorf("an episode without a still: %d %s", r.Status, r.Raw)
	}
	if r := h.do("GET", "/episodes/999999/still", nil); r.Status != 404 {
		t.Errorf("an unknown episode: %d", r.Status)
	}
	fetched := img.Total()

	// Season posters, by the stored show.
	showList := items(h.want(h.do("GET", base+"/shows", nil), 200))
	if len(showList) != 1 {
		t.Fatalf("shows: %v", showList)
	}
	showID := showList[0]["id"].(float64)
	show := fmt.Sprintf("%s/shows/%v", base, showID)
	for _, season := range []int{0, 1} {
		res, body := h.get(fmt.Sprintf("%s%s/seasons/%d/poster", Prefix, show, season))
		if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/jpeg" || string(body) != string(testfakes.TinyJPEG) || res.Header.Get("ETag") == "" {
			t.Errorf("poster of season %d: %d %v", season, res.StatusCode, res.Header)
		}
	}
	if r := h.do("GET", show+"/seasons/7/poster", nil); r.Status != 404 {
		t.Errorf("poster of a season the show does not have: %d", r.Status)
	}
	if r := h.do("GET", base+"/shows/999/seasons/1/poster", nil); r.Status != 404 {
		t.Errorf("poster of an unknown show: %d", r.Status)
	}
	if img.Total() != fetched {
		t.Error("serving an image fetched one")
	}

	// Previews of the layout actions: the answer is the server's own, and
	// nothing is stored or written to the event log.
	eventsBefore := h.want(h.do("GET", "/events?limit=1", nil), 200).Body["total"]
	prev := h.want(h.do("POST", show+"/rename", M{"title": "Naruto: Classic", "year": 2002, "dry_run": true}), 200).Body
	plan, _ := prev["plan"].(map[string]any)
	moves, _ := plan["moves"].([]any)
	if prev["dry_run"] != true || prev["before"].(map[string]any)["folder_name"] != "Naruto (2002)" || prev["show"].(map[string]any)["folder_name"] != "Naruto_ Classic (2002)" ||
		plan["available"] != true || plan["op_counts"].(map[string]any)["move_link"] != float64(2) || plan["removals"] != float64(0) || len(moves) == 0 {
		t.Fatalf("rename preview: %v", prev)
	}
	if m := moves[0].(map[string]any); !strings.HasPrefix(m["from"].(string), "Naruto (2002)/") || !strings.HasPrefix(m["to"].(string), "Naruto_ Classic (2002)/") {
		t.Errorf("first move of the rename preview: %v", m)
	}
	if r := h.do("POST", show+"/rename", M{"title": "", "dry_run": true}); r.Status != 422 {
		t.Errorf("a preview validates like the action: %d", r.Status)
	}
	prev = h.want(h.do("POST", show+"/renumber", M{"dry_run": true}), 200).Body
	if prev["dry_run"] != true || prev["plan"].(map[string]any)["ops_total"] != float64(0) {
		t.Errorf("renumber preview of a show in order: %v", prev)
	}
	prev = h.want(h.do("POST", show+"/place", M{"anime_id": animeID, "season": 3, "title": "Naruto Classic", "dry_run": true}), 200).Body
	season := prev["show"].(map[string]any)["seasons"].([]any)[0].(map[string]any)
	if season["season"] != float64(3) || season["title"] != "Naruto Classic" || prev["before"].(map[string]any)["seasons"].([]any)[0].(map[string]any)["season"] != float64(1) ||
		prev["plan"].(map[string]any)["op_counts"].(map[string]any)["move_link"] != float64(2) {
		t.Errorf("place preview: %v", prev)
	}
	// A show of its own, previewed through the older route: the show does
	// not exist yet, and the one it leaves empty is named.
	prev = h.want(h.do("PUT", fmt.Sprintf("%s/seasons/%v", base, animeID), M{"own_show": true, "dry_run": true}), 200).Body
	if prev["before"] != nil || prev["show"].(map[string]any)["id"] != float64(-1) || fmt.Sprint(prev["removed_shows"]) != "[Naruto (2002)]" {
		t.Errorf("own-show preview: %v", prev)
	}
	after := items(h.want(h.do("GET", base+"/shows", nil), 200))
	if len(after) != 1 || after[0]["folder_name"] != "Naruto (2002)" || after[0]["seasons"].([]any)[0].(map[string]any)["season"] != float64(1) {
		t.Errorf("a preview changed the stored layout: %v", after)
	}
	if got := h.want(h.do("GET", "/events?limit=1", nil), 200).Body["total"]; got != eventsBefore {
		t.Errorf("a preview wrote an event: %v, then %v", eventsBefore, got)
	}
	if _, err := os.Lstat(filepath.Join(pubRoot, "Naruto_ Classic (2002)")); !os.IsNotExist(err) {
		t.Errorf("a preview touched the tree: %v", err)
	}
	// The same action without dry_run stores what the preview showed.
	if r := h.want(h.do("POST", show+"/place", M{"anime_id": animeID, "season": 3}), 200); r.Body["seasons"].([]any)[0].(map[string]any)["season"] != float64(3) {
		t.Errorf("place: %s", r.Raw)
	}
	if r := h.do("POST", show+"/place", M{"season": 3}); r.Status != 422 {
		t.Errorf("place without an anime: %d", r.Status)
	}

	// The library-wide refresh: one job for the one anime, then nothing to
	// ask when every source is off.
	ref := h.want(h.do("POST", "/metadata/refresh", M{"force": true}), 202).Body
	jobs, _ := ref["job_ids"].([]any)
	if ref["anime"] != float64(1) || len(jobs) != 1 || fmt.Sprint(ref["sources"]) != "[anilist ani.zip]" || ref["created"] != float64(1) {
		t.Fatalf("library refresh: %v", ref)
	}
	if j := h.waitJob(jobs[0].(float64)); j["state"] != "succeeded" || j["kind"] != "metadata_refresh" {
		t.Errorf("library refresh job: %v", j)
	}
	h.want(h.do("PATCH", "/settings", M{"metadata.anilist.enabled": false, "metadata.anizip.enabled": false}), 200)
	if r := h.do("POST", "/metadata/refresh", nil); r.Status != 409 || r.errCode() != "anidb_not_configured" {
		t.Errorf("library refresh with every source off: %d %s", r.Status, r.Raw)
	}

	// Event kinds: the registry with counts from the log.
	kinds := h.want(h.do("GET", "/events/kinds", nil), 200)
	seen := map[string]map[string]any{}
	for _, k := range items(kinds) {
		seen[k["kind"].(string)] = k
	}
	if k := seen["publish.applied"]; k == nil || k["known"] != true || k["count"].(float64) < 1 || k["description"] == "" {
		t.Errorf("publish.applied in the kinds: %v", k)
	}
	if k := seen["presentation.season_placed"]; k == nil || k["count"] != float64(1) {
		t.Errorf("presentation.season_placed in the kinds: %v", k)
	}
	if k := seen["blocklist.added"]; k == nil || k["count"] != float64(0) || k["last_event_id"] != float64(0) {
		t.Errorf("a kind that never happened: %v", k)
	}
}

// TestAniDBDraftTest tries a configuration before it is saved.
func TestAniDBDraftTest(t *testing.T) {
	h, udp, web, _ := anidbHarness(t)
	h.setupAndLogin()
	web.Set(testfakes.AniDBXMLAnime{AID: app.AniDBTestAID, Type: "TV Series", Titles: [][3]string{{"x-jat", "main", "Test"}}})
	draft := M{"enabled": true, "http_client": web.Client, "http_client_version": web.ClientVer,
		"udp_client": udp.Client, "udp_client_version": udp.ClientVer, "username": udp.User, "password": anidbSecret}
	if r := h.do("POST", "/settings/anidb/test", M{"http_client": "not a name"}); r.Status != 422 || !strings.Contains(string(r.Raw), "http_client") {
		t.Errorf("an invalid draft: %d %s", r.Status, r.Raw)
	}
	if r := h.do("POST", "/settings/anidb/test", M{"password": "x", "clear_password": true}); r.Status != 422 {
		t.Errorf("password with clear_password: %d", r.Status)
	}
	if len(udp.Packets()) != 0 || web.Count() != 0 {
		t.Fatal("an invalid draft sent something")
	}
	res := h.want(h.do("POST", "/settings/anidb/test", draft), 200)
	if res.Body["ok"] != true || res.Body["draft"] != true || res.Body["udp_auth"].(map[string]any)["outcome"] != "ok" || res.Body["http"].(map[string]any)["outcome"] != "ok" {
		t.Fatalf("draft test: %s", res.Raw)
	}
	if strings.Contains(string(res.Raw), anidbSecret) {
		t.Error("the answer carries the password")
	}
	if web.Count() != 1 {
		t.Errorf("HTTP requests of the draft test: %d", web.Count())
	}
	// Nothing was stored: the configuration is as it was, and a test of
	// the stored one is skipped as unconfigured.
	if cfg := h.want(h.do("GET", "/settings/anidb", nil), 200).Body; cfg["enabled"] != false || cfg["password_set"] != false || cfg["http_client"] != "" {
		t.Errorf("the draft was stored: %v", cfg)
	}
	sent := len(udp.Packets())
	if st := h.want(h.do("POST", "/settings/anidb/test", nil), 200).Body; st["ok"] != false || st["draft"] != false || st["udp_ping"].(map[string]any)["outcome"] != "skipped" {
		t.Errorf("stored test after a draft: %v", st)
	}
	if len(udp.Packets()) != sent {
		t.Error("the stored, unconfigured test sent a packet")
	}
	// The draft logged out when it was done: PING, AUTH, LOGOUT.
	var cmds []string
	for _, p := range udp.Packets() {
		cmds = append(cmds, p.Command)
	}
	if got := strings.Join(cmds, " "); got != "PING AUTH LOGOUT" {
		t.Errorf("packets of the draft test: %s", got)
	}
}
