package publish

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/crowquillx/kura/internal/fsmeta"
)

var bg = context.Background()

func TestNoContentReads(t *testing.T) {
	fsmeta.AssertNoContentReads(t, ".", "../fsmeta")
}

// env is a library root with a sibling "remote" directory whose name shares
// the root's prefix, so any prefix check that ignores component boundaries
// would confuse the two.
type env struct {
	t      testing.TB
	base   string
	root   string
	remote string
	pub    *Publisher
	j      *MemJournal
}

func newEnv(t testing.TB, mod ...func(*Config)) *env {
	t.Helper()
	base := t.TempDir()
	e := &env{t: t, base: base, root: filepath.Join(base, "library"), remote: filepath.Join(base, "library-remote")}
	must(t, os.Mkdir(e.root, 0o755))
	must(t, os.Mkdir(e.remote, 0o755))
	cfg := Config{Root: e.root, AllowedTargets: []string{e.remote}}
	for _, f := range mod {
		f(&cfg)
	}
	pub, err := New(cfg)
	must(t, err)
	e.pub = pub
	e.j = NewMemJournal(NewOwned())
	return e
}

func (e *env) target(name string) string { return e.remote + "/" + name }

func (e *env) plan(d Desired) Plan {
	e.t.Helper()
	pl, err := e.pub.Plan(bg, d, e.j.Owned())
	must(e.t, err)
	return pl
}

func (e *env) sync(d Desired, opts Options) Result {
	e.t.Helper()
	res, err := e.pub.Apply(bg, e.plan(d), e.j, opts)
	must(e.t, err)
	// Ops begun ahead and then skipped (a mount that is down, drift, the
	// removal gate) are discarded: a finished Apply leaves nothing pending.
	if pending, _ := e.j.Pending(); len(pending) != 0 {
		e.t.Fatalf("Apply finished with %d pending journal ops: %v", len(pending), pending)
	}
	return res
}

func (e *env) link(rel, target, key string) Link {
	return Link{RelPath: rel, Target: e.target(target), Key: key}
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// snapshot describes every entry under dir: "D", "L:<target>" or "F:<content>".
func snapshot(t testing.TB, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	must(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		if rel == "." {
			return nil
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			out[rel] = "L:" + target
		case d.IsDir():
			out[rel] = "D"
		default:
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			out[rel] = "F:" + string(b)
		}
		return nil
	}))
	return out
}

// expect is the snapshot a fully published desired state must produce, plus
// any extra (foreign) entries.
func expect(d Desired, extra map[string]string) map[string]string {
	out := map[string]string{}
	add := func(rel, v string) {
		out[rel] = v
		for _, a := range ancestors(rel) {
			out[a] = "D"
		}
	}
	for k, v := range extra {
		add(k, v)
	}
	for _, l := range d.Links {
		add(l.RelPath, "L:"+l.Target)
	}
	for _, f := range d.Files {
		add(f.RelPath, "F:"+string(f.Content))
	}
	return out
}

func diffSnap(t testing.TB, got, want map[string]string) {
	t.Helper()
	keys := map[string]bool{}
	for k := range got {
		keys[k] = true
	}
	for k := range want {
		keys[k] = true
	}
	for _, k := range sortedKeys(keys) {
		if got[k] != want[k] {
			t.Errorf("tree differs at %q: got %q, want %q", k, got[k], want[k])
		}
	}
}

func kinds(pl Plan) []string {
	var out []string
	for _, op := range pl.Ops {
		out = append(out, string(op.Kind)+" "+op.RelPath)
	}
	return out
}

func noTemps(t testing.TB, dir string) {
	t.Helper()
	for rel := range snapshot(t, dir) {
		if strings.Contains(rel, TempPrefix) {
			t.Errorf("temporary entry left behind: %s", rel)
		}
	}
}

func rels(dirs []ChangedDir) []string {
	var out []string
	for _, d := range dirs {
		out = append(out, d.Rel)
	}
	return out
}

func TestConfigValidation(t *testing.T) {
	bad := []Config{
		{Root: "rel", AllowedTargets: []string{"/mnt/r"}},
		{Root: "/", AllowedTargets: []string{"/mnt/r"}},
		{Root: "/lib/", AllowedTargets: []string{"/mnt/r"}},
		{Root: "/lib"},
		{Root: "/lib", AllowedTargets: []string{"mnt"}},
		{Root: "/lib", AllowedTargets: []string{"/"}},
		{Root: "/lib", AllowedTargets: []string{"/lib/remote"}},  // mount inside the root
		{Root: "/mnt/r/lib", AllowedTargets: []string{"/mnt/r"}}, // root inside a mount
		{Root: "/lib", AllowedTargets: []string{"/lib"}},
	}
	for _, c := range bad {
		if _, err := New(c); !errors.Is(err, ErrConfig) {
			t.Errorf("New(%+v) = %v, want ErrConfig", c, err)
		}
	}
	if _, err := New(Config{Root: "/lib", AllowedTargets: []string{"/lib-remote", "/mnt/r"}}); err != nil {
		t.Errorf("sibling prefix rejected: %v", err)
	}
}

func TestLifecycle(t *testing.T) {
	e := newEnv(t)
	ep1 := "Show [AniDB Anime=1]/Season 01/Show - S01E01.mkv"
	ep2 := "Show [AniDB Anime=1]/Season 01/Show - S01E02.mkv"
	nfo := "Show [AniDB Anime=1]/tvshow.nfo"

	// Create.
	d := Desired{
		Links: []Link{e.link(ep1, "a/ep1.mkv", "ep:1"), e.link(ep2, "a/ep2.mkv", "ep:2")},
		Files: []Sidecar{{RelPath: nfo, Content: []byte("<tvshow/>"), Key: "anime:1"}},
	}
	pl := e.plan(d)
	want := []string{
		"mkdir Show [AniDB Anime=1]", "mkdir Show [AniDB Anime=1]/Season 01",
		"create_link " + ep1, "create_link " + ep2, "write_file " + nfo,
	}
	if got := kinds(pl); !reflect.DeepEqual(got, want) {
		t.Fatalf("plan = %q\nwant  %q", got, want)
	}
	res, err := e.pub.Apply(bg, pl, e.j, Options{})
	must(t, err)
	if res.Counts.Done != 5 || res.Counts.Changed != 5 || len(res.Warnings) != 0 {
		t.Fatalf("result = %+v", res)
	}
	// A new show folder is one scan target, not three.
	if got := rels(res.ChangedDirs); !reflect.DeepEqual(got, []string{"Show [AniDB Anime=1]"}) {
		t.Errorf("ChangedDirs = %q", got)
	}
	if res.ChangedDirs[0].Abs != e.root+"/Show [AniDB Anime=1]" {
		t.Errorf("ChangedDirs abs = %q", res.ChangedDirs[0].Abs)
	}
	diffSnap(t, snapshot(t, e.root), expect(d, nil))
	if pl := e.plan(d); !pl.Empty() || len(pl.Foreign)+len(pl.Conflicts)+len(pl.Drifted) != 0 {
		t.Fatalf("second plan is not empty: %+v", pl)
	}
	owned := e.j.Owned()
	if owned.Links[ep1] != (OwnedLink{Key: "ep:1", Target: e.target("a/ep1.mkv")}) || len(owned.Dirs) != 2 ||
		owned.Files[nfo] != (OwnedFile{Key: "anime:1", Sum: SumContent([]byte("<tvshow/>")), Size: 9}) {
		t.Fatalf("manifest = %+v", owned)
	}

	// Retarget (an upgrade) and rewrite the sidecar.
	d.Links[0].Target = e.target("b/ep1.v2.mkv")
	d.Files[0].Content = []byte("<tvshow>2</tvshow>")
	pl = e.plan(d)
	if got := kinds(pl); !reflect.DeepEqual(got, []string{"retarget_link " + ep1, "write_file " + nfo}) {
		t.Fatalf("plan = %q", got)
	}
	if pl.Ops[0].OldTarget != e.target("a/ep1.mkv") || !pl.Ops[1].Overwrite {
		t.Fatalf("ops = %+v", pl.Ops)
	}
	res, err = e.pub.Apply(bg, pl, e.j, Options{})
	must(t, err)
	if got := rels(res.ChangedDirs); !reflect.DeepEqual(got, []string{"Show [AniDB Anime=1]"}) {
		t.Errorf("ChangedDirs = %q", got)
	}
	diffSnap(t, snapshot(t, e.root), expect(d, nil))

	// Only a link changes: the scan target is its season folder.
	d.Links[1].Target = e.target("b/ep2.v2.mkv")
	res = e.sync(d, Options{})
	if got := rels(res.ChangedDirs); !reflect.DeepEqual(got, []string{"Show [AniDB Anime=1]/Season 01"}) {
		t.Errorf("ChangedDirs = %q", got)
	}

	// Move: same key, new path, and a new target at the same time.
	moved := "Show Renamed [AniDB Anime=1]/Season 01/Show Renamed - S01E01.mkv"
	d.Links[0] = e.link(moved, "c/ep1.v3.mkv", "ep:1")
	pl = e.plan(d)
	want = []string{
		"mkdir Show Renamed [AniDB Anime=1]", "mkdir Show Renamed [AniDB Anime=1]/Season 01",
		"move_link " + moved, "retarget_link " + moved,
	}
	if got := kinds(pl); !reflect.DeepEqual(got, want) {
		t.Fatalf("plan = %q\nwant  %q", got, want)
	}
	if pl.Removals() != 0 {
		t.Error("a move must not count as a removal")
	}
	res, err = e.pub.Apply(bg, pl, e.j, Options{})
	must(t, err)
	if got := rels(res.ChangedDirs); !reflect.DeepEqual(got, []string{"Show Renamed [AniDB Anime=1]", "Show [AniDB Anime=1]/Season 01"}) {
		t.Errorf("ChangedDirs = %q", got)
	}
	diffSnap(t, snapshot(t, e.root), expect(d, nil))

	// Remove everything: links first, then the directories Kura made.
	pl = e.plan(Desired{})
	want = []string{
		"remove_file " + nfo, "remove_link " + moved, "remove_link " + ep2,
		"rmdir_empty Show Renamed [AniDB Anime=1]/Season 01", "rmdir_empty Show [AniDB Anime=1]/Season 01",
		"rmdir_empty Show Renamed [AniDB Anime=1]", "rmdir_empty Show [AniDB Anime=1]",
	}
	if got := kinds(pl); !reflect.DeepEqual(got, want) {
		t.Fatalf("plan = %q\nwant  %q", got, want)
	}
	res, err = e.pub.Apply(bg, pl, e.j, Options{Force: true})
	must(t, err)
	if res.Counts.Done != 7 {
		t.Fatalf("result = %+v", res)
	}
	if got := rels(res.ChangedDirs); !reflect.DeepEqual(got, []string{"Show Renamed [AniDB Anime=1]", "Show [AniDB Anime=1]"}) {
		t.Errorf("ChangedDirs = %q", got)
	}
	if got := snapshot(t, e.root); len(got) != 0 {
		t.Fatalf("root not empty: %v", got)
	}
	owned = e.j.Owned()
	if len(owned.Links)+len(owned.Files)+len(owned.Dirs) != 0 {
		t.Fatalf("manifest not empty: %+v", owned)
	}
	// The targets never existed. The publisher did not need them to.
	if got := snapshot(t, e.remote); len(got) != 0 {
		t.Fatalf("remote changed: %v", got)
	}
}

