package api

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/indexer"
	"github.com/crowquillx/kura/internal/testfakes"
)

// TestOwnershipThroughTheAPI: a reference root is created and listed
// through HTTP; the library anime it already holds shows up on the anime
// objects, on the dashboard, in the conflict list and as an event, while
// the import itself is not held back.
func TestOwnershipThroughTheAPI(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.seed()
	h.must(h.mem.AddDir("/shoko/Naruto [AniDB Anime=239]/Season 1"))
	h.must(h.mem.AddSymlink("/shoko/Naruto [AniDB Anime=239]/Season 1/Naruto - 001.mkv", "/elsewhere/n001.mkv"))
	h.setupAndLogin()
	libID, mountID := h.addRoots()

	if r := h.do("POST", "/storage/roots", M{"name": "shoko", "kind": "reference", "path": "/shoko", "sentinel": "x"}); r.Status != 422 {
		t.Fatalf("a reference root with a sentinel: %d %s", r.Status, r.Raw)
	}
	ref := h.want(h.do("POST", "/storage/roots", M{"name": "shoko", "kind": "reference", "path": "/shoko"}), 201)
	refID := ref.Body["id"].(float64)
	if ref.Body["kind"] != "reference" {
		t.Fatalf("root: %s", ref.Raw)
	}
	// Nothing was scanned yet: nothing is owned.
	if r := h.want(h.do("GET", "/ownership?aid=239", nil), 200); r.Body["owned"] != false || r.Body["owned_elsewhere"] != nil || r.Body["policy"] != "refuse" {
		t.Fatalf("before the scan: %s", r.Raw)
	}
	if r := h.do("GET", "/ownership", nil); r.Status != 422 {
		t.Errorf("ownership without aid: %d", r.Status)
	}
	job := h.runJob(fmt.Sprintf("/storage/roots/%v/scan", refID), nil)
	if job["kind"] != "scan_reference" || job["state"] != "succeeded" {
		t.Fatalf("reference scan job: %v", job)
	}
	if r := h.do("POST", fmt.Sprintf("/storage/roots/%v/scan", mountID), nil); r.Status != 409 {
		t.Errorf("scanning a mount: %d", r.Status)
	}
	if r := h.want(h.do("GET", fmt.Sprintf("/storage/roots/%v/health", refID), nil), 200); r.Body["reference_entries"] != float64(1) {
		t.Errorf("reference root health: %s", r.Raw)
	}
	own := h.want(h.do("GET", "/ownership?aid=239", nil), 200)
	oe, _ := own.Body["owned_elsewhere"].(map[string]any)
	if own.Body["owned"] != true || oe["root"] != "shoko" || oe["show_folder"] != "Naruto [AniDB Anime=239]" || oe["via_aid"] != float64(239) || oe["relation"] != "same" ||
		len(own.Body["entries"].([]any)) != 1 {
		t.Fatalf("ownership: %s", own.Raw)
	}
	if r := h.want(h.do("GET", "/ownership/conflicts", nil), 200); r.Body["total"] != float64(0) {
		t.Fatalf("conflicts before the library was scanned: %s", r.Raw)
	}

	// The importer imports what the external manager placed, and the
	// conflict is raised.
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	conf := h.want(h.do("GET", "/ownership/conflicts", nil), 200)
	if conf.Body["total"] != float64(1) || conf.Body["policy"] != "refuse" {
		t.Fatalf("conflicts: %s", conf.Raw)
	}
	c := items(conf)[0]
	if c["aid"] != float64(239) || c["assets"].(float64) < 1 || c["owned_elsewhere"].(map[string]any)["relation"] != "same" || c["detected_at"] == "" {
		t.Fatalf("conflict: %v", c)
	}
	if r := h.want(h.do("GET", "/ownership/conflicts?relation=franchise", nil), 200); r.Body["total"] != float64(0) || r.Body["by_relation"].(map[string]any)["same"] != float64(1) {
		t.Errorf("filtered conflicts: %s", r.Raw)
	}
	if r := h.do("GET", "/ownership/conflicts?relation=x", nil); r.Status != 422 {
		t.Errorf("bad relation: %d", r.Status)
	}
	list := h.want(h.do("GET", "/anime", nil), 200)
	if a := items(list)[0]; a["owned_elsewhere"] == nil || a["owned_elsewhere"].(map[string]any)["root"] != "shoko" {
		t.Fatalf("anime list: %v", a)
	}
	detail := h.want(h.do("GET", fmt.Sprintf("/anime/%v", c["anime_id"]), nil), 200)
	if detail.Body["owned_elsewhere"] == nil {
		t.Fatalf("anime detail: %s", detail.Raw)
	}
	if d := h.want(h.do("GET", "/dashboard", nil), 200); d.Body["ownership_conflicts"] != float64(1) {
		t.Errorf("dashboard: %v", d.Body["ownership_conflicts"])
	}
	ev := h.want(h.do("GET", "/events?kind=ownership.conflict", nil), 200)
	if ev.Body["total"] != float64(1) {
		t.Fatalf("ownership.conflict events: %s", ev.Raw)
	}
	// A second scan raises nothing new.
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	if ev := h.want(h.do("GET", "/events?kind=ownership.conflict", nil), 200); ev.Body["total"] != float64(1) {
		t.Errorf("the conflict was raised twice: %s", ev.Raw)
	}

	// The setting is typed.
	set := h.want(h.do("GET", "/settings", nil), 200).Body["settings"].(map[string]any)["acquire.owned_elsewhere"].(map[string]any)
	if set["value"] != "refuse" || set["type"] != "enum" || len(set["options"].([]any)) != 3 {
		t.Errorf("setting: %v", set)
	}
	if r := h.do("PATCH", "/settings", M{"acquire.owned_elsewhere": "never"}); r.Status != 422 {
		t.Errorf("a bad policy: %d", r.Status)
	}
	h.want(h.do("PATCH", "/settings", M{"acquire.owned_elsewhere": "warn"}), 200)
	if r := h.want(h.do("GET", "/ownership?aid=239", nil), 200); r.Body["policy"] != "warn" {
		t.Errorf("policy after the change: %v", r.Body["policy"])
	}

	// Deleting the reference root removes what it held, and the conflict.
	h.want(h.do("DELETE", fmt.Sprintf("/storage/roots/%v", refID), nil), 204)
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)
	if r := h.want(h.do("GET", "/ownership/conflicts", nil), 200); r.Body["total"] != float64(0) {
		t.Errorf("conflicts after the root was deleted: %s", r.Raw)
	}
	if v := h.mem.Violations(); len(v) != 0 {
		t.Errorf("content access: %v", v)
	}
}

