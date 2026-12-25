package anidb

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sync"
	"time"
)

// Limiter is the one queue of a channel. Every request of the channel calls
// Acquire first; nothing else may send.
//
// It enforces, in this order: the back-off in force (a ban, a server
// error, silence), the daily budget, and the spacing between two requests.
// Its state is persisted after every change, and a state that cannot be
// persisted refuses the request: a limiter that forgets is not a limiter.
type Limiter struct {
	// Channel names the state row: "http", "udp" or "images".
	Channel string
	// MinInterval is the least time between the starts of two requests.
	MinInterval time.Duration
	// DailyBudget is the most requests per UTC day; 0 means no budget.
	DailyBudget int
	Clock       Clock
	Store       StateStore
	Metrics     *Metrics

	once sync.Once
	// locks is shared by every Limiter of the same channel over the same
	// store, so two clients built one after the other (a configuration
	// change) still form one queue.
	locks *channelLocks
	st    limiterState
}

type channelLocks struct {
	queue sync.Mutex // held while waiting: one request at a time
	mu    sync.Mutex // guards the stored state
}

type channelKey struct {
	store   StateStore
	channel string
}

var channels sync.Map // channelKey -> *channelLocks

func (l *Limiter) init() {
	l.once.Do(func() {
		if l.Store != nil && reflect.TypeOf(l.Store).Comparable() {
			v, _ := channels.LoadOrStore(channelKey{l.Store, l.Channel}, &channelLocks{})
			l.locks = v.(*channelLocks)
			return
		}
		l.locks = &channelLocks{}
	})
}

type limiterState struct {
	Day           string    `json:"day"`
	Used          int       `json:"used"`
	LastAt        time.Time `json:"last_at"`
	BackoffUntil  time.Time `json:"backoff_until"`
	BackoffKind   string    `json:"backoff_kind,omitempty"`
	BackoffReason string    `json:"backoff_reason,omitempty"`
	// Failures counts consecutive server errors and timeouts; it is the
	// exponent of the next back-off.
	Failures int `json:"failures,omitempty"`
}

// LimiterStatus is the state of a channel for the status endpoint.
type LimiterStatus struct {
	Channel         string     `json:"channel"`
	MinIntervalSecs float64    `json:"min_interval_seconds"`
	DailyBudget     int        `json:"daily_budget"`
	UsedToday       int        `json:"used_today"`
	Day             string     `json:"day"`
	LastRequestAt   *time.Time `json:"last_request_at"`
	NextAllowedAt   *time.Time `json:"next_allowed_at"`
	BackoffUntil    *time.Time `json:"backoff_until"`
	BackoffKind     string     `json:"backoff_kind,omitempty"`
	BackoffReason   string     `json:"backoff_reason,omitempty"`
	Banned          bool       `json:"banned"`
}

func (l *Limiter) clock() Clock {
	if l.Clock == nil {
		return realClock{}
	}
	return l.Clock
}

// load reads the stored state. It is read again before every decision:
// another Limiter of the channel, in this process or in another one (the
// command line beside the server), may have written it. Caller holds mu.
func (l *Limiter) load(ctx context.Context) error {
	if l.Store != nil {
		b, err := l.Store.LoadState(ctx, l.Channel)
		if err != nil {
			return fmt.Errorf("anidb: read %s limiter state: %w", l.Channel, err)
		}
		if len(b) > 0 {
			st, err := parseState(l.Channel, b)
			if err != nil {
				return err
			}
			l.st = st
		}
	}
	return nil
}

// save persists the state. Caller holds mu.
func (l *Limiter) save(ctx context.Context) error {
	if l.Store == nil {
		return nil
	}
	b, err := json.Marshal(l.st)
	if err != nil {
		return err
	}
	// A cancelled request must still record what it did.
	if err := l.Store.SaveState(context.WithoutCancel(ctx), l.Channel, b); err != nil {
		return fmt.Errorf("anidb: store %s limiter state: %w", l.Channel, err)
	}
	return nil
}

func day(t time.Time) string { return t.UTC().Format("2006-01-02") }

// check reports why no request may start now. Caller holds mu.
func (l *Limiter) check(now time.Time) error {
	if now.Before(l.st.BackoffUntil) {
		return &BackoffError{Channel: l.Channel, Kind: l.st.BackoffKind, Reason: l.st.BackoffReason, Until: l.st.BackoffUntil}
	}
	if d := day(now); d != l.st.Day {
		l.st.Day, l.st.Used = d, 0
	}
	if l.DailyBudget > 0 && l.st.Used >= l.DailyBudget {
		return ErrBudget
	}
	return nil
}