func TestSidecarUnchangedIsNotRewritten(t *testing.T) {
	e := newEnv(t)
	d := Desired{Files: []Sidecar{{RelPath: "a/poster.jpg", Content: []byte("img-1")}}}
	e.sync(d, Options{})
	before, err := os.Lstat(filepath.Join(e.root, "a/poster.jpg"))
	must(t, err)
	if before.Mode().Perm() != 0o644 {
		t.Errorf("mode = %v", before.Mode())
	}
	if pl := e.plan(d); !pl.Empty() {
		t.Fatalf("plan = %q", kinds(pl))
	}
	// Same size, different bytes: the checksum in the manifest catches it.
	d.Files[0].Content = []byte("img-2")
	if got := kinds(e.plan(d)); !reflect.DeepEqual(got, []string{"write_file a/poster.jpg"}) {
		t.Fatalf("plan = %q", got)
	}
	e.sync(d, Options{})
	diffSnap(t, snapshot(t, e.root), expect(d, nil))
	noTemps(t, e.root)
}

func TestSwaps(t *testing.T) {
	e := newEnv(t)
	d := Desired{Links: []Link{e.link("s/a.mkv", "a", "ep:1"), e.link("s/b.mkv", "b", "ep:2"), e.link("s/c", "c", "ep:3")}}
	e.sync(d, Options{})

	// Two keys trade paths; a link becomes a directory; a link becomes a file.
	d = Desired{
		Links: []Link{e.link("s/a.mkv", "b", "ep:2"), e.link("s/b.mkv", "a", "ep:1"), e.link("s/c/inner.mkv", "c", "ep:3")},
	}
	pl := e.plan(d)
	if len(pl.Conflicts) != 0 {
		t.Fatalf("conflicts: %+v", pl.Conflicts)
	}
	e.sync(d, Options{Force: true})
	diffSnap(t, snapshot(t, e.root), expect(d, nil))

	d = Desired{
		Links: []Link{e.link("s/a.mkv", "b", "ep:2")},
		Files: []Sidecar{{RelPath: "s/b.mkv", Content: []byte("now a file")}},
	}
	for i := 0; i < 3; i++ {
		e.sync(d, Options{Force: true})
	}
	diffSnap(t, snapshot(t, e.root), expect(d, nil))
	if pl := e.plan(d); !pl.Empty() || len(pl.Conflicts)+len(pl.Drifted) != 0 {
		t.Fatalf("did not converge: %q %+v %+v", kinds(pl), pl.Conflicts, pl.Drifted)
	}
}

func TestAtomicRetarget(t *testing.T) {
	e := newEnv(t)
	rel := "Show/Season 01/Show - S01E01.mkv"
	d := Desired{Links: []Link{e.link(rel, "v0.mkv", "ep:1")}}
	e.sync(d, Options{})

	path := filepath.Join(e.root, rel)
	var stop atomic.Bool
	var reads atomic.Int64
	var readErr atomic.Value
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				target, err := os.Readlink(path)
				if err != nil {
					readErr.CompareAndSwap(nil, err)
					return
				}
				if !strings.HasPrefix(target, e.remote+"/v") {
					readErr.CompareAndSwap(nil, fmt.Errorf("unexpected target %q", target))
					return
				}
				reads.Add(1)
			}
		}()
	}
	const n = 2000
	for i := 1; i <= n; i++ {
		d.Links[0].Target = e.target(fmt.Sprintf("v%d.mkv", i))
		res := e.sync(d, Options{NoDirSync: true})
		if res.Counts.Done != 1 || res.Counts.Changed != 1 || res.Ops[0].Op.Kind != OpRetargetLink {
			t.Fatalf("retarget %d: %+v", i, res)
		}
	}
	stop.Store(true)
	wg.Wait()
	if err := readErr.Load(); err != nil {
		t.Fatalf("a reader saw the link in a bad state: %v", err)
	}
	if reads.Load() == 0 {
		t.Fatal("the readers never ran")
	}
	t.Logf("%d retargets, %d concurrent reads, no ENOENT", n, reads.Load())
	if got, _ := os.Readlink(path); got != e.target(fmt.Sprintf("v%d.mkv", n)) {
		t.Fatalf("final target = %q", got)
	}
	noTemps(t, e.root)
}

// crashScenario is two desired states and some foreign entries. Going from
// the first to the second uses every op kind.
type crashScenario struct {
	first, second func(e *env) Desired
	foreign       func(e *env) map[string]string // rel -> snapshot value
}

var scenario = crashScenario{
	first: func(e *env) Desired {
		return Desired{
			Links: []Link{
				e.link("Show A/Season 01/A - S01E01.mkv", "a/1.mkv", "ep:1"),
				e.link("Show A/Season 01/A - S01E02.mkv", "a/2.mkv", "ep:2"),
				e.link("Show B/Season 01/B - S01E01.mkv", "b/1.mkv", "ep:3"),
				e.link("Show C/C - 01.mkv", "c/1.mkv", "ep:4"),
				e.link("Old Name/Season 01/X - S01E01.mkv", "x/1.mkv", "ep:5"),
				e.link("Show E/Season 01/E - S01E01.mkv", "e/1.mkv", "ep:7"),
			},
			Files: []Sidecar{
				{RelPath: "Show A/tvshow.nfo", Content: []byte("<tvshow>A</tvshow>"), Key: "anime:1"},
				{RelPath: "Show A/poster.jpg", Content: []byte("poster-1"), Key: "anime:1"},
				{RelPath: "Show B/tvshow.nfo", Content: []byte("<tvshow>B</tvshow>"), Key: "anime:2"},
				{RelPath: "Show C/tvshow.nfo", Content: []byte("<tvshow>C</tvshow>"), Key: "anime:3"},
				{RelPath: "Show E/tvshow.nfo", Content: []byte("<tvshow>E</tvshow>"), Key: "anime:5"},
			},
		}
	},
	second: func(e *env) Desired {
		return Desired{
			Links: []Link{
				e.link("Show A/Season 01/A - S01E01.mkv", "a/1.v2.mkv", "ep:1"),   // retarget
				e.link("Show A/Season 01/A - S01E02.mkv", "a/2.mkv", "ep:2"),      // unchanged
				e.link("Show B/Season 01/B - S01E01.mkv", "b/1.mkv", "ep:3"),      // unchanged
				e.link("New Name/Season 01/X - S01E01.mkv", "x/1.v2.mkv", "ep:5"), // move + retarget
				e.link("Show D/Season 01/D - S01E01.mkv", "d/1.mkv", "ep:6"),      // create
				// ep:4 (Show C) and ep:7 (Show E) are removed.
			},
			Files: []Sidecar{
				{RelPath: "Show A/tvshow.nfo", Content: []byte("<tvshow>A, second edition</tvshow>"), Key: "anime:1"}, // new size
				{RelPath: "Show A/poster.jpg", Content: []byte("poster-2"), Key: "anime:1"},                           // same size
				{RelPath: "Show B/tvshow.nfo", Content: []byte("<tvshow>B</tvshow>"), Key: "anime:2"},                 // unchanged
				{RelPath: "Show D/tvshow.nfo", Content: []byte("<tvshow>D</tvshow>"), Key: "anime:4"},                 // new
			},
		}
	},
	foreign: func(e *env) map[string]string {
		return map[string]string{
			"Show A/notes.txt":             "F:my notes",
			"Show A/Season 01/extra.mkv":   "L:" + e.target("someone/elses.mkv"),
			"Show C/keep.txt":              "F:keeps Show C alive",
			"Foreign Show/ep.mkv":          "L:/somewhere/else/ep.mkv",
			"Foreign Show/Season 01/x.nfo": "F:<x/>",
			"Empty Foreign Dir":            "D",
		}
	},
}

