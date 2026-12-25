package api

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	kuraapi "github.com/crowquillx/kura/api"
)

// requiredOf returns the fields api/openapi.yaml marks as required on a
// top-level component schema. The document is read as text: Kura has no
// YAML parser, and the list is one flow sequence on the line after
// "type: object".
func requiredOf(t *testing.T, schema string) []string {
	t.Helper()
	_, rest, ok := strings.Cut(string(kuraapi.Document), "\n    "+schema+":\n      type: object\n      required: [")
	list, _, closed := strings.Cut(rest, "]")
	if !ok || !closed {
		t.Fatalf("schema %s has no required list", schema)
	}
	var out []string
	for _, f := range strings.Split(list, ",") {
		out = append(out, strings.TrimSpace(f))
	}
	return out
}

// assertRequired fails when a response object lacks a field its schema
// calls required.
func assertRequired(t *testing.T, schema string, obj map[string]any) {
	t.Helper()
	if obj == nil {
		t.Errorf("%s: no object to check", schema)
		return
	}
	for _, f := range requiredOf(t, schema) {
		if _, ok := obj[f]; !ok {
			t.Errorf("%s: the response lacks the required field %q", schema, f)
		}
	}
}

// TestUIGaps covers the routes and fields the web interface asked for: the
// anime by AniDB ID, the release-folder filter and cursor paging of the
// review queue, undoing a decision, editing an override, clearing the
// media-server key, deleting a presentation, and the required fields of
// the schemas the interface reads most.
func TestUIGaps(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	h.seed()
	// Twelve more files in another release folder, each a lone conflict.
	const other = mountRoot + "/__all__/Naruto.Other.Release-Grp"
	for n := 40; n < 52; n++ {
		h.link(fmt.Sprintf("%s/Season 01/Naruto (2002) - S01E%02d - %03d - Wrong [DVD]-Grp.mkv", show, n-39, n-39), fmt.Sprintf("%s/Naruto.%03d.480p-Grp.mkv", other, n+100), int64(2000+n))
	}
	h.setupAndLogin()
	libID, mountID := h.addRoots()
	h.runJob(fmt.Sprintf("/storage/roots/%v/scan", libID), nil)

	// --- GET /anime/by-aid/{aid} ---
	list := h.want(h.do("GET", "/anime", nil), 200)
	assertRequired(t, "Anime", items(list)[0])
	byAID := h.want(h.do("GET", "/anime/by-aid/239", nil), 200)
	byID := h.want(h.do("GET", fmt.Sprintf("/anime/%v", byAID.Body["id"]), nil), 200)
	if byAID.Body["aid"] != float64(239) || string(byAID.Raw) != string(byID.Raw) {
		t.Fatalf("by-aid and by-id differ:\n%s\n%s", byAID.Raw, byID.Raw)
	}
	assertRequired(t, "Anime", byAID.Body)
	for _, ep := range byAID.Body["episodes"].([]any) {
		assertRequired(t, "EpisodeAvailability", ep.(map[string]any))
	}
	missing := h.do("GET", "/anime/by-aid/144", nil)
	if d, _ := missing.Body["error"].(map[string]any)["details"].(map[string]any); missing.Status != 404 || d["in_library"] != false || d["aid"] != float64(144) {
		t.Errorf("an anime the library does not hold: %d %s", missing.Status, missing.Raw)
	}
	// The sibling routes still answer: the fixed word does not shadow them.
	h.want(h.do("GET", fmt.Sprintf("/anime/%v/episodes", byAID.Body["id"]), nil), 200)
	if r := h.do("GET", "/anime/by-aid/episodes", nil); r.Status != 400 {
		t.Errorf("/anime/by-aid/episodes: %d", r.Status)
	}
	if r := h.do("GET", "/anime/by-aid/0", nil); r.Status != 400 {
		t.Errorf("/anime/by-aid/0: %d", r.Status)
	}

	// --- /identifications: release_folder, root_id, cursor ---
	all := h.want(h.do("GET", "/identifications?status=review&limit=500", nil), 200)
	total := int(all.Body["total"].(float64))
	if total < 13 || all.Body["next_cursor"] != nil {
		t.Fatalf("review queue: %d, next_cursor %v", total, all.Body["next_cursor"])
	}
	for _, it := range items(all) {
		assertRequired(t, "Identification", it)
	}
	folder := h.want(h.do("GET", "/identifications?status=review&release_folder=Naruto.Other.Release-Grp", nil), 200)
	if folder.Body["total"] != float64(12) {
		t.Fatalf("release_folder filter: %s", folder.Raw)
	}
	for _, it := range items(folder) {
		if it["asset"].(map[string]any)["release_folder"] != "Naruto.Other.Release-Grp" {
			t.Errorf("an item of another folder: %v", it["asset"])
		}
	}
	for query, want := range map[string]float64{
		"release_folder=Naruto.Other": 0, "release_folder=__all__": 0, "release_folder=Naruto.Other.Release-Grp&root_id=" + fmt.Sprint(mountID): 12,
		"release_folder=Naruto.Other.Release-Grp&root_id=" + fmt.Sprint(libID): 0, "release_folder=Naruto.Other.Release%25Grp": 0,
	} {
		if got := h.want(h.do("GET", "/identifications?status=review&"+query, nil), 200).Body["total"]; got != want {
			t.Errorf("identifications?%s: total %v, want %v", query, got, want)
		}
	}
	if r := h.do("GET", "/identifications?release_folder=a/b", nil); r.Status != 422 {
		t.Errorf("a release folder with a slash: %d", r.Status)
	}
	// Walk the queue five at a time by cursor: every item once, in order,
	// and the walk survives items leaving the list behind it.
	var walked []float64
	cursor, first := "", true
	for pages := 0; pages < 20; pages++ {
		path := "/identifications?status=review&limit=5"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		page := h.want(h.do("GET", path, nil), 200)
		for _, it := range items(page) {
			walked = append(walked, it["id"].(float64))
		}
		if first {
			// The first item is decided while the client is on page one.
			first = false
			h.want(h.do("POST", fmt.Sprintf("/identifications/%v/ignore", walked[0]), nil), 200)
		}
		next, _ := page.Body["next_cursor"].(string)
		if next == "" {
			break
		}
		cursor = next
	}
	seen := map[float64]bool{}
	for _, id := range walked {
		if seen[id] {
			t.Errorf("identification %v came twice", id)
		}
		seen[id] = true
	}
	if len(walked) != total {
		t.Errorf("the cursor walk saw %d of %d items", len(walked), total)
	}
	if r := h.do("GET", "/identifications?cursor=nonsense", nil); r.Status != 422 {
		t.Errorf("a bad cursor: %d", r.Status)
	}

	// --- Undo: POST /identifications/{id}/reopen ---
	var ignoredRow map[string]any
	for _, it := range items(h.want(h.do("GET", "/identifications?status=ignored", nil), 200)) {
		ignoredRow = it
	}
	if ignoredRow == nil || ignoredRow["manual"] != true {
		t.Fatalf("the ignored identification: %v", ignoredRow)
	}
	back := h.want(h.do("POST", fmt.Sprintf("/identifications/%v/reopen", ignoredRow["id"]), M{"note": "wrong key"}), 200)
	if back.Body["status"] != "review" || back.Body["manual"] != false || back.Body["reason"] != "positional_conflict" || back.Body["reopened_identification_id"] != ignoredRow["id"] ||
		len(back.Body["episodes"].([]any)) != 0 {
		t.Fatalf("reopened: %s", back.Raw)
	}
	assertRequired(t, "Identification", back.Body)
	// The decision is history, not gone.
	old := h.do("GET", fmt.Sprintf("/identifications/%v", ignoredRow["id"]), nil)
	if old.Status != 200 || old.Body["current"] != false || old.Body["status"] != "ignored" {
		t.Errorf("the undone decision: %d %s", old.Status, old.Raw)
	}
	if r := h.do("POST", fmt.Sprintf("/identifications/%v/reopen", back.Body["id"]), nil); r.Status != 409 || r.errCode() != "not_a_decision" {
		t.Errorf("reopening what no person decided: %d %s", r.Status, r.Raw)
	}
	// A confirm on an automatically identified file, undone: the names give
	// an automatic claim, so the file is held in review for a person.
	auto := items(h.want(h.do("GET", "/identifications?status=auto&limit=1", nil), 200))[0]
	h.want(h.do("POST", fmt.Sprintf("/identifications/%v/reject", auto["id"]), nil), 200)
	rejected := items(h.want(h.do("GET", fmt.Sprintf("/identifications?asset_id=%v", auto["asset_id"]), nil), 200))[0]
	held := h.want(h.do("POST", fmt.Sprintf("/identifications/%v/reopen", rejected["id"]), nil), 200)
	if held.Body["status"] != "review" || held.Body["manual"] != true || held.Body["reason"] != "reopened" || len(held.Body["candidates"].([]any)) == 0 {
		t.Fatalf("reopened over an automatic claim: %s", held.Raw)
	}
	// A rerun does not apply at once what was just taken back.
	h.runJob("/identifications/rerun", M{"all": true})
	if after := items(h.want(h.do("GET", fmt.Sprintf("/identifications?asset_id=%v", auto["asset_id"]), nil), 200))[0]; after["status"] != "review" || after["id"] != held.Body["id"] {
		t.Errorf("a rerun replaced the reopened review: %v", after)
	}
	if ev := h.want(h.do("GET", "/events?kind=identification.reopened", nil), 200); ev.Body["total"] != float64(2) {
		t.Errorf("identification.reopened events: %v", ev.Body["total"])
	}

	// --- PATCH /mapping/overrides/{id} ---
	seg := M{"external_id": "78857", "obj_kind": "series", "ordering": "aired", "season": 1, "has_season": true, "src_start": 1, "src_end": 3, "tgt_start": 1, "tgt_end": 3}
	ov := h.want(h.do("POST", "/mapping/overrides", M{"action": "add", "aid": 239, "kind": "R", "provider": "tvdb", "segments": []M{seg}, "reason": "first"}), 201)
	ovPath := fmt.Sprintf("/mapping/overrides/%v", ov.Body["id"])
	off := h.want(h.do("PATCH", ovPath, M{"enabled": false, "reason": "switched off"}), 200)
	if off.Body["enabled"] != false || off.Body["reason"] != "switched off" || off.Body["action"] != "add" || len(off.Body["segments"].([]any)) != 1 {
		t.Fatalf("patched override: %s", off.Raw)
	}
	if r := h.do("PATCH", ovPath, M{"action": "nonsense"}); r.Status != 422 {
		t.Errorf("an invalid action: %d", r.Status)
	}
	if r := h.do("PATCH", ovPath, M{"action": "suppress"}); r.Status != 422 {
		t.Errorf("suppress with the stored segments: %d", r.Status)
	}
	sup := h.want(h.do("PATCH", ovPath, M{"action": "suppress", "segments": []M{}, "enabled": true}), 200)
	if sup.Body["action"] != "suppress" || sup.Body["enabled"] != true || len(sup.Body["segments"].([]any)) != 0 {
		t.Errorf("patched to suppress: %s", sup.Raw)
	}
	if r := h.do("PATCH", "/mapping/overrides/99999", M{"enabled": false}); r.Status != 404 {
		t.Errorf("an unknown override: %d", r.Status)
	}
	h.want(h.do("DELETE", ovPath, nil), 204)

	// --- Clearing the media-server key ---
	h.want(h.do("PUT", "/settings/media-server", M{"enabled": true, "kind": "silo", "base_url": "http://silo.invalid", "api_key": siloSecret}), 200)
	if r := h.do("PUT", "/settings/media-server", M{"enabled": true, "kind": "silo", "base_url": "http://silo.invalid", "clear_api_key": true}); r.Status != 422 {
		t.Errorf("clearing the key of an enabled media server: %d", r.Status)
	}
	if r := h.do("PUT", "/settings/media-server", M{"enabled": false, "kind": "silo", "base_url": "http://silo.invalid", "api_key": "x", "clear_api_key": true}); r.Status != 422 {
		t.Errorf("clearing and setting at once: %d", r.Status)
	}
	for _, bad := range []M{{"kind": "plex"}, {"kind": "silo", "base_url": "ftp://silo.invalid"}} {
		bad["enabled"], bad["clear_api_key"] = false, true
		if r := h.do("PUT", "/settings/media-server", bad); r.Status != 422 {
			t.Errorf("clearing the key with %v: %d", bad, r.Status)
		}
	}
	if ms := h.want(h.do("GET", "/settings/media-server", nil), 200); ms.Body["api_key_set"] != true || ms.Body["enabled"] != true {
		t.Fatalf("a refused request changed the key: %s", ms.Raw)
	}
	cleared := h.want(h.do("PUT", "/settings/media-server", M{"enabled": false, "kind": "silo", "base_url": "http://silo.invalid", "clear_api_key": true}), 200)
	if cleared.Body["api_key_set"] != false || cleared.Body["enabled"] != false || cleared.Body["base_url"] != "http://silo.invalid" {
		t.Fatalf("cleared: %s", cleared.Raw)
	}

	// --- Plan, publish, and DELETE /presentations/{id} ---
	pubRoot := filepath.Join(t.TempDir(), "published")
	h.must(os.MkdirAll(pubRoot, 0o755))
	foreign := filepath.Join(pubRoot, "not-kuras.txt")
	h.must(os.WriteFile(foreign, []byte("mine"), 0o644))
	pres := h.want(h.do("POST", "/presentations", M{"name": "anidb", "root_path": pubRoot, "mode": "anidb"}), 201)
	presPath := fmt.Sprintf("/presentations/%v", pres.Body["id"])
	plan := h.want(h.do("POST", presPath+"/plan", nil), 200)
	assertRequired(t, "Plan", plan.Body)
	h.runJob(presPath+"/publish", nil)
	entries, _ := os.ReadDir(pubRoot)
	if len(entries) != 2 {
		t.Fatalf("published root: %d entries", len(entries))
	}
	inUse := h.do("DELETE", presPath, nil)
	if d, _ := inUse.Body["error"].(map[string]any)["details"].(map[string]any); inUse.Status != 409 || inUse.errCode() != "presentation_in_use" || d["links"].(float64) < 1 {
		t.Fatalf("deleting a presentation that owns links: %d %s", inUse.Status, inUse.Raw)
	}
	h.want(h.do("DELETE", presPath, M{"unpublish": true}), 204)
	entries, _ = os.ReadDir(pubRoot)
	if len(entries) != 1 || entries[0].Name() != "not-kuras.txt" {
		t.Errorf("after the unpublish the root holds %d entries; only the file Kura did not create may stay", len(entries))
	}
	if r := h.want(h.do("GET", "/presentations", nil), 200); r.Body["total"] != float64(0) {
		t.Errorf("presentations after the delete: %s", r.Raw)
	}
	if r := h.do("DELETE", presPath, nil); r.Status != 404 {
		t.Errorf("deleting it again: %d", r.Status)
	}
	// One that owns nothing is deleted without ceremony.
	empty := h.want(h.do("POST", "/presentations", M{"name": "empty", "root_path": t.TempDir(), "mode": "franchise"}), 201)
	h.want(h.do("DELETE", fmt.Sprintf("/presentations/%v?unpublish=false", empty.Body["id"]), nil), 204)

	// --- Dashboard ---
	dash := h.want(h.do("GET", "/dashboard", nil), 200).Body
	acq, _ := dash["acquisitions"].(map[string]any)
	if acq["in_flight"] != float64(0) || acq["failed"] != float64(0) || acq["not_cached_24h"] != float64(0) || dash["pending_upgrades"] != float64(0) {
		t.Errorf("dashboard acquisitions: %v, pending_upgrades %v", dash["acquisitions"], dash["pending_upgrades"])
	}
	if v := h.mem.Violations(); len(v) != 0 {
		t.Errorf("content access: %v", v)
	}
}
