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

// TestFranchiseThroughTheAPI runs the franchise presentation and the
// metadata sources through the API, against fakes of AniList, ani.zip and an
// image host.
func TestFranchiseThroughTheAPI(t *testing.T) {
	al, az, img := testfakes.NewAniList(), testfakes.NewAniZip(), testfakes.NewImageHost()
	t.Cleanup(al.Close)
	t.Cleanup(az.Close)
	t.Cleanup(img.Close)
	host, _ := url.Parse(img.URL)
	naruto := testfakes.AniListMedia(20, "Naruto", "NARUTO", [3]int{2002, 10, 3}, "FINISHED")
	naruto["coverImage"] = map[string]any{"extraLarge": img.Put("/cover/20.jpg", testfakes.TinyJPEG), "large": nil}
	al.Media[20] = naruto
	// ani.zip supplies the AniList ID where the datasets have none.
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

	// A new presentation is a franchise presentation unless it says
	// otherwise; an unknown mode is refused.
	if r := h.do("POST", "/presentations", M{"name": "x", "root_path": pubRoot, "mode": "tvdb"}); r.Status != 422 {
		t.Fatalf("unknown mode: %d %s", r.Status, r.Raw)
	}
	pres := h.want(h.do("POST", "/presentations", M{"name": "anime", "root_path": pubRoot}), 201)
	if pres.Body["mode"] != "franchise" {
		t.Fatalf("default mode: %s", pres.Raw)
	}
	presID := pres.Body["id"].(float64)
	base := fmt.Sprintf("/presentations/%v", presID)

	// The scan is followed by a metadata refresh of the new anime.
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	h.eventually("the metadata refresh after the scan", func() bool {
		return h.want(h.do("GET", "/jobs?kind=metadata_refresh&state=succeeded", nil), 200).Body["total"] == float64(1)
	})
	h.eventually("the image download", func() bool {
		st := h.want(h.do("GET", "/metadata/status", nil), 200)
		images, _ := st.Body["images"].(map[string]any)
		return st.Body["with_metadata"] == float64(1) && images["ok"] == float64(2) && images["pending"] == nil
	})
	if st := h.want(h.do("GET", "/metadata/status", nil), 200); st.Body["anilist_enabled"] != true || st.Body["anizip_enabled"] != true || st.Body["due"] != float64(0) {
		t.Errorf("metadata status: %s", st.Raw)
	}

	// The plan says what it would assign.
	plan := h.want(h.do("POST", base+"/plan", nil), 200)
	shows, _ := plan.Body["new_shows"].([]any)
	seasons, _ := plan.Body["new_seasons"].([]any)
	if len(shows) != 1 || len(seasons) != 1 || shows[0].(map[string]any)["folder_name"] != "Naruto (2002)" || plan.Body["out_of_order_seasons"] == nil || plan.Body["title_changes"] == nil {
		t.Fatalf("plan: %s", plan.Raw)
	}
	if r := h.want(h.do("GET", base+"/shows", nil), 200); r.Body["total"] != float64(0) {
		t.Errorf("the plan stored a show: %s", r.Raw)
	}
	h.runJob(base+"/publish", nil)
	stem := "Naruto (2002)/Season 01/Naruto - S01E001 [AniDB Anime=239] [AniDB Episode=1]"
	for _, rel := range []string{stem + ".mkv", "Naruto (2002)/Season 01/Naruto - S01E104 [AniDB Anime=239] [AniDB Episode=104].mkv"} {
		if _, err := os.Readlink(filepath.Join(pubRoot, rel)); err != nil {
			t.Errorf("link: %v", err)
		}
	}
	for _, rel := range []string{"Naruto (2002)/tvshow.nfo", "Naruto (2002)/poster.jpg", "Naruto (2002)/Season 01/season.nfo", "Naruto (2002)/Season 01/poster.jpg", stem + ".nfo", stem + "-thumb.jpg"} {
		if info, err := os.Lstat(filepath.Join(pubRoot, rel)); err != nil || !info.Mode().IsRegular() {
			t.Errorf("sidecar %s: %v", rel, err)
		}
	}

	// The anime carries the merged metadata and the poster route.
	list := items(h.want(h.do("GET", "/anime", nil), 200))
	if len(list) != 1 {
		t.Fatalf("anime: %v", list)
	}
	an := list[0]
	animeID := an["id"].(float64)
	posterURL, _ := an["poster_url"].(string)
	if an["preferred_title"] != "Naruto" || !strings.Contains(fmt.Sprint(an["description"]), "The story of NARUTO") || an["start_date"] != "2002-10-03" ||
		posterURL != fmt.Sprintf("/api/v1/anime/%v/poster", animeID) || an["metadata_sources"].(map[string]any)["title"] != "ani.zip" || an["metadata_sources"].(map[string]any)["plot"] != "anilist" || an["metadata"] != nil {
		t.Errorf("anime: %v", an)
	}
	req, _ := http.NewRequest("GET", h.ts.URL+posterURL, nil)
	res, err := h.client.Do(req)
	h.must(err)
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/jpeg" || string(body) != string(testfakes.TinyJPEG) || res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("poster: %d %s, %d bytes", res.StatusCode, res.Header.Get("Content-Type"), len(body))
	}
	// The poster needs a session, like everything else.
	if res, err := http.Get(h.ts.URL + posterURL); err != nil || res.StatusCode != 401 {
		t.Errorf("poster without a session: %v %v", res.StatusCode, err)
	}

	// The stored layout and the explicit actions.
	stored := h.want(h.do("GET", base+"/shows", nil), 200)
	showList := items(stored)
	if len(showList) != 1 || showList[0]["folder_name"] != "Naruto (2002)" || showList[0]["out_of_order"] != false {
		t.Fatalf("shows: %s", stored.Raw)
	}
	showID := showList[0]["id"].(float64)
	show := fmt.Sprintf("%s/shows/%v", base, showID)
	if r := h.want(h.do("POST", show+"/renumber", nil), 200); len(r.Body["seasons"].([]any)) != 1 {
		t.Errorf("renumber: %s", r.Raw)
	}
	if r := h.do("POST", base+"/shows/999/renumber", nil); r.Status != 404 {
		t.Errorf("renumber of an unknown show: %d", r.Status)
	}
	// The season order of the show (ADR 0026).
	if showList[0]["season_order"] != "release" || showList[0]["automatic_order"] != true || showList[0]["reordered_at"] != "" ||
		showList[0]["seasons"].([]any)[0].(map[string]any)["start_date_source"] != "anilist" {
		t.Errorf("season order of a new show: %s", stored.Raw)
	}
	for _, body := range []M{{}, {"anime_ids": []float64{animeID, animeID}}, {"anime_ids": []float64{999}}, {"mode": "release", "anime_ids": []float64{animeID}}, {"mode": "sometimes"}} {
		if r := h.do("PUT", show+"/season-order", body); r.Status != 422 {
			t.Errorf("season order %v: %d %s", body, r.Status, r.Raw)
		}
	}
	prev := h.want(h.do("PUT", show+"/season-order", M{"anime_ids": []float64{animeID}, "dry_run": true}), 200)
	if prev.Body["dry_run"] != true || prev.Body["show"].(map[string]any)["season_order"] != "manual" {
		t.Errorf("season order preview: %s", prev.Raw)
	}
	if r := h.want(h.do("PUT", show+"/season-order", M{"anime_ids": []float64{animeID}}), 200); r.Body["season_order"] != "manual" || r.Body["automatic_order"] != false {
		t.Errorf("manual season order: %s", r.Raw)
	}
	if r := h.want(h.do("DELETE", show+"/season-order?dry_run=true", nil), 200); r.Body["dry_run"] != true || r.Body["show"].(map[string]any)["season_order"] != "release" {
		t.Errorf("release order preview: %s", r.Raw)
	}
	if r := h.want(h.do("DELETE", show+"/season-order", nil), 200); r.Body["season_order"] != "release" {
		t.Errorf("release order: %s", r.Raw)
	}
	if r := h.do("DELETE", base+"/shows/999/season-order", nil); r.Status != 404 {
		t.Errorf("season order of an unknown show: %d", r.Status)
	}
	if r := h.do("PATCH", base, M{"season_order": "sometimes"}); r.Status != 422 {
		t.Errorf("unknown presentation season order: %d", r.Status)
	}
	if r := h.want(h.do("PATCH", base, M{"season_order": "frozen"}), 200); r.Body["season_order"] != "frozen" {
		t.Errorf("frozen: %s", r.Raw)
	}
	if r := h.want(h.do("GET", base+"/shows", nil), 200); items(r)[0]["automatic_order"] != false {
		t.Errorf("a show in a frozen presentation: %s", r.Raw)
	}
	h.want(h.do("PATCH", base, M{"season_order": "release"}), 200)
	if p := h.want(h.do("POST", base+"/plan", nil), 200); p.Body["reordered_shows"] == nil || p.Body["order_held"] == nil {
		t.Errorf("plan without the season order fields: %s", p.Raw)
	}
	if r := h.do("POST", show+"/rename", M{"title": ""}); r.Status != 422 {
		t.Errorf("empty title: %d %s", r.Status, r.Raw)
	}
	renamed := h.want(h.do("POST", show+"/rename", M{"title": "Naruto: Classic", "year": 2002}), 200)
	if renamed.Body["folder_name"] != "Naruto_ Classic (2002)" {
		t.Errorf("rename: %s", renamed.Raw)
	}
	place := fmt.Sprintf("%s/seasons/%v", base, animeID)
	if r := h.want(h.do("PUT", place, M{"season": 3, "title": "Naruto Classic"}), 200); r.Body["seasons"].([]any)[0].(map[string]any)["season"] != float64(3) {
		t.Errorf("place: %s", r.Raw)
	}
	if r := h.do("PUT", place, M{"show_id": 999}); r.Status != 404 {
		t.Errorf("an unknown show: %d %s", r.Status, r.Raw)
	}
	if r := h.do("PUT", place, M{"show_id": showID, "own_show": true}); r.Status != 422 {
		t.Errorf("show_id with own_show: %d %s", r.Status, r.Raw)
	}
	// The next plan moves the two links and removes none.
	plan = h.want(h.do("POST", base+"/plan", nil), 200)
	counts := plan.Body["op_counts"].(map[string]any)
	if counts["move_link"] != float64(2) || counts["remove_link"] != nil || plan.Body["removals"] != float64(0) {
		t.Fatalf("plan after the rename: %s", plan.Raw)
	}
	h.runJob(base+"/publish", nil)
	if _, err := os.Readlink(filepath.Join(pubRoot, "Naruto_ Classic (2002)/Season 03/Naruto Classic - S03E001 [AniDB Anime=239] [AniDB Episode=1].mkv")); err != nil {
		t.Error(err)
	}
	// Back to what the metadata gives, with an empty body.
	if r := h.want(h.do("POST", show+"/rename", nil), 200); r.Body["folder_name"] != "Naruto (2002)" || r.Body["title_changed"] != false {
		t.Errorf("rename from metadata: %s", r.Raw)
	}

	// Conversion: a dry run changes nothing; the real one moves links.
	if r := h.do("POST", base+"/convert", M{"mode": "tvdb"}); r.Status != 422 {
		t.Errorf("convert to an unknown mode: %d", r.Status)
	}
	dry := h.want(h.do("POST", base+"/convert", M{"mode": "anidb", "dry_run": true}), 200)
	if dry.Body["from_mode"] != "franchise" || dry.Body["to_mode"] != "anidb" || dry.Body["op_counts"].(map[string]any)["move_link"] != float64(2) || dry.Body["removals"] != float64(0) {
		t.Errorf("dry run: %s", dry.Raw)
	}
	if got := items(h.want(h.do("GET", "/presentations", nil), 200)); got[0]["mode"] != "franchise" {
		t.Errorf("the dry run changed the mode: %v", got)
	}
	done := h.want(h.do("POST", base+"/convert", M{"mode": "anidb"}), 200)
	if done.Body["result"].(map[string]any)["Failed"] != float64(0) || done.Body["presentation"].(map[string]any)["mode"] != "anidb" {
		t.Errorf("convert: %s", done.Raw)
	}
	if _, err := os.Readlink(filepath.Join(pubRoot, "Naruto [anidb-239]/Season 01/Naruto - S01E001.mkv")); err != nil {
		t.Error(err)
	}
	if _, err := os.Lstat(filepath.Join(pubRoot, "Naruto_ Classic (2002)")); !os.IsNotExist(err) {
		t.Errorf("the franchise folder is still there: %v", err)
	}
	// The layout routes are for franchise presentations.
	if r := h.do("GET", base+"/shows", nil); r.Status != 409 || r.errCode() != "not_franchise" {
		t.Errorf("shows of an anidb presentation: %d %s", r.Status, r.Raw)
	}

	// A manual refresh names the sources it will ask.
	ref := h.want(h.do("POST", fmt.Sprintf("/anime/%v/refresh-metadata", animeID), M{"force": true}), 202)
	if fmt.Sprint(ref.Body["sources"]) != "[anilist ani.zip]" || ref.Body["job_id"] == nil {
		t.Errorf("refresh-metadata: %s", ref.Raw)
	}
	// With both switched off and no AniDB client, there is nobody to ask.
	h.want(h.do("PATCH", "/settings", M{"metadata.anilist.enabled": false, "metadata.anizip.enabled": false}), 200)
	if r := h.do("POST", fmt.Sprintf("/anime/%v/refresh-metadata", animeID), nil); r.Status != 409 || r.errCode() != "anidb_not_configured" {
		t.Errorf("refresh with every source off: %d %s", r.Status, r.Raw)
	}
	if r := h.do("PATCH", "/settings", M{"metadata.franchise_relations": "prequel, sequel"}); r.Status != 200 {
		t.Errorf("relation setting: %d %s", r.Status, r.Raw)
	}
}
