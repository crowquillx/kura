package publish

import (
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

// lazily returns d with the content of every file behind a loader, and the
// count of loader calls.
func lazily(d Desired) (Desired, *int) {
	n := new(int)
	out := Desired{Links: d.Links}
	for _, f := range d.Files {
		body := f.Content
		f.Load = func() ([]byte, error) { *n++; return body, nil }
		f.Content, f.Sum, f.Size = nil, SumContent(body), int64(len(body))
		out.Files = append(out.Files, f)
	}
	return out, n
}

// plainOps are the ops as the journal stores them.
func plainOps(ops []Op) []Op {
	out := make([]Op, len(ops))
	for i, op := range ops {
		op.Root, op.Content, op.Load = "", nil, nil
		op.Target, op.OldTarget = lastPart(op.Target), lastPart(op.OldTarget)
		out[i] = op
	}
	return out
}

func lastPart(s string) string { return s[strings.LastIndexByte(s, '/')+1:] }

// A file given by checksum and loader is published exactly like one given by
// its bytes, and a loader runs only for a file that is written.
func TestLoadedContentMatchesContent(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewSource(1))
	gen := func(e *env, seed int64) Desired {
		r := rand.New(rand.NewSource(seed))
		var d Desired
		for s := range 4 {
			dir := fmt.Sprintf("Show %d", s)
			if r.Intn(5) == 0 {
				continue
			}
			d.Links = append(d.Links, e.link(dir+"/Season 01/e.mkv", fmt.Sprint(s), fmt.Sprint("ep:", s)))
			for _, name := range []string{"poster", "fanart", "tvshow"} {
				if r.Intn(4) == 0 {
					continue
				}
				ext := []string{"jpg", "png"}[r.Intn(2)]
				d.Files = append(d.Files, Sidecar{RelPath: dir + "/" + name + "." + ext, Key: fmt.Sprint(name, ":", s, r.Intn(3)/2),
					Content: []byte(strings.Repeat("x", r.Intn(3)) + fmt.Sprint(r.Intn(3)))})
			}
		}
		return d
	}
	for round := range 10 {
		a, b := newEnv(t), newEnv(t)
		for step := range 4 {
			seed := r.Int63()
			da := gen(a, seed)
			db, loads := lazily(gen(b, seed))
			pa, pb := a.plan(da), b.plan(db)
			if !reflect.DeepEqual(plainOps(pa.Ops), plainOps(pb.Ops)) {
				t.Fatalf("round %d.%d: plans differ:\n%v\n%v", round, step, pa.Ops, pb.Ops)
			}
			if *loads != 0 {
				t.Fatalf("round %d.%d: planning read %d files", round, step, *loads)
			}
			ra, err := a.pub.Apply(bg, pa, a.j, Options{Force: true, NoDirSync: true})
			must(t, err)
			rb, err := b.pub.Apply(bg, pb, b.j, Options{Force: true, NoDirSync: true})
			must(t, err)
			writes := 0
			for _, op := range pb.Ops {
				if op.Kind == OpWriteFile {
					writes++
				}
			}
			if *loads != writes || ra.Counts != rb.Counts || rb.Counts.Failed != 0 {
				t.Fatalf("round %d.%d: %d loads for %d writes, counts %+v and %+v", round, step, *loads, writes, ra.Counts, rb.Counts)
			}
			for _, o := range rb.Ops {
				if o.Op.Content != nil {
					t.Fatalf("the result holds the content of %s", o.Op.RelPath)
				}
			}
			diffSnap(t, stripRemote(b), stripRemote(a))
			diffSnap(t, snapshot(t, b.root), expect(db0(da, b), nil))
			if !reflect.DeepEqual(a.j.Owned().Files, b.j.Owned().Files) {
				t.Fatalf("round %d.%d: manifests differ", round, step)
			}
			if pl := b.plan(db); !pl.Empty() || *loads != writes {
				t.Fatalf("round %d.%d: a second plan has %v and read %d files", round, step, kinds(pl), *loads-writes)
			}
		}
	}
}

// db0 is d with a's targets rewritten to b's.
func db0(d Desired, b *env) Desired {
	out := Desired{Files: d.Files}
	for _, l := range d.Links {
		l.Target = b.target(lastPart(l.Target))
		out.Links = append(out.Links, l)
	}
	return out
}

