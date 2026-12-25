package api

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/testfakes"
)

// scrambled is a usenet-style obfuscated file name.
func scrambled(n int) string { return fmt.Sprintf("%032x.mkv", 0x5f4d+n) }

// packNZB writes an .nzb whose files are given in order, each one segment
// of the file's size.
func packNZB(name string, files ...testfakes.FakeFile) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<nzb xmlns="http://www.newzbin.com/DTD/2003/nzb">` + "\n")
	b.WriteString(` <head><meta type="name">` + name + `</meta></head>` + "\n")
	for i, f := range files {
		fmt.Fprintf(&b, ` <file poster="p" date="1700000000" subject="&quot;%s&quot; yEnc (1/1)"><segments><segment bytes="%d" number="1">%d@example.invalid</segment></segments></file>`+"\n", f.Name, f.Size, i)
	}
	b.WriteString(`</nzb>`)
	return []byte(b.String())
}

type assignRig struct {
	*harness
	dec   *testfakes.Decypharr
	acq   any
	files []testfakes.FakeFile
	// byName maps a file's base name to its asset ID.
	byName map[string]float64
}

// newAssignRig hands an obfuscated usenet pack of n files over for
// episodes 1 to 4 of Kura no Shiro and waits for its import; every file
// goes to review.
func newAssignRig(t *testing.T, n int) *assignRig {
	h, dec := syntheticHarness(t)
	h.want(h.do("POST", "/backends", M{"name": "decypharr usenet", "kind": "decypharr-usenet", "base_url": dec.Server.URL, "secret": e2eToken, "download_dir": "/downloads"}), 201)
	r := &assignRig{harness: h, dec: dec, byName: map[string]float64{}}
	name := "[Kulot] Kura no Shiro (01-04) [BD 1080p]"
	for i := 1; i <= n; i++ {
		r.files = append(r.files, testfakes.FakeFile{Name: scrambled(i), Size: int64(1_000_000_000 + i*1000)})
	}
	nzb := packNZB(name, r.files...)
	dec.NZB("nzb:pack", name, false, r.files...)
	dec.FileKeys[testfakes.FileKey(nzb)] = "nzb:pack"
	res := h.want(h.do("POST", "/acquisitions/handoff", M{"aid": testfakes.AIDShiro, "nzb_base64": base64.StdEncoding.EncodeToString(nzb), "file_name": "pack.nzb"}), 201)
	r.acq = res.Body["acquisition_id"]
	h.waitImported("the pack to be imported", r.acq)
	for _, f := range r.assignment("").Body["files"].([]any) {
		f := f.(map[string]any)
		r.byName[f["name"].(string)] = f["asset_id"].(float64)
		if f["in_review"] != true {
			t.Fatalf("file not in review after the import: %v", f)
		}
	}
	if len(r.byName) != n {
		t.Fatalf("%d files after the import, want %d", len(r.byName), n)
	}
	return r
}

func (r *assignRig) assignment(query string) response {
	return r.want(r.do("GET", fmt.Sprintf("/acquisitions/%v/assignment%s", r.acq, query), nil), 200)
}

// setNZB stores the NZB file list of the acquisition as given.
func (r *assignRig) setNZB(list ...map[string]any) {
	raw, _ := json.Marshal(list)
	id := int64(r.acq.(float64))
	r.must(r.rt.Store.Q().SetAcquisitionNZB(r.ctx, db.SetAcquisitionNZBParams{NzbFiles: string(raw), NzbObfuscated: 1, ID: id}))
}

func ep(n int) M { return M{"aid": testfakes.AIDShiro, "kind": "R", "number": n} }

// pairs reads a suggestion as file name -> episode number.
func (r *assignRig) pairs(body map[string]any) []string {
	names := map[float64]string{}
	for n, id := range r.byName {
		names[id] = n
	}
	var out []string
	for _, p := range body["suggestion"].(map[string]any)["pairs"].([]any) {
		p := p.(map[string]any)
		e := p["episodes"].([]any)[0].(map[string]any)
		out = append(out, fmt.Sprintf("%s=%v", names[p["asset_id"].(float64)], e["number"]))
	}
	return out
}

// TestAssignmentSuggestion: the suggestion orders the files by the NZB's
// list, matching each by base name and a size that is the file's exactly
// or as encoded, puts the files not found after them, and pairs them with
// the covered episodes in number order.
func TestAssignmentSuggestion(t *testing.T) {
	r := newAssignRig(t, 4)
	f := r.files
	// The NZB lists f3 first, a par2, f1 with the exact size, f2 with an
	// encoded size, and f4 under its name with a size it cannot have.
	r.setNZB(
		map[string]any{"name": f[2].Name, "size": f[2].Size, "index": 0},
		map[string]any{"name": "pack.par2", "size": 1000, "index": 1},
		map[string]any{"name": f[0].Name, "size": f[0].Size, "index": 2},
		map[string]any{"name": f[1].Name, "size": f[1].Size + f[1].Size/50, "index": 4},
		map[string]any{"name": f[3].Name, "size": f[3].Size * 2, "index": 5},
	)
	body := r.assignment("").Body
	s := body["suggestion"].(map[string]any)
	if s["available"] != true || s["is_suggestion"] != true || s["order_basis"] != "nzb_partial" {
		t.Fatalf("suggestion %v", s)
	}
	want := []string{f[2].Name + "=1", f[0].Name + "=2", f[1].Name + "=3", f[3].Name + "=4"}
	if got := r.pairs(body); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("pairs %v, want %v", got, want)
	}
	match := map[string]any{}
	for _, file := range body["files"].([]any) {
		file := file.(map[string]any)
		match[file["name"].(string)] = fmt.Sprintf("%v %v", file["nzb_match"], file["nzb_position"])
	}
	if match[f[2].Name] != "exact 1" || match[f[0].Name] != "exact 3" || match[f[1].Name] != "encoded 4" || match[f[3].Name] != "<nil> <nil>" {
		t.Fatalf("matches %v", match)
	}
	if eps := body["episodes"].([]any); len(eps) != 4 {
		t.Fatalf("episodes %v", eps)
	}

	// A file a person decides leaves the suggestion with its episode.
	ident := r.want(r.do("GET", fmt.Sprintf("/assets/%v", r.byName[f[0].Name]), nil), 200).Body["identification"].(map[string]any)["id"]
	r.want(r.do("POST", fmt.Sprintf("/identifications/%v/confirm", ident), M{"episodes": []M{ep(2)}}), 200)
	body = r.assignment("").Body
	want = []string{f[2].Name + "=1", f[1].Name + "=3", f[3].Name + "=4"}
	if got := r.pairs(body); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("pairs without the decided file %v, want %v", got, want)
	}
	if got := r.pairs(r.assignment("?include_identified=true").Body); len(got) != 4 {
		t.Fatalf("pairs with every file %v", got)
	}

	// A file rejected by a person holds no episode: three files, four
	// episodes, no suggestion.
	ident = r.want(r.do("GET", fmt.Sprintf("/assets/%v", r.byName[f[3].Name]), nil), 200).Body["identification"].(map[string]any)["id"]
	r.want(r.do("POST", fmt.Sprintf("/identifications/%v/reject", ident), M{}), 200)
	s = r.assignment("").Body["suggestion"].(map[string]any)
	if s["available"] != false || s["reason"] != "counts_differ" || len(s["pairs"].([]any)) != 0 || s["files"] != float64(2) || s["episodes"] != float64(3) {
		t.Fatalf("suggestion with unequal counts %v", s)
	}
	if r.do("GET", fmt.Sprintf("/acquisitions/%v/assignment?include_identified=maybe", r.acq), nil).Status != 422 {
		t.Fatal("a bad include_identified was taken")
	}
}

// TestAssignmentSubmit: a dry run writes nothing; a submission confirms
// each file as a person's decision in one step, publishes once, and the
// decisions survive a re-identification. Foreign files and an episode
// given twice are refused.
func TestAssignmentSubmit(t *testing.T) {
	r := newAssignRig(t, 4)
	pubRoot := filepath.Join(t.TempDir(), "published")
	r.must(os.MkdirAll(pubRoot, 0o755))
	r.want(r.do("POST", "/presentations", M{"name": "anidb", "root_path": pubRoot, "mode": "anidb"}), 201)
	r.want(r.do("PATCH", "/settings", M{"publish.auto": true}), 200)
	f := r.files
	path := fmt.Sprintf("/acquisitions/%v/assignment", r.acq)
	body := M{"assignments": []M{
		{"asset_id": r.byName[f[0].Name], "episodes": []M{ep(4)}},
		{"asset_id": r.byName[f[1].Name], "episodes": []M{ep(3)}},
		{"asset_id": r.byName[f[2].Name], "episodes": []M{ep(2)}},
		{"asset_id": r.byName[f[3].Name], "episodes": []M{ep(1)}},
	}, "note": "checked against the runtimes"}

	identOf := func(name string) map[string]any {
		return r.want(r.do("GET", fmt.Sprintf("/assets/%v", r.byName[name]), nil), 200).Body["identification"].(map[string]any)
	}
	before := identOf(f[0].Name)["id"]

	// Refusals.
	foreign := M{"assignments": []M{{"asset_id": 999999, "episodes": []M{ep(1)}}}}
	if res := r.do("POST", path, foreign); res.Status != 422 || !strings.Contains(string(res.Raw), "assignments[0].asset_id") {
		t.Fatalf("foreign asset: %d %s", res.Status, res.Raw)
	}
	twice := M{"assignments": []M{{"asset_id": r.byName[f[0].Name], "episodes": []M{ep(1)}}, {"asset_id": r.byName[f[1].Name], "episodes": []M{ep(1)}}}}
	if res := r.do("POST", path, twice); res.Status != 422 || !strings.Contains(string(res.Raw), "assignments[1].episodes[0]") {
		t.Fatalf("one episode for two files: %d %s", res.Status, res.Raw)
	}
	sameFile := M{"assignments": []M{{"asset_id": r.byName[f[0].Name], "episodes": []M{ep(1)}}, {"asset_id": r.byName[f[0].Name], "episodes": []M{ep(2)}}}}
	if res := r.do("POST", path, sameFile); res.Status != 422 {
		t.Fatalf("one file twice: %d %s", res.Status, res.Raw)
	}
	unknown := M{"assignments": []M{{"asset_id": r.byName[f[0].Name], "episodes": []M{{"aid": testfakes.AIDShiro, "kind": "R", "number": 999}}}}}
	if res := r.do("POST", path, unknown); res.Status != 422 || !strings.Contains(string(res.Raw), "assignments[0].episodes[0].number") {
		t.Fatalf("an episode the datasets do not know: %d %s", res.Status, res.Raw)
	}
	if res := r.do("POST", "/acquisitions/999999/assignment", body); res.Status != 404 {
		t.Fatalf("unknown acquisition: %d", res.Status)
	}

	// A dry run.
	dry := r.want(r.do("POST", path, M{"assignments": body["assignments"], "dry_run": true}), 200).Body
	if dry["would_confirm"] != float64(4) || dry["confirmed"] != float64(0) || dry["dry_run"] != true {
		t.Fatalf("dry run %v", dry)
	}
	if got := identOf(f[0].Name); got["id"] != before || got["status"] != "review" || r.srv.assignPublishes.Load() != 0 {
		t.Fatalf("the dry run wrote: %v", got)
	}

	// The submission.
	res := r.want(r.do("POST", path, body), 200).Body
	if res["confirmed"] != float64(4) || res["dry_run"] != false {
		t.Fatalf("submit %v", res)
	}
	if n := r.srv.assignPublishes.Load(); n != 1 {
		t.Fatalf("%d publishes asked for, want 1", n)
	}
	check := func(when string) {
		t.Helper()
		for i, want := range []int{4, 3, 2, 1} {
			got := identOf(f[i].Name)
			detail := r.want(r.do("GET", fmt.Sprintf("/identifications/%v", got["id"]), nil), 200).Body
			eps := detail["episodes"].([]any)
			if got["status"] != "confirmed" || got["manual"] != true || len(eps) != 1 || eps[0].(map[string]any)["number"] != float64(want) {
				t.Fatalf("%s: %s is %v with %v, want a person's confirmation of %d", when, f[i].Name, got, eps, want)
			}
		}
	}
	check("after the submission")
	files := r.assignment("").Body["files"].([]any)
	for _, file := range files {
		if file := file.(map[string]any); file["decided_by_person"] != true || file["in_suggestion"] != false {
			t.Fatalf("file after the submission %v", file)
		}
	}

	// A re-identification keeps every decision.
	r.runJob("/identifications/rerun", M{"all": true})
	check("after a re-identification")

	// The same submission again changes nothing and publishes nothing.
	again := r.want(r.do("POST", path, body), 200).Body
	if again["unchanged"] != float64(4) || again["confirmed"] != float64(0) || r.srv.assignPublishes.Load() != 1 {
		t.Fatalf("again %v", again)
	}
	// Swapping two files replaces a decision, which the answer says.
	swap := M{"assignments": []M{{"asset_id": r.byName[f[0].Name], "episodes": []M{ep(3)}}, {"asset_id": r.byName[f[1].Name], "episodes": []M{ep(4)}}}, "dry_run": true}
	items := r.want(r.do("POST", path, swap), 200).Body["items"].([]any)
	if it := items[0].(map[string]any); it["change"] != "replace_decision" || it["previous"].(map[string]any)["manual"] != true {
		t.Fatalf("swap %v", it)
	}
}

// TestDecisionSurvivesAFailedPublish: a decision is stored before its
// publish is queued, so a publish that cannot be queued does not make the
// request fail.
func TestDecisionSurvivesAFailedPublish(t *testing.T) {
	r := newAssignRig(t, 2)
	r.want(r.do("POST", "/presentations", M{"name": "anidb", "root_path": t.TempDir(), "mode": "anidb"}), 201)
	r.want(r.do("PATCH", "/settings", M{"publish.auto": true}), 200)
	mustExec(t, r.rawDB(), `CREATE TRIGGER no_publish BEFORE INSERT ON jobs WHEN NEW.kind = 'publish' BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	first, second := r.byName[r.files[0].Name], r.byName[r.files[1].Name]
	res := r.want(r.do("POST", fmt.Sprintf("/acquisitions/%v/assignment", r.acq), M{"assignments": []M{{"asset_id": first, "episodes": []M{ep(1)}}}}), 200)
	if res.Body["confirmed"] != float64(1) {
		t.Fatalf("assignment: %s", res.Raw)
	}
	ident := func() any {
		return r.want(r.do("GET", fmt.Sprintf("/assets/%v", second), nil), 200).Body["identification"].(map[string]any)["id"]
	}
	r.want(r.do("POST", fmt.Sprintf("/identifications/%v/confirm", ident()), M{"episodes": []M{ep(2)}}), 200)
	r.want(r.do("POST", fmt.Sprintf("/identifications/%v/reopen", ident()), nil), 200)
	r.want(r.do("POST", fmt.Sprintf("/identifications/%v/confirm", ident()), M{"provisional": M{"title": "Unknown Show", "type": "TV"}, "episodes": []M{{"kind": "R", "number": 1}}}), 200)
	r.want(r.do("POST", fmt.Sprintf("/identifications/%v/reject", ident()), nil), 200)
	r.want(r.do("POST", fmt.Sprintf("/identifications/%v/ignore", ident()), nil), 200)
	if n := strings.Count(r.logs.String(), "queue a publish after"); n != 6 {
		t.Errorf("%d warnings about the publish, want 6", n)
	}
}

// TestReviewItemsNameTheirAcquisition: a review item says which
// acquisition its file came from and how many of that acquisition's files
// are in review.
func TestReviewItemsNameTheirAcquisition(t *testing.T) {
	r := newAssignRig(t, 3)
	list := items(r.want(r.do("GET", "/identifications?status=review&limit=50", nil), 200))
	if len(list) != 3 {
		t.Fatalf("%d review items", len(list))
	}
	for _, it := range list {
		a := it["asset"].(map[string]any)
		if a["acquisition_id"] != r.acq || a["acquisition_review_files"] != float64(3) {
			t.Fatalf("asset %v", a)
		}
	}
}
