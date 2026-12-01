package main

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRealManifest runs the full flow over the private manifest of a live
// library. It is skipped unless local/ (or KURA_LOCAL_DATA) holds the files.
func TestRealManifest(t *testing.T) {
	local := os.Getenv("KURA_LOCAL_DATA")
	if local == "" {
		local = filepath.Join("..", "..", "local")
	}
	files := map[string]string{}
	for _, f := range []string{"anime-list-master.xml", "animap.json", "library-links.tsv", "library-sizes.tsv"} {
		files[f] = filepath.Join(local, f)
		if _, err := os.Stat(files[f]); err != nil {
			t.Skipf("local data not present (%s)", f)
		}
	}
	dir := t.TempDir()
	data, lib := filepath.Join(dir, "data"), filepath.Join(dir, "library")
	plain := cli{t, []string{"--data-dir", data}}
	k := cli{t, []string{"--data-dir", data, "--manifest", files["library-links.tsv"], "--sizes", files["library-sizes.tsv"]}}
	plain.run(0, "datasets", "import-file", "anime-lists", files["anime-list-master.xml"])
	plain.run(0, "datasets", "import-file", "animap", files["animap.json"])
	out := k.run(0, "import", "--root", "reference", "--library-path", "/library", "--mount-path", "/mnt/remote/decypharr", "--mount-sentinel", "__all__")
	for _, want := range []string{"1127 links", "1114 assets (1114 new", "auto:1108", "review:6", "content_opens=0 content_bytes_read=0"} {
		if !strings.Contains(out, want) {
			t.Errorf("import output lacks %q:\n%s", want, out)
		}
	}
	report := func() reportData {
		var r reportData
		if err := json.Unmarshal([]byte(k.run(0, "report", "--json", "--state-hash")), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	rep := report()
	reasons := map[string]int64{}
	for _, r := range rep.ReviewReasons {
		reasons[r.Reason] = r.N
	}
	// 17 links are wrong. 13 of them sit next to a right link to the same
	// file: those files are identified (0.90) and the links are findings.
	// 4 are the only link to their file: a person decides. One Black Clover
	// film is ambiguous between two anime, and one 294 MB file claims 26
	// episodes.
	if reasons["positional_conflict"] != 4 || reasons["ambiguous_anime"] != 1 || reasons["implausible_range"] != 1 || len(reasons) != 3 {
		t.Errorf("review reasons: %v", reasons)
	}
	if rep.SourceFindings["wrong_link"] != 13 || len(rep.SourceFindings) != 1 {
		t.Errorf("source findings: %v", rep.SourceFindings)
	}
	byConfidence := map[string]int{}
	rows, err := openStateDB(t, data).Query(`SELECT printf('%.2f', confidence), reason, COUNT(*) FROM identifications WHERE current = 1 AND status = 'auto' GROUP BY 1, 2`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var conf, reason string
		var n int
		if err := rows.Scan(&conf, &reason, &n); err != nil {
			t.Fatal(err)
		}
		byConfidence[conf+"/"+reason] = n
	}
	rows.Close()
	if byConfidence["0.95/"] != 1095 || byConfidence["0.90/source_link_conflict"] != 13 || len(byConfidence) != 2 {
		t.Errorf("auto identifications by confidence and reason: %v", byConfidence)
	}
	t.Logf("real manifest: auto %v, review %v, source findings %v", byConfidence, reasons, rep.SourceFindings)
	if rep.IOTotal.ContentOpens != 0 || rep.IOTotal.ContentBytesRead != 0 {
		t.Errorf("content counters: %+v", rep.IOTotal)
	}
	// Every JySzE file that Sonarr linked under the wrong episode shows both
	// candidates in the review queue.
	review := k.run(0, "review", "list")
	if !strings.Contains(review, "aid 239 ep 11 per") || !strings.Contains(review, "aid 239 ep 111 per") || !strings.Contains(review, "6 identifications need review") {
		t.Errorf("review list:\n%.2000s", review)
	}
	if out := k.run(0, "publish", "--presentation", "anidb", "--root", lib, "--mode", "anidb"); !strings.Contains(out, "6 shows, 1108 links, 6 sidecars") || !strings.Contains(out, "failed=0") {
		t.Errorf("publish:\n%s", out)
	}
	for _, p := range []string{
		"Naruto [anidb-239]/Season 01/Naruto - S01E220.mkv",
		"Naruto Shippuuden [anidb-4880]/Season 01/Naruto Shippuuden - S01E500.mkv",
		"Boruto - Naruto Next Generations [anidb-12661]/Season 01/Boruto - Naruto Next Generations - S01E293.mkv",
		// File 103 has a wrong S01E03 link next to the right S03E20 one: it
		// is published as what it is.
		"Naruto [anidb-239]/Season 01/Naruto - S01E103.mkv",
		"Black Clover (2017) [anidb-12665]/Season 01/Black Clover (2017) - S01E170.mkv",
	} {
		target, err := os.Readlink(filepath.Join(lib, p))
		if err != nil || !strings.HasPrefix(target, "/mnt/remote/decypharr/__all__/") {
			t.Errorf("%s -> %q %v", p, target, err)
		}
	}
	// Sonarr's wrong S01E03 link points at file 103. Episode 3 itself has
	// its own file in the library; whatever is published as episode 3 must
	// not be file 103.
	if target, err := os.Readlink(filepath.Join(lib, "Naruto [anidb-239]/Season 01/Naruto - S01E003.mkv")); err == nil && strings.Contains(target, "Naruto.103.") {
		t.Errorf("the wrong link for episode 3 was published: %s", target)
	}
	// The 294 MB file that claims episodes 1 to 26 is not published.
	if _, err := os.Lstat(filepath.Join(lib, "Inuyasha [anidb-144]/Season 01/Inuyasha - S01E001-E026.mkv")); err == nil {
		t.Error("the implausible 26-episode file was published")
	}
	// Second run: a no-op.
	before := report()
	if out := k.run(0, "import", "--root", "reference"); !strings.Contains(out, "events written 0, changed=false") {
		t.Errorf("second import:\n%s", out)
	}
	if out := k.run(0, "identify", "--rerun"); !strings.Contains(out, "1114 unchanged, 0 created") {
		t.Errorf("identify --rerun:\n%s", out)
	}
	if out := k.run(0, "publish", "--presentation", "anidb"); !strings.Contains(out, "planned ops: none") {
		t.Errorf("second publish:\n%s", out)
	}
	if after := report(); after.StateHash != before.StateHash || after.Events != before.Events {
		t.Errorf("second run changed state: %s/%d -> %s/%d", before.StateHash, before.Events, after.StateHash, after.Events)
	}
	// Conversion to mode "franchise", without any metadata source (tests
	// reach no network): no relation is known, so each anime is a show of
	// its own, named from the datasets. Every link is moved, none removed.
	if out := k.run(0, "presentation", "convert", "--presentation", "anidb", "--mode", "franchise"); !strings.Contains(out, "6 shows, 1108 links") ||
		!strings.Contains(out, "move_link=1108") || strings.Contains(out, "remove_link") || !strings.Contains(out, "failed=0") {
		t.Errorf("convert:\n%s", out)
	}
	for _, p := range []string{
		"Naruto/Season 01/Naruto - S01E220 [AniDB Anime=239] [AniDB Episode=220].mkv",
		"Black Clover (2017)/Season 01/Black Clover (2017) - S01E170 [AniDB Anime=12665] [AniDB Episode=170].mkv",
	} {
		target, err := os.Readlink(filepath.Join(lib, p))
		if err != nil || !strings.HasPrefix(target, "/mnt/remote/decypharr/__all__/") {
			t.Errorf("%s -> %q %v", p, target, err)
		}
	}
	if out := k.run(0, "presentation", "convert", "--presentation", "anidb", "--mode", "franchise"); !strings.Contains(out, "planned ops: none") {
		t.Errorf("second convert:\n%s", out)
	}
}

// openStateDB opens Kura's database read-only for assertions the command
// line has no output for.
func openStateDB(t *testing.T, dataDir string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dataDir, "kura.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}
