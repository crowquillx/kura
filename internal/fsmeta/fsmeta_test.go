package fsmeta

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

var bg = context.Background()

func TestNoContentAPIs(t *testing.T) {
	AssertNoContentReads(t, ".", "../publish")
}

type recTB struct{ msgs []string }

func (r *recTB) Helper() {}
func (r *recTB) Errorf(f string, a ...any) {
	r.msgs = append(r.msgs, f)
	for _, x := range a {
		if s, ok := x.(interface{ String() string }); ok {
			r.msgs = append(r.msgs, s.String())
		}
	}
}

func TestLintFindsContentIO(t *testing.T) {
	dir := t.TempDir()
	src := `package bad

import (
	"database/sql"
	"io"
	"os"
	ex "os/exec"
	"syscall"
)

func f(r *os.Root, db string) {
	os.Open("a")                       // line 12
	os.OpenFile("a", 0, 0)             // line 13
	os.ReadFile("a")                   // line 14
	io.ReadAll(nil)                    // line 15
	os.Create("a")                     // line 16
	syscall.Open("a", 0, 0)            // line 17
	ex.Command("ffprobe")              // line 18
	r.Open("a")                        // line 19
	g := os.ReadFile                   // line 20
	_ = g
	os.Create("ok") //kura:allow-content-io sidecar write
	r.OpenFile("ok", 0, 0) //kura:allow-content-io sidecar write
	os.Lstat("fine")
	sql.Open("sqlite", db)
	os.Lstat("x") //kura:allow-content-io excuses nothing
	os.Open("y") //kura:allow-content-io
}
`
	if err := os.WriteFile(filepath.Join(dir, "bad.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	// Test files are exempt.
	if err := os.WriteFile(filepath.Join(dir, "bad_test.go"), []byte("package bad\nimport \"os\"\nvar _ = os.ReadFile\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	findings, err := CheckNoContentReads(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int]string{}
	for _, f := range findings {
		got[f.Pos.Line] += f.What + "|"
	}
	for line := 12; line <= 20; line++ {
		if got[line] == "" {
			t.Errorf("line %d: no finding", line)
		}
	}
	for _, line := range []int{22, 23, 24, 25} {
		if got[line] != "" {
			t.Errorf("line %d: unexpected finding %q", line, got[line])
		}
	}
	if !strings.Contains(got[26], "excuses nothing") {
		t.Errorf("line 26: want unused-directive finding, got %q", got[26])
	}
	if !strings.Contains(got[27], "needs a reason") || !strings.Contains(got[27], "os.Open") {
		t.Errorf("line 27: want reason finding and os.Open finding, got %q", got[27])
	}
	if len(findings) != 12 {
		t.Errorf("got %d findings, want 12: %v", len(findings), findings)
	}

	rec := &recTB{}
	AssertNoContentReads(rec, dir)
	if len(rec.msgs) == 0 {
		t.Error("AssertNoContentReads did not fail on a bad package")
	}
	rec = &recTB{}
	AssertNoContentReads(rec, t.TempDir())
	if len(rec.msgs) == 0 {
		t.Error("AssertNoContentReads passed on a directory with no Go files")
	}
}

func TestOSFS(t *testing.T) {
	dir := t.TempDir()
	must(t, os.Mkdir(filepath.Join(dir, "d"), 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "d", "f.mkv"), make([]byte, 1234), 0o644))
	must(t, os.Symlink(filepath.Join(dir, "d", "f.mkv"), filepath.Join(dir, "link")))
	must(t, os.Symlink("/nonexistent/target", filepath.Join(dir, "dangling")))

	o := NewOSFS(OSOptions{Root: dir})
	entries, err := o.ReadDir(bg, dir)
	must(t, err)
	want := []Entry{{"d", TypeDir}, {"dangling", TypeSymlink}, {"link", TypeSymlink}}
	if len(entries) != len(want) {
		t.Fatalf("ReadDir = %v", entries)
	}
	for i := range want {
		if entries[i] != want[i] {
			t.Errorf("entry %d = %v, want %v", i, entries[i], want[i])
		}
	}
	li, err := o.Lstat(bg, filepath.Join(dir, "link"))
	must(t, err)
	if li.Type != TypeSymlink {
		t.Errorf("Lstat type = %v", li.Type)
	}
	si, err := o.Stat(bg, filepath.Join(dir, "link"))
	must(t, err)
	if si.Type != TypeFile || si.Size != 1234 || si.Ino == 0 || si.Nlink != 1 || si.ModTime.IsZero() {
		t.Errorf("Stat = %+v", si)
	}
	if _, err := o.Stat(bg, filepath.Join(dir, "dangling")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat dangling: %v", err)
	}
	tgt, err := o.Readlink(bg, filepath.Join(dir, "dangling"))
	must(t, err)
	if tgt != "/nonexistent/target" {
		t.Errorf("Readlink = %q", tgt)
	}
	if _, err := o.Lstat(bg, "/etc"); !errors.Is(err, ErrOutsideRoot) {
		t.Errorf("outside root: %v", err)
	}
	if _, err := o.Lstat(bg, dir+"-sibling"); !errors.Is(err, ErrOutsideRoot) {
		t.Errorf("sibling with shared prefix: %v", err)
	}
	if _, err := o.Lstat(bg, filepath.Join(dir, "..", "x")); !errors.Is(err, ErrOutsideRoot) {
		t.Errorf("dotdot: %v", err)
	}
	if _, err := o.Lstat(bg, "relative"); !errors.Is(err, ErrNotAbsolute) {
		t.Errorf("relative: %v", err)
	}
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if _, err := o.Lstat(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

func TestOSFSHungMount(t *testing.T) {
	release := make(chan struct{})
	o := NewOSFS(OSOptions{Timeout: 30 * time.Millisecond, MaxInFlight: 3})
	o.lstat = func(string) (os.FileInfo, error) { <-release; return nil, syscall.ENOTCONN }

	for i := 0; i < 3; i++ {
		if _, err := o.Lstat(bg, "/mnt/dead"); !errors.Is(err, ErrTimeout) || errors.Is(err, ErrSaturated) {
			t.Fatalf("call %d: want plain ErrTimeout, got %v", i, err)
		}
	}
	if o.InFlight() != 3 {
		t.Fatalf("InFlight = %d, want 3", o.InFlight())
	}
	// The cap is reached: further calls fail without starting a system call.
	calls := 0
	o.stat = func(string) (os.FileInfo, error) { calls++; return nil, nil }
	_, err := o.Stat(bg, "/mnt/dead")
	if !errors.Is(err, ErrSaturated) || !errors.Is(err, ErrTimeout) {
		t.Fatalf("want ErrSaturated (which is an ErrTimeout), got %v", err)
	}
	if calls != 0 {
		t.Fatal("a call started although the in-flight cap was full")
	}
	// A context that ends first wins over the timeout.
	ctx, cancel := context.WithTimeout(bg, time.Millisecond)
	defer cancel()
	if _, err := o.Stat(ctx, "/mnt/dead"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want deadline exceeded, got %v", err)
	}
	// The kernel answers at last: slots come back.
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for o.InFlight() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("slots were not released")
		}
		time.Sleep(time.Millisecond)
	}
	o.stat = os.Stat
	if _, err := o.Stat(bg, "/"); err != nil {
		t.Fatalf("after recovery: %v", err)
	}
}

func TestCounting(t *testing.T) {
	m := NewMemFS()
	must(t, m.AddFile("/lib/a.mkv", 10))
	must(t, m.AddSymlink("/lib/l", "/lib/a.mkv"))
	must(t, m.AddDir("/dead"))
	m.SetDown("/dead", DownHang)
	m.SetHangTimeout(time.Millisecond)
	c := NewCounting(m)
	var _ FS = c

	c.ReadDir(bg, "/lib")
	c.Lstat(bg, "/lib/l")
	c.Lstat(bg, "/lib/none")
	c.Stat(bg, "/lib/l")
	c.Stat(bg, "/dead/x")
	c.Readlink(bg, "/lib/l")
	c.Readlink(bg, "/lib/a.mkv")

	s := c.Snapshot()
	if s.ReadDir.Calls != 1 || s.Lstat.Calls != 2 || s.Stat.Calls != 2 || s.Readlink.Calls != 2 {
		t.Errorf("calls: %+v", s)
	}
	if s.Lstat.Errors != 1 || s.Lstat.NotExist != 1 {
		t.Errorf("lstat errors: %+v", s.Lstat)
	}
	if s.Stat.Errors != 1 || s.Stat.Timeouts != 1 || s.Stat.Latency < time.Millisecond {
		t.Errorf("stat: %+v", s.Stat)
	}
	if s.Readlink.Errors != 1 {
		t.Errorf("readlink: %+v", s.Readlink)
	}
	if s.MetadataCalls() != 7 {
		t.Errorf("MetadataCalls = %d", s.MetadataCalls())
	}
	if s.ContentOpens != 0 || s.ContentBytesRead != 0 {
		t.Errorf("content counters moved: %+v", s)
	}
	// Snapshot is a copy.
	c.Lstat(bg, "/lib")
	if s.Lstat.Calls != 2 || c.Snapshot().Lstat.Calls != 3 {
		t.Error("Snapshot is not a copy")
	}
}

func TestPathMap(t *testing.T) {
	pm, err := NewPathMap(
		Mapping{"/mnt/remote", "/mnt/cache/remote"},
		Mapping{"/mnt/remote/usenet", "/srv/usenet"},
		Mapping{"/data", "/host/data"},
	)
	must(t, err)
	fwd := []struct{ in, want string }{
		{"/mnt/remote/a/b.mkv", "/mnt/cache/remote/a/b.mkv"},
		{"/mnt/remote", "/mnt/cache/remote"},
		{"/mnt/remote/usenet/x.mkv", "/srv/usenet/x.mkv"}, // longest prefix
		{"/mnt/remote//a/./b.mkv", "/mnt/cache/remote/a/b.mkv"},
		{"/data/x", "/host/data/x"},
	}
	for _, c := range fwd {
		got, err := pm.Forward(c.in)
		if err != nil || got != c.want {
			t.Errorf("Forward(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	rev := []struct{ in, want string }{
		{"/mnt/cache/remote/a/b.mkv", "/mnt/remote/a/b.mkv"},
		{"/srv/usenet/x.mkv", "/mnt/remote/usenet/x.mkv"},
		{"/host/data", "/data"},
	}
	for _, c := range rev {
		got, err := pm.Reverse(c.in)
		if err != nil || got != c.want {
			t.Errorf("Reverse(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	bad := []struct {
		in   string
		want error
	}{
		{"mnt/remote/a", ErrNotAbsolute},
		{"", ErrNotAbsolute},
		{"../mnt/remote", ErrNotAbsolute},
		{"/mnt/remote/../../etc/passwd", ErrEscapesRoot},
		{"/mnt/remote/a/..", ErrEscapesRoot},
		{"/mnt/remote-other/a", ErrNoMapping}, // component boundary
		{"/mnt/remot", ErrNoMapping},
		{"/etc/passwd", ErrNoMapping},
	}
	for _, c := range bad {
		if got, err := pm.Forward(c.in); !errors.Is(err, c.want) {
			t.Errorf("Forward(%q) = %q, %v; want %v", c.in, got, err, c.want)
		}
	}
	if _, err := pm.Reverse("/mnt/cache/remote/../x"); !errors.Is(err, ErrEscapesRoot) {
		t.Errorf("Reverse dotdot: %v", err)
	}
	for _, pairs := range [][]Mapping{
		{{"rel", "/a"}},
		{{"/a/", "/b"}},
		{{"/a/../b", "/c"}},
		{{"/a", "/b"}, {"/a", "/c"}},
		{{"/a", "/b"}, {"/c", "/b"}},
	} {
		if _, err := NewPathMap(pairs...); err == nil {
			t.Errorf("NewPathMap(%v) accepted", pairs)
		}
	}
	root, err := NewPathMap(Mapping{"/", "/host"})
	must(t, err)
	if got, _ := root.Forward("/a/b"); got != "/host/a/b" {
		t.Errorf("root mapping = %q", got)
	}
	if got, _ := root.Reverse("/host/a"); got != "/a" {
		t.Errorf("root reverse = %q", got)
	}
}

func TestMountProbe(t *testing.T) {
	m := NewMemFS()
	must(t, m.Mount("/mnt/remote", 7))
	must(t, m.AddFile("/mnt/remote/version.txt", 3))
	must(t, m.AddFile("/mnt/remote/__all__/Show/ep.mkv", 1<<30))
	must(t, m.AddDir("/mnt/remote/__empty__"))
	must(t, m.AddDir("/mnt/plain/sub"))
	must(t, m.Mount("/mnt/blank", 8))
	p := MountProbe{FS: m}

	check := func(root, sentinel string, want Health) {
		t.Helper()
		if r := p.CheckDetail(bg, root, sentinel); r.Health != want {
			t.Errorf("Check(%q, %q) = %s (%s), want %s", root, sentinel, r.Health, r.Reason, want)
		}
	}
	check("/mnt/remote", "", HealthHealthy)
	check("/mnt/remote", "version.txt", HealthHealthy)
	check("/mnt/remote", "__all__", HealthHealthy)
	check("/mnt/remote", "__empty__", HealthEmpty)
	check("/mnt/remote", "nope.txt", HealthEmpty)
	check("/mnt/remote", "../x", HealthError)
	check("/mnt/remote", "/abs", HealthError)
	check("mnt/remote", "", HealthError)
	check("/mnt/nowhere", "", HealthMissing)
	check("/mnt/plain", "", HealthEmpty) // lists entries but is not a mountpoint
	check("/mnt/blank", "", HealthEmpty) // a mountpoint that lists nothing
	check("/mnt/remote/version.txt", "", HealthError)
	if (MountProbe{FS: m, AllowSameDevice: true}).Check(bg, "/mnt/plain", "") != HealthHealthy {
		t.Error("AllowSameDevice did not skip the mountpoint test")
	}

	// Unmounted: the directory remains, empty, on the parent's device.
	m.SetDown("/mnt/remote", DownVanish)
	check("/mnt/remote", "version.txt", HealthEmpty)
	if (MountProbe{FS: m, AllowSameDevice: true}).Check(bg, "/mnt/remote", "") != HealthEmpty {
		t.Error("vanished mount with AllowSameDevice should be empty")
	}
	m.SetDown("/mnt/remote", DownHang)
	m.SetHangTimeout(time.Millisecond)
	check("/mnt/remote", "version.txt", HealthTimeout)
	ctx, cancel := context.WithTimeout(bg, time.Millisecond)
	defer cancel()
	m.SetHangTimeout(time.Hour)
	if h := p.Check(ctx, "/mnt/remote", ""); h != HealthTimeout {
		t.Errorf("hang with deadline = %s", h)
	}
	m.SetUp("/mnt/remote")
	check("/mnt/remote", "version.txt", HealthHealthy)

	m.SetErrorUnder("/mnt/remote", syscall.ENOTCONN)
	check("/mnt/remote", "", HealthError)
	m.SetErrorUnder("/mnt/remote", nil)
	m.SetError("/mnt/remote/version.txt", syscall.EIO)
	check("/mnt/remote", "version.txt", HealthError)
	check("/mnt/remote", "", HealthHealthy)

	if Health("").OK() || !HealthHealthy.OK() {
		t.Error("Health.OK is wrong")
	}
	if len(m.Violations()) != 0 {
		t.Errorf("probe opened content: %v", m.Violations())
	}
}

func TestMountProbeRealDir(t *testing.T) {
	dir := t.TempDir()
	o := NewOSFS(OSOptions{})
	if h := (MountProbe{FS: o}).Check(bg, dir, ""); h != HealthEmpty {
		t.Errorf("plain temp dir = %s, want empty (not a mountpoint)", h)
	}
	must(t, os.WriteFile(filepath.Join(dir, "version.txt"), nil, 0o644))
	if h := (MountProbe{FS: o, AllowSameDevice: true}).Check(bg, dir, "version.txt"); h != HealthHealthy {
		t.Errorf("temp dir with sentinel = %s", h)
	}
	if h := (MountProbe{FS: o}).Check(bg, filepath.Join(dir, "gone"), ""); h != HealthMissing {
		t.Errorf("missing = %s", h)
	}
}

func TestMemFS(t *testing.T) {
	m := NewMemFS()
	var _ FS = m
	must(t, m.AddFile("/mnt/r/show/ep1.mkv", 100))
	must(t, m.AddSymlink("/lib/show/ep1.mkv", "/mnt/r/show/ep1.mkv"))
	must(t, m.AddSymlink("/lib/rel", "show/ep1.mkv"))
	must(t, m.AddSymlink("/lib/dirlink", "/mnt/r/show"))
	must(t, m.AddSymlink("/lib/loop", "/lib/loop"))
	if err := m.AddFile("/mnt/r/show/ep1.mkv", 1); err == nil {
		t.Error("duplicate AddFile accepted")
	}

	in, err := m.Stat(bg, "/lib/show/ep1.mkv")
	must(t, err)
	if in.Type != TypeFile || in.Size != 100 {
		t.Errorf("Stat = %+v", in)
	}
	in, err = m.Lstat(bg, "/lib/show/ep1.mkv")
	must(t, err)
	if in.Type != TypeSymlink {
		t.Errorf("Lstat = %+v", in)
	}
	if in, err := m.Stat(bg, "/lib/rel"); err != nil || in.Size != 100 {
		t.Errorf("relative link: %+v %v", in, err)
	}
	if in, err := m.Lstat(bg, "/lib/dirlink/ep1.mkv"); err != nil || in.Type != TypeFile {
		t.Errorf("through dir link: %+v %v", in, err)
	}
	if _, err := m.Stat(bg, "/lib/loop"); !errors.Is(err, syscall.ELOOP) {
		t.Errorf("loop: %v", err)
	}
	if _, err := m.Readlink(bg, "/mnt/r/show/ep1.mkv"); !errors.Is(err, syscall.EINVAL) {
		t.Errorf("readlink on file: %v", err)
	}
	if _, err := m.ReadDir(bg, "/mnt/r/show/ep1.mkv"); !errors.Is(err, syscall.ENOTDIR) {
		t.Errorf("readdir on file: %v", err)
	}
	es, err := m.ReadDir(bg, "/lib")
	must(t, err)
	if len(es) != 4 || es[0].Name != "dirlink" || es[3] != (Entry{"show", TypeDir}) {
		t.Errorf("ReadDir = %v", es)
	}

	// Mount down: the link dangles and fails fast.
	m.SetDown("/mnt/r", DownVanish)
	if _, err := m.Stat(bg, "/lib/show/ep1.mkv"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("vanished target: %v", err)
	}
	if tgt, err := m.Readlink(bg, "/lib/show/ep1.mkv"); err != nil || tgt != "/mnt/r/show/ep1.mkv" {
		t.Errorf("readlink while down: %q %v", tgt, err)
	}
	if es, err := m.ReadDir(bg, "/mnt/r"); err != nil || len(es) != 0 {
		t.Errorf("vanished root: %v %v", es, err)
	}
	m.SetDown("/mnt/r", DownHang)
	m.SetHangTimeout(time.Millisecond)
	if _, err := m.Stat(bg, "/lib/show/ep1.mkv"); !errors.Is(err, ErrTimeout) {
		t.Errorf("hung target: %v", err)
	}
	if _, err := m.Lstat(bg, "/lib/show/ep1.mkv"); err != nil {
		t.Errorf("lstat of the link must not touch the mount: %v", err)
	}
	m.SetUp("/mnt/r")
	if _, err := m.Stat(bg, "/lib/show/ep1.mkv"); err != nil {
		t.Errorf("after SetUp: %v", err)
	}

	m.SetLatency(5 * time.Millisecond)
	start := time.Now()
	m.Lstat(bg, "/lib")
	if time.Since(start) < 5*time.Millisecond {
		t.Error("latency not applied")
	}
	ctx, cancel := context.WithTimeout(bg, time.Millisecond)
	defer cancel()
	m.SetPathLatency("/lib", time.Hour)
	if _, err := m.Lstat(ctx, "/lib"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("latency with deadline: %v", err)
	}
	m.SetLatency(0)
	m.SetPathLatency("/lib", 0)

	must(t, m.Remove("/lib/show"))
	if _, err := m.Lstat(bg, "/lib/show/ep1.mkv"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("after Remove: %v", err)
	}

	if err := m.Open("/mnt/r/show/ep1.mkv"); !errors.Is(err, ErrContentAccess) {
		t.Errorf("Open: %v", err)
	}
	if v := m.Violations(); len(v) != 1 || v[0] != "/mnt/r/show/ep1.mkv" {
		t.Errorf("Violations = %v", v)
	}
	if !strings.Contains(m.String(), "/mnt/r/show/ep1.mkv (100)") {
		t.Errorf("String:\n%s", m)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// TestRouterIsolatesAHungMount: each prefix has its own OSFS, so a mount
// that hangs fills its own in-flight slots and no other prefix's.
func TestRouterIsolatesAHungMount(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	made := map[string]*OSFS{}
	newFS := func(prefix string) FS {
		o := NewOSFS(OSOptions{Timeout: 20 * time.Millisecond, MaxInFlight: 2})
		if prefix == "/mnt/dead" {
			o.lstat = func(string) (os.FileInfo, error) { <-release; return nil, syscall.ENOTCONN }
		} else {
			o.lstat = func(string) (os.FileInfo, error) { return os.Lstat("/") }
		}
		made[prefix] = o
		return o
	}
	fallback := NewOSFS(OSOptions{})
	r := NewRouter(fallback, newFS)
	var _ FS = r
	r.SetPrefixes([]string{"/mnt/dead", "/mnt/live", "/mnt/dead", "relative"})
	if got := r.Prefixes(); len(got) != 2 {
		t.Fatalf("prefixes %q", got)
	}
	cases := []struct {
		path string
		want FS
	}{
		{"/mnt/dead/a/b.mkv", made["/mnt/dead"]},
		{"/mnt/dead", made["/mnt/dead"]},
		{"/mnt/deadline/x", fallback},
		{"/mnt/live/x", made["/mnt/live"]},
		{"/srv/library", fallback},
	}
	for _, c := range cases {
		if got := r.For(c.path); got != c.want {
			t.Errorf("For(%s) = %p, want %p", c.path, got, c.want)
		}
	}
	// A nested prefix wins over the one that contains it.
	r.Add("/mnt/dead/inner")
	r.Add("/mnt/dead/inner")
	if r.For("/mnt/dead/inner/x") != made["/mnt/dead/inner"] || len(r.Prefixes()) != 3 {
		t.Fatalf("nested prefix: %q", r.Prefixes())
	}
	// Saturate the dead mount.
	for i := 0; i < 3; i++ {
		if _, err := r.Lstat(bg, "/mnt/dead/x"); !errors.Is(err, ErrTimeout) {
			t.Fatalf("dead %d: %v", i, err)
		}
	}
	if made["/mnt/dead"].InFlight() != 2 {
		t.Fatalf("dead in flight %d", made["/mnt/dead"].InFlight())
	}
	// The other root answers at once.
	if _, err := r.Lstat(bg, "/mnt/live/x"); err != nil {
		t.Fatalf("live root: %v", err)
	}
	// Keeping a prefix keeps its FS (and its stuck calls).
	dead := made["/mnt/dead"]
	r.SetPrefixes([]string{"/mnt/dead"})
	if r.For("/mnt/dead/x") != dead || r.For("/mnt/live/x") != fallback {
		t.Fatal("SetPrefixes did not keep the remaining prefix's FS")
	}
}