// TestGrabOwnedElsewhere: over HTTP, a candidate of an anime a reference
// library holds is marked, a grab is refused with 409 owned_elsewhere, and
// the explicit override grabs it.
func TestGrabOwnedElsewhere(t *testing.T) {
	mem := fsmeta.NewMemFS()
	for _, d := range []string{libRoot, "/shoko/Kura no Shiro {anidb-800001}"} {
		if err := mem.AddDir(d); err != nil {
			t.Fatal(err)
		}
	}
	if err := mem.Mount(mountRoot, 7); err != nil {
		t.Fatal(err)
	}
	dec := testfakes.NewDecypharr(e2eToken, mem, "/downloads", mountRoot)
	t.Cleanup(dec.Close)
	prow := testfakes.NewProwlarr(e2eKey, nyaaItem(relSubs, 'a', 101, 1, 700<<20))
	t.Cleanup(prow.Close)
	dec.Torrent(hx('a'), relSubs, true, testfakes.FakeFile{Name: relSubs, Size: 700 << 20})
	h := newHarness(t, harnessOptions{mem: mem,
		appOptions: func(o *app.Options) {
			o.TuneIndexer = func(c *indexer.Config) { c.RatePerMinute, c.CacheTTL = -1, -1 }
		},
		datasets: func(rt *app.App) error {
			lists, animap, err := testfakes.WriteDatasets(t.TempDir())
			if err != nil {
				return err
			}
			if _, err := rt.Datasets().ImportFile(context.Background(), "anime-lists", lists); err != nil {
				return err
			}
			_, err = rt.Datasets().ImportFile(context.Background(), "animap", animap)
			return err
		}})
	h.rt.SetAcquireHook(nil, func(s *acquire.Settings) { s.PollInterval, s.Polls = 5*time.Millisecond, 3 })
	h.setupAndLogin()
	h.addRoots()
	ref := h.want(h.do("POST", "/storage/roots", M{"name": "shoko", "kind": "reference", "path": "/shoko"}), 201)
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", ref.Body["id"]), nil)
	h.want(h.do("POST", "/backends", M{"name": "decypharr", "kind": "decypharr-torrent", "base_url": dec.Server.URL, "secret": e2eToken, "download_dir": "/downloads"}), 201)
	h.want(h.do("POST", "/indexers", M{"name": "prowlarr", "kind": "prowlarr", "base_url": prow.Server.URL, "api_key": e2eKey}), 201)
	def := h.want(h.do("GET", "/quality-profiles/default", nil), 200)
	h.want(h.do("POST", "/quality-profiles", M{"name": "default", "document": def.Body["document"]}), 201)

	search := h.want(h.do("POST", "/search", M{"aid": testfakes.AIDShiro}), 200)
	if oe, _ := search.Body["owned_elsewhere"].(map[string]any); oe["relation"] != "same" || search.Body["owned_elsewhere_policy"] != "refuse" {
		t.Fatalf("search: %s", search.Raw)
	}
	cands := search.Body["candidates"].([]any)
	if len(cands) != 1 {
		t.Fatalf("%d candidates", len(cands))
	}
	cand := cands[0].(map[string]any)
	if cand["owned_elsewhere"] != true || !has(cand["flags"], "owned_elsewhere") || cand["chosen"] != false {
		t.Fatalf("candidate: %v", cand)
	}
	grab := M{"search_id": search.Body["search_id"], "key": cand["key"]}
	if r := h.do("POST", "/search/grab", grab); r.Status != 409 || r.errCode() != "owned_elsewhere" {
		t.Fatalf("a grab without the override: %d %s", r.Status, r.Raw)
	}
	if r := h.want(h.do("GET", "/acquisitions", nil), 200); r.Body["total"] != float64(0) {
		t.Fatalf("an acquisition exists after a refused grab: %s", r.Raw)
	}
	grab["override_owned_elsewhere"] = true
	g := h.want(h.do("POST", "/search/grab", grab), 201)
	if g.Body["acquisition_id"] == nil {
		t.Fatalf("grab: %s", g.Raw)
	}
	if ev := h.want(h.do("GET", "/events?kind=acquisition.owned_elsewhere", nil), 200); ev.Body["total"] != float64(1) {
		t.Errorf("the override was not recorded as an event: %s", ev.Raw)
	}
}