// Acquire waits for the channel's turn and records one request. It returns
// a *BackoffError or ErrBudget without waiting when nothing may be sent.
func (l *Limiter) Acquire(ctx context.Context) error {
	l.init()
	l.locks.queue.Lock()
	defer l.locks.queue.Unlock()
	c := l.clock()

	l.locks.mu.Lock()
	if err := l.load(ctx); err != nil {
		l.locks.mu.Unlock()
		return err
	}
	now := c.Now()
	if err := l.check(now); err != nil {
		l.locks.mu.Unlock()
		return err
	}
	wait := l.st.LastAt.Add(l.MinInterval).Sub(now)
	// A clock that went backwards must not produce an endless wait.
	if wait > l.MinInterval {
		wait = l.MinInterval
	}
	l.locks.mu.Unlock()

	if wait > 0 {
		if err := c.Sleep(ctx, wait); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	l.locks.mu.Lock()
	defer l.locks.mu.Unlock()
	if err := l.load(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	now = c.Now()
	// A ban may have arrived while this request waited.
	if err := l.check(now); err != nil {
		return err
	}
	l.st.LastAt = now
	l.st.Used++
	return l.save(ctx)
}

// Backoff stops the channel for d. A back-off never shortens one already in
// force, and nothing but time lifts a ban.
func (l *Limiter) Backoff(ctx context.Context, kind, reason string, d time.Duration) *BackoffError {
	l.init()
	l.locks.mu.Lock()
	defer l.locks.mu.Unlock()
	_ = l.load(context.WithoutCancel(ctx))
	now := l.clock().Now()
	until := now.Add(d)
	active := now.Before(l.st.BackoffUntil)
	switch {
	case active && l.st.BackoffKind == BackoffBanned && kind != BackoffBanned:
		// A ban in force is not replaced by anything weaker.
	case active && until.Before(l.st.BackoffUntil):
		// Never shortened; the newer reason is the more useful one.
		if kind == BackoffBanned {
			l.st.BackoffKind, l.st.BackoffReason = kind, clip(reason, 200)
		}
	default:
		l.st.BackoffUntil, l.st.BackoffKind, l.st.BackoffReason = until, kind, clip(reason, 200)
	}
	_ = l.save(ctx)
	l.Metrics.backoff(l.Channel, kind)
	return &BackoffError{Channel: l.Channel, Kind: l.st.BackoffKind, Reason: l.st.BackoffReason, Until: l.st.BackoffUntil}
}

// Fail records a server error or a timeout and backs off exponentially:
// base, 2x base, 4x base, ... up to limit.
func (l *Limiter) Fail(ctx context.Context, kind, reason string, base, limit time.Duration) *BackoffError {
	l.init()
	l.locks.mu.Lock()
	_ = l.load(context.WithoutCancel(ctx))
	d := base
	for i := 0; i < l.st.Failures && d < limit; i++ {
		d *= 2
	}
	if d > limit {
		d = limit
	}
	l.st.Failures++
	_ = l.save(ctx)
	l.locks.mu.Unlock()
	return l.Backoff(ctx, kind, reason, d)
}

// Success resets the failure count.
func (l *Limiter) Success(ctx context.Context) {
	l.init()
	l.locks.mu.Lock()
	defer l.locks.mu.Unlock()
	if l.load(context.WithoutCancel(ctx)) != nil {
		return
	}
	if l.st.Failures != 0 {
		l.st.Failures = 0
		_ = l.save(ctx)
	}
}

// ClearSoft lifts a back-off that was caused by the configuration (a wrong
// password, a wrong client name) or by a server error. It is called when
// the operator changes the configuration. It never lifts a ban.
func (l *Limiter) ClearSoft(ctx context.Context) error {
	l.init()
	l.locks.mu.Lock()
	defer l.locks.mu.Unlock()
	if err := l.load(ctx); err != nil {
		return err
	}
	if l.st.BackoffKind == BackoffBanned || l.st.BackoffUntil.IsZero() {
		return nil
	}
	l.st.BackoffUntil, l.st.BackoffKind, l.st.BackoffReason, l.st.Failures = time.Time{}, "", "", 0
	return l.save(ctx)
}

// Status reports the channel's state without changing it.
func (l *Limiter) Status(ctx context.Context) (LimiterStatus, error) {
	st, err := l.stateForStatus(ctx)
	if err != nil {
		return LimiterStatus{Channel: l.Channel}, err
	}
	now := l.clock().Now()
	out := LimiterStatus{Channel: l.Channel, MinIntervalSecs: l.MinInterval.Seconds(), DailyBudget: l.DailyBudget, Day: day(now)}
	if st.Day == out.Day {
		out.UsedToday = st.Used
	}
	if !st.LastAt.IsZero() {
		last, next := st.LastAt, st.LastAt.Add(l.MinInterval)
		out.LastRequestAt = &last
		if next.After(now) {
			out.NextAllowedAt = &next
		}
	}
	if now.Before(st.BackoffUntil) {
		until := st.BackoffUntil
		out.BackoffUntil, out.BackoffKind, out.BackoffReason = &until, st.BackoffKind, st.BackoffReason
		out.Banned = st.BackoffKind == BackoffBanned
		out.NextAllowedAt = &until
	}
	return out, nil
}

// stateForStatus reads the state to report. A StatePeeker is read without
// the channel's lock: every change of the state is stored before the lock is
// released, so the stored value is a complete one.
func (l *Limiter) stateForStatus(ctx context.Context) (limiterState, error) {
	if p, ok := l.Store.(StatePeeker); ok {
		b, err := p.PeekState(ctx, l.Channel)
		if err != nil {
			return limiterState{}, fmt.Errorf("anidb: read %s limiter state: %w", l.Channel, err)
		}
		return parseState(l.Channel, b)
	}
	l.init()
	l.locks.mu.Lock()
	defer l.locks.mu.Unlock()
	if err := l.load(ctx); err != nil {
		return limiterState{}, err
	}
	return l.st, nil
}

func parseState(channel string, b []byte) (limiterState, error) {
	var st limiterState
	if len(b) > 0 {
		if err := json.Unmarshal(b, &st); err != nil {
			return st, fmt.Errorf("anidb: stored %s limiter state is not readable: %w", channel, err)
		}
	}
	return st, nil
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
