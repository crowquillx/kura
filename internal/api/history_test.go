package api

import (
	"fmt"
	"testing"

	"github.com/crowquillx/kura/internal/testfakes"
)

// TestAnimeHistoryAndQuality: an anime's page says how each file scores
// under the profile that judges it, which episodes its monitor wants
// upgraded, and what happened to the anime, newest first.
func TestAnimeHistoryAndQuality(t *testing.T) {
	h, dec := syntheticHarness(t)
	ep1 := "[SubsPlease] Kura no Shiro - 01 (1080p) [ABCD1234].mkv"
	dec.Torrent(hx('c'), ep1, true, testfakes.FakeFile{Name: ep1, Size: 700 << 20})
	acq := h.want(h.do("POST", "/acquisitions/handoff", M{"aid": testfakes.AIDShiro, "magnet": magnetFor('c', ep1)}), 201).Body["acquisition_id"]
	h.eventually("the episode to be imported", func() bool {
		a := h.want(h.do("GET", fmt.Sprintf("/acquisitions/%v", acq), nil), 200).Body
		return a["state"] == "available" && a["import_step"] == "settled"
	})
	anime := h.want(h.do("GET", fmt.Sprintf("/anime/by-aid/%d", testfakes.AIDShiro), nil), 200).Body
	id := anime["id"]
	episode := func(a M, n float64) M {
		for _, e := range a["episodes"].([]any) {
			if e := e.(map[string]any); e["kind"] == "R" && e["number"] == n {
				return e
			}
		}
		t.Fatalf("no episode %v", n)
		return nil
	}

	// Unmonitored: the default profile judges, and nothing is wanted.
	q := anime["quality"].(map[string]any)
	if q["profile_name"] != "Default" || q["monitored"] != false || q["profile_id"] != nil {
		t.Fatalf("quality: %v", q)
	}
	e1 := episode(anime, 1)
	asset := e1["assets"].([]any)[0].(map[string]any)
	if asset["release_group"] != "SubsPlease" || asset["quality_score"] == nil || asset["meets_cutoff"] != false || e1["upgrade_wanted"] != false {
		t.Fatalf("episode 1: %v / %v", e1, asset)
	}
	if e2 := episode(anime, 2); e2["upgrade_wanted"] != false || len(e2["assets"].([]any)) != 0 {
		t.Fatalf("episode 2: %v", e2)
	}

	// Monitored for upgrades: the monitor's profile judges, and the web
	// release below the Blu-ray cutoff is wanted upgraded.
	prof := h.defaultProfile()
	h.want(h.do("POST", "/monitors", M{"aid": testfakes.AIDShiro, "mode": "all", "profile_id": prof}), 201)
	anime = h.want(h.do("GET", fmt.Sprintf("/anime/%v", id), nil), 200).Body
	q = anime["quality"].(map[string]any)
	if q["profile_name"] != "default" || q["monitored"] != true || q["profile_id"] != prof || q["cutoff"].(map[string]any)["source"] != "bd" {
		t.Fatalf("monitored quality: %v", q)
	}
	if episode(anime, 1)["upgrade_wanted"] != true || episode(anime, 2)["upgrade_wanted"] != false {
		t.Fatalf("upgrade wanted: %v", episode(anime, 1))
	}
	eps := h.want(h.do("GET", fmt.Sprintf("/anime/%v/episodes?available=true", id), nil), 200)
	if len(items(eps)) != 1 || items(eps)[0]["upgrade_wanted"] != true || items(eps)[0]["assets"].([]any)[0].(map[string]any)["release_group"] != "SubsPlease" {
		t.Fatalf("episode list: %s", eps.Raw)
	}

	// History: the acquisition's transitions and the events about the
	// anime, newest first, with no acquisition.transition event twice.
	hist := h.want(h.do("GET", fmt.Sprintf("/anime/%v/history", id), nil), 200)
	list := items(hist)
	sources := map[string]int{}
	kinds := map[string]bool{}
	for i, it := range list {
		sources[it["source"].(string)]++
		if it["source"] == "event" {
			kinds[it["kind"].(string)] = true
		}
		if i > 0 && list[i-1]["ts"].(string) < it["ts"].(string) {
			t.Fatalf("not newest first at %d: %v", i, list)
		}
	}
	if sources["acquisition"] == 0 || !kinds["acquisition.imported"] || !kinds["monitor.changed"] || kinds["acquisition.transition"] {
		t.Fatalf("history: %v %v", sources, kinds)
	}
	if last := list[len(list)-1]; last["source"] != "acquisition" || last["to"] != "pending" || last["acquisition_title"] == "" {
		t.Fatalf("oldest: %v", last)
	}
	paged := h.want(h.do("GET", fmt.Sprintf("/anime/%v/history?limit=2&offset=1", id), nil), 200)
	if len(items(paged)) != 2 || paged.Body["total"] != hist.Body["total"] || items(paged)[0]["id"] != list[1]["id"] {
		t.Fatalf("paged: %s", paged.Raw)
	}
	h.want(h.do("GET", "/anime/999999/history", nil), 404)
}
