// Package worker runs rows of the jobs table. The database is the queue:
// a job is claimed with a fenced lease, kept alive by heartbeats, and its
// outcome is written with the lease epoch, so a worker that lost its lease
// cannot record a result.
package worker

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/crowquillx/kura/internal/store"
)

// Job is what a handler receives.
type Job struct {
	ID      int64
	Kind    string
	Payload []byte
	Attempt int64
	// Beat extends the lease. A long handler may call it between steps; an
	// error means the lease is lost and the handler must stop. The worker
	// also heartbeats on its own, so calling Beat is optional.
	Beat func(ctx context.Context) error
	// Save replaces the job's stored payload, for a handler that records
	// its progress there so that a retry, in this process or after a
	// restart, does not repeat what is done. An error that is
	// store.ErrStaleLease means the lease is lost and the handler must
	// stop. Nil when the job is run outside a worker.
	Save func(ctx context.Context, payload any) error
}

// Handler runs one job. The returned value is stored as the job's result.
// The context is cancelled when the lease is lost, the job is cancelled, or
// the shutdown deadline passes.
type Handler func(ctx context.Context, j Job) (result any, err error)

// permanentError marks a failure that must not be retried.
type permanentError struct{ err error }

func (e *permanentError) Error() string { return e.err.Error() }
func (e *permanentError) Unwrap() error { return e.err }

// Permanent wraps an error so the job fails at once instead of being
// retried.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &permanentError{err}
}

// Config configures a Worker.
type Config struct {
	Store    *store.Store
	Owner    string // lease owner, unique per process
	Handlers map[string]Handler
	// LeaseTTL is the lease length (default 2 min); a heartbeat extends it
	// every LeaseTTL/3.
	LeaseTTL time.Duration
	// Poll is how often the queue is checked when nothing wakes the worker
	// (default 1 s).
	Poll time.Duration
	// Concurrency is the number of jobs run at once (default 2).
	Concurrency int
	// BackoffBase and BackoffCap bound the wait before a retry: base, 2x
	// base, 4x base, ... up to the cap (defaults 5 s and 5 min).
	BackoffBase time.Duration
	BackoffCap  time.Duration
	// Before runs once in Start, before any job is leased.
	Before func(ctx context.Context) error
	// OnFinish, when set, is called after a job's outcome was written (or
	// rejected as stale).
	OnFinish func(kind, outcome string)
	Log      *slog.Logger
}

// Outcomes reported to Config.OnFinish.
const (
	OutcomeSucceeded = "succeeded"
	OutcomeRetry     = "retry"
	OutcomeFailed    = "failed"
	OutcomeStale     = "stale"
	OutcomeAbandoned = "abandoned" // shutdown deadline passed; the lease will expire
)

// Worker leases and runs jobs.
type Worker struct {
	cfg     Config
	wake    chan struct{}
	stop    chan struct{}
	done    chan struct{}
	running sync.WaitGroup
	slots   chan struct{}
	// jobCtx is the parent of every handler context; Shutdown cancels it
	// when its deadline passes.
	jobCtx    context.Context
	cancelAll context.CancelFunc
	stopOnce  sync.Once
	abandoned atomic.Bool
	started   atomic.Bool
}

// New builds a Worker.
func New(cfg Config) *Worker {
	if cfg.LeaseTTL <= 0 {
		cfg.LeaseTTL = 2 * time.Minute
	}
	if cfg.Poll <= 0 {
		cfg.Poll = time.Second
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 2
	}
	if cfg.BackoffBase <= 0 {
		cfg.BackoffBase = 5 * time.Second
	}
	if cfg.BackoffCap <= 0 {
		cfg.BackoffCap = 5 * time.Minute
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Worker{cfg: cfg, wake: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{}),
		slots: make(chan struct{}, cfg.Concurrency), jobCtx: ctx, cancelAll: cancel}
}

// Backoff is the wait before attempt+1: base * 2^(attempt-1), capped.
func Backoff(base, limit time.Duration, attempt int64) time.Duration {
	d := base
	for i := int64(1); i < attempt && d < limit; i++ {
		d *= 2
	}
	return min(d, limit)
}

