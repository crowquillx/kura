package app

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/testfakes"
)

// indexRig is an App with nothing but the image index. Its merge takes a
// second of the test bubble's clock and answers with the stored version as
// the poster URL of anime 1.
type indexRig struct {
	*App
	stored         atomic.Int64
	builds, active atomic.Int64
	// fail, when set, is what the next builds end with.
	fail atomic.Pointer[error]
}

func newIndexRig(t *testing.T) *indexRig {
	r := &indexRig{App: &App{Log: slog.New(slog.DiscardHandler)}}
	r.imgBuilds.ctx, r.imgBuilds.stop = context.WithCancel(context.Background())
	r.imgBuilds.merge = func(ctx context.Context) (map[int]*library.Meta, error) {
		r.builds.Add(1)
		if r.active.Add(1) != 1 {
			t.Error("two builds at once")
		}
		defer r.active.Add(-1)
		v := r.stored.Load()
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if e := r.fail.Load(); e != nil {
			if *e == nil {
				panic("merge")
			}
			return nil, *e
		}
		return map[int]*library.Meta{1: {PosterURL: strconv.FormatInt(v, 10)}}, nil
	}
	return r
}

type indexAnswer struct {
	version int64
	took    time.Duration
	err     error
}

func (r *indexRig) ask(ctx context.Context) (a indexAnswer) {
	start := time.Now()
	idx, err := r.imageIndex(ctx)
	a.err, a.took = err, time.Since(start)
	if err == nil {
		a.version, _ = strconv.ParseInt(idx.posters[1][0], 10, 64)
	}
	return a
}

// page asks n times at once; the answers are ready after wait.
func (r *indexRig) page(ctx context.Context, n int) (wait func() []indexAnswer) {
	out := make([]indexAnswer, n)
	var wg sync.WaitGroup
	for i := range out {
		wg.Go(func() { out[i] = r.ask(ctx) })
	}
	return func() []indexAnswer { wg.Wait(); return out }
}

func wantAll(t *testing.T, what string, got []indexAnswer, version int64, took time.Duration, err error) {
	t.Helper()
	for _, a := range got {
		if a.version != version || a.took != took || !errors.Is(a.err, err) {
			t.Fatalf("%s: version %d after %v, error %v; want version %d after %v, error %v", what, a.version, a.took, a.err, version, took, err)
		}
	}
}

func (r *indexRig) wantBuilds(t *testing.T, what string, n int64) {
	t.Helper()
	if got := r.builds.Load(); got != n {
		t.Fatalf("%s: %d builds, want %d", what, got, n)
	}
}

func TestImageIndexBuildsOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, ctx := newIndexRig(t), t.Context()
		wantAll(t, "the first page", r.page(ctx, 200)(), 0, time.Second, nil)
		r.wantBuilds(t, "the first page", 1)
		wantAll(t, "a fresh index", r.page(ctx, 200)(), 0, 0, nil)
		r.wantBuilds(t, "a fresh index", 1)

		// Too old: the page is answered at once from what is there, and one
		// build renews it. The unannounced change shows after that.
		r.stored.Store(1)
		time.Sleep(imageIndexTTL)
		wantAll(t, "an expired index", r.page(ctx, 200)(), 0, 0, nil)
		time.Sleep(time.Second)
		synctest.Wait()
		wantAll(t, "the renewed index", r.page(ctx, 200)(), 1, 0, nil)
		r.wantBuilds(t, "an expired index", 2)
		r.closeImageBuilds()
	})
}

func TestImageIndexAnnouncedChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, ctx := newIndexRig(t), t.Context()
		announce := func(v int64) { r.stored.Store(v); r.imgIdx.Store(nil) }
		// While the first index is built: who came before the change may get
		// what was read before it, who comes after it may not.
		before := r.page(ctx, 50)
		time.Sleep(time.Second / 2)
		announce(1)
		after := r.page(ctx, 50)
		wantAll(t, "before the change", before(), 0, time.Second, nil)
		wantAll(t, "after the change", after(), 1, 3*time.Second/2, nil)
		r.wantBuilds(t, "a change during the first build", 2)
		if a := r.ask(ctx); a.version != 1 || a.took != 0 {
			t.Fatalf("the index kept: %+v", a)
		}

		// While an expired index is renewed: the renewal must not bring the
		// old state back.
		time.Sleep(imageIndexTTL)
		wantAll(t, "expired", r.page(ctx, 50)(), 1, 0, nil)
		time.Sleep(time.Second / 2)
		announce(2)
		wantAll(t, "after a change during the renewal", r.page(ctx, 50)(), 2, 3*time.Second/2, nil)
		r.wantBuilds(t, "a change during the renewal", 4)

		// Nobody asks between the change and the end of the build.
		time.Sleep(imageIndexTTL)
		r.ask(ctx)
		time.Sleep(time.Second / 2)
		announce(3)
		time.Sleep(time.Second)
		synctest.Wait()
		wantAll(t, "after a build a change overtook", r.page(ctx, 50)(), 3, time.Second, nil)
		r.closeImageBuilds()
	})
}

func TestImageIndexFailedBuild(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, ctx := newIndexRig(t), t.Context()
		boom := errors.New("boom")
		r.fail.Store(&boom)
		wantAll(t, "a failed build", r.page(ctx, 50)(), 0, time.Second, boom)
		r.wantBuilds(t, "a failed build", 1)
		r.fail.Store(new(error)) // a panic must not end the process
		if a := r.ask(ctx); a.err == nil {
			t.Fatal("a build that panicked gave an index")
		}
		r.fail.Store(nil)
		wantAll(t, "the next page", r.page(ctx, 50)(), 0, time.Second, nil)

		// A renewal that fails leaves the old index, and is tried again.
		r.stored.Store(1)
		time.Sleep(imageIndexTTL)
		r.fail.Store(&boom)
		for range 2 {
			wantAll(t, "a failed renewal", r.page(ctx, 50)(), 0, 0, nil)
			time.Sleep(2 * time.Second)
		}
		r.wantBuilds(t, "failed renewals", 5)
		r.fail.Store(nil)
		r.ask(ctx)
		time.Sleep(2 * time.Second)
		wantAll(t, "a renewal after failures", r.page(ctx, 50)(), 1, 0, nil)
		r.closeImageBuilds()
	})
}

func TestImageIndexCancelledRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newIndexRig(t)
		first, cancel := context.WithCancel(t.Context())
		gone := r.page(first, 1) // this one starts the build
		synctest.Wait()
		others := r.page(t.Context(), 50)
		time.Sleep(time.Second / 4)
		cancel()
		wantAll(t, "the request that went away", gone(), 0, time.Second/4, context.Canceled)
		wantAll(t, "the others", others(), 0, time.Second, nil)

		// The same for the request that finds an expired index.
		r.stored.Store(1)
		time.Sleep(imageIndexTTL)
		second, cancel := context.WithCancel(t.Context())
		r.ask(second)
		cancel()
		time.Sleep(2 * time.Second)
		wantAll(t, "after the renewal", r.page(t.Context(), 50)(), 1, 0, nil)
		r.wantBuilds(t, "cancelled requests", 2)
		r.closeImageBuilds()
	})
}

// TestImageIndexClose: closing ends the build that runs, releases who waits
// for it and for the one after it, and starts nothing more. The bubble
// fails the test if a goroutine is left.
func TestImageIndexClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, ctx := newIndexRig(t), t.Context()
		running := r.page(ctx, 20)
		synctest.Wait()
		r.imgIdx.Store(nil)
		queued := r.page(ctx, 20)
		synctest.Wait()
		start := time.Now()
		r.closeImageBuilds()
		if d := time.Since(start); d != 0 {
			t.Errorf("closing took %v", d)
		}
		wantAll(t, "waiting at the close", running(), 0, 0, context.Canceled)
		wantAll(t, "queued at the close", queued(), 0, 0, errImageBuildsClosed)
		wantAll(t, "after the close", r.page(ctx, 20)(), 0, 0, errImageBuildsClosed)
		r.closeImageBuilds()
		r.wantBuilds(t, "closing", 1)
	})
}

