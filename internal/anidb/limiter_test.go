package anidb

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/testfakes"
)

var ctx = context.Background()

func TestLimiterSpacing(t *testing.T) {
	clock := testfakes.NewFakeClock()
	l := &Limiter{Channel: "udp", MinInterval: 4 * time.Second, Clock: clock, Store: &MemState{}}
	var at []time.Time
	for i := 0; i < 6; i++ {
		if err := l.Acquire(ctx); err != nil {
			t.Fatal(err)
		}
		at = append(at, clock.Now())
	}
	for i := 1; i < len(at); i++ {
		if d := at[i].Sub(at[i-1]); d < 4*time.Second {
			t.Errorf("request %d started %v after the one before it", i, d)
		}
	}
	// No burst allowance: five gaps of exactly four seconds.
	if got := clock.Slept(); got != 20*time.Second {
		t.Errorf("slept %v for six requests, want 20s", got)
	}
	// Time that passed on its own counts.
	clock.Advance(3 * time.Second)
	before := clock.Slept()
	if err := l.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	if got := clock.Slept() - before; got != time.Second {
		t.Errorf("slept %v after 3 idle seconds, want 1s", got)
	}
	clock.Advance(time.Hour)
	before = clock.Slept()
	if err := l.Acquire(ctx); err != nil || clock.Slept() != before {
		t.Errorf("an idle channel waited (%v)", err)
	}
}

func TestLimiterSurvivesRestart(t *testing.T) {
	clock := testfakes.NewFakeClock()
	st := &MemState{}
	a := &Limiter{Channel: "http", MinInterval: 4 * time.Second, DailyBudget: 3, Clock: clock, Store: st}
	if err := a.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	// A new process: the spacing and the count carry over.
	b := &Limiter{Channel: "http", MinInterval: 4 * time.Second, DailyBudget: 3, Clock: clock, Store: st}
	if err := b.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	if clock.Slept() != 4*time.Second {
		t.Errorf("a restart let a request through after %v", clock.Slept())
	}
	s, _ := b.Status(ctx)
	if s.UsedToday != 2 {
		t.Errorf("used today = %d, want 2", s.UsedToday)
	}
}

func TestLimiterDailyBudget(t *testing.T) {
	clock := testfakes.NewFakeClock()
	l := &Limiter{Channel: "http", MinInterval: 4 * time.Second, DailyBudget: 3, Clock: clock, Store: &MemState{}}
	for i := 0; i < 3; i++ {
		if err := l.Acquire(ctx); err != nil {
			t.Fatal(err)
		}
	}
	slept := clock.Slept()
	for i := 0; i < 3; i++ {
		if err := l.Acquire(ctx); !errors.Is(err, ErrBudget) {
			t.Fatalf("request over the budget: %v", err)
		}
	}
	if clock.Slept() != slept {
		t.Error("a refused request waited")
	}
	if s, _ := l.Status(ctx); s.UsedToday != 3 || s.DailyBudget != 3 {
		t.Errorf("status %+v", s)
	}
	// The budget is per UTC day.
	clock.Advance(12*time.Hour + time.Second)
	if err := l.Acquire(ctx); err != nil {
		t.Fatalf("first request of the next day: %v", err)
	}
	if s, _ := l.Status(ctx); s.UsedToday != 1 {
		t.Errorf("used on the new day = %d", s.UsedToday)
	}
}

func TestLimiterBan(t *testing.T) {
	clock := testfakes.NewFakeClock()
	st := &MemState{}
	l := &Limiter{Channel: "udp", MinInterval: 4 * time.Second, Clock: clock, Store: st, Metrics: &Metrics{}}
	if err := l.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	be := l.Backoff(ctx, BackoffBanned, "555 BANNED - test", 24*time.Hour)
	if !IsBanned(be) || !be.Until.Equal(clock.Now().Add(24*time.Hour)) {
		t.Fatalf("ban = %+v", be)
	}
	var got *BackoffError
	if err := l.Acquire(ctx); !errors.As(err, &got) || got.Kind != BackoffBanned {
		t.Fatalf("after a ban: %v", err)
	}
	// Nothing lifts a ban but time: not a weaker back-off, not a
	// configuration change, not a restart.
	l.Backoff(ctx, BackoffServer, "601", time.Minute)
	if err := l.ClearSoft(ctx); err != nil {
		t.Fatal(err)
	}
	clock.Advance(23 * time.Hour)
	fresh := &Limiter{Channel: "udp", MinInterval: 4 * time.Second, Clock: clock, Store: st}
	if err := fresh.Acquire(ctx); !IsBanned(err) {
		t.Fatalf("23 h into a ban, after a restart: %v", err)
	}
	if s, _ := fresh.Status(ctx); !s.Banned || s.BackoffUntil == nil || s.BackoffKind != BackoffBanned {
		t.Errorf("status %+v", s)
	}
	clock.Advance(time.Hour + time.Second)
	if err := fresh.Acquire(ctx); err != nil {
		t.Fatalf("after the ban: %v", err)
	}
	_, _, backoffs := l.Metrics.Snapshot()
	if len(backoffs) != 2 {
		t.Errorf("back-off counters = %+v", backoffs)
	}
}

func TestLimiterFailureBackoffDoubles(t *testing.T) {
	clock := testfakes.NewFakeClock()
	l := &Limiter{Channel: "udp", MinInterval: 4 * time.Second, Clock: clock, Store: &MemState{}}
	for i, want := range []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 30 * time.Minute, 30 * time.Minute} {
		be := l.Fail(ctx, BackoffServer, "601", 5*time.Minute, 30*time.Minute)
		if got := be.Until.Sub(clock.Now()); got != want {
			t.Errorf("failure %d: back-off %v, want %v", i+1, got, want)
		}
		if err := l.Acquire(ctx); err == nil {
			t.Fatal("a request passed during a back-off")
		}
		clock.Advance(want)
	}
	if err := l.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	l.Success(ctx)
	if be := l.Fail(ctx, BackoffServer, "601", 5*time.Minute, 30*time.Minute); be.Until.Sub(clock.Now()) != 5*time.Minute {
		t.Error("a success did not reset the back-off")
	}
	// A back-off that came from the configuration is lifted by ClearSoft.
	if err := l.ClearSoft(ctx); err != nil {
		t.Fatal(err)
	}
	clock.Advance(4 * time.Second)
	if err := l.Acquire(ctx); err != nil {
		t.Errorf("after ClearSoft: %v", err)
	}
}

type failingState struct{ MemState }

func (f *failingState) SaveState(context.Context, string, []byte) error {
	return errors.New("disk full")
}

func TestLimiterRefusesWhenStateCannotBeStored(t *testing.T) {
	l := &Limiter{Channel: "udp", MinInterval: time.Second, Clock: testfakes.NewFakeClock(), Store: &failingState{}}
	if err := l.Acquire(ctx); err == nil {
		t.Error("a request passed although its record could not be stored")
	}
}