// Start runs Config.Before, queues jobs whose leases expired while no worker
// was running, and starts leasing in the background.
func (w *Worker) Start(ctx context.Context) error {
	if w.cfg.Before != nil {
		if err := w.cfg.Before(ctx); err != nil {
			return fmt.Errorf("worker: start-up step: %w", err)
		}
	}
	requeued, failed, err := w.cfg.Store.RequeueExpired(ctx)
	if err != nil {
		return fmt.Errorf("worker: requeue expired jobs: %w", err)
	}
	if requeued+failed > 0 {
		w.cfg.Log.Info("jobs with expired leases", "requeued", requeued, "failed", failed)
	}
	w.started.Store(true)
	go w.loop()
	return nil
}

// Wake makes the worker look at the queue now.
func (w *Worker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *Worker) loop() {
	defer close(w.done)
	t := time.NewTicker(w.cfg.Poll)
	defer t.Stop()
	for {
		w.leaseAll()
		select {
		case <-w.stop:
			return
		case <-t.C:
		case <-w.wake:
		}
	}
}

// leaseAll claims runnable jobs while slots are free.
func (w *Worker) leaseAll() {
	ctx := context.Background()
	for {
		kinds, err := w.cfg.Store.R().ListQueuedKinds(ctx)
		if err != nil {
			w.cfg.Log.Error("list queued job kinds", "error", err)
			return
		}
		sort.Strings(kinds)
		leased := false
		for _, kind := range kinds {
			h, ok := w.cfg.Handlers[kind]
			if !ok {
				continue
			}
			select {
			case <-w.stop:
				return // checked on its own first: a select would pick at random
			default:
			}
			select {
			case w.slots <- struct{}{}:
			default:
				return // every slot is busy
			}
			lease, err := w.cfg.Store.LeaseJob(ctx, kind, w.cfg.Owner, w.cfg.LeaseTTL)
			if err != nil || lease == nil {
				<-w.slots
				if err != nil {
					w.cfg.Log.Error("lease job", "kind", kind, "error", err)
				}
				continue
			}
			leased = true
			w.running.Add(1)
			go func() {
				defer w.running.Done()
				defer func() { <-w.slots; w.Wake() }()
				w.run(h, lease)
			}()
		}
		if !leased {
			return
		}
	}
}

func (w *Worker) run(h Handler, lease *store.Lease) {
	log := w.cfg.Log.With("job_id", lease.JobID, "kind", lease.Kind, "attempt", lease.Attempt)
	ctx, cancel := context.WithCancel(w.jobCtx)
	defer cancel()
	var mu sync.Mutex // serialises lease writes; Heartbeat mutates the lease
	beat := func(c context.Context) error {
		mu.Lock()
		defer mu.Unlock()
		err := w.cfg.Store.Heartbeat(c, lease, w.cfg.LeaseTTL)
		if errors.Is(err, store.ErrStaleLease) {
			cancel()
		}
		return err
	}
	save := func(c context.Context, payload any) error {
		mu.Lock()
		defer mu.Unlock()
		err := w.cfg.Store.SaveJobPayload(c, lease, payload)
		if errors.Is(err, store.ErrStaleLease) {
			cancel()
		}
		return err
	}
	// The watcher extends the lease every LeaseTTL/3 and, more often, looks
	// at the row: a job that was cancelled or taken over stops promptly.
	hbDone := make(chan struct{})
	go func() {
		defer close(hbDone)
		every := w.cfg.LeaseTTL / 3
		check := min(every, 2*time.Second)
		t := time.NewTicker(check)
		defer t.Stop()
		lastBeat := time.Now()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if row, err := w.cfg.Store.R().GetJob(ctx, lease.JobID); err == nil && (row.State != "running" || row.LeaseEpoch != lease.Epoch) {
					log.Warn("the job was cancelled or its lease was taken over; stopping")
					cancel()
					return
				}
				if time.Since(lastBeat) >= every {
					lastBeat = time.Now()
					if err := beat(ctx); err != nil && !errors.Is(err, context.Canceled) {
						log.Warn("heartbeat", "error", err)
					}
				}
			}
		}
	}()

	started := time.Now()
	result, err := safely(func() (any, error) {
		return h(ctx, Job{ID: lease.JobID, Kind: lease.Kind, Payload: []byte(lease.Payload), Attempt: lease.Attempt, Beat: beat, Save: save})
	})
	cancel()
	<-hbDone
	mu.Lock()
	defer mu.Unlock()

	outcome := OutcomeSucceeded
	wctx, wcancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer wcancel()
	switch {
	case w.abandoned.Load() && err != nil:
		// The shutdown deadline cancelled the handler. Nothing is written:
		// the lease expires and the job runs again after the next start.
		outcome = OutcomeAbandoned
	case err == nil:
		if result == nil {
			result = struct{}{}
		}
		if werr := w.cfg.Store.CompleteJob(wctx, lease, result); werr != nil {
			outcome = w.writeFailed(log, werr)
		}
	default:
		var perm *permanentError
		var werr error
		if errors.As(err, &perm) {
			outcome = OutcomeFailed
			werr = w.cfg.Store.FailJobPermanent(wctx, lease, err)
		} else {
			outcome = OutcomeRetry
			werr = w.cfg.Store.FailJob(wctx, lease, err, Backoff(w.cfg.BackoffBase, w.cfg.BackoffCap, lease.Attempt))
		}
		if werr != nil {
			outcome = w.writeFailed(log, werr)
		} else if row, rerr := w.cfg.Store.Q().GetJob(wctx, lease.JobID); rerr == nil && row.State == "failed" {
			outcome = OutcomeFailed // the last attempt
		}
	}
	level := slog.LevelInfo
	if err != nil {
		level = slog.LevelWarn
	}
	log.Log(context.Background(), level, "job finished", "outcome", outcome, "duration", time.Since(started).Round(time.Millisecond), "error", errText(err))
	if w.cfg.OnFinish != nil {
		w.cfg.OnFinish(lease.Kind, outcome)
	}
}

