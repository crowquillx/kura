package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

type cli struct {
	t      *testing.T
	global []string
}

// runJSON is run for a command that must print one JSON document into v.
func (c cli) runJSON(v any, args ...string) {
	c.t.Helper()
	if out, _ := c.output(0, args...); json.Unmarshal([]byte(out), v) != nil {
		c.t.Fatalf("kura %s printed no JSON: %s", strings.Join(args, " "), out)
	}
}

func (c cli) run(wantCode int, args ...string) string {
	c.t.Helper()
	stdout, stderr := c.output(wantCode, args...)
	return stdout + stderr
}

func (c cli) output(wantCode int, args ...string) (stdout, stderr string) {
	c.t.Helper()
	var out, errOut bytes.Buffer
	code := run(context.Background(), append(append([]string(nil), c.global...), args...), &out, &errOut)
	if code != wantCode {
		c.t.Fatalf("kura %s: exit %d, want %d\nstdout: %s\nstderr: %s", strings.Join(args, " "), code, wantCode, out.String(), errOut.String())
	}
	return out.String(), errOut.String()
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
	if out := plain.run(1, "datasets", "import-file", "--json", "anime-lists", linksFile); !strings.Contains(out, `"rejected"`) {
		t.Errorf("import-file --json of a rejected file: %s", out)
	}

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
	if _, err := os.Lstat(lib); !os.IsNotExist(err) {
		t.Fatalf("the dry run created the library root: %v", err)
	}
	if out := k.run(0, "presentation", "list"); strings.Contains(out, lib) {
		t.Fatalf("the dry run stored the presentation:\n%s", out)
	}
	k.run(0, "publish", "--presentation", "anidb", "--root", lib+"-new", "--dry-run") // mode franchise
	if out := k.run(0, "publish", "--presentation", "anidb", "--root", lib, "--mode", "anidb"); !strings.Contains(out, "new folder names 1") || !strings.Contains(out, "missing kept 1") || !strings.Contains(out, "failed=0") {
		t.Errorf("publish:\n%s", out)
	}
	if out := k.run(1, "publish", "--presentation", "other", "--root", lib, "--dry-run"); !strings.Contains(out, "already has root") {
		t.Errorf("dry run on the root of another presentation:\n%s", out)
	}
	var listed []struct {
		Name string `json:"name"`
		Root string `json:"root_path"`
	}
	if k.runJSON(&listed, "presentation", "list", "--json"); len(listed) != 1 || listed[0].Name != "anidb" || listed[0].Root != lib {
		t.Errorf("presentation list --json: %+v", listed)
	}
	k.run(1, "presentation", "list", "--bogus-flag")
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
	var confirmed struct {
		AssetID int64 `json:"asset_id"`
	}
	if k.runJSON(&confirmed, "review", "confirm", "--asset", jsonInt(review[0].AssetID), "--episode", "239:103", "--note", "file name is right", "--json"); confirmed.AssetID != review[0].AssetID {
		t.Errorf("review confirm --json: %+v", confirmed)
	}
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
	if out := k.run(0, "presentation", "shows", "--presentation", "anidb"); !strings.Contains(out, "[manual season order]") {
		t.Errorf("a placement by number did not make the order manual:\n%s", out)
	}
	if out := k.run(0, "presentation", "renumber", "--presentation", "anidb", "--show", "1"); !strings.Contains(out, "Season 01  aid 239") || strings.Contains(out, "manual season order") {
		t.Errorf("presentation renumber:\n%s", out)
	}
	// The season order, of one show and of the presentation (ADR 0026).
	animeRow := regexp.MustCompile(`aid 239\s+anime (\d+)`).FindStringSubmatch(k.run(0, "presentation", "shows", "--presentation", "anidb"))
	if animeRow == nil {
		t.Fatal("no anime row ID in presentation shows")
	}
	if out := k.run(0, "presentation", "season-order", "--presentation", "anidb", "--show", "1", "--order", animeRow[1], "--dry-run"); !strings.Contains(out, "dry run: nothing was stored") || !strings.Contains(out, "[manual season order]") {
		t.Errorf("season-order --dry-run:\n%s", out)
	}
	if out := k.run(0, "presentation", "season-order", "--presentation", "anidb", "--show", "1", "--order", animeRow[1]); !strings.Contains(out, "[manual season order]") {
		t.Errorf("season-order --order:\n%s", out)
	}
	if out := k.run(0, "presentation", "season-order", "--presentation", "anidb", "--show", "1", "--mode", "release"); strings.Contains(out, "manual season order") {
		t.Errorf("season-order --mode release:\n%s", out)
	}
	k.run(1, "presentation", "season-order", "--presentation", "anidb", "--show", "1", "--order", "x")
	k.run(1, "presentation", "season-order", "--presentation", "anidb", "--mode", "sometimes")
	if out := k.run(0, "presentation", "season-order", "--presentation", "anidb", "--mode", "frozen"); !strings.Contains(out, "season order frozen") {
		t.Errorf("season-order --mode frozen:\n%s", out)
	}
	if out := k.run(0, "presentation", "list"); !strings.Contains(out, "frozen") {
		t.Errorf("presentation list:\n%s", out)
	}
	k.run(0, "presentation", "season-order", "--presentation", "anidb", "--mode", "release")
	if out := k.run(0, "publish", "--presentation", "anidb"); !strings.Contains(out, "move_link=4") || strings.Contains(out, "remove_link") {
		t.Errorf("publish after the rename:\n%s", out)
	}
	// The show ID mode, for one show and for the presentation: only the
	// show's tvshow.nfo is rewritten, and the ID is the one first assigned.
	out = k.run(0, "presentation", "show-id", "--presentation", "anidb", "--show", "1", "--mode", "synthetic_imdb")
	id := regexp.MustCompile(`\[imdb (tt9\d{9})\]`).FindStringSubmatch(out)
	if id == nil || !strings.HasSuffix(id[1], "000001") || !strings.Contains(out, "show ID mode set on the show") {
		t.Fatalf("presentation show-id --show:\n%s", out)
	}
	if out := k.run(0, "publish", "--presentation", "anidb", "--dry-run"); !strings.Contains(out, "planned ops: write_file=1\n") {
		t.Errorf("the plan after a show ID mode change:\n%s", out)
	}
	k.run(0, "publish", "--presentation", "anidb")
	k.run(0, "presentation", "show-id", "--presentation", "anidb", "--show", "1", "--mode", "inherit")
	if out := k.run(0, "presentation", "show-id", "--presentation", "anidb", "--mode", "synthetic_imdb"); !strings.Contains(out, "show ID mode synthetic_imdb") || !strings.Contains(out, "no real title") {
		t.Errorf("presentation show-id:\n%s", out)
	}
	if out := k.run(0, "presentation", "shows", "--presentation", "anidb"); !strings.Contains(out, "[imdb "+id[1]+"]") || strings.Contains(out, "set on the show") {
		t.Errorf("presentation shows after the mode change:\n%s", out)
	}
	if out := k.run(0, "publish", "--presentation", "anidb", "--dry-run"); !strings.Contains(out, "planned ops: none") {
		t.Errorf("the same ID by another mode planned something:\n%s", out)
	}
	if out := k.run(0, "presentation", "list"); !strings.Contains(out, "synthetic_imdb") {
		t.Errorf("presentation list:\n%s", out)
	}
	k.run(1, "presentation", "show-id", "--presentation", "anidb")
	k.run(1, "presentation", "show-id", "--presentation", "anidb", "--mode", "imdb")
	k.run(1, "presentation", "show-id", "--presentation", "anidb", "--mode", "inherit")
	k.run(1, "presentation", "show-id", "--presentation", "anidb", "--show", "99", "--mode", "none")
	k.run(1, "publish", "--presentation", "anidb", "--mode", "anidb")
	k.run(1, "presentation", "convert", "--presentation", "anidb", "--mode", "tvdb")
	// No test of this package has a metadata source.
	k.run(1, "metadata", "refresh")
	if out := k.run(0, "metadata", "status"); !strings.Contains(out, "AniList false, ani.zip false") {
		t.Errorf("metadata status:\n%s", out)
	}

	// A reference library another tool owns: a real directory, listed only.
	// It holds Naruto, which the library above holds too.
	shoko := filepath.Join(dir, "shoko")
	if err := os.MkdirAll(filepath.Join(shoko, "Naruto [AniDB Anime=239]", "Season 1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/nowhere/naruto-001.mkv", filepath.Join(shoko, "Naruto [AniDB Anime=239]", "Season 1", "Naruto - 001.mkv")); err != nil {
		t.Fatal(err)
	}
	plain.run(1, "ownership", "scan")
	if out := plain.run(0, "ownership", "list"); !strings.Contains(out, "0 library anime are owned") {
		t.Errorf("ownership list before a reference root exists:\n%s", out)
	}
	if out := plain.run(0, "import", "--reference-name", "shoko", "--reference-path", shoko); !strings.Contains(out, "1 entries (1 added, 0 removed)") ||
		!strings.Contains(out, "1 library anime are owned by a reference library (1 new") {
		t.Errorf("import of a reference root:\n%s", out)
	}
	if out := plain.run(0, "ownership", "list", "--entries"); !strings.Contains(out, "same") || !strings.Contains(out, "Naruto [AniDB Anime=239]") ||
		!strings.Contains(out, "1 library anime are owned by a reference library; 1 reference entries; acquire.owned_elsewhere = refuse") {
		t.Errorf("ownership list:\n%s", out)
	}
	if out := plain.run(0, "ownership", "check", "--aid", "239"); !strings.Contains(out, "owned elsewhere (same)") {
		t.Errorf("ownership check:\n%s", out)
	}
	if out := plain.run(0, "ownership", "check", "--aid", "5"); !strings.Contains(out, "no reference library holds it") {
		t.Errorf("ownership check of another anime:\n%s", out)
	}
	if out := plain.run(0, "ownership", "scan", "--root", "shoko"); !strings.Contains(out, "(0 added, 0 removed)") {
		t.Errorf("a second reference scan:\n%s", out)
	}
	var owned reportData
	if err := json.Unmarshal([]byte(plain.run(0, "report", "--json")), &owned); err != nil || owned.ReferenceEntries != 1 || owned.OwnershipConflicts != 1 {
		t.Errorf("report: %d entries, %d conflicts, %v", owned.ReferenceEntries, owned.OwnershipConflicts, err)
	}
	// Nothing in the reference library was touched.
	if target, err := os.Readlink(filepath.Join(shoko, "Naruto [AniDB Anime=239]", "Season 1", "Naruto - 001.mkv")); err != nil || target != "/nowhere/naruto-001.mkv" {
		t.Errorf("the reference library changed: %q %v", target, err)
	}
}

// TestPrintPublishFailed: failed operations are an error in both forms, and
// the JSON form is still printed in full.
func TestPrintPublishFailed(t *testing.T) {
	for _, asJSON := range []bool{false, true} {
		for failed, want := range map[int]string{0: "", 2: "2 operations failed"} {
			var buf bytes.Buffer
			var res app.PublishOutcome
			res.Result.Counts.Failed = failed
			got := ""
			if err := (&env{out: &buf}).printPublish("publish", db.Presentation{Name: "anime"}, res, false, asJSON, nil); err != nil {
				got = err.Error()
			}
			if got != want {
				t.Errorf("json %v, %d failed: error %q, want %q", asJSON, failed, got, want)
			}
			var out publishOutput
			if asJSON && (json.Unmarshal(buf.Bytes(), &out) != nil || out.Result.Failed != failed) {
				t.Errorf("%d failed: JSON %s", failed, buf.String())
			}
		}
	}
}

func jsonInt(v int64) string { b, _ := json.Marshal(v); return string(b) }

// TestSettingsCLI: the command line reads and writes the settings the API
// validates, before any account exists, and never prints a secret.
func TestSettingsCLI(t *testing.T) {
	dir := t.TempDir()
	k := cli{t, []string{"--data-dir", filepath.Join(dir, "data")}}
	if out := k.run(0, "settings", "get", "scan.interval_minutes"); strings.TrimSpace(out) != "15" {
		t.Errorf("default: %q", out)
	}
	if out := k.run(0, "settings", "set", "scan.interval_minutes", "30"); !strings.Contains(out, "scan.interval_minutes = 30") {
		t.Errorf("set: %q", out)
	}
	for _, bad := range [][]string{
		{"set", "scan.interval_minutes", "-1"}, {"set", "scan.interval_minutes", "soon"}, {"set", "no.such.setting", "1"},
		{"set", "acquire.owned_elsewhere", "sometimes"}, {"set", "media_server.nonsense", "1"}, {"set", "media_server.enabled", "true"},
		{"set", "media_server.api_key", ""}, {"get", "nope"}, {"unset", "media_server.base_url"}, {"frobnicate"}, {"set", "publish.auto"},
	} {
		k.run(1, append([]string{"settings"}, bad...)...)
	}
	if out := k.run(0, "settings", "get", "scan.interval_minutes"); strings.TrimSpace(out) != "30" {
		t.Errorf("a refused value changed the setting: %q", out)
	}
	// Plain text for an enum, a list as comma-separated text, JSON for the rest.
	k.run(0, "settings", "set", "acquire.owned_elsewhere", "warn")
	k.run(0, "settings", "set", "publish.auto", "true")
	if out := k.run(0, "settings", "set", "import.path_map", `[{"From":"/a","To":"/b"}]`); !strings.Contains(out, `"From":"/a"`) {
		t.Errorf("path map: %q", out)
	}
	if out := k.run(0, "settings", "unset", "acquire.owned_elsewhere"); !strings.Contains(out, `"refuse"`) {
		t.Errorf("unset: %q", out)
	}

	var unset struct {
		Key   string `json:"key"`
		Value int    `json:"value"`
	}
	if k.runJSON(&unset, "settings", "unset", "scan.interval_minutes", "--json"); unset.Key != "scan.interval_minutes" || unset.Value != 15 {
		t.Errorf("unset --json: %+v", unset)
	}
	// A reset is for secrets whose key file is gone; it refuses while they can be read.
	k.run(1, "secrets", "reset", "--yes")
	if err := os.Remove(filepath.Join(dir, "data", "secret.key")); err != nil {
		t.Fatal(err)
	}
	var reset struct {
		Removed *int `json:"removed"`
	}
	if k.runJSON(&reset, "secrets", "reset", "--yes", "--json"); reset.Removed == nil {
		t.Error("secrets reset --json lacks removed")
	}

	// The media server: fields, and a write-only key read from a file.
	const secret = "silo-key-0123456789abcdef"
	keyFile := filepath.Join(dir, "key")
	if err := os.WriteFile(keyFile, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	k.run(0, "settings", "set", "media_server.base_url", "http://silo.invalid:8096")
	if out := k.run(0, "settings", "set", "media_server.api_key", "--value-file", keyFile); strings.Contains(out, secret) || !strings.Contains(out, "(set)") {
		t.Errorf("setting the key printed it: %q", out)
	}
	k.run(0, "settings", "set", "media_server.enabled", "true")
	k.run(0, "settings", "set", "anidb.username", "12345") // a string made of digits stays a string
	k.run(0, "settings", "set", "anidb.password", "hunter2-hunter2")
	k.run(0, "settings", "set", "seadex.cache_hours", "12")
	list := k.run(0, "settings", "list")
	jsonList := k.run(0, "settings", "list", "--json")
	one := k.run(0, "settings", "get", "media_server.api_key", "--json")
	for _, out := range []string{list, jsonList, one, k.run(0, "settings", "get", "anidb.password")} {
		if strings.Contains(out, secret) || strings.Contains(out, "hunter2") {
			t.Fatalf("a secret was printed:\n%s", out)
		}
	}
	for _, want := range []string{"media_server.api_key", "(set)", "media_server.enabled", "anidb.password", "seadex.cache_hours", "identify.folder_consensus_min_files", "allow|warn|refuse", "scan.interval_minutes"} {
		if !strings.Contains(list, want) {
			t.Errorf("list lacks %q:\n%s", want, list)
		}
	}
	if out := k.run(0, "settings", "get", "anidb.username"); strings.TrimSpace(out) != `"12345"` {
		t.Errorf("anidb.username: %q", out)
	}
	if out := k.run(0, "settings", "list", "--modified"); strings.Contains(out, "retention.jobs_days") || !strings.Contains(out, "publish.auto") {
		t.Errorf("list --modified:\n%s", out)
	}
	// Another field changes; the key stays.
	k.run(0, "settings", "set", "media_server.library_id", "7")
	if out := k.run(0, "settings", "get", "media_server.api_key"); strings.TrimSpace(out) != "(set)" {
		t.Errorf("the key was lost by another change: %q", out)
	}
	// Clearing the key also disables the media server.
	if out := k.run(0, "settings", "unset", "media_server.api_key"); !strings.Contains(out, "(not set)") {
		t.Errorf("unset key: %q", out)
	}
	if out := k.run(0, "settings", "get", "media_server.enabled"); strings.TrimSpace(out) != "false" {
		t.Errorf("enabled after the key was cleared: %q", out)
	}
	if out := k.run(0, "settings", "unset", "anidb.password"); !strings.Contains(out, "(not set)") {
		t.Errorf("unset password: %q", out)
	}
}

// TestPublishQueuesMediaServerScan: a publish from the command line that
// changed something leaves the scan requests for the media server as a job
// row, as the server's own publish does. The command sends nothing itself;
// a dry run and a publish that changes nothing queue nothing.
func TestPublishQueuesMediaServerScan(t *testing.T) {
	dir := t.TempDir()
	fixtures := filepath.Join("..", "..", "internal", "mapping", "testdata")
	const rel = "/mnt/remote/debrid/__all__/Naruto.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE/"
	linksFile := filepath.Join(dir, "links.tsv")
	if err := os.WriteFile(linksFile, []byte("anime/Naruto (2002) [tvdbid-78857]/Season 01/Naruto (2002) - S01E01 - 001 - Enter Naruto Uzumaki! [DVD v4]-JySzE.mkv\t"+
		rel+"Naruto.001.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	data, lib := filepath.Join(dir, "data"), filepath.Join(dir, "published")
	k := cli{t, []string{"--data-dir", data, "--manifest", linksFile}}
	k.run(0, "datasets", "import-file", "anime-lists", filepath.Join(fixtures, "anime-lists.xml"))
	k.run(0, "datasets", "import-file", "animap", filepath.Join(fixtures, "animap.json"))
	k.run(0, "import", "--root", "reference", "--library-path", "/library", "--mount-name", "debrid", "--mount-path", "/mnt/remote/debrid", "--mount-sentinel", "__all__")
	keyFile := filepath.Join(dir, "key")
	if err := os.WriteFile(keyFile, []byte("silo-key-0123456789abcdef\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	k.run(0, "settings", "set", "media_server.base_url", "http://silo.invalid:8096")
	k.run(0, "settings", "set", "media_server.api_key", "--value-file", keyFile)
	k.run(0, "settings", "set", "media_server.enabled", "true")

	pending := func() []db.Job {
		t.Helper()
		st, err := store.Open(context.Background(), filepath.Join(data, "kura.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		var out []db.Job
		rows, err := st.ReadDB().QueryContext(context.Background(), `SELECT id, kind, state, payload FROM jobs WHERE kind = ?`, app.KindNotify)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var j db.Job
			if err := rows.Scan(&j.ID, &j.Kind, &j.State, &j.Payload); err != nil {
				t.Fatal(err)
			}
			out = append(out, j)
		}
		return out
	}
	if out := k.run(0, "publish", "--presentation", "anidb", "--root", lib, "--mode", "anidb", "--dry-run"); strings.Contains(out, "media server") || len(pending()) != 0 {
		t.Fatalf("a dry run queued a scan request:\n%s", out)
	}
	out := k.run(0, "publish", "--presentation", "anidb", "--root", lib, "--mode", "anidb")
	jobs := pending()
	if !strings.Contains(out, "media server: 1 directories queued") || len(jobs) != 1 || jobs[0].State != "queued" ||
		!strings.Contains(jobs[0].Payload, filepath.Join(lib, "Naruto")) {
		t.Fatalf("publish:\n%s\njobs: %+v", out, jobs)
	}
	// Nothing changed: nothing more is queued, and the row is as it was.
	if out := k.run(0, "publish", "--presentation", "anidb"); strings.Contains(out, "media server") {
		t.Errorf("an unchanged publish reported a scan request:\n%s", out)
	}
	if again := pending(); len(again) != 1 || again[0].Payload != jobs[0].Payload {
		t.Errorf("jobs after an unchanged publish: %+v", again)
	}
}
