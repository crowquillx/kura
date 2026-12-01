package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type cli struct {
	t      *testing.T
	global []string
}

func (c cli) run(wantCode int, args ...string) string {
	c.t.Helper()
	var out, errOut bytes.Buffer
	code := run(context.Background(), append(append([]string(nil), c.global...), args...), &out, &errOut)
	if code != wantCode {
		c.t.Fatalf("kura %s: exit %d, want %d\nstdout: %s\nstderr: %s", strings.Join(args, " "), code, wantCode, out.String(), errOut.String())
	}
	return out.String() + errOut.String()
}

// TestSmoke runs the whole flow in manifest mode: datasets, import, review,
// report, publish, a second run that changes nothing, and a manual decision.
func TestSmoke(t *testing.T) {
	dir := t.TempDir()
	fixtures := filepath.Join("..", "..", "internal", "mapping", "testdata")
	const rel = "/mnt/remote/debrid/__all__/Naruto.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE/"
	const show = "anime/Naruto (2002) [tvdbid-78857]/"
	links := strings.Join([]string{
		show + "Season 01/Naruto (2002) - S01E01 - 001 - Enter Naruto Uzumaki! [DVD v4]-JySzE.mkv\t" + rel + "Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv",
		show + "Season 01/Naruto (2002) - S01E03 - 003 - Sasuke and Sakura Friends or Foes [DVD v4]-JySzE.mkv\t" + rel + "Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv",
		show + "Season 03/Naruto (2002) - S03E21 - 104 - Run Idate Run! [DVD v4]-JySzE.mkv\t" + rel + "Naruto.104.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv",
		show + "Season 01/Naruto (2002) - S01E09 - 009 - Dangling.mkv\t" + rel + "Naruto.009.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv",
	}, "\n") + "\n"
	sizes := "100\t" + rel + "Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv\n" +
		"103\t" + rel + "Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv\n" +
		"104\t" + rel + "Naruto.104.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv\n"
	linksFile, sizesFile := filepath.Join(dir, "links.tsv"), filepath.Join(dir, "sizes.tsv")
	for p, body := range map[string]string{linksFile: links, sizesFile: sizes} {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	data, lib := filepath.Join(dir, "data"), filepath.Join(dir, "published")
	plain := cli{t, []string{"--data-dir", data}}
	k := cli{t, []string{"--data-dir", data, "--log-format", "json", "--manifest", linksFile, "--sizes", sizesFile}}

	plain.run(2)
	plain.run(2, "frobnicate")
	plain.run(1, "report", "--bogus-flag")
	if out := plain.run(1, "identify", "--rerun"); !strings.Contains(out, "no active import") {
		t.Errorf("identify without datasets: %s", out)
	}
	if out := plain.run(0, "datasets", "import-file", "anime-lists", filepath.Join(fixtures, "anime-lists.xml")); !strings.Contains(out, "anime-lists: activated") {
		t.Fatalf("import-file: %s", out)
	}
	plain.run(0, "datasets", "import-file", "animap", filepath.Join(fixtures, "animap.json"))
	if out := plain.run(0, "datasets", "status"); strings.Count(out, "active") != 2 {
		t.Fatalf("datasets status: %s", out)
	}
	plain.run(1, "datasets", "import-file", "anime-lists", linksFile) // not XML: rejected

	out := k.run(0, "import", "--root", "reference", "--library-path", "/library", "--mount-name", "debrid", "--mount-path", "/mnt/remote/debrid", "--mount-sentinel", "__all__")
	for _, want := range []string{"4 links", "4 assets (4 new", "auto:3", "review:1", "missing:1", "content_opens=0 content_bytes_read=0", "debrid:healthy"} {
		if !strings.Contains(out, want) {
			t.Errorf("import output lacks %q:\n%s", want, out)
		}
	}
	if out := k.run(0, "review", "list"); !strings.Contains(out, "positional_conflict") || !strings.Contains(out, "aid 239 ep 3 per") ||
		!strings.Contains(out, "aid 239 ep 103 per") || !strings.Contains(out, "1 identifications need review") {
		t.Errorf("review list:\n%s", out)
	}

	var rep reportData
	if err := json.Unmarshal([]byte(k.run(0, "report", "--json", "--state-hash")), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Anime != 1 || rep.Episodes != 3 || rep.AssetsByState["available"] != 3 || rep.AssetsByState["missing"] != 1 ||
		rep.IOTotal.ContentOpens != 0 || rep.IOTotal.ContentBytesRead != 0 || rep.IOTotal.MetadataCalls == 0 ||
		len(rep.ReviewReasons) != 1 || rep.ReviewReasons[0].Reason != "positional_conflict" || len(rep.StateHash) != 64 {
		t.Errorf("report: %+v", rep)
	}

	// Dry run: a plan, nothing on disk, no folder name stored.
	if out := k.run(0, "publish", "--presentation", "anidb", "--root", lib, "--mode", "anidb", "--dry-run"); !strings.Contains(out, "create_link=3") || !strings.Contains(out, "changed=0") {
		t.Errorf("dry run:\n%s", out)
	}
	if entries, _ := os.ReadDir(lib); len(entries) != 0 {
		t.Fatalf("dry run wrote %d entries", len(entries))
	}
	if out := k.run(0, "publish", "--presentation", "anidb"); !strings.Contains(out, "new folder names 1") || !strings.Contains(out, "missing kept 1") || !strings.Contains(out, "failed=0") {
		t.Errorf("publish:\n%s", out)
	}
	link := filepath.Join(lib, "Naruto [anidb-239]", "Season 01", "Naruto - S01E104.mkv")
	if target, err := os.Readlink(link); err != nil || target != rel+"Naruto.104.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv" {
		t.Fatalf("published link: %q %v", target, err)
	}
	if _, err := os.Lstat(filepath.Join(lib, "Naruto [anidb-239]", "Season 01", "Naruto - S01E003.mkv")); err == nil {
		t.Error("the wrong link was published")
	}
	if nfo, err := os.ReadFile(filepath.Join(lib, "Naruto [anidb-239]", "tvshow.nfo")); err != nil || !strings.Contains(string(nfo), `<uniqueid type="anidb" default="true">239</uniqueid>`) {
		t.Errorf("tvshow.nfo: %q %v", nfo, err)
	}

	// Second run: no change anywhere.
	hash := func() string {
		var r reportData
		if err := json.Unmarshal([]byte(k.run(0, "report", "--json", "--state-hash")), &r); err != nil {
			t.Fatal(err)
		}
		return r.StateHash
	}
	before := hash()
	if out := k.run(0, "import", "--root", "reference"); !strings.Contains(out, "events written 0, changed=false") {
		t.Errorf("second import:\n%s", out)
	}
	if out := k.run(0, "identify", "--rerun"); !strings.Contains(out, "4 unchanged, 0 created") {
		t.Errorf("identify --rerun:\n%s", out)
	}
	if out := k.run(0, "publish", "--presentation", "anidb"); !strings.Contains(out, "planned ops: none") {
		t.Errorf("second publish:\n%s", out)
	}
	if after := hash(); after != before {
		t.Error("the second run changed the state hash")
	}

	// A person settles the wrong link; it is then published and survives a re-run.
	var review []struct{ AssetID int64 }
	if err := json.Unmarshal([]byte(k.run(0, "review", "list", "--json")), &review); err != nil || len(review) != 1 {
		t.Fatalf("review json: %v %+v", err, review)
	}
	k.run(1, "review", "confirm", "--asset", "1", "--episode", "nonsense")
	k.run(0, "review", "confirm", "--asset", jsonInt(review[0].AssetID), "--episode", "239:103", "--note", "file name is right")
	if out := k.run(0, "identify", "--rerun"); !strings.Contains(out, "1 manual kept") {
		t.Errorf("identify after confirm:\n%s", out)
	}
	if out := k.run(0, "publish", "--presentation", "anidb"); !strings.Contains(out, "create_link=1") {
		t.Errorf("publish after confirm:\n%s", out)
	}
	if _, err := os.Readlink(filepath.Join(lib, "Naruto [anidb-239]", "Season 01", "Naruto - S01E103.mkv")); err != nil {
		t.Error(err)
	}
	if out := k.run(0, "review", "list"); !strings.Contains(out, "0 identifications need review") {
		t.Errorf("review list after confirm:\n%s", out)
	}

	// Conversion to mode "franchise": every link is moved, none removed,
	// every target stays; a second run does nothing.
	targets := func() map[string]bool {
		out := map[string]bool{}
		_ = filepath.WalkDir(lib, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.Type()&os.ModeSymlink != 0 {
				target, _ := os.Readlink(p)
				out[target] = true
			}
			return nil
		})
		return out
	}
	before2 := targets()
	if out := k.run(0, "presentation", "convert", "--presentation", "anidb", "--mode", "franchise", "--dry-run"); !strings.Contains(out, "move_link=4") || strings.Contains(out, "remove_link") || !strings.Contains(out, "changed=0") {
		t.Errorf("convert --dry-run:\n%s", out)
	}
	if out := k.run(0, "presentation", "list"); !strings.Contains(out, "anidb  anidb") {
		t.Errorf("the dry run changed the mode:\n%s", out)
	}
	if out := k.run(0, "presentation", "convert", "--presentation", "anidb", "--mode", "franchise"); !strings.Contains(out, "move_link=4") || strings.Contains(out, "remove_link") || !strings.Contains(out, "failed=0") {
		t.Errorf("convert:\n%s", out)
	}
	if after := targets(); len(after) != 4 || len(before2) != 4 {
		t.Errorf("targets before %d, after %d", len(before2), len(after))
	} else {
		for target := range before2 {
			if !after[target] {
				t.Errorf("target %s lost its link", target)
			}
		}
	}
	// Without a metadata source the names are the datasets': no English
	// title and no year.
	if _, err := os.Readlink(filepath.Join(lib, "Naruto", "Season 01", "Naruto - S01E103 [AniDB Anime=239] [AniDB Episode=103].mkv")); err != nil {
		t.Error(err)
	}
	if _, err := os.Lstat(filepath.Join(lib, "Naruto [anidb-239]")); !os.IsNotExist(err) {
		t.Errorf("the old show folder is still there: %v", err)
	}
	if out := k.run(0, "presentation", "convert", "--presentation", "anidb", "--mode", "franchise"); !strings.Contains(out, "planned ops: none") {
		t.Errorf("second convert:\n%s", out)
	}
	if out := k.run(0, "presentation", "shows", "--presentation", "anidb"); !strings.Contains(out, "show 1: Naruto\n") || !strings.Contains(out, "Season 01  aid 239") {
		t.Errorf("presentation shows:\n%s", out)
	}
	// The layout actions through the command line: a title, a season.
	if out := k.run(0, "presentation", "rename", "--presentation", "anidb", "--show", "1", "--title", "Naruto: Classic"); !strings.Contains(out, "show 1: Naruto_ Classic") {
		t.Errorf("presentation rename:\n%s", out)
	}
	if out := k.run(0, "presentation", "place", "--presentation", "anidb", "--aid", "239", "--season", "2"); !strings.Contains(out, "Season 02  aid 239") {
		t.Errorf("presentation place:\n%s", out)
	}
	if out := k.run(0, "presentation", "renumber", "--presentation", "anidb", "--show", "1"); !strings.Contains(out, "Season 01  aid 239") {
		t.Errorf("presentation renumber:\n%s", out)
	}
	if out := k.run(0, "publish", "--presentation", "anidb"); !strings.Contains(out, "move_link=4") || strings.Contains(out, "remove_link") {
		t.Errorf("publish after the rename:\n%s", out)
	}
	k.run(1, "publish", "--presentation", "anidb", "--mode", "anidb")
	k.run(1, "presentation", "convert", "--presentation", "anidb", "--mode", "tvdb")
	// No test of this package has a metadata source.
	k.run(1, "metadata", "refresh")
	if out := k.run(0, "metadata", "status"); !strings.Contains(out, "AniList false, ani.zip false") {
		t.Errorf("metadata status:\n%s", out)
	}
}

func jsonInt(v int64) string { b, _ := json.Marshal(v); return string(b) }