func (w *Worker) writeFailed(log *slog.Logger, err error) string {
	if errors.Is(err, store.ErrStaleLease) {
		log.Warn("the lease was lost; this run's outcome was not recorded")
		return OutcomeStale
	}
	log.Error("record job outcome", "error", err)
	return OutcomeAbandoned
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func safely(fn func() (any, error)) (result any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = Permanent(fmt.Errorf("handler panicked: %v", r))
		}
	}()
	return fn()
}

// Shutdown stops leasing and waits for running jobs until ctx is done. Jobs
// still running then are cancelled and left as they are: their leases expire
// and they run again after the next start.
func (w *Worker) Shutdown(ctx context.Context) error {
	w.stopOnce.Do(func() { close(w.stop) })
	if w.started.Load() {
		<-w.done
	}
	finished := make(chan struct{})
	go func() { w.running.Wait(); close(finished) }()
	select {
	case <-finished:
		w.cancelAll()
		return nil
	case <-ctx.Done():
		w.abandoned.Store(true)
		w.cancelAll()
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
		}
		return fmt.Errorf("worker: shutdown deadline passed with jobs still running: %w", ctx.Err())
	}
}

// Schedule is recurring work: a job that should exist at least once per
// interval.
type Schedule struct {
	Kind        string
	DedupeKey   string
	Payload     any
	Every       time.Duration // 0 disables
	MaxAttempts int64
}

// Scheduler enqueues recurring jobs. It keeps no state of its own: a job is
// due when the newest job with its dedupe key was created at least Every
// ago, or when there is none. The dedupe key keeps a due job from being
// queued twice.
type Scheduler struct {
	Store *store.Store
	// Plan returns the schedules that apply now. It is called on every tick
	// so that a changed setting takes effect without a restart.
	Plan func(ctx context.Context) ([]Schedule, error)
	Tick time.Duration // default 30 s
	Wake func()
	Log  *slog.Logger
}

// RunOnce evaluates every schedule and returns how many jobs it enqueued.
func (s *Scheduler) RunOnce(ctx context.Context) (int, error) {
	plan, err := s.Plan(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, sc := range plan {
		if sc.Every <= 0 {
			continue
		}
		last, err := s.Store.R().LatestJobByDedupeKey(ctx, sc.DedupeKey)
		if err == nil {
			created, perr := store.ParseTime(last.CreatedAt)
			if last.State == "queued" || last.State == "running" || (perr == nil && s.Store.Clock().Sub(created) < sc.Every) {
				continue
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return n, err
		}
		_, created, err := s.Store.EnqueueWith(ctx, sc.Kind, sc.DedupeKey, sc.Payload, store.EnqueueOptions{MaxAttempts: sc.MaxAttempts})
		if err != nil {
			return n, err
		}
		if created {
			n++
		}
	}
	if n > 0 && s.Wake != nil {
		s.Wake()
	}
	return n, nil
}

// Run evaluates the schedules now and on every tick until ctx is done.
func (s *Scheduler) Run(ctx context.Context) {
	tick := s.Tick
	if tick <= 0 {
		tick = 30 * time.Second
	}
	log := s.Log
	if log == nil {
		log = slog.Default()
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		if _, err := s.RunOnce(ctx); err != nil && ctx.Err() == nil {
			log.Error("scheduler", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