func writeForeign(t testing.TB, root string, entries map[string]string) {
	t.Helper()
	for _, rel := range sortedKeys(entries) {
		v := entries[rel]
		path := filepath.Join(root, rel)
		must(t, os.MkdirAll(filepath.Dir(path), 0o755))
		switch {
		case v == "D":
			must(t, os.MkdirAll(path, 0o755))
		case strings.HasPrefix(v, "L:"):
			must(t, os.Symlink(v[2:], path))
		default:
			must(t, os.WriteFile(path, []byte(v[2:]), 0o600))
		}
	}
}

var errCrash = errors.New("injected crash")

// crashAfter returns a hook that lets n steps run and aborts the next one.
func crashAfter(n int, count *int) func(Step) error {
	return func(Step) error {
		if *count >= n {
			return errCrash
		}
		*count++
		return nil
	}
}

func TestCrashAtEveryStep(t *testing.T) {
	type run struct {
		phase string
		batch int // Options.JournalBatch; 0 is the default
	}
	var runs []run
	for _, phase := range []string{"fresh publish", "update"} {
		// 1 journals every op on its own; 3 splits the scenario's link ops
		// over several batches, so a crash lands between, inside and at
		// the edges of them; the default holds all of them in one.
		for _, batch := range []int{1, 3, 0} {
			runs = append(runs, run{phase, batch})
		}
	}
	for _, rc := range runs {
		phase, batch := rc.phase, rc.batch
		// At most one batch begun ahead and one batch of finished ops
		// waiting for their commit can be pending at a crash.
		maxPending := 1
		if batch != 1 {
			b := batch
			if b == 0 {
				b = defaultJournalBatch
			}
			maxPending = 2*b - 1
		}
		t.Run(fmt.Sprintf("%s/batch %d", phase, batch), func(t *testing.T) {
			// setup builds the starting state and returns the desired state
			// whose apply gets interrupted, plus the expected final tree.
			setup := func() (*env, Desired, map[string]string) {
				e := newEnv(t)
				foreign := scenario.foreign(e)
				writeForeign(t, e.root, foreign)
				d := scenario.first(e)
				if phase == "update" {
					e.sync(d, Options{})
					d = scenario.second(e)
				}
				return e, d, expect(d, foreign)
			}

			// Count the steps of an uninterrupted run.
			e, d, want := setup()
			total := 0
			_, err := e.pub.Apply(bg, e.plan(d), e.j, Options{Force: true, JournalBatch: batch, StepHook: func(Step) error { total++; return nil }})
			must(t, err)
			diffSnap(t, snapshot(t, e.root), want)
			if total < 20 {
				t.Fatalf("only %d steps; the scenario is too small", total)
			}

			for n := 0; n < total; n++ {
				e, d, want := setup()
				count := 0
				_, err := e.pub.Apply(bg, e.plan(d), e.j, Options{Force: true, JournalBatch: batch, StepHook: crashAfter(n, &count)})
				if !errors.Is(err, ErrAborted) || !errors.Is(err, errCrash) {
					t.Fatalf("crash after %d steps: Apply = %v, want ErrAborted", n, err)
				}

				// A second Apply must refuse to run over an unrecovered journal.
				if pending, _ := e.j.Pending(); len(pending) > 0 {
					if _, err := e.pub.Apply(bg, e.plan(d), e.j, Options{Force: true}); !errors.Is(err, ErrPendingJournal) {
						t.Fatalf("crash after %d steps: Apply over pending journal = %v", n, err)
					}
				}

				rep, err := e.pub.Recover(bg, e.j)
				if err != nil {
					t.Fatalf("crash after %d steps: Recover: %v", n, err)
				}
				if len(rep.Committed)+len(rep.Failed) > maxPending {
					t.Fatalf("crash after %d steps: %d pending ops, want at most %d", n, len(rep.Committed)+len(rep.Failed), maxPending)
				}
				noTemps(t, e.root)
				if pending, _ := e.j.Pending(); len(pending) != 0 {
					t.Fatalf("crash after %d steps: still pending after Recover: %v", n, pending)
				}
				// Recover is idempotent.
				before := snapshot(t, e.root)
				rep2, err := e.pub.Recover(bg, e.j)
				if err != nil || len(rep2.Committed)+len(rep2.Failed)+len(rep2.TempsRemoved) != 0 {
					t.Fatalf("crash after %d steps: second Recover did work: %+v %v", n, rep2, err)
				}
				diffSnap(t, snapshot(t, e.root), before)

				// Re-plan and apply: the tree converges.
				pl := e.plan(d)
				if len(pl.Conflicts)+len(pl.Drifted) != 0 {
					t.Fatalf("crash after %d steps: re-plan has conflicts %+v drifted %+v", n, pl.Conflicts, pl.Drifted)
				}
				res, err := e.pub.Apply(bg, pl, e.j, Options{Force: true})
				if err != nil {
					t.Fatalf("crash after %d steps: re-apply: %v", n, err)
				}
				if res.Counts.Failed+res.Counts.Drifted != 0 {
					t.Fatalf("crash after %d steps: re-apply result %+v", n, res.Ops)
				}
				got := snapshot(t, e.root)
				diffSnap(t, got, want)
				if t.Failed() {
					t.Fatalf("crash after %d steps: tree did not converge", n)
				}
				if pl := e.plan(d); !pl.Empty() || len(pl.Conflicts)+len(pl.Drifted) != 0 {
					t.Fatalf("crash after %d steps: plan after convergence: %q %+v %+v", n, kinds(pl), pl.Conflicts, pl.Drifted)
				}
				// The manifest matches the disk.
				owned := e.j.Owned()
				if len(owned.Links) != len(d.Links) || len(owned.Files) != len(d.Files) {
					t.Fatalf("crash after %d steps: manifest has %d links and %d files", n, len(owned.Links), len(owned.Files))
				}
				for _, l := range d.Links {
					if owned.Links[l.RelPath] != (OwnedLink{Key: l.Key, Target: l.Target}) {
						t.Fatalf("crash after %d steps: manifest link %q = %+v", n, l.RelPath, owned.Links[l.RelPath])
					}
				}
				for dir := range owned.Dirs {
					if got[dir] != "D" {
						t.Fatalf("crash after %d steps: manifest owns directory %q that is not on disk", n, dir)
					}
				}
				if s := snapshot(t, e.remote); len(s) != 0 {
					t.Fatalf("crash after %d steps: remote changed: %v", n, s)
				}
			}
			t.Logf("%s, batch %d: crashed and recovered at each of %d step boundaries", phase, batch, total)
		})
	}
}

