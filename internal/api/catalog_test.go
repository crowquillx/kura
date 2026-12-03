package api

import (
	"context"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/anilist"
	"github.com/crowquillx/kura/internal/anizip"
	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/artwork"
	"github.com/crowquillx/kura/internal/testfakes"
)

// TestCatalogSearch finds anime to add by the datasets' titles, by AniDB and
// AniList addresses, and through AniList's search against a fake.
func TestCatalogSearch(t *testing.T) {
	al := testfakes.NewAniList()
	t.Cleanup(al.Close)
	al.Media[20] = testfakes.AniListMedia(20, "Naruto", "NARUTO", [3]int{2002, 10, 3}, "FINISHED")
	// 19603 is tied to AniDB 9977 by the fixture; 756 to no AniDB anime.
	al.Media[19603] = testfakes.AniListMedia(19603, "Hidden English Name", "Kakusareta", [3]int{2014, 10, 4}, "FINISHED")
	al.Media[756] = testfakes.AniListMedia(756, "Hidden English Extra", "Kakusareta Extra", [3]int{2006, 1, 1}, "FINISHED")
	h := newHarness(t, harnessOptions{appOptions: func(o *app.Options) {
		o.Metadata = app.MetadataServices{AniListEndpoint: al.URL,
			Tune: func(a *anilist.Client, _ *anizip.Client, _ *artwork.Cache) {
				a.HTTP.Sleep = func(context.Context, time.Duration) error { return nil }
			}}
	}})
	h.setupAndLogin()

	// The datasets' own titles, best first, with nothing sent to AniList.
	r := h.want(h.do("GET", "/catalog/search?q=naruto", nil), 200)
	list := items(r)
	if len(list) < 3 || list[0]["aid"] != float64(239) || list[0]["rank"] != float64(0) || list[0]["via"] != "title" || list[0]["episodes"] == nil {
		t.Fatalf("naruto: %s", r.Raw)
	}
	titles := map[string]bool{}
	for _, it := range list {
		titles[it["matched_title"].(string)] = true
		if it["anime_id"] != nil || it["monitor_id"] != nil || it["poster_url"] != nil {
			t.Errorf("nothing is in the library or monitored yet: %v", it)
		}
	}
	if !titles["Naruto Shippuuden"] || !titles["Boruto: Naruto Next Generations"] {
		t.Errorf("titles: %v", titles)
	}
	if st := r.Body["anilist"].(map[string]any); st["state"] != "not_asked" || len(al.Searches) != 0 {
		t.Errorf("anilist: %v, %v", st, al.Searches)
	}

	// An ID or an address names one anime.
	for _, q := range []string{"239", "https://anidb.net/anime/239", "anidb.net/a239", "https://anilist.co/anime/20/Naruto"} {
		list := items(h.want(h.do("GET", "/catalog/search?q="+q, nil), 200))
		if len(list) != 1 || list[0]["aid"] != float64(239) || list[0]["via"] != "id" {
			t.Errorf("%s: %v", q, list)
		}
	}
	if list := items(h.want(h.do("GET", "/catalog/search?q=999999", nil), 200)); len(list) != 0 {
		t.Errorf("an unknown AID: %v", list)
	}

	// AniList finds an English title the datasets do not hold, and one it
	// cannot tie to AniDB is listed apart.
	r = h.want(h.do("GET", "/catalog/search?q=hidden+english&online=true", nil), 200)
	list = items(r)
	st := r.Body["anilist"].(map[string]any)
	unmapped, _ := st["unmapped"].([]any)
	if len(list) != 1 || list[0]["aid"] != float64(9977) || list[0]["via"] != "anilist" || list[0]["anilist_id"] != float64(19603) || list[0]["rank"] != float64(2) ||
		st["state"] != "fetched" || len(unmapped) != 1 || unmapped[0].(map[string]any)["anilist_id"] != float64(756) {
		t.Fatalf("online: %s", r.Raw)
	}
	// The same search again is answered from memory and the cache.
	r = h.want(h.do("GET", "/catalog/search?q=Hidden++English&online=true", nil), 200)
	if r.Body["anilist"].(map[string]any)["state"] != "remembered" || len(items(r)) != 1 || len(al.Searches) != 1 || len(al.Batches) != 0 {
		t.Errorf("remembered: %s; searches %v, batches %v", r.Raw, al.Searches, al.Batches)
	}
	// Two letters are not sent.
	if r := h.want(h.do("GET", "/catalog/search?q=hi&online=true", nil), 200); r.Body["anilist"].(map[string]any)["state"] != "not_asked" {
		t.Errorf("two letters: %s", r.Raw)
	}

	// A monitor shows in the results, and starting one queues a metadata
	// refresh of the anime.
	doc := h.want(h.do("GET", "/quality-profiles/default", nil), 200)
	profile := h.want(h.do("POST", "/quality-profiles", M{"name": "default", "document": doc.Body["document"]}), 201).Body["id"]
	mon := h.want(h.do("POST", "/monitors", M{"aid": 239, "mode": "all", "profile_id": profile}), 201)
	if list := items(h.want(h.do("GET", "/catalog/search?q=239", nil), 200)); list[0]["monitor_id"] != mon.Body["id"] {
		t.Errorf("monitor: %v", list)
	}
	h.eventually("the metadata refresh of the new monitor", func() bool {
		return h.want(h.do("GET", "/jobs?kind=metadata_refresh", nil), 200).Body["total"] == float64(1)
	})

	if r := h.do("GET", "/catalog/search?q=x&limit=0", nil); r.Status != 422 {
		t.Errorf("limit 0: %d", r.Status)
	}
	if r := h.do("GET", "/catalog/239/poster", nil); r.Status != 404 {
		t.Errorf("poster before any download: %d", r.Status)
	}
}
