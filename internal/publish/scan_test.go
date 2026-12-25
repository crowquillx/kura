package publish

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/fsmeta"
)

// scanSerially is the rule scan must keep: one directory at a time, the last
// one found first, stopping at the first error.
func scanSerially(ctx context.Context, p *Publisher, needTarget, needSize func(rel string) bool) (*tree, error) {
	t := &tree{entries: map[string]*actual{}, nchild: map[string]int{}}
	stack := []string{""}
	for len(stack) > 0 {
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, err := p.fs.ReadDir(ctx, p.abs(dir))
		if err != nil {
			return nil, fmt.Errorf("publish: cannot list %s: %w", p.abs(dir), err)
		}
		t.nchild[dir] = len(entries)
		for _, e := range entries {
			if strings.HasPrefix(e.Name, TempPrefix) {
				continue
			}
			rel := e.Name
			if dir != "" {
				rel = dir + "/" + e.Name
			}
			a := &actual{typ: e.Type}
			switch e.Type {
			case fsmeta.TypeDir:
				stack = append(stack, rel)
			case fsmeta.TypeSymlink:
				if needTarget(rel) {
					if a.target, err = p.fs.Readlink(ctx, p.abs(rel)); err != nil {
						return nil, fmt.Errorf("publish: cannot read link %s: %w", p.abs(rel), err)
					}
				}
			case fsmeta.TypeFile:
				if needSize(rel) {
					in, err := p.fs.Lstat(ctx, p.abs(rel))
					if err != nil {
						return nil, fmt.Errorf("publish: cannot stat %s: %w", p.abs(rel), err)
					}
					a.size = in.Size
				}
			}
			t.entries[rel] = a
		}
	}
	return t, nil
}

func scanPublisher(t *testing.T, f fsmeta.FS) *Publisher {
	t.Helper()
	p, err := New(Config{Root: "/lib", AllowedTargets: []string{"/mnt/r"}, FS: f})
	must(t, err)
	return p
}

// Whatever order the directories answer in, a scan finds what the serial walk
// finds, with the same calls, or stops with the same error.
func TestScanMatchesTheSerialWalk(t *testing.T) {
	failures := 0
	for seed := range 300 {
		r := rand.New(rand.NewSource(int64(seed)))
		mem := fsmeta.NewMemFS()
		must(t, mem.AddDir("/lib"))
		dirs, paths := []string{"/lib"}, []string{"/lib"}
		for i := range r.Intn(60) {
			at := dirs[r.Intn(len(dirs))]
			p := fmt.Sprintf("%s/%c%d", at, 'a'+rune(r.Intn(26)), i)
			switch r.Intn(6) {
			case 0, 1, 2:
				must(t, mem.AddDir(p))
				dirs = append(dirs, p)
			case 3:
				must(t, mem.AddSymlink(p, "/mnt/r/"+fmt.Sprint(i)))
			case 4:
				must(t, mem.AddFile(p, int64(i)))
			case 5:
				p = fmt.Sprintf("%s/%s%d", at, TempPrefix, i)
				must(t, mem.AddFile(p, 1))
			}
			paths = append(paths, p)
		}
		for range r.Intn(4) {
			p := paths[r.Intn(len(paths))]
			if p != "/lib" {
				mem.SetError(p, fmt.Errorf("fault at %s", p))
			}
		}
		for range r.Intn(6) {
			mem.SetPathLatency(paths[r.Intn(len(paths))], time.Duration(r.Intn(500))*time.Microsecond)
		}
		need := func(rel string) bool { return len(rel)%5 != 0 }
		serial, parallel := fsmeta.NewCounting(mem), fsmeta.NewCounting(mem)
		want, werr := scanSerially(bg, scanPublisher(t, serial), need, need)
		got, gerr := scanPublisher(t, parallel).scan(bg, need, need)
		if fmt.Sprint(werr) != fmt.Sprint(gerr) {
			t.Fatalf("seed %d: error %v, want %v", seed, gerr, werr)
		}
		if werr != nil {
			failures++
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("seed %d: the trees differ", seed)
		}
		// The root's Stat is scan's own.
		if g, w := parallel.Snapshot().MetadataCalls(), serial.Snapshot().MetadataCalls()+1; g != w {
			t.Fatalf("seed %d: %d calls, want %d", seed, g, w)
		}
	}
	if failures < 30 || failures > 270 {
		t.Errorf("%d of 300 scans failed; the test needs both kinds", failures)
	}
}