func stripRemote(e *env) map[string]string {
	s := snapshot(e.t, e.root)
	for k, v := range s {
		s[k] = strings.ReplaceAll(v, e.remote, "")
	}
	return s
}

// A crash at any step leaves the same tree and the same journal whether the
// content comes from memory or from a loader, and Recover decides the same.
func TestCrashWithLoadedContent(t *testing.T) {
	t.Parallel()
	type state struct {
		tree, after       map[string]string
		pending           []Op
		committed, failed []Op
	}
	run := func(lazy bool, n int) (state, bool) {
		e := newEnv(t)
		first := Desired{Links: []Link{e.link("A/e.mkv", "e", "ep:1")}, Files: []Sidecar{
			{RelPath: "A/poster.jpg", Content: []byte("one"), Key: "poster:1"}, {RelPath: "A/fanart.jpg", Content: []byte("fan"), Key: "fanart:1"}}}
		second := Desired{Links: first.Links, Files: []Sidecar{
			{RelPath: "A/poster.png", Content: []byte("two"), Key: "poster:1"}, {RelPath: "A/fanart.jpg", Content: []byte("FAN"), Key: "fanart:1"}}}
		e.sync(first, Options{})
		if lazy {
			second, _ = lazily(second)
		}
		count := 0
		_, err := e.pub.Apply(bg, e.plan(second), e.j, Options{StepHook: crashAfter(n, &count)})
		if err == nil {
			return state{}, true
		}
		var s state
		s.tree = map[string]string{}
		for k, v := range snapshot(t, e.root) {
			if strings.Contains(k, TempPrefix) {
				k = "A/temp"
			}
			s.tree[k] = strings.ReplaceAll(v, e.remote, "")
		}
		pending, _ := e.j.Pending()
		rep, err := e.pub.Recover(bg, e.j)
		must(t, err)
		norm := func(ops []Op) []Op {
			ops = plainOps(ops)
			for i := range ops {
				ops[i].PrevIno, ops[i].PrevDev = 0, 0
			}
			return ops
		}
		s.pending, s.committed, s.failed = norm(pending), norm(rep.Committed), norm(rep.Failed)
		s.after = stripRemote(e)
		e.sync(second, Options{})
		diffSnap(t, stripRemote(e), map[string]string{"A": "D", "A/e.mkv": "L:/e", "A/poster.png": "F:two", "A/fanart.jpg": "F:FAN"})
		return s, false
	}
	for n := 0; ; n++ {
		a, doneA := run(false, n)
		b, doneB := run(true, n)
		if doneA != doneB || !reflect.DeepEqual(a, b) {
			t.Fatalf("crash after %d steps:\ncontent %+v\nloader  %+v", n, a, b)
		}
		if doneA {
			if n < 8 {
				t.Fatalf("only %d steps", n)
			}
			return
		}
	}
}