func TestDrift(t *testing.T) {
	e := newEnv(t)
	a, b, c := "s/a.mkv", "s/b.mkv", "s/c.mkv"
	nfo := "s/tvshow.nfo"
	d := Desired{
		Links: []Link{e.link(a, "a", "ep:1"), e.link(b, "b", "ep:2"), e.link(c, "c", "ep:3")},
		Files: []Sidecar{{RelPath: nfo, Content: []byte("<kura/>")}},
	}
	e.sync(d, Options{})

	// Someone repoints a, replaces b with a real file and edits the nfo.
	relink := func(rel, target string) {
		must(t, os.Remove(filepath.Join(e.root, rel)))
		must(t, os.Symlink(target, filepath.Join(e.root, rel)))
	}
	relink(a, "/somewhere/else.mkv")
	must(t, os.Remove(filepath.Join(e.root, b)))
	must(t, os.WriteFile(filepath.Join(e.root, b), []byte("real video"), 0o644))
	must(t, os.WriteFile(filepath.Join(e.root, nfo), []byte("<edited by hand/>"), 0o644))
	before := snapshot(t, e.root)

	// Plan sees the drift and proposes nothing for those paths, whether the
	// caller wants them changed or removed.
	for _, want := range []Desired{
		{Links: []Link{e.link(a, "a2", "ep:1"), e.link(b, "b2", "ep:2"), e.link(c, "c", "ep:3")},
			Files: []Sidecar{{RelPath: nfo, Content: []byte("<kura version='2'/>")}}},
		{Links: []Link{e.link(c, "c", "ep:3")}},
	} {
		pl := e.plan(want)
		if !pl.Empty() {
			t.Fatalf("plan touches drifted entries: %q", kinds(pl))
		}
		if len(pl.Drifted) != 3 {
			t.Fatalf("Drifted = %+v", pl.Drifted)
		}
	}
	diffSnap(t, snapshot(t, e.root), before)

	// Drift that appears between Plan and Apply is caught by the identity
	// check right before the change.
	e2 := newEnv(t)
	e2.sync(Desired{
		Links: []Link{e2.link(a, "a", "ep:1"), e2.link(b, "b", "ep:2"), e2.link(c, "c", "ep:3")},
		Files: []Sidecar{{RelPath: nfo, Content: []byte("<kura/>")}, {RelPath: "s/x.nfo", Content: []byte("<x/>")}},
	}, Options{})
	pl := e2.plan(Desired{
		Links: []Link{e2.link(b, "b2", "ep:2")},                                  // remove a and c, retarget b
		Files: []Sidecar{{RelPath: nfo, Content: []byte("<kura version='2'/>")}}, // rewrite nfo, remove x.nfo
	})
	if got := kinds(pl); !reflect.DeepEqual(got, []string{"retarget_link " + b, "write_file " + nfo, "remove_file s/x.nfo", "remove_link " + a, "remove_link " + c}) {
		t.Fatalf("plan = %q", got)
	}
	must(t, os.Remove(filepath.Join(e2.root, a)))
	must(t, os.Symlink("/somewhere/else.mkv", filepath.Join(e2.root, a)))
	must(t, os.Remove(filepath.Join(e2.root, b)))
	must(t, os.Symlink(e2.target("someone-else"), filepath.Join(e2.root, b)))
	must(t, os.WriteFile(filepath.Join(e2.root, nfo), []byte("<edited by hand/>"), 0o644))
	must(t, os.WriteFile(filepath.Join(e2.root, "s/x.nfo"), []byte("<edited x/>"), 0o644))
	before = snapshot(t, e2.root)
	res, err := e2.pub.Apply(bg, pl, e2.j, Options{Force: true})
	must(t, err)
	if res.Counts.Drifted != 4 || res.Counts.Done != 1 {
		t.Fatalf("counts = %+v: %+v", res.Counts, res.Ops)
	}
	delete(before, c) // the one undrifted removal went through
	diffSnap(t, snapshot(t, e2.root), before)
	if _, ok := e2.j.Owned().Links[a]; !ok {
		t.Error("a drifted link was dropped from the manifest")
	}

	// The identity check inside the unlink itself.
	m, err := e2.pub.newMutator(bg, nil)
	must(t, err)
	defer m.close()
	if err := m.unlinkLink(a, e2.target("a")); !errors.Is(err, ErrDrifted) {
		t.Errorf("unlinkLink on a repointed link = %v", err)
	}
	if err := m.unlinkFile(nfo, 7); !errors.Is(err, ErrDrifted) {
		t.Errorf("unlinkFile on an edited file = %v", err)
	}
	if err := m.unlinkLink(nfo, "x"); !errors.Is(err, ErrDrifted) {
		t.Errorf("unlinkLink on a file = %v", err)
	}
	if err := m.unlinkFile(a, 0); !errors.Is(err, ErrDrifted) {
		t.Errorf("unlinkFile on a link = %v", err)
	}
	if err := m.unlinkTemp(a); !errors.Is(err, ErrInvalidPath) {
		t.Errorf("unlinkTemp on a non-temp name = %v", err)
	}
	if err := m.rmdir(a); !errors.Is(err, ErrDrifted) {
		t.Errorf("rmdir on a link = %v", err)
	}
	diffSnap(t, snapshot(t, e2.root), before)
}

func TestRepairDrift(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.RepairDrift = true })
	a, b := "s/a.mkv", "s/b.mkv"
	d := Desired{Links: []Link{e.link(a, "a", "ep:1"), e.link(b, "b", "ep:2")}}
	e.sync(d, Options{})
	// a points at another file on the mount (a lost rename after a power
	// cut looks like this); b points outside every allowed prefix.
	for rel, target := range map[string]string{a: e.target("older"), b: "/somewhere/else.mkv"} {
		must(t, os.Remove(filepath.Join(e.root, rel)))
		must(t, os.Symlink(target, filepath.Join(e.root, rel)))
	}
	pl := e.plan(d)
	if got := kinds(pl); !reflect.DeepEqual(got, []string{"retarget_link " + a}) || len(pl.Drifted) != 1 || pl.Drifted[0].RelPath != b {
		t.Fatalf("plan = %q drifted = %+v", got, pl.Drifted)
	}
	e.sync(d, Options{})
	if got, _ := os.Readlink(filepath.Join(e.root, a)); got != e.target("a") {
		t.Errorf("a = %q", got)
	}
	if got, _ := os.Readlink(filepath.Join(e.root, b)); got != "/somewhere/else.mkv" {
		t.Errorf("b was touched: %q", got)
	}
}

func TestForeignIsNeverTouched(t *testing.T) {
	e := newEnv(t)
	foreign := scenario.foreign(e)
	writeForeign(t, e.root, foreign)

	d := scenario.first(e)
	// Desired paths that collide with foreign entries.
	d.Links = append(d.Links,
		e.link("Show A/Season 01/extra.mkv", "kura/extra.mkv", "ep:100"),      // a foreign link with another target
		e.link("Foreign Show/ep.mkv/inside.mkv", "kura/inside.mkv", "ep:101"), // a foreign link as parent
		e.link("Empty Foreign Dir", "kura/dir.mkv", "ep:102"),                 // a foreign directory
	)
	d.Files = append(d.Files, Sidecar{RelPath: "Show A/notes.txt", Content: []byte("kura's notes")})
	pl := e.plan(d)
	var conflicts []string
	for _, c := range pl.Conflicts {
		conflicts = append(conflicts, c.RelPath)
	}
	wantConflicts := []string{"Empty Foreign Dir", "Foreign Show/ep.mkv/inside.mkv", "Show A/Season 01/extra.mkv", "Show A/notes.txt"}
	if !reflect.DeepEqual(conflicts, wantConflicts) {
		t.Fatalf("conflicts = %q", conflicts)
	}
	var gotForeign []string
	for _, f := range pl.Foreign {
		gotForeign = append(gotForeign, f.RelPath)
	}
	wantForeign := []string{"Empty Foreign Dir", "Foreign Show", "Foreign Show/Season 01", "Foreign Show/Season 01/x.nfo", "Foreign Show/ep.mkv",
		"Show A", "Show A/Season 01", "Show A/Season 01/extra.mkv", "Show A/notes.txt", "Show C", "Show C/keep.txt"}
	if !reflect.DeepEqual(gotForeign, wantForeign) {
		t.Fatalf("foreign = %q", gotForeign)
	}
	res, err := e.pub.Apply(bg, pl, e.j, Options{})
	must(t, err)
	if res.Counts.Failed+res.Counts.Drifted != 0 {
		t.Fatalf("result = %+v", res.Ops)
	}
	diffSnap(t, snapshot(t, e.root), expect(scenario.first(e), foreign))

	// A foreign link that is identical to the desired one is still foreign.
	e2 := newEnv(t)
	writeForeign(t, e2.root, map[string]string{"s/a.mkv": "L:" + e2.target("a")})
	pl = e2.plan(Desired{Links: []Link{e2.link("s/a.mkv", "a", "ep:1")}})
	if !pl.Empty() || len(pl.Conflicts) != 1 {
		t.Fatalf("plan = %q conflicts = %+v", kinds(pl), pl.Conflicts)
	}

	// Removing everything Kura owns leaves every foreign entry in place,
	// including the directories that hold them.
	res = e.sync(Desired{}, Options{Force: true})
	if res.Counts.Failed+res.Counts.Drifted != 0 {
		t.Fatalf("result = %+v", res.Ops)
	}
	// "Show A" and its season folder pre-existed, so Kura never owned them.
	diffSnap(t, snapshot(t, e.root), expect(Desired{}, foreign))
	if o := e.j.Owned(); len(o.Links)+len(o.Files) != 0 {
		t.Fatalf("manifest = %+v", o)
	}
}

