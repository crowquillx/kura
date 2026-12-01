package main

import (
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
	for _, f := range []string{"anime-list-master.xml", "animap.json", "tanime-debrid-links.tsv", "tanime-debrid-sizes.tsv"} {
		files[f] = filepath.Join(local, f)
		if _, err := os.Stat(files[f]); err != nil {
			t.Skipf("local data not present (%s)", f)
		}
	}
	dir := t.TempDir()
	data, lib := filepath.Join(dir, "data"), filepath.Join(dir, "library")
	plain := cli{t, []string{"--data-dir", data}}
	k := cli{t, []string{"--data-dir", data, "--manifest", files["tanime-debrid-links.tsv"], "--sizes", files["tanime-debrid-sizes.tsv"]}}
	plain.run(0, "datasets", "import-file", "anime-lists", files["anime-list-master.xml"])
	plain.run(0, "datasets", "import-file", "animap", files["animap.json"])
	out := k.run(0, "import", "--root", "tanime", "--library-path", "/library", "--mount-path", "/mnt/remote/decypharr", "--mount-sentinel", "__all__")
	for _, want := range []string{"1127 links", "1114 assets (1114 new", "auto:1096", "review:18", "content_opens=0 content_bytes_read=0"} {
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
	if reasons["positional_conflict"] != 17 || reasons["ambiguous_anime"] != 1 || len(reasons) != 2 {
		t.Errorf("review reasons: %v", reasons)
	}
	if rep.IOTotal.ContentOpens != 0 || rep.IOTotal.ContentBytesRead != 0 {
		t.Errorf("content counters: %+v", rep.IOTotal)
	}
	// Every JySzE file that Sonarr linked under the wrong episode shows both
	// candidates in the review queue.
	review := k.run(0, "review", "list")
	if !strings.Contains(review, "aid 239 ep 3 per") || !strings.Contains(review, "aid 239 ep 103 per") || !strings.Contains(review, "18 identifications need review") {
		t.Errorf("review list:\n%.2000s", review)
	}
	if out := k.run(0, "publish", "--presentation", "anidb", "--root", lib); !strings.Contains(out, "6 shows, 1096 links, 6 sidecars") || !strings.Contains(out, "failed=0") {
		t.Errorf("publish:\n%s", out)
	}
	for _, p := range []string{
		"Naruto [anidb-239]/Season 01/Naruto - S01E220.mkv",
		"Naruto Shippuuden [anidb-4880]/Season 01/Naruto Shippuuden - S01E500.mkv",
		"Boruto - Naruto Next Generations [anidb-12661]/Season 01/Boruto - Naruto Next Generations - S01E293.mkv",
		"Inuyasha [anidb-144]/Season 01/Inuyasha - S01E001-E026.mkv",
		"Black Clover (2017) [anidb-12665]/Season 01/Black Clover (2017) - S01E170.mkv",
	} {
		target, err := os.Readlink(filepath.Join(lib, p))
		if err != nil || !strings.HasPrefix(target, "/mnt/remote/decypharr/__all__/") {
			t.Errorf("%s -> %q %v", p, target, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(lib, "Naruto [anidb-239]/Season 01/Naruto - S01E003.mkv")); err == nil {
		t.Error("the wrong link for episode 3 was published")
	}
	// Second run: a no-op.
	before := report()
	if out := k.run(0, "import", "--root", "tanime"); !strings.Contains(out, "events written 0, changed=false") {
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
}
