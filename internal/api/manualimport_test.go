package api

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/testfakes"
)

// TestManualImportThroughTheAPI browses a mount, previews a folder of it,
// imports the files a person decided with manual identifications and a
// publish, leaves out the one they did not, and refuses a reference root
// for anything but a listing.
func TestManualImportThroughTheAPI(t *testing.T) {
	h, _ := syntheticHarness(t)
	mounts := items(h.want(h.do("GET", "/storage/roots", nil), 200))
	var mountID any
	for _, r := range mounts {
		if r["kind"] == "mount" {
			mountID = r["id"]
		}
	}
	folder := "__all__/[Grp] Kura no Shiro (BD 1080p)"
	ep1 := "[Grp] Kura no Shiro - 01 (BD 1080p).mkv"
	ep2 := "[Grp] Kura no Shiro - 02 (BD 1080p).mkv"
	extra := "[Grp] Kura no Shiro - NCOP (BD 1080p).mkv"
	for i, n := range []string{ep1, ep2, extra} {
		h.must(h.mem.AddFile(mountRoot+"/"+folder+"/"+n, int64(900+i)<<20))
	}
	h.must(h.mem.AddFile(mountRoot+"/"+folder+"/notes.txt", 10))
	h.want(h.do("POST", "/presentations", M{"name": "anidb", "root_path": t.TempDir(), "mode": "anidb"}), 201)

	// Browsing is one listing: folders first, video files marked.
	b := h.want(h.do("GET", fmt.Sprintf("/storage/roots/%v/browse?path=__all__", mountID), nil), 200).Body
	if b["importable"] != true || b["parent"] != "" || b["total"] != float64(1) {
		t.Fatalf("browse: %v", b)
	}
	b = h.want(h.do("GET", fmt.Sprintf("/storage/roots/%v/browse?path=%s", mountID, url.QueryEscape(folder)), nil), 200).Body
	if b["videos"] != float64(3) || b["total"] != float64(4) {
		t.Fatalf("browse the release: %v", b)
	}
	for _, bad := range []string{"../etc", "/abs", "a//b", "__all__/"} {
		h.want(h.do("GET", fmt.Sprintf("/storage/roots/%v/browse?path=%s", mountID, url.QueryEscape(bad)), nil), 422)
	}
	h.want(h.do("GET", fmt.Sprintf("/storage/roots/%v/browse?path=nothing", mountID), nil), 404)

	// The preview records nothing.
	before := len(items(h.want(h.do("GET", "/assets", nil), 200)))
	p := h.want(h.do("POST", fmt.Sprintf("/storage/roots/%v/import/preview", mountID), M{"path": folder}), 200).Body
	files := p["files"].([]any)
	if len(files) != 3 || len(items(h.want(h.do("GET", "/assets", nil), 200))) != before {
		t.Fatalf("preview: %v", p)
	}
	byName := map[string]map[string]any{}
	for _, f := range files {
		f := f.(map[string]any)
		byName[f["name"].(string)] = f
		if f["root"] != "debrid" || f["asset_id"] != nil || f["summary"] == "" {
			t.Errorf("preview row: %v", f)
		}
	}
	if eps := byName[ep2]["parsed"].(map[string]any)["episodes"].([]any); len(eps) != 1 || eps[0] != float64(2) {
		t.Errorf("parsed episodes of %s: %v", ep2, eps)
	}

	// Each listed file needs episodes of this folder's files.
	h.want(h.do("POST", fmt.Sprintf("/storage/roots/%v/import", mountID), M{"path": folder, "files": []M{{"content_path": "/elsewhere.mkv", "episodes": []M{{"aid": testfakes.AIDShiro, "number": 1}}}}}), 422)
	r := h.want(h.do("POST", fmt.Sprintf("/storage/roots/%v/import", mountID), M{"path": folder, "files": []M{{"content_path": byName[ep1]["content_path"], "episodes": []M{}}}}), 422)
	if !strings.Contains(string(r.Raw), "files[0].episodes") {
		t.Errorf("empty episodes: %s", r.Raw)
	}
	jobs := func() int {
		n := 0
		for _, j := range items(h.want(h.do("GET", "/jobs?limit=500", nil), 200)) {
			if j["kind"] == "publish" {
				n++
			}
		}
		return n
	}
	published := jobs()
	r = h.want(h.do("POST", fmt.Sprintf("/storage/roots/%v/import", mountID), M{"path": folder, "note": "by hand", "files": []M{
		{"content_path": byName[ep1]["content_path"], "episodes": []M{{"aid": testfakes.AIDShiro, "kind": "R", "number": 1}}},
		{"content_path": byName[ep2]["content_path"], "episodes": []M{{"aid": testfakes.AIDShiro, "number": 2}}},
	}}), 200)
	if r.Body["created"] != float64(2) || r.Body["left_out"] != float64(1) || len(r.Body["publish_job_ids"].([]any)) != 1 || jobs() <= published {
		t.Fatalf("import: %s", r.Raw)
	}
	asset := r.Body["imported"].([]any)[1].(map[string]any)
	a := h.want(h.do("GET", fmt.Sprintf("/assets/%v", asset["asset_id"]), nil), 200).Body
	ident := a["identification"].(map[string]any)
	if ident["status"] != "confirmed" || ident["manual"] != true {
		t.Fatalf("identification: %v", ident)
	}
	// The preview now names the recorded asset and the decision.
	p = h.want(h.do("POST", fmt.Sprintf("/storage/roots/%v/import/preview", mountID), M{"path": folder}), 200).Body
	for _, f := range p["files"].([]any) {
		f := f.(map[string]any)
		if f["name"] == ep1 && (f["asset_id"] == nil || f["current"] != "confirmed" || f["manual"] != true) {
			t.Errorf("preview after the import: %v", f)
		}
	}
	// Without a publish.
	r = h.want(h.do("POST", fmt.Sprintf("/storage/roots/%v/import", mountID), M{"path": folder, "publish": false, "files": []M{
		{"content_path": byName[ep1]["content_path"], "episodes": []M{{"aid": testfakes.AIDShiro, "number": 1}}}}}), 200)
	if r.Body["created"] != float64(0) || len(r.Body["publish_job_ids"].([]any)) != 0 {
		t.Errorf("second import: %s", r.Raw)
	}

	// Two links to one file are one file: nothing is left out.
	linked := "__all__/linked"
	h.must(h.mem.AddDir(mountRoot + "/" + linked))
	for _, n := range []string{"a.mkv", "b.mkv"} {
		h.must(h.mem.AddSymlink(mountRoot+"/"+linked+"/"+n, mountRoot+"/"+folder+"/"+ep1))
	}
	r = h.want(h.do("POST", fmt.Sprintf("/storage/roots/%v/import", mountID), M{"path": linked, "publish": false, "files": []M{
		{"content_path": byName[ep1]["content_path"], "episodes": []M{{"aid": testfakes.AIDShiro, "number": 1}}}}}), 200)
	if r.Body["left_out"] != float64(0) {
		t.Errorf("two links to one file: %s", r.Raw)
	}

	// A reference root is listed, never imported from.
	h.must(h.mem.AddDir("/shelf/Show [anidb-800001]"))
	h.must(h.mem.AddFile("/shelf/Show [anidb-800001]/Show - 01.mkv", 5))
	ref := h.want(h.do("POST", "/storage/roots", M{"name": "shelf", "kind": "reference", "path": "/shelf", "media_path": "/shelf"}), 201).Body["id"]
	counter, err := h.rt.RootFS(int64(ref.(float64)))
	h.must(err)
	calls := counter.Snapshot()
	b = h.want(h.do("GET", fmt.Sprintf("/storage/roots/%v/browse?path=%s", ref, url.QueryEscape("Show [anidb-800001]")), nil), 200).Body
	if b["importable"] != false || b["videos"] != float64(1) {
		t.Fatalf("browse a reference root: %v", b)
	}
	// One ReadDir of the root, to see that the folder is a real one, and
	// one of the folder.
	if got := counter.Snapshot(); got.ReadDir.Calls-calls.ReadDir.Calls != 2 || got.MetadataCalls()-calls.MetadataCalls() != 2 {
		t.Errorf("browsing a reference root made calls other than ReadDir: %+v -> %+v", calls, got)
	}
	// A link to a folder is not followed, in a reference root or elsewhere.
	h.must(h.mem.AddSymlink("/shelf/Away", "/mnt/debrid/__all__"))
	h.want(h.do("GET", fmt.Sprintf("/storage/roots/%v/browse?path=Away", ref), nil), 409)
	h.must(h.mem.AddSymlink(mountRoot+"/__all__/away", "/shelf"))
	h.want(h.do("GET", fmt.Sprintf("/storage/roots/%v/browse?path=%s", mountID, url.QueryEscape("__all__/away")), nil), 409)
	h.want(h.do("POST", fmt.Sprintf("/storage/roots/%v/import/preview", mountID), M{"path": "__all__/away"}), 409)
	h.want(h.do("POST", fmt.Sprintf("/storage/roots/%v/import/preview", ref), M{"path": "Show [anidb-800001]"}), 409)
	h.want(h.do("POST", fmt.Sprintf("/storage/roots/%v/import", ref), M{"path": "Show [anidb-800001]", "files": []M{{"content_path": "/shelf/Show [anidb-800001]/Show - 01.mkv", "episodes": []M{{"aid": testfakes.AIDShiro, "number": 1}}}}}), 409)
	if v := h.mem.Violations(); len(v) != 0 {
		t.Fatalf("content access: %v", v)
	}
}