func TestTraversalRejected(t *testing.T) {
	e := newEnv(t)
	outside := filepath.Join(e.base, "outside")
	must(t, os.Mkdir(outside, 0o755))
	must(t, os.WriteFile(filepath.Join(outside, "victim"), []byte("v"), 0o644))

	for _, rel := range []string{"../x", "../outside/victim", "/abs/x", "a/../../x", "a/../b", "a//b", "a/./b", "./a", "a/", "", ".", "..",
		"a/" + TempPrefix + "x", "a\x00b"} {
		_, err := e.pub.Plan(bg, Desired{Links: []Link{{RelPath: rel, Target: e.target("a"), Key: "k"}}}, NewOwned())
		if !errors.Is(err, ErrInvalidPath) {
			t.Errorf("link rel %q: %v", rel, err)
		}
		_, err = e.pub.Plan(bg, Desired{Files: []Sidecar{{RelPath: rel, Content: []byte("x")}}}, NewOwned())
		if !errors.Is(err, ErrInvalidPath) {
			t.Errorf("file rel %q: %v", rel, err)
		}
		owned := NewOwned()
		owned.Links[rel] = OwnedLink{Key: "k", Target: e.target("a")}
		if _, err := e.pub.Plan(bg, Desired{}, owned); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("owned rel %q: %v", rel, err)
		}
		// A hand-made plan is checked again before anything runs.
		pl := Plan{Root: e.root, Ops: []Op{{Kind: OpRemoveLink, Root: e.root, RelPath: rel, Target: e.target("a")}}}
		if _, err := e.pub.Apply(bg, pl, e.j, Options{Force: true}); !errors.Is(err, ErrInvalidPlan) {
			t.Errorf("apply rel %q: %v", rel, err)
		}
	}
	for _, target := range []string{"relative/a", "../a", "", e.remote, e.remote + "/../outside/victim", e.remote + "2/a", e.remote + "/a/",
		e.root + "/a", "/etc/passwd", e.remote + "//a"} {
		_, err := e.pub.Plan(bg, Desired{Links: []Link{{RelPath: "a", Target: target, Key: "k"}}}, NewOwned())
		if !errors.Is(err, ErrInvalidTarget) {
			t.Errorf("target %q: %v", target, err)
		}
		pl := Plan{Root: e.root, Ops: []Op{{Kind: OpCreateLink, Root: e.root, RelPath: "a", Target: target}}}
		if _, err := e.pub.Apply(bg, pl, e.j, Options{}); !errors.Is(err, ErrInvalidPlan) {
			t.Errorf("apply target %q: %v", target, err)
		}
	}
	for _, d := range []Desired{
		{Links: []Link{e.link("a", "a", "k"), e.link("a", "b", "k2")}},
		{Links: []Link{e.link("a", "a", "k"), e.link("b", "b", "k")}},
		{Links: []Link{e.link("a", "a", "")}},
		{Links: []Link{e.link("a", "a", "k"), e.link("a/b", "b", "k2")}},
		{Links: []Link{e.link("a", "a", "k")}, Files: []Sidecar{{RelPath: "a"}}},
	} {
		if _, err := e.pub.Plan(bg, d, NewOwned()); !errors.Is(err, ErrInvalidDesired) {
			t.Errorf("desired %+v: %v", d, err)
		}
	}
	if _, err := e.pub.Apply(bg, Plan{Root: "/other"}, e.j, Options{}); !errors.Is(err, ErrInvalidPlan) {
		t.Errorf("foreign root: %v", err)
	}

	// The central guard, asked directly.
	m, err := e.pub.newMutator(bg, nil)
	must(t, err)
	defer m.close()
	for _, rel := range []string{"../library-remote/x", "../outside/victim", "/etc/passwd", "a/../../outside/victim", "", ".", ".."} {
		if _, err := m.guard(rel); err == nil {
			t.Errorf("guard(%q) passed", rel)
		}
		if err := m.unlinkTemp(rel); err == nil {
			t.Errorf("unlinkTemp(%q) passed", rel)
		}
		if err := m.rmdir(rel); err == nil {
			t.Errorf("rmdir(%q) passed", rel)
		}
	}
	if err := m.symlink("/etc/passwd", "evil"); !errors.Is(err, ErrInvalidTarget) {
		t.Errorf("symlink to a target outside the allowed prefixes = %v", err)
	}
	diffSnap(t, snapshot(t, outside), map[string]string{"victim": "F:v"})
}

func TestParentReplacedBySymlink(t *testing.T) {
	e := newEnv(t)
	ep1, ep2 := "Show/Season 01/ep1.mkv", "Show/Season 01/ep2.mkv"
	nfo := "Show/Season 01/ep1.nfo"
	e.sync(Desired{Links: []Link{e.link(ep1, "1", "ep:1")}, Files: []Sidecar{{RelPath: nfo, Content: []byte("<e/>")}}}, Options{})

	// Plan: remove ep1 and its nfo, add ep2 with an nfo.
	d := Desired{Links: []Link{e.link(ep2, "2", "ep:2")}, Files: []Sidecar{{RelPath: "Show/Season 01/ep2.nfo", Content: []byte("<e2/>")}}}
	pl := e.plan(d)
	if len(pl.Ops) != 4 {
		t.Fatalf("plan = %q", kinds(pl))
	}

	// The show folder moves out of the library and a symlink takes its
	// place. If the publisher followed it, it would delete and create
	// entries outside the root.
	outside := filepath.Join(e.base, "outside")
	must(t, os.Mkdir(outside, 0o755))
	must(t, os.Rename(filepath.Join(e.root, "Show"), filepath.Join(outside, "Show")))
	must(t, os.Symlink(filepath.Join(outside, "Show"), filepath.Join(e.root, "Show")))
	before := snapshot(t, outside)

	res, err := e.pub.Apply(bg, pl, e.j, Options{Force: true})
	must(t, err)
	if res.Counts.Failed != 4 || res.Counts.Changed != 0 {
		t.Fatalf("result = %+v", res.Ops)
	}
	for _, r := range res.Ops {
		if !errors.Is(r.Err, ErrSymlinkParent) {
			t.Errorf("%s: err = %v, want ErrSymlinkParent", r.Op, r.Err)
		}
	}
	diffSnap(t, snapshot(t, outside), before)
	if len(e.j.Failed()) != 4 || len(e.j.Owned().Links) != 1 {
		t.Errorf("journal: %d failed, manifest %+v", len(e.j.Failed()), e.j.Owned())
	}

	// A fresh Plan does not descend through the symlink at all.
	pl = e.plan(d)
	if len(pl.Conflicts) != 2 {
		t.Fatalf("plan = %q conflicts = %+v", kinds(pl), pl.Conflicts)
	}
	_, err = e.pub.Apply(bg, pl, e.j, Options{Force: true})
	must(t, err)
	diffSnap(t, snapshot(t, outside), before)

	// Second layer: even with the guard bypassed, the os.Root handle makes
	// the kernel refuse a path that leaves the root.
	m, err := e.pub.newMutator(bg, nil)
	must(t, err)
	defer m.close()
	if err := m.root.Remove(ep1); err == nil {
		t.Fatal("os.Root removed a file through a symlink that leaves the root")
	}
	if err := m.root.Symlink(e.target("x"), "Show/Season 01/evil.mkv"); err == nil {
		t.Fatal("os.Root created a link through a symlink that leaves the root")
	}
	diffSnap(t, snapshot(t, outside), before)

	// Recover and CleanTemps obey the same guard.
	must(t, os.Symlink("/x", filepath.Join(outside, "Show", TempPrefix+"zz")))
	if removed, err := e.pub.CleanTemps(bg); len(removed) != 0 {
		t.Fatalf("CleanTemps followed the symlink: %v %v", removed, err)
	}
}

func TestNeverMutatesOutsideRoot(t *testing.T) {
	// The allowed target prefix sits next to the root and shares its name
	// prefix: <base>/library and <base>/library-remote.
	e := newEnv(t)
	for _, rel := range []string{"a/1.mkv", "a/1.v2.mkv", "a/2.mkv", "b/1.mkv", "c/1.mkv", "d/1.mkv", "e/1.mkv", "x/1.mkv", "x/1.v2.mkv"} {
		must(t, os.MkdirAll(filepath.Dir(e.target(rel)), 0o755))
		must(t, os.WriteFile(e.target(rel), []byte("video "+rel), 0o644))
	}
	remoteBefore := snapshot(t, e.remote)

	var steps []Step
	audit := func(s Step) error { steps = append(steps, s); return nil }
	run := func(d Desired) {
		t.Helper()
		res := e.sync(d, Options{Force: true, StepHook: audit})
		if res.Counts.Failed+res.Counts.Drifted != 0 {
			t.Fatalf("result = %+v", res.Ops)
		}
	}
	run(scenario.first(e))
	run(scenario.second(e))
	run(Desired{})

	seen := map[StepKind]int{}
	for _, s := range steps {
		seen[s.Kind]++
		if strings.HasPrefix(string(s.Kind), "journal.") {
			continue
		}
		for _, path := range []string{s.Path, s.NewPath} {
			if s.Kind != StepRename && path == "" {
				continue
			}
			if !strings.HasPrefix(path, e.root+"/") || strings.HasPrefix(path, e.remote) {
				t.Errorf("%s touched %q, outside the library root", s.Kind, path)
			}
		}
	}
	for _, k := range []StepKind{StepMkdir, StepSymlink, StepRename, StepUnlink, StepRmdir, StepWriteTemp} {
		if seen[k] == 0 {
			t.Errorf("the scenario never exercised %s", k)
		}
	}
	diffSnap(t, snapshot(t, e.remote), remoteBefore)
	if got := snapshot(t, e.root); len(got) != 0 {
		t.Errorf("root not empty: %v", got)
	}

	// The default FS is confined to the root: it cannot even stat a target.
	if _, err := e.pub.fs.Lstat(bg, e.target("a/1.mkv")); !errors.Is(err, fsmeta.ErrOutsideRoot) {
		t.Errorf("publisher FS reached a target: %v", err)
	}
}

