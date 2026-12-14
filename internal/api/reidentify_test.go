package api

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/crowquillx/kura/internal/testfakes"
)

// TestReidentifyFromTheAnimePage: a file the importer placed on one
// episode is reassigned to another through the review confirm; the
// decision is a manual identification, and with publish.auto a publish is
// queued so the link follows.
func TestReidentifyFromTheAnimePage(t *testing.T) {
	h, dec := syntheticHarness(t)
	pubRoot := filepath.Join(t.TempDir(), "published")
	h.must(os.MkdirAll(pubRoot, 0o755))
	h.want(h.do("POST", "/presentations", M{"name": "anidb", "root_path": pubRoot, "mode": "anidb"}), 201)
	ep1 := "[SubsPlease] Kura no Shiro - 01 (1080p) [ABCD1234].mkv"
	dec.Torrent(hx('c'), ep1, true, testfakes.FakeFile{Name: ep1, Size: 700 << 20})
	acq := h.want(h.do("POST", "/acquisitions/handoff", M{"aid": testfakes.AIDShiro, "magnet": magnetFor('c', ep1)}), 201).Body["acquisition_id"]
	h.eventually("the episode to be imported", func() bool {
		a := h.want(h.do("GET", fmt.Sprintf("/acquisitions/%v", acq), nil), 200).Body
		return a["state"] == "available" && a["import_step"] == "settled"
	})
	anime := h.want(h.do("GET", fmt.Sprintf("/anime/by-aid/%d", testfakes.AIDShiro), nil), 200).Body
	var assetID any
	for _, e := range anime["episodes"].([]any) {
		if e := e.(map[string]any); e["number"] == float64(1) && e["kind"] == "R" {
			assetID = e["assets"].([]any)[0].(map[string]any)["asset_id"]
		}
	}
	asset := h.want(h.do("GET", fmt.Sprintf("/assets/%v", assetID), nil), 200).Body
	identID := asset["identification"].(map[string]any)["id"]

	h.want(h.do("PATCH", "/settings", M{"publish.auto": true}), 200)
	publishes := func() int {
		n := 0
		for _, j := range items(h.want(h.do("GET", "/jobs?limit=500", nil), 200)) {
			if j["kind"] == "publish" {
				n++
			}
		}
		return n
	}
	before := publishes()
	r := h.want(h.do("POST", fmt.Sprintf("/identifications/%v/confirm", identID), M{"episodes": []M{{"aid": testfakes.AIDShiro, "kind": "R", "number": 2}}, "note": "the release mislabels it"}), 200)
	if r.Body["status"] != "confirmed" || r.Body["manual"] != true {
		t.Fatalf("confirm: %s", r.Raw)
	}
	ev := r.Body["evidence"].([]any)[0].(map[string]any)
	if ev["kind"] != "manual" || ev["provenance"] != "user" {
		t.Fatalf("evidence: %v", ev)
	}
	anime = h.want(h.do("GET", fmt.Sprintf("/anime/by-aid/%d", testfakes.AIDShiro), nil), 200).Body
	for _, e := range anime["episodes"].([]any) {
		e := e.(map[string]any)
		if n := e["number"]; e["kind"] == "R" && (n == float64(1) && len(e["assets"].([]any)) != 0 || n == float64(2) && len(e["assets"].([]any)) != 1) {
			t.Fatalf("episode %v after the reassignment: %v", n, e["assets"])
		}
	}
	if publishes() <= before {
		t.Fatal("no publish was queued after the confirm")
	}
}