// TestImageIndexRandomised checks the rule against random requests, changes,
// failures and cancellations: a request never gets a state older than the
// last change announced before it started.
func TestImageIndexRandomised(t *testing.T) {
	for seed := range uint64(20) {
		synctest.Test(t, func(t *testing.T) {
			r := newIndexRig(t)
			var announced atomic.Int64
			var wg sync.WaitGroup
			boom := errors.New("boom")
			for n := range uint64(12) {
				rnd := rand.New(rand.NewPCG(seed, n))
				wg.Go(func() {
					for range 60 {
						time.Sleep(time.Duration(rnd.IntN(4000)) * time.Millisecond)
						ctx, cancel := t.Context(), context.CancelFunc(func() {})
						if rnd.IntN(5) == 0 {
							ctx, cancel = context.WithTimeout(ctx, time.Duration(rnd.IntN(1500))*time.Millisecond)
						}
						floor := announced.Load()
						a := r.ask(ctx)
						cancel()
						switch {
						case a.err == nil && a.version < floor:
							t.Errorf("seed %d: version %d after version %d was announced", seed, a.version, floor)
						case a.err != nil && !errors.Is(a.err, boom) && ctx.Err() == nil:
							t.Errorf("seed %d: %v", seed, a.err)
						case a.took > 2*time.Second:
							t.Errorf("seed %d: waited %v, more than the rest of one build and another", seed, a.took)
						}
					}
				})
			}
			wg.Go(func() {
				rnd := rand.New(rand.NewPCG(seed, 99))
				for range 40 {
					time.Sleep(time.Duration(rnd.IntN(6000)) * time.Millisecond)
					switch rnd.IntN(4) {
					case 0:
						r.fail.Store(&boom)
					case 1:
						r.fail.Store(nil)
					default:
						v := r.stored.Add(1)
						r.imgIdx.Store(nil)
						announced.Store(v)
					}
				}
			})
			wg.Wait()
			r.closeImageBuilds()
		})
	}
}

// TestImageIndexAnnouncements: each announced change drops the index, and
// a setting that says nothing about images does not.
func TestImageIndexAnnouncements(t *testing.T) {
	m := newMetaRig(t, library.ModeAniDB)
	m.configure(nil)
	m.acquire(shiro1, shiroSize, "")
	for _, c := range []struct {
		name string
		do   func() error
		keep bool
	}{
		{"a metadata refresh", func() error { _, err := m.a.RefreshMetadata(m.ctx, testfakes.AIDShiro, false); return err }, false},
		{"an image download", func() error { _, err := m.a.DownloadImages(m.ctx, 0, -1, nil); return err }, false},
		{"the source order", func() error { return m.a.SetSettingText(m.ctx, SettingSourceOrder, "anizip,anilist,anidb") }, false},
		{"a reload of the mapping", func() error { return m.a.Reload(m.ctx) }, false},
		{"another setting", func() error { return m.a.SetSettingText(m.ctx, library.SettingTitleOrder, "en") }, true},
	} {
		if _, err := m.a.imageIndex(m.ctx); err != nil {
			t.Fatal(err)
		}
		m.must(c.do())
		if kept := m.a.imgIdx.Load() != nil; kept != c.keep {
			t.Errorf("%s: index kept: %v, want %v", c.name, kept, c.keep)
		}
	}
	// The two orders prefer different posters, and a change of the order
	// shows in the very next answer.
	for order, want := range map[string]string{"anizip,anilist,anidb": "/poster/zip.jpg", "anilist,anizip,anidb": "/cover/shiro.jpg"} {
		m.must(m.a.SetSettingText(m.ctx, SettingSourceOrder, order))
		idx, err := m.a.imageIndex(m.ctx)
		m.must(err)
		if got := idx.posters[testfakes.AIDShiro]; len(got) != 2 || !strings.HasSuffix(got[0], want) {
			t.Errorf("order %s: posters %v, want %s first", order, got, want)
		}
	}
}
