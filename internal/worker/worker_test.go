package worker

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/store/storetest"
)

func TestNoContentReads(t *testing.T) { fsmeta.AssertNoContentReads(t, ".") }

// clock is the real time plus an offset tests can move.
type clock struct{ offset atomic.Int64 }

func (c *clock) Now() time.Time          { return time.Now().Add(time.Duration(c.offset.Load())) }
func (c *clock) Advance(d time.Duration) { c.offset.Add(int64(d)) }

func open(t *testing.T) (*store.Store, *clock) {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	c := &clock{}
	st.Clock = c.Now
	return st, c
}

func job(t *testing.T, st *store.Store, id int64) db.Job {
	t.Helper()
	j, err := st.Q().GetJob(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func fast(st *store.Store, owner string, handlers map[string]Handler) Config {
	return Config{Store: st, Owner: owner, Handlers: handlers, Poll: 10 * time.Millisecond, BackoffBase: 10 * time.Millisecond, BackoffCap: 40 * time.Millisecond}
}

func TestBackoff(t *testing.T) {
	for _, c := range []struct {
		attempt int64
		want    time.Duration
	}{{1, 5 * time.Second}, {2, 10 * time.Second}, {3, 20 * time.Second}, {6, 160 * time.Second}, {7, 5 * time.Minute}, {60, 5 * time.Minute}, {0, 5 * time.Second}} {
		if got := Backoff(5*time.Second, 5*time.Minute, c.attempt); got != c.want {
			t.Errorf("Backoff(attempt %d) = %s, want %s", c.attempt, got, c.want)
		}
	}
}

// TestCrashLeaseExpiryAndFencing: a worker takes a job and stalls without
// heartbeating, as a crashed process would. Its lease expires, a second
// worker runs the job to completion, and the first worker's late completion
// is rejected. The job is recorded as done exactly once, by the second run.
func TestCrashLeaseExpiryAndFencing(t *testing.T) {
	st, clk := open(t)
	ctx := context.Background()
	id, _, err := st.Enqueue(ctx, "work", "work:1", map[string]int{"n": 1})
	if err != nil {
		t.Fatal(err)
	}

	stalled, release := make(chan struct{}), make(chan struct{})
	var staleOutcome atomic.Value
	cfgA := fast(st, "A", map[string]Handler{"work": func(ctx context.Context, j Job) (any, error) {
		close(stalled)
		<-release // ignores cancellation: the process is "gone"
		return map[string]string{"by": "A"}, nil
	}})
	cfgA.LeaseTTL = time.Hour // so no heartbeat happens during the test
	cfgA.Concurrency = 1      // its only slot stays taken: like a dead process, it leases nothing more
	cfgA.OnFinish = func(kind, outcome string) { staleOutcome.Store(outcome) }
	a := New(cfgA)
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	<-stalled
	if j := job(t, st, id); j.State != "running" || j.LeaseOwner != "A" || j.Attempts != 1 {
		t.Fatalf("after the first lease: %+v", j)
	}

	// The lease runs out. A second worker starts: start-up queues the
	// orphaned job again, and it runs.
	clk.Advance(2 * time.Hour)
	var runsB atomic.Int32
	b := New(fast(st, "B", map[string]Handler{"work": func(ctx context.Context, j Job) (any, error) {
		runsB.Add(1)
		return map[string]string{"by": "B"}, nil
	}}))
	if err := b.Start(ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the second run", func() bool { return job(t, st, id).State == "succeeded" })
	done := job(t, st, id)
	if done.Result != `{"by":"B"}` || done.Attempts != 2 || done.LeaseEpoch != 2 {
		t.Fatalf("after the second run: %+v", done)
	}

	// The first worker comes back and tries to record its result.
	close(release)
	eventually(t, "the stale completion to be rejected", func() bool { return staleOutcome.Load() != nil })
	if got := staleOutcome.Load(); got != OutcomeStale {
		t.Fatalf("the late completion was %v, want %s", got, OutcomeStale)
	}
	after := job(t, st, id)
	if after.Result != `{"by":"B"}` || after.State != "succeeded" || after.UpdatedAt != done.UpdatedAt {
		t.Fatalf("the stale worker changed the job: %+v", after)
	}
	if runsB.Load() != 1 {
		t.Fatalf("the job ran %d times on the second worker", runsB.Load())
	}
	for _, w := range []*Worker{a, b} {
		sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		if err := w.Shutdown(sctx); err != nil {
			t.Error(err)
		}
		cancel()
	}
}

// TestStaleLeaseWritesRejected checks the fencing at the store level for
// every write a worker makes.
func TestStaleLeaseWritesRejected(t *testing.T) {
	st, clk := open(t)
	ctx := context.Background()
	id, _, _ := st.Enqueue(ctx, "work", "k", struct{}{})
	old, err := st.LeaseJob(ctx, "work", "A", time.Minute)
	if err != nil || old == nil {
		t.Fatal(err)
	}
	clk.Advance(2 * time.Minute)
	fresh, err := st.LeaseJob(ctx, "work", "B", time.Minute)
	if err != nil || fresh == nil || fresh.Epoch != old.Epoch+1 {
		t.Fatalf("takeover: %+v %v", fresh, err)
	}
	for name, werr := range map[string]error{
		"heartbeat":      st.Heartbeat(ctx, old, time.Minute),
		"complete":       st.CompleteJob(ctx, old, "x"),
		"fail":           st.FailJob(ctx, old, errors.New("x"), 0),
		"fail permanent": st.FailJobPermanent(ctx, old, errors.New("x")),
	} {
		if !errors.Is(werr, store.ErrStaleLease) {
			t.Errorf("%s with a stale lease: %v", name, werr)
		}
	}
	if j := job(t, st, id); j.State != "running" || j.LeaseOwner != "B" {
		t.Fatalf("job after stale writes: %+v", j)
	}
	if err := st.CompleteJob(ctx, fresh, "ok"); err != nil {
		t.Fatal(err)
	}
}

func TestRetryBackoffAndMaxAttempts(t *testing.T) {
	st, _ := open(t)
	ctx := context.Background()
	var calls atomic.Int32
	var mu sync.Mutex
	var times []time.Time
	w := New(fast(st, "A", map[string]Handler{
		"flaky": func(ctx context.Context, j Job) (any, error) {
			mu.Lock()
			times = append(times, time.Now())
			mu.Unlock()
			if calls.Add(1) < 3 {
				return nil, errors.New("not yet")
			}
			return "done", nil
		},
		"broken": func(ctx context.Context, j Job) (any, error) { return nil, errors.New("always") },
		"fatal":  func(ctx context.Context, j Job) (any, error) { return nil, Permanent(errors.New("no point retrying")) },
		"panics": func(ctx context.Context, j Job) (any, error) { panic("boom") },
	}))
	flaky, _, _ := st.Enqueue(ctx, "flaky", "flaky", struct{}{})
	broken, _, _ := st.Enqueue(ctx, "broken", "broken", struct{}{})
	fatal, _, _ := st.EnqueueWith(ctx, "fatal", "fatal", struct{}{}, store.EnqueueOptions{MaxAttempts: 9})
	panics, _, _ := st.Enqueue(ctx, "panics", "panics", struct{}{})
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	terminal := func(id int64) bool { s := job(t, st, id).State; return s == "succeeded" || s == "failed" }
	eventually(t, "all jobs to end", func() bool { return terminal(flaky) && terminal(broken) && terminal(fatal) && terminal(panics) })

	if j := job(t, st, flaky); j.State != "succeeded" || j.Attempts != 3 || j.Result != `"done"` || j.LastError != "" {
		t.Errorf("flaky: %+v", j)
	}
	mu.Lock()
	// Waits of 10 ms then 20 ms. run_after is stored with millisecond
	// precision, so a gap may read up to 2 ms short of the nominal wait.
	const slack = 2 * time.Millisecond
	if len(times) != 3 || times[1].Sub(times[0]) < 10*time.Millisecond-slack || times[2].Sub(times[1]) < 20*time.Millisecond-slack {
		t.Errorf("backoff gaps: %v %v", times[1].Sub(times[0]), times[2].Sub(times[1]))
	}
	mu.Unlock()
	if j := job(t, st, broken); j.State != "failed" || j.Attempts != 3 || j.LastError != "always" || !j.FinishedAt.Valid {
		t.Errorf("broken: %+v", j)
	}
	if j := job(t, st, fatal); j.State != "failed" || j.Attempts != 1 {
		t.Errorf("a permanent failure was retried: %+v", j)
	}
	if j := job(t, st, panics); j.State != "failed" || j.Attempts != 1 {
		t.Errorf("a panic was not a permanent failure: %+v", j)
	}
	// Retry gives a failed job a fresh budget.
	if err := st.RetryJob(ctx, broken); err != nil {
		t.Fatal(err)
	}
	w.Wake()
	eventually(t, "the retried job to fail again", func() bool { j := job(t, st, broken); return j.State == "failed" && j.Attempts == 3 })
	if err := st.RetryJob(ctx, flaky); !errors.Is(err, store.ErrJobState) {
		t.Errorf("retry of a succeeded job: %v", err)
	}
	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := w.Shutdown(sctx); err != nil {
		t.Error(err)
	}
}

func TestGracefulShutdown(t *testing.T) {
	st, clk := open(t)
	ctx := context.Background()
	started := make(chan string, 4)
	finish := make(chan struct{})
	handlers := map[string]Handler{
		"slow": func(ctx context.Context, j Job) (any, error) {
			started <- "slow"
			<-finish
			return "finished", nil
		},
		"stuck": func(ctx context.Context, j Job) (any, error) {
			started <- "stuck"
			<-ctx.Done() // returns only when the worker gives up on it
			return nil, ctx.Err()
		},
	}
	w := New(fast(st, "A", handlers))
	slow, _, _ := st.Enqueue(ctx, "slow", "slow", struct{}{})
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	<-started

	// Shutdown stops leasing at once and waits for the running job.
	shut := make(chan error, 1)
	go func() {
		sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		shut <- w.Shutdown(sctx)
	}()
	time.Sleep(50 * time.Millisecond) // let Shutdown begin
	late, _, _ := st.Enqueue(ctx, "slow", "slow:late", struct{}{})
	w.Wake()
	time.Sleep(80 * time.Millisecond)
	select {
	case err := <-shut:
		t.Fatalf("Shutdown returned while a job was running: %v", err)
	default:
	}
	if j := job(t, st, late); j.State != "queued" {
		t.Fatalf("a job was leased during shutdown: %+v", j)
	}
	close(finish)
	if err := <-shut; err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if j := job(t, st, slow); j.State != "succeeded" || j.Result != `"finished"` {
		t.Fatalf("the job that was running at shutdown: %+v", j)
	}
	if j := job(t, st, late); j.State != "queued" {
		t.Fatalf("the late job: %+v", j)
	}
	if err := st.CancelJob(ctx, late); err != nil {
		t.Fatal(err)
	}

	// Past the deadline a job is abandoned, not failed: it keeps its lease
	// and runs again once the lease has expired.
	w2 := New(fast(st, "B", handlers))
	stuck, _, _ := st.Enqueue(ctx, "stuck", "stuck", struct{}{})
	if err := w2.Start(ctx); err != nil {
		t.Fatal(err)
	}
	<-started
	sctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	err := w2.Shutdown(sctx)
	cancel()
	if err == nil {
		t.Fatal("Shutdown past its deadline reported success")
	}
	if j := job(t, st, stuck); j.State != "running" || j.Attempts != 1 || j.LastError != "" {
		t.Fatalf("an abandoned job must keep its lease untouched: %+v", j)
	}
	clk.Advance(time.Hour)
	handlers["stuck"] = func(ctx context.Context, j Job) (any, error) { return "second run", nil }
	w3 := New(fast(st, "C", handlers))
	if err := w3.Start(ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the abandoned job to run again", func() bool { return job(t, st, stuck).State == "succeeded" })
	if j := job(t, st, stuck); j.Attempts != 2 || j.Result != `"second run"` {
		t.Fatalf("after the re-run: %+v", j)
	}
	sctx, cancel = context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := w3.Shutdown(sctx); err != nil {
		t.Error(err)
	}
}

func TestStartupOrderAndCancel(t *testing.T) {
	st, _ := open(t)
	ctx := context.Background()
	var order []string
	var mu sync.Mutex
	note := func(s string) { mu.Lock(); order = append(order, s); mu.Unlock() }
	running := make(chan struct{})
	cfg := fast(st, "A", map[string]Handler{
		"quick": func(ctx context.Context, j Job) (any, error) { note("job"); return nil, nil },
		"long": func(ctx context.Context, j Job) (any, error) {
			close(running)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	})
	cfg.Before = func(ctx context.Context) error { note("before"); return nil }
	quick, _, _ := st.Enqueue(ctx, "quick", "quick", struct{}{})
	w := New(cfg)
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the quick job", func() bool { return job(t, st, quick).State == "succeeded" })
	mu.Lock()
	if len(order) != 2 || order[0] != "before" {
		t.Errorf("order: %v", order)
	}
	mu.Unlock()

	// Cancelling a running job stops its handler and keeps the state.
	long, _, _ := st.Enqueue(ctx, "long", "long", struct{}{})
	w.Wake()
	<-running
	if err := st.CancelJob(ctx, long); err != nil {
		t.Fatal(err)
	}
	sctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if err := w.Shutdown(sctx); err != nil {
		t.Fatalf("the cancelled handler did not stop: %v", err)
	}
	if j := job(t, st, long); j.State != "cancelled" {
		t.Fatalf("cancelled job: %+v", j)
	}

	// A failing start-up step stops Start before any job runs.
	bad := fast(st, "B", cfg.Handlers)
	bad.Before = func(context.Context) error { return errors.New("recover failed") }
	if err := New(bad).Start(ctx); err == nil {
		t.Error("Start succeeded although the start-up step failed")
	}
}

func TestSchedulerDedupes(t *testing.T) {
	st, clk := open(t)
	ctx := context.Background()
	interval := 15 * time.Minute
	s := &Scheduler{Store: st, Plan: func(context.Context) ([]Schedule, error) {
		return []Schedule{
			{Kind: "scan_root", DedupeKey: "scan_root:1", Payload: struct{}{}, Every: interval},
			{Kind: "scan_root", DedupeKey: "scan_root:2", Payload: struct{}{}, Every: interval},
			{Kind: "datasets_update", DedupeKey: "datasets_update", Payload: struct{}{}, Every: 24 * time.Hour},
			{Kind: "off", DedupeKey: "off", Payload: struct{}{}, Every: 0},
		}, nil
	}}
	count := func() int64 {
		var n int64
		if err := st.ReadDB().QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n, err := s.RunOnce(ctx); err != nil || n != 3 {
		t.Fatalf("first tick enqueued %d: %v", n, err)
	}
	// Still queued: nothing is added, however much time passes.
	clk.Advance(time.Hour)
	if n, _ := s.RunOnce(ctx); n != 0 || count() != 3 {
		t.Fatalf("a queued job was duplicated: %d new, %d total", n, count())
	}
	// Finish them all.
	for {
		l, err := st.LeaseJob(ctx, "scan_root", "t", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if l == nil {
			break
		}
		if err := st.CompleteJob(ctx, l, "ok"); err != nil {
			t.Fatal(err)
		}
	}
	l, _ := st.LeaseJob(ctx, "datasets_update", "t", time.Minute)
	_ = st.CompleteJob(ctx, l, "ok")
	// The jobs were created more than an interval ago, so the scans are due;
	// the dataset update (daily) is not.
	if n, _ := s.RunOnce(ctx); n != 2 || count() != 5 {
		t.Fatalf("after an hour: %d new, %d total", n, count())
	}
	if n, _ := s.RunOnce(ctx); n != 0 {
		t.Fatalf("second tick in the same minute enqueued %d", n)
	}
	clk.Advance(24 * time.Hour)
	if n, _ := s.RunOnce(ctx); n != 1 {
		t.Fatalf("a day later: %d new (the two scans are still queued, the update is due)", n)
	}
}
