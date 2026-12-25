package api

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// laterWrites runs small writes whose outcome no answer depends on, such as
// the time a session was last seen, after the request that caused them.
// There is one writer connection, and an import can hold it for a while:
// a request does not wait for it to note that it happened.
//
// The writes run one at a time. At most one waits per key, the newest. One
// that fails is logged and dropped; the next request asks for it again.
type laterWrites struct {
	log    *slog.Logger
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	pending map[string]laterWrite // what waits or runs, by key
	queue   []string              // the keys, in order
	running bool
	closed  bool
	idle    chan struct{} // closed when the running loop ends
}

type laterWrite struct {
	at time.Time
	fn func(context.Context) error
}

// maxLaterWrites bounds the keys. They are stored sessions and API keys, so
// only a very large number of those meets it.
const maxLaterWrites = 4096

func newLaterWrites(log *slog.Logger) *laterWrites {
	ctx, cancel := context.WithCancel(context.Background())
	return &laterWrites{log: log, ctx: ctx, cancel: cancel, pending: map[string]laterWrite{}}
}

// do queues fn, in the place of a write with the same key that has not
// started. at is the time the write is about (waiting).
func (l *laterWrites) do(key string, at time.Time, fn func(context.Context) error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	old, dup := l.pending[key]
	if l.closed || (dup && !at.After(old.at)) || (!dup && len(l.pending) >= maxLaterWrites) {
		return
	}
	l.pending[key] = laterWrite{at, fn}
	if dup {
		return
	}
	l.queue = append(l.queue, key)
	if !l.running {
		l.running, l.idle = true, make(chan struct{})
		go l.run()
	}
}

// waiting returns the time of the write that waits or runs for the key, or
// the zero time. A key leaves only after its write was committed.
func (l *laterWrites) waiting(key string) time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pending[key].at
}

func (l *laterWrites) run() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for len(l.queue) > 0 {
		key := l.queue[0]
		l.queue = l.queue[1:]
		w := l.pending[key]
		l.mu.Unlock()
		if err := w.fn(l.ctx); err != nil && l.ctx.Err() == nil {
			l.log.Warn("the last use of a session or an API key was not recorded", "error", err)
		}
		l.mu.Lock()
		if l.pending[key].at.After(w.at) { // a newer one came while this one ran
			l.queue = append(l.queue, key)
			continue
		}
		delete(l.pending, key)
	}
	l.running = false
	close(l.idle)
}

// close refuses new writes and waits up to d for the queued ones, then
// gives them up.
func (l *laterWrites) close(d time.Duration) {
	l.mu.Lock()
	l.closed = true
	idle, running := l.idle, l.running
	l.mu.Unlock()
	if running {
		select {
		case <-idle:
		case <-time.After(d):
		}
	}
	l.cancel()
	if running {
		<-idle
	}
}