// slotFS has the slots of an OSFS: a call on a path that hangs keeps its slot
// until release is closed, also after its caller gave up.
type slotFS struct {
	fsmeta.FS
	hangs   func(path string) bool
	delay   time.Duration // of a call that does not hang
	timeout time.Duration
	release chan struct{}
	held    atomic.Int64
	most    atomic.Int64
}

func (s *slotFS) ReadDir(ctx context.Context, path string) ([]fsmeta.Entry, error) {
	n := s.held.Add(1)
	for m := s.most.Load(); n > m && !s.most.CompareAndSwap(m, n); m = s.most.Load() {
	}
	if !s.hangs(path) {
		defer s.held.Add(-1)
		time.Sleep(s.delay)
		return s.FS.ReadDir(ctx, path)
	}
	go func() { <-s.release; s.held.Add(-1) }()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(s.timeout):
		return nil, fsmeta.ErrTimeout
	}
}

func shows(t *testing.T, n int) *fsmeta.MemFS {
	t.Helper()
	mem := fsmeta.NewMemFS()
	for i := range n {
		must(t, mem.AddDir(fmt.Sprintf("/lib/show %03d/Season 01", i)))
	}
	return mem
}

func TestScanBoundsItsCalls(t *testing.T) {
	none := func(string) bool { return false }
	t.Run("healthy", func(t *testing.T) {
		s := &slotFS{FS: shows(t, 100), hangs: none, delay: time.Millisecond}
		tr, err := scanPublisher(t, s).scan(bg, none, none)
		must(t, err)
		if len(tr.entries) != 200 || s.most.Load() < 2 || s.most.Load() > scanWorkers {
			t.Errorf("%d entries, %d calls at once", len(tr.entries), s.most.Load())
		}
	})
	// In every directory of a chain ten others hang. The walk goes down the
	// chain first, more slowly than a call times out, so there is always
	// something ahead of the last error. Every call that is given up keeps
	// its slot, and the scan must not go on to fill the rest.
	t.Run("hung", func(t *testing.T) {
		mem := fsmeta.NewMemFS()
		dir := "/lib"
		for range 5 {
			for i := range 10 {
				must(t, mem.AddDir(fmt.Sprintf("%s/hung%d", dir, i)))
			}
			dir += "/z"
			must(t, mem.AddDir(dir))
		}
		s := &slotFS{FS: mem, delay: 60 * time.Millisecond, timeout: 30 * time.Millisecond, release: make(chan struct{}),
			hangs: func(p string) bool { return strings.Contains(p, "hung") }}
		defer close(s.release)
		_, err := scanPublisher(t, s).scan(bg, none, none)
		if !errors.Is(err, fsmeta.ErrTimeout) || !strings.Contains(err.Error(), "/lib/z/z/z/z/hung9:") {
			t.Errorf("error = %v", err)
		}
		if n := s.held.Load(); n > scanWorkers {
			t.Errorf("%d calls stuck, want at most %d", n, scanWorkers)
		}
	})
	// An error ends the scan without waiting for directories behind it.
	t.Run("error ahead of a hung directory", func(t *testing.T) {
		mem := shows(t, 4)
		mem.SetError("/lib/show 003", errors.New("denied"))
		s := &slotFS{FS: mem, timeout: time.Minute, release: make(chan struct{}), hangs: func(p string) bool { return p == "/lib/show 001" }}
		defer close(s.release)
		start := time.Now()
		_, err := scanPublisher(t, s).scan(bg, none, none)
		if err == nil || !strings.Contains(err.Error(), "denied") || time.Since(start) > 20*time.Second {
			t.Errorf("error = %v after %v", err, time.Since(start))
		}
	})
}