// Content that is not what the plan recorded is never written, and the file
// it would have replaced stays: at the same path or under another extension.
func TestDamagedContentIsNotPublished(t *testing.T) {
	damage := map[string]func() ([]byte, error){
		"missing":   func() ([]byte, error) { return nil, errors.New("gone") },
		"truncated": func() ([]byte, error) { return []byte("ne"), nil },
		"replaced":  func() ([]byte, error) { return []byte("bad"), nil },
	}
	for name, load := range damage {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			link := []Link{e.link("A/e.mkv", "e", "ep:1")}
			e.sync(Desired{Links: link, Files: []Sidecar{
				{RelPath: "A/poster.jpg", Content: []byte("old"), Key: "poster:1"},
				{RelPath: "A/fanart.jpg", Content: []byte("old"), Key: "fanart:1"},
				{RelPath: "A/logo.png", Content: []byte("old"), Key: "logo:1"}}}, Options{})
			good, _ := lazily(Desired{Links: link, Files: []Sidecar{
				{RelPath: "A/poster.png", Content: []byte("new"), Key: "poster:1"},
				{RelPath: "A/fanart.jpg", Content: []byte("new"), Key: "fanart:1"},
				{RelPath: "A/banner.jpg", Content: []byte("new"), Key: "banner:1"},
				{RelPath: "A/tvshow.nfo", Content: []byte("nfo"), Key: "nfo:1"}}})
			bad := Desired{Links: link, Files: append([]Sidecar(nil), good.Files...)}
			for i := range 3 {
				bad.Files[i].Load = load
			}
			// The logo is not wanted any more: it goes, the poster does not.
			want := map[string]string{"A": "D", "A/e.mkv": "L:" + e.target("e"), "A/poster.jpg": "F:old", "A/fanart.jpg": "F:old", "A/tvshow.nfo": "F:nfo"}
			res := e.sync(bad, Options{})
			diffSnap(t, snapshot(t, e.root), want)
			if res.Counts.Failed != 0 || res.Counts.Skipped != 4 || len(res.Warnings) != 1 {
				t.Errorf("counts %+v, warnings %q", res.Counts, res.Warnings)
			}
			owned := e.j.Owned().Files
			if len(e.j.Failed()) != 0 || owned["A/fanart.jpg"].Sum != SumContent([]byte("old")) || owned["A/poster.jpg"].Key == "" || len(owned) != 3 {
				t.Errorf("manifest %+v, failed %v", owned, e.j.Failed())
			}
			// Once it can be read the plan completes.
			e.sync(good, Options{})
			diffSnap(t, snapshot(t, e.root), map[string]string{"A": "D", "A/e.mkv": "L:" + e.target("e"),
				"A/poster.png": "F:new", "A/fanart.jpg": "F:new", "A/banner.jpg": "F:new", "A/tvshow.nfo": "F:nfo"})
		})
	}
}

// A file marked Keep leaves what is published alone and writes nothing; its
// Else is used only where nothing is published.
func TestKeep(t *testing.T) {
	e := newEnv(t)
	link := []Link{e.link("A/e.mkv", "e", "ep:1"), e.link("B/e.mkv", "f", "ep:2")}
	file := func(rel, body, key string) Sidecar { return Sidecar{RelPath: rel, Content: []byte(body), Key: key} }
	e.sync(Desired{Links: link, Files: []Sidecar{file("A/poster.jpg", "p", "poster:1"), file("A/fanart.jpg", "f", "fanart:1"), file("A/logo.png", "l", "logo:1")}}, Options{})
	alt := file("B/poster.png", "alt", "poster:2")
	other := file("A/poster.webp", "alt", "poster:1")
	d := Desired{Links: link, Files: []Sidecar{
		{RelPath: "A/poster.png", Key: "poster:1", Keep: true, Else: &other}, // published under another extension
		{RelPath: "A/fanart.jpg", Key: "fanart:1", Keep: true},
		{RelPath: "A/banner.jpg", Key: "banner:1", Keep: true}, // never published
		{RelPath: "B/poster.jpg", Key: "poster:2", Keep: true, Else: &Sidecar{RelPath: "B/poster.gif", Key: "poster:2", Keep: true, Else: &alt}},
	}}
	if got, want := kinds(e.plan(d)), []string{"write_file B/poster.png", "remove_file A/logo.png"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("plan %q, want %q", got, want)
	}
	e.sync(d, Options{})
	if pl := e.plan(d); !pl.Empty() || len(pl.Foreign)+len(pl.Drifted) != 0 {
		t.Errorf("a second plan: %q", kinds(pl))
	}
	// Gone from the desired set altogether, everything goes as before.
	e.sync(Desired{}, Options{Force: true})
	diffSnap(t, snapshot(t, e.root), map[string]string{})

	for _, bad := range []Sidecar{
		{RelPath: "A/x", Load: func() ([]byte, error) { return nil, nil }},
		{RelPath: "A/x", Load: func() ([]byte, error) { return nil, nil }, Sum: SumContent(nil), Content: []byte("x")},
		{RelPath: "../x", Keep: true},
		{RelPath: "A/x", Keep: true, Else: &Sidecar{RelPath: "/x"}},
	} {
		if _, err := e.pub.Plan(bg, Desired{Files: []Sidecar{bad}}, NewOwned()); !errors.Is(err, ErrInvalidDesired) && !errors.Is(err, ErrInvalidPath) {
			t.Errorf("Plan(%+v) = %v", bad, err)
		}
	}
}
