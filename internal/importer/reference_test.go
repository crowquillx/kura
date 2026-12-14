package importer

import (
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"testing"

	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

func TestReferenceAID(t *testing.T) {
	cases := map[string]int{
		"Show Name [AniDB Anime=239]":       239,
		"Show Name [anidb-239]":             239,
		"Show Name {anidb-239}":             239,
		"Show - 01 [anidb-17].mkv":          17,
		"Show Name [anidbid-5]":             5,
		"Show Name [tvdbid-78857]":          0,
		"Show Name [AniDB Animation=239]":   0,
		"Show about AniDB 239":              0,
		"Show Name [anidb-0]":               0,
		"Show Name [anidb-abc]":             0,
		"Season 01":                         0,
		"Show Name [AniDB Anime=239][x264]": 239,
	}
	for name, want := range cases {
		if got := ReferenceAID(name); got != want {
			t.Errorf("ReferenceAID(%q) = %d, want %d", name, got, want)
		}
	}
}

const refRoot = "/shoko"

func refEntries(v *env) []string {
	v.t.Helper()
	rows, err := v.st.Q().ListReferenceEntries(v.ctx)
	v.must(err)
	var out []string
	for _, r := range rows {
		out = append(out, fmt.Sprintf("%s|%d|%s|%s", r.RootName, r.AnidbAid, r.ShowFolder, r.SeasonFolder))
	}
	sort.Strings(out)
	return out
}

// TestScanReference walks a tree shaped like a Shoko-driven symlink library
// with nothing but directory listings, and checks that a second run writes
// nothing, that a vanished show is removed, and that a listing that fails
// or a root that comes back empty removes nothing.
func TestScanReference(t *testing.T) {
	v := newEnv(t)
	_, err := v.st.Q().InsertStorageRoot(v.ctx, db.InsertStorageRootParams{Name: "shoko", Kind: RootReference, Path: refRoot, MediaPath: refRoot, CreatedAt: v.st.Now()})
	v.must(err)
	// Tag on the show folder; tag on season folders; tags on files only;
	// a show folder that is itself a link; a folder with no tag at all.
	v.must(v.mem.AddDir(refRoot + "/Alpha [AniDB Anime=10]/Season 1"))
	v.must(v.mem.AddSymlink(refRoot+"/Alpha [AniDB Anime=10]/Season 1/Alpha - 01.mkv", "/elsewhere/a01.mkv"))
	v.must(v.mem.AddDir(refRoot + "/Beta/Season 1 [anidb-20]"))
	v.must(v.mem.AddDir(refRoot + "/Beta/Season 2 {anidb-21}"))
	v.must(v.mem.AddSymlink(refRoot+"/Gamma/Season 1/Gamma - 01 [anidb-30].mkv", "/elsewhere/g01.mkv"))
	v.must(v.mem.AddSymlink(refRoot+"/Gamma/Season 1/Gamma - 02 [anidb-30].mkv", "/elsewhere/g02.mkv"))
	v.must(v.mem.AddSymlink(refRoot+"/Gamma/Gamma Film [anidb-31].mkv", "/elsewhere/gf.mkv"))
	v.must(v.mem.AddSymlink(refRoot+"/Delta [anidb-40]", "/elsewhere/delta"))
	v.must(v.mem.AddDir(refRoot + "/Untagged/Season 1"))
	// Too deep to be listed.
	v.must(v.mem.AddSymlink(refRoot+"/Gamma/Season 1/extras/deep/Thing [anidb-99].mkv", "/elsewhere/x.mkv"))

	count := fsmeta.NewCounting(v.mem)
	rep, err := ScanReference(v.ctx, count, v.st, "shoko")
	v.must(err)
	want := []string{
		"shoko|10|Alpha [AniDB Anime=10]|",
		"shoko|20|Beta|Season 1 [anidb-20]",
		"shoko|21|Beta|Season 2 {anidb-21}",
		"shoko|30|Gamma|Season 1",
		"shoko|31|Gamma|",
		"shoko|40|Delta [anidb-40]|",
	}
	sort.Strings(want)
	if got := refEntries(v); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("entries:\n got %v\nwant %v", got, want)
	}
	if rep.Added != 6 || rep.Removed != 0 || rep.Entries != 6 || !rep.Changed() {
		t.Errorf("report %+v", rep)
	}
	io := count.Snapshot()
	if io.Lstat.Calls+io.Stat.Calls+io.Readlink.Calls != 0 || io.ReadDir.Calls == 0 {
		t.Errorf("a reference scan may only list directories: %+v", io)
	}
	if vs := v.mem.Violations(); len(vs) > 0 {
		t.Errorf("content access: %v", vs)
	}
	root, err := v.st.Q().GetStorageRootByName(v.ctx, "shoko")
	v.must(err)
	if !root.LastScanAt.Valid {
		t.Error("last_scan_at was not set")
	}

	// A second run over the same tree writes no state and no event.
	before, err := v.st.Dump(v.ctx, store.StateTables...)
	v.must(err)
	rep, err = ScanReference(v.ctx, count, v.st, "shoko")
	v.must(err)
	after, err := v.st.Dump(v.ctx, store.StateTables...)
	v.must(err)
	if before != after || rep.Changed() {
		t.Errorf("the second scan changed state: %+v", rep)
	}

	// A listing that fails keeps what was known below it.
	v.mem.SetError(refRoot+"/Beta", errors.New("input/output error"))
	rep, err = ScanReference(v.ctx, count, v.st, "shoko")
	v.must(err)
	if rep.Removed != 0 || rep.Held == "" || len(rep.WalkErrors) != 1 || len(refEntries(v)) != 6 {
		t.Errorf("after a failed listing: %+v, %v", rep, refEntries(v))
	}
	v.mem.SetError(refRoot+"/Beta", nil)

	// A show that is gone is removed.
	v.must(v.mem.Remove(refRoot + "/Delta [anidb-40]"))
	rep, err = ScanReference(v.ctx, count, v.st, "shoko")
	v.must(err)
	if rep.Removed != 1 || rep.Added != 0 || len(refEntries(v)) != 5 {
		t.Errorf("after a removal: %+v, %v", rep, refEntries(v))
	}

	// An unreadable root is an error; an empty one removes nothing.
	v.mem.SetError(refRoot, fs.ErrNotExist)
	if _, err := ScanReference(v.ctx, count, v.st, "shoko"); err == nil {
		t.Error("an unreadable root must fail the scan")
	}
	v.mem.SetError(refRoot, nil)
	for _, name := range []string{"Alpha [AniDB Anime=10]", "Beta", "Gamma", "Untagged"} {
		v.must(v.mem.Remove(refRoot + "/" + name))
	}
	rep, err = ScanReference(v.ctx, count, v.st, "shoko")
	v.must(err)
	if rep.Removed != 0 || rep.Held == "" || len(refEntries(v)) != 5 {
		t.Errorf("an empty root must remove nothing: %+v, %v", rep, refEntries(v))
	}

	// Only a reference root is scanned this way.
	if _, err := ScanReference(v.ctx, count, v.st, "reference"); err == nil {
		t.Error("a library root was scanned as a reference root")
	}
}