func TestRemoveFractionGate(t *testing.T) {
	e := newEnv(t)
	var d Desired
	for i := 0; i < 10; i++ {
		d.Links = append(d.Links, e.link(fmt.Sprintf("s/%02d.mkv", i), fmt.Sprintf("%02d", i), fmt.Sprintf("ep:%d", i)))
	}
	e.sync(d, Options{})
	full := snapshot(t, e.root)

	// 2 of 10 is exactly the default limit and passes.
	two := Desired{Links: d.Links[:8]}
	if pl := e.plan(two); pl.RemoveFraction() != 0.2 || pl.OwnedLinks != 10 {
		t.Fatalf("fraction = %v", pl.RemoveFraction())
	}
	// 3 of 10 does not: the removals are refused, and there is nothing
	// else in this plan.
	three := Desired{Links: d.Links[:7]}
	pl := e.plan(three)
	res, err := e.pub.Apply(bg, pl, e.j, Options{})
	must(t, err)
	if res.RemovalsRefused != 3 || res.Counts.Skipped != len(pl.Ops) || res.Counts.Done != 0 || !strings.Contains(res.Gate, "3 of 10") {
		t.Fatalf("result = %+v, refused %d, gate %q", res.Counts, res.RemovalsRefused, res.Gate)
	}
	for _, r := range res.Ops {
		if r.Detail != "remove-fraction gate" {
			t.Errorf("%s: %q", r.Op, r.Detail)
		}
	}
	diffSnap(t, snapshot(t, e.root), full)
	if len(e.j.Committed()) != 11 { // the first publish only
		t.Fatalf("journal moved: %d", len(e.j.Committed()))
	}
	// The whole-plan gate refuses with an error, before any change.
	if _, err := e.pub.Apply(bg, pl, e.j, Options{WholePlanGate: true}); !errors.Is(err, ErrTooManyRemovals) {
		t.Fatalf("whole-plan gate = %v", err)
	}
	// A dry run reports the gate too.
	if res, err := e.pub.Apply(bg, pl, e.j, Options{DryRun: true}); err != nil || res.RemovalsRefused != 3 {
		t.Fatalf("dry run = %v, refused %d", err, res.RemovalsRefused)
	}
	if _, err := e.pub.Apply(bg, pl, e.j, Options{DryRun: true, WholePlanGate: true}); !errors.Is(err, ErrTooManyRemovals) {
		t.Fatalf("dry run, whole plan = %v", err)
	}
	// An empty desired set (a caller bug, a database that failed to load).
	if res, err := e.pub.Apply(bg, e.plan(Desired{}), e.j, Options{}); err != nil || res.RemovalsRefused != 10 {
		t.Fatalf("empty desired = %v, refused %d", err, res.RemovalsRefused)
	}
	diffSnap(t, snapshot(t, e.root), full)
	// A custom limit, then Force.
	if res, err := e.pub.Apply(bg, pl, e.j, Options{MaxRemoveFraction: 0.25}); err != nil || res.RemovalsRefused != 3 {
		t.Fatalf("limit 0.25 = %v, refused %d", err, res.RemovalsRefused)
	}
	if res, err := e.pub.Apply(bg, pl, e.j, Options{MaxRemoveFraction: 0.3}); err != nil || res.RemovalsRefused != 0 {
		t.Fatalf("limit 0.3 = %v, refused %d", err, res.RemovalsRefused)
	}
	diffSnap(t, snapshot(t, e.root), expect(three, nil))
	res = e.sync(Desired{}, Options{Force: true})
	if res.Counts.Failed != 0 || len(snapshot(t, e.root)) != 0 {
		t.Fatalf("forced removal: %+v", res.Counts)
	}
}

// TestRemoveFractionGateAppliesTheRest: a plan over the gate still creates,
// retargets and writes; only its removals, and what waits for one of them,
// are held back.
func TestRemoveFractionGateAppliesTheRest(t *testing.T) {
	e := newEnv(t)
	var d Desired
	for i := 0; i < 10; i++ {
		d.Links = append(d.Links, e.link(fmt.Sprintf("s/%02d.mkv", i), fmt.Sprintf("%02d", i), fmt.Sprintf("ep:%d", i)))
	}
	e.sync(d, Options{})
	next := Desired{Links: []Link{
		e.link("s/00.mkv", "00-v2", "ep:0"),     // retargeted
		e.link("s/01.mkv", "01", "ep:1"),        // kept
		e.link("t/new.mkv", "new", "ep:100"),    // created
		e.link("s/02.mkv/x.mkv", "x", "ep:101"), // under a path a refused removal would free
	}, Files: []Sidecar{{RelPath: "s/tvshow.nfo", Content: []byte("<a/>")}}}
	pl := e.plan(next)
	res, err := e.pub.Apply(bg, pl, e.j, Options{})
	must(t, err)
	if res.RemovalsRefused != 8 {
		t.Fatalf("refused %d", res.RemovalsRefused)
	}
	got := snapshot(t, e.root)
	if got["s/00.mkv"] != "L:"+e.target("00-v2") || got["t/new.mkv"] != "L:"+e.target("new") || got["s/tvshow.nfo"] != "F:<a/>" {
		t.Fatalf("the rest of the plan was not applied: %v", got)
	}
	for i := 2; i < 10; i++ {
		rel := fmt.Sprintf("s/%02d.mkv", i)
		if got[rel] != "L:"+e.target(fmt.Sprintf("%02d", i)) {
			t.Errorf("%s was removed past the gate: %q", rel, got[rel])
		}
	}
	for _, r := range res.Ops {
		if strings.HasPrefix(r.Op.RelPath, "s/02.mkv/") && (r.Outcome != OutcomeSkipped || !strings.Contains(r.Detail, "waits for a removal")) {
			t.Errorf("%s: %s %q", r.Op, r.Outcome, r.Detail)
		}
	}
	if res.Counts.Failed != 0 {
		t.Fatalf("failed ops: %+v", res.Counts)
	}
	// Forced, the removals follow and the held create with them.
	e.sync(next, Options{Force: true})
	diffSnap(t, snapshot(t, e.root), expect(next, map[string]string{"s/tvshow.nfo": "F:<a/>"}))
}

func TestDryRun(t *testing.T) {
	e := newEnv(t)
	writeForeign(t, e.root, map[string]string{"keep.txt": "F:x"})
	pl := e.plan(scenario.first(e))
	res, err := e.pub.Apply(bg, pl, nil, Options{DryRun: true})
	must(t, err)
	if !res.DryRun || res.Counts.Skipped != len(pl.Ops) || len(res.Ops) != len(pl.Ops) || len(res.ChangedDirs) != 0 {
		t.Fatalf("result = %+v", res.Counts)
	}
	diffSnap(t, snapshot(t, e.root), map[string]string{"keep.txt": "F:x"})
}

func TestCancelledContext(t *testing.T) {
	e := newEnv(t)
	pl := e.plan(scenario.first(e))
	ctx, cancel := context.WithCancel(bg)
	n := 0
	res, err := e.pub.Apply(ctx, pl, e.j, Options{StepHook: func(Step) error {
		if n++; n == 9 {
			cancel()
		}
		return nil
	}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Apply = %v", err)
	}
	if len(res.Ops) != len(pl.Ops) || res.Counts.Skipped == 0 || res.Counts.Done == 0 {
		t.Fatalf("result = %+v", res.Counts)
	}
	if pending, _ := e.j.Pending(); len(pending) != 0 {
		t.Fatalf("pending after cancel: %v", pending)
	}
	noTemps(t, e.root)
	e.sync(scenario.first(e), Options{})
	diffSnap(t, snapshot(t, e.root), expect(scenario.first(e), nil))
}

// recFS records every path it is asked about.
type recFS struct {
	fsmeta.FS
	mu    sync.Mutex
	paths []string
}

func (r *recFS) note(p string) {
	r.mu.Lock()
	r.paths = append(r.paths, p)
	r.mu.Unlock()
}
func (r *recFS) ReadDir(ctx context.Context, p string) ([]fsmeta.Entry, error) {
	r.note(p)
	return r.FS.ReadDir(ctx, p)
}
func (r *recFS) Lstat(ctx context.Context, p string) (fsmeta.Info, error) {
	r.note(p)
	return r.FS.Lstat(ctx, p)
}
func (r *recFS) Stat(ctx context.Context, p string) (fsmeta.Info, error) {
	r.note(p)
	return r.FS.Stat(ctx, p)
}
func (r *recFS) Readlink(ctx context.Context, p string) (string, error) {
	r.note(p)
	return r.FS.Readlink(ctx, p)
}

func TestHealthGateOnMemFS(t *testing.T) {
	mem := fsmeta.NewMemFS()
	owned := NewOwned()
	own := func(rel, target, key string) {
		must(t, mem.AddSymlink("/lib/"+rel, target))
		owned.Links[rel] = OwnedLink{Key: key, Target: target}
		for _, a := range ancestors(rel) {
			owned.Dirs[a] = struct{}{}
		}
	}
	own("A/1.mkv", "/mnt/a/1.mkv", "ep:1") // dropped from desired
	own("A/2.mkv", "/mnt/a/2.mkv", "ep:2") // retargeted within a
	own("A/3.mkv", "/mnt/a/3.mkv", "ep:3") // moved
	own("A/4.mkv", "/mnt/a/4.mkv", "ep:4") // retargeted from a to b
	own("B/1.mkv", "/mnt/b/1.mkv", "ep:5") // dropped from desired
	own("B/2.mkv", "/mnt/b/2.mkv", "ep:6") // retargeted from b to a
	own("B/3.mkv", "/mnt/b/3.mkv", "ep:7") // kept
	must(t, mem.AddFile("/lib/A/tvshow.nfo", 5))
	owned.Files["A/tvshow.nfo"] = OwnedFile{Size: 5, Sum: SumContent([]byte("<a/>!"))}
	// The remote mounts exist in the MemFS only so that a publisher that
	// looked at them would be caught: mount a is down and hangs.
	must(t, mem.AddFile("/mnt/b/1.mkv", 1<<30))
	must(t, mem.AddDir("/mnt/a"))
	mem.SetDown("/mnt/a", fsmeta.DownHang)

	rec := &recFS{FS: mem}
	counting := fsmeta.NewCounting(rec)
	var asked []string
	pub, err := New(Config{
		Root: "/lib", AllowedTargets: []string{"/mnt/a", "/mnt/b"}, FS: counting,
		TargetHealthy: func(target string) fsmeta.Health {
			asked = append(asked, target)
			if strings.HasPrefix(target, "/mnt/a/") {
				return fsmeta.HealthTimeout
			}
			return fsmeta.HealthHealthy
		},
	})
	must(t, err)

	desired := Desired{
		Links: []Link{
			{RelPath: "A/2.mkv", Target: "/mnt/a/2.v2.mkv", Key: "ep:2"},
			{RelPath: "A/moved/3.mkv", Target: "/mnt/a/3.mkv", Key: "ep:3"},
			{RelPath: "A/4.mkv", Target: "/mnt/b/4.mkv", Key: "ep:4"},
			{RelPath: "B/2.mkv", Target: "/mnt/a/6.mkv", Key: "ep:6"},
			{RelPath: "B/3.mkv", Target: "/mnt/b/3.mkv", Key: "ep:7"},
			{RelPath: "A/new.mkv", Target: "/mnt/a/new.mkv", Key: "ep:8"},
			{RelPath: "B/new.mkv", Target: "/mnt/b/new.mkv", Key: "ep:9"},
		},
		Files: []Sidecar{{RelPath: "A/tvshow.nfo", Content: []byte("<a/>!")}},
	}
	pl, err := pub.Plan(bg, desired, owned)
	must(t, err)
	// Only operations that involve the healthy mount alone survive.
	// A retarget is judged by its new target alone: the link A/4.mkv moves
	// off the mount that is down.
	if got := kinds(pl); !reflect.DeepEqual(got, []string{"retarget_link A/4.mkv", "create_link B/new.mkv", "remove_link B/1.mkv"}) {
		t.Fatalf("plan = %q", got)
	}
	var held []string
	for _, h := range pl.Held {
		held = append(held, string(h.Op.Kind)+" "+h.Op.RelPath)
		if h.Health != fsmeta.HealthTimeout || !strings.HasPrefix(h.Target, "/mnt/a/") {
			t.Errorf("held = %+v", h)
		}
	}
	sort.Strings(held)
	wantHeld := []string{"create_link A/new.mkv", "move_link A/moved/3.mkv", "remove_link A/1.mkv",
		"retarget_link A/2.mkv", "retarget_link B/2.mkv"}
	if !reflect.DeepEqual(held, wantHeld) {
		t.Fatalf("held = %q", held)
	}
	// The callback is asked once per mount, not once per link.
	if len(asked) != 2 {
		t.Errorf("TargetHealthy called %d times: %q", len(asked), asked)
	}
	// Every filesystem call stayed inside the library root, and none read
	// content. The hung mount was never touched: no call timed out.
	for _, p := range rec.paths {
		if p != "/lib" && !strings.HasPrefix(p, "/lib/") {
			t.Errorf("publisher looked at %q", p)
		}
	}
	s := counting.Snapshot()
	if s.ContentOpens != 0 || s.ContentBytesRead != 0 || len(mem.Violations()) != 0 {
		t.Errorf("content was read: %+v %v", s, mem.Violations())
	}
	if s.Stat.Calls != 1 || s.Stat.Timeouts+s.Lstat.Timeouts+s.ReadDir.Timeouts+s.Readlink.Timeouts != 0 {
		t.Errorf("stats = %+v", s)
	}
	if s.MetadataCalls() == 0 {
		t.Error("no metadata calls counted")
	}

	// With every mount down, nothing at all is planned, even for an empty
	// desired set: a dead mount can only withhold work.
	pub2, err := New(Config{Root: "/lib", AllowedTargets: []string{"/mnt/a", "/mnt/b"}, FS: mem,
		TargetHealthy: func(string) fsmeta.Health { return fsmeta.HealthEmpty }})
	must(t, err)
	pl, err = pub2.Plan(bg, Desired{}, owned)
	must(t, err)
	if got := kinds(pl); !reflect.DeepEqual(got, []string{"remove_file A/tvshow.nfo"}) || len(pl.Held) != 7 {
		t.Fatalf("plan = %q, held %d", got, len(pl.Held))
	}
}

func TestHealthRecheckedAtApply(t *testing.T) {
	health := fsmeta.HealthHealthy
	e := newEnv(t, func(c *Config) { c.TargetHealthy = func(string) fsmeta.Health { return health } })
	d := scenario.first(e)
	e.sync(d, Options{})
	want := snapshot(t, e.root)

	pl := e.plan(scenario.second(e)) // planned while healthy
	health = fsmeta.HealthMissing    // the mount drops before the apply
	res, err := e.pub.Apply(bg, pl, e.j, Options{Force: true})
	must(t, err)
	for _, r := range res.Ops {
		switch r.Op.Kind {
		case OpCreateLink, OpRetargetLink, OpMoveLink, OpRemoveLink:
			if r.Outcome != OutcomeSkipped {
				t.Errorf("%s: %s", r.Op, r.Outcome)
			}
		}
	}
	got := snapshot(t, e.root)
	for rel, v := range want {
		if strings.HasPrefix(v, "L:") && got[rel] != v {
			t.Errorf("link %q changed while the mount was down: %q", rel, got[rel])
		}
	}
	health = fsmeta.HealthHealthy
	for i := 0; i < 2; i++ {
		e.sync(scenario.second(e), Options{Force: true})
	}
	diffSnap(t, snapshot(t, e.root), expect(scenario.second(e), nil))
}

func TestRecoverRollsForwardAndFails(t *testing.T) {
	e := newEnv(t)
	e.sync(Desired{Links: []Link{e.link("s/a.mkv", "a", "ep:1"), e.link("s/b.mkv", "b", "ep:2")}}, Options{})

	// Pending ops as a crash would leave them.
	begin := func(op Op) Op {
		op.Root = e.root
		ids, err := e.j.Begin([]Op{op})
		must(t, err)
		op.ID = ids[0]
		return op
	}
	// a was retargeted on disk, but the commit was lost.
	must(t, os.Remove(filepath.Join(e.root, "s/a.mkv")))
	must(t, os.Symlink(e.target("a2"), filepath.Join(e.root, "s/a.mkv")))
	done := begin(Op{Kind: OpRetargetLink, RelPath: "s/a.mkv", Key: "ep:1", Target: e.target("a2"), OldTarget: e.target("a")})
	// b's retarget got as far as the temporary link.
	must(t, os.Symlink(e.target("b2"), filepath.Join(e.root, "s", TempPrefix+"abc")))
	notDone := begin(Op{Kind: OpRetargetLink, RelPath: "s/b.mkv", Key: "ep:2", Target: e.target("b2"), OldTarget: e.target("b")})
	// An op from another root, and one with a hostile path.
	other := begin(Op{Kind: OpRemoveLink, RelPath: "s/a.mkv"})
	other.Root = "/other"
	e.j.pending[other.ID] = other
	hostile := begin(Op{Kind: OpRemoveLink, RelPath: "../library-remote/x"})
	// A foreign file that merely resembles nothing of ours stays.
	must(t, os.WriteFile(filepath.Join(e.root, "s", "foreign.tmp"), []byte("x"), 0o644))

	rep, err := e.pub.Recover(bg, e.j)
	must(t, err)
	if len(rep.Committed) != 1 || rep.Committed[0].ID != done.ID {
		t.Errorf("Committed = %+v", rep.Committed)
	}
	var failedIDs []int64
	for _, op := range rep.Failed {
		failedIDs = append(failedIDs, op.ID)
	}
	if !reflect.DeepEqual(failedIDs, []int64{notDone.ID, other.ID, hostile.ID}) {
		t.Errorf("Failed = %v", failedIDs)
	}
	if !reflect.DeepEqual(rep.TempsRemoved, []string{e.root + "/s/" + TempPrefix + "abc"}) {
		t.Errorf("TempsRemoved = %q", rep.TempsRemoved)
	}
	owned := e.j.Owned()
	if owned.Links["s/a.mkv"].Target != e.target("a2") || owned.Links["s/b.mkv"].Target != e.target("b") {
		t.Errorf("manifest = %+v", owned.Links)
	}
	diffSnap(t, snapshot(t, e.root), map[string]string{
		"s": "D", "s/a.mkv": "L:" + e.target("a2"), "s/b.mkv": "L:" + e.target("b"), "s/foreign.tmp": "F:x",
	})

	// CleanTemps sweeps the whole tree and leaves directories alone.
	must(t, os.MkdirAll(filepath.Join(e.root, "deep/er", TempPrefix+"dir"), 0o755))
	must(t, os.Symlink("/x", filepath.Join(e.root, "deep/er", TempPrefix+"1")))
	must(t, os.WriteFile(filepath.Join(e.root, TempPrefix+"2"), nil, 0o644))
	removed, err := e.pub.CleanTemps(bg)
	must(t, err)
	sort.Strings(removed)
	if !reflect.DeepEqual(removed, []string{e.root + "/" + TempPrefix + "2", e.root + "/deep/er/" + TempPrefix + "1"}) {
		t.Errorf("CleanTemps = %q", removed)
	}
}

// TestRecoverParentReplacedByFile: a pending op beneath a path that is now a
// file did not happen, and does not stay pending.
func TestRecoverParentReplacedByFile(t *testing.T) {
	for _, op := range []Op{
		{Kind: OpMkdir, RelPath: "Show/Season 01"},
		{Kind: OpWriteFile, RelPath: "Show/tvshow.nfo", Size: 1},
	} {
		t.Run(string(op.Kind), func(t *testing.T) {
			e := newEnv(t)
			must(t, os.WriteFile(filepath.Join(e.root, "Show"), []byte("x"), 0o644))
			op.Root = e.root
			_, err := e.j.Begin([]Op{op})
			must(t, err)
			rep, err := e.pub.Recover(bg, e.j)
			must(t, err)
			if pending, _ := e.j.Pending(); len(pending) != 0 || len(rep.Failed) != 1 {
				t.Errorf("pending %v, report %+v", pending, rep)
			}
			diffSnap(t, snapshot(t, e.root), map[string]string{"Show": "F:x"})
		})
	}
}

// TestRemoveBeneathReplacedParent: a tracked file or directory beneath a path
// that is now a file is gone, so its removal is settled and not a failure.
func TestRemoveBeneathReplacedParent(t *testing.T) {
	e := newEnv(t)
	must(t, os.WriteFile(filepath.Join(e.root, "Show"), []byte("x"), 0o644))
	plan := Plan{Root: e.root, Ops: []Op{
		{Kind: OpRemoveFile, Root: e.root, RelPath: "Show/tvshow.nfo", Size: 1},
		{Kind: OpRmdirEmpty, Root: e.root, RelPath: "Show/Season 01"},
	}}
	res, err := e.pub.Apply(bg, plan, e.j, Options{})
	must(t, err)
	if res.Counts.Failed != 0 || len(e.j.Committed()) != 2 {
		t.Errorf("counts %+v, committed %v", res.Counts, e.j.Committed())
	}
	diffSnap(t, snapshot(t, e.root), map[string]string{"Show": "F:x"})
}

// failOnce is a journal whose first Commit fails.
type failOnce struct {
	*MemJournal
	failed bool
}

func (j *failOnce) Commit(ops []Op) error {
	if !j.failed {
		j.failed = true
		return errors.New("database is locked")
	}
	return j.MemJournal.Commit(ops)
}

// TestFailedCommitStaysPending: ops whose commit failed are reported as
// failed and left for Recover; the last flush does not commit them after all.
func TestFailedCommitStaysPending(t *testing.T) {
	e := newEnv(t)
	d := Desired{Links: []Link{e.link("a.mkv", "a", "ep:1"), e.link("b.mkv", "b", "ep:2"), e.link("c.mkv", "c", "ep:3")}}
	j := &failOnce{MemJournal: e.j}
	res, err := e.pub.Apply(bg, e.plan(d), j, Options{JournalBatch: 2})
	if err == nil || res.Counts.Failed != 2 || len(e.j.Committed()) != 0 {
		t.Fatalf("err %v, counts %+v, committed %v", err, res.Counts, e.j.Committed())
	}
	if pending, _ := e.j.Pending(); len(pending) != 2 {
		t.Errorf("pending %v", pending)
	}
	rep, err := e.pub.Recover(bg, e.j)
	must(t, err)
	if len(rep.Committed) != 2 {
		t.Errorf("Recover committed %v", rep.Committed)
	}
}

func TestMissingRoot(t *testing.T) {
	e := newEnv(t)
	must(t, os.Remove(e.root))
	if _, err := e.pub.Plan(bg, Desired{}, NewOwned()); !errors.Is(err, ErrRootUnavailable) {
		t.Errorf("Plan = %v", err)
	}
	must(t, os.WriteFile(e.root, nil, 0o644))
	if _, err := e.pub.Plan(bg, Desired{}, NewOwned()); !errors.Is(err, ErrRootUnavailable) {
		t.Errorf("Plan on a file = %v", err)
	}
	// Only a library that is yet to be created is planned without a root.
	must(t, os.Remove(e.root))
	cfg := e.pub.cfg
	cfg.NewRoot = true
	pub, err := New(cfg)
	must(t, err)
	pl, err := pub.Plan(bg, scenario.first(e), NewOwned())
	if err != nil || len(pl.Ops) == 0 {
		t.Errorf("Plan of a new root = %d operations, %v", len(pl.Ops), err)
	}
	if _, err := os.Lstat(e.root); !os.IsNotExist(err) {
		t.Errorf("Plan created the root: %v", err)
	}
}

func TestManifestOnlyCleanup(t *testing.T) {
	// The user deleted the tree by hand. Desired entries come back; rows for
	// unwanted entries are dropped without touching the disk.
	e := newEnv(t)
	d := scenario.first(e)
	e.sync(d, Options{})
	must(t, os.RemoveAll(filepath.Join(e.root, "Show C")))
	must(t, os.RemoveAll(filepath.Join(e.root, "Show A")))
	keep := Desired{Links: d.Links[:3], Files: d.Files[:3]}
	res := e.sync(keep, Options{Force: true})
	if res.Counts.Failed+res.Counts.Drifted != 0 {
		t.Fatalf("result = %+v", res.Ops)
	}
	diffSnap(t, snapshot(t, e.root), expect(keep, nil))
	if pl := e.plan(keep); !pl.Empty() {
		t.Fatalf("plan = %q", kinds(pl))
	}
	o := e.j.Owned()
	if len(o.Links) != 3 || len(o.Files) != 3 || len(o.Dirs) != 4 {
		t.Fatalf("manifest = %+v", o)
	}
}

// TestRetargetOffAnUnhealthyMount: a retarget whose old target is on a
// mount that is down is applied when its new target's mount is healthy; a
// removal and a retarget onto the mount that is down wait.
func TestRetargetOffAnUnhealthyMount(t *testing.T) {
	down := map[string]bool{}
	var other string
	e := newEnv(t, func(c *Config) {
		other = filepath.Join(filepath.Dir(c.Root), "other-remote")
		c.AllowedTargets = append(c.AllowedTargets, other)
		c.TargetHealthy = func(target string) fsmeta.Health {
			for prefix := range down {
				if strings.HasPrefix(target, prefix+"/") {
					return fsmeta.HealthMissing
				}
			}
			return fsmeta.HealthHealthy
		}
	})
	d := Desired{Links: []Link{e.link("s/1.mkv", "1", "ep:1"), e.link("s/2.mkv", "2", "ep:2"), e.link("s/3.mkv", "3", "ep:3")}}
	e.sync(d, Options{})
	down[e.remote] = true
	next := Desired{Links: []Link{
		{RelPath: "s/1.mkv", Target: other + "/1.mkv", Key: "ep:1"}, // off the mount that is down
		e.link("s/3.mkv", "3-v2", "ep:3"),                           // onto it
	}} // s/2.mkv is removed while its mount is down
	pl := e.plan(next)
	res, err := e.pub.Apply(bg, pl, e.j, Options{Force: true})
	must(t, err)
	got := snapshot(t, e.root)
	cases := []struct{ rel, want string }{
		{"s/1.mkv", "L:" + other + "/1.mkv"},
		{"s/2.mkv", "L:" + e.target("2")},
		{"s/3.mkv", "L:" + e.target("3")},
	}
	for _, c := range cases {
		if got[c.rel] != c.want {
			t.Errorf("%s = %q, want %q", c.rel, got[c.rel], c.want)
		}
	}
	if len(pl.Held) != 2 || res.Counts.Failed != 0 {
		t.Errorf("held %d, result %+v", len(pl.Held), res.Counts)
	}
	// The same at apply time: planned while healthy, applied after the old
	// mount dropped.
	delete(down, e.remote)
	e2 := newEnv(t, func(c *Config) {
		c.AllowedTargets = append(c.AllowedTargets, other)
		c.TargetHealthy = func(target string) fsmeta.Health {
			if down["all-old"] && !strings.HasPrefix(target, other+"/") {
				return fsmeta.HealthMissing
			}
			return fsmeta.HealthHealthy
		}
	})
	e2.sync(Desired{Links: []Link{e2.link("s/1.mkv", "1", "ep:1")}}, Options{})
	pl = e2.plan(Desired{Links: []Link{{RelPath: "s/1.mkv", Target: other + "/1.mkv", Key: "ep:1"}}})
	down["all-old"] = true
	res, err = e2.pub.Apply(bg, pl, e2.j, Options{})
	must(t, err)
	if res.Counts.Done != 1 || snapshot(t, e2.root)["s/1.mkv"] != "L:"+other+"/1.mkv" {
		t.Fatalf("retarget at apply time: %+v %v", res.Counts, snapshot(t, e2.root))
	}
}
