// Package anidb holds Kura's two AniDB clients: the HTTP API (anime and
// episode metadata) and the UDP API (file records by exact size and ED2K).
//
// Both are disabled until an operator registers a client at AniDB and
// enters its name and version: without them every call returns
// ErrNotConfigured and sends nothing. AniDB bans clients that ask too fast
// or ask again for what they were already told, so the rules are enforced
// here, in code, and not left to callers: one queue per channel, a fixed
// spacing between requests, a daily budget, a persistent cache with a
// minimum re-fetch age, and a persisted back-off after a ban reply that no
// caller can override. See README.md and docs/adr/0014.
//
// Nothing in this package has been run against AniDB. The tests use fakes
// written from docs/research/anidb-identification.md; README.md lists which
// protocol details come from second-hand documentation.
package anidb

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

var (
	// ErrNotConfigured is returned by every call while no registered client
	// name and version (and, for commands that need a session, no account)
	// is configured. Nothing was sent.
	ErrNotConfigured = errors.New("anidb: not configured: register a client at AniDB and enter its name and version")
	// ErrDisabled is returned while the integration, or the channel, is
	// switched off. Nothing was sent.
	ErrDisabled = errors.New("anidb: disabled")
	// ErrBudget is returned once the channel's daily request budget is used
	// up. Nothing was sent.
	ErrBudget = errors.New("anidb: the daily request budget is used up")
	// ErrNotFound: AniDB has no such anime, episode or file.
	ErrNotFound = errors.New("anidb: not found")
	// ErrTimeout: no reply arrived. The channel is in back-off afterwards.
	ErrTimeout = errors.New("anidb: no reply")
	// ErrLoginFailed, ErrAccessDenied and ErrClientOutdated are AUTH
	// failures (500, 502, 503). The channel is in back-off afterwards, so a
	// wrong password is not sent again and again.
	ErrLoginFailed    = errors.New("anidb: login failed")
	ErrAccessDenied   = errors.New("anidb: access denied")
	ErrClientOutdated = errors.New("anidb: client version outdated")
	// ErrIllegalInput (505) and ErrUnknownCommand (598) mean Kura sent
	// something AniDB does not accept: a defect here, never retried.
	ErrIllegalInput   = errors.New("anidb: illegal input or access denied")
	ErrUnknownCommand = errors.New("anidb: unknown command")
	// ErrInvalidSession: the session was refused twice in a row.
	ErrInvalidSession = errors.New("anidb: invalid session")
	// ErrProtocol: a reply that does not have the documented shape.
	ErrProtocol = errors.New("anidb: unexpected reply")
)

// Back-off kinds. A ban is lifted only by time; the others are also lifted
// when the operator changes the configuration.
const (
	BackoffBanned  = "banned"
	BackoffServer  = "server"
	BackoffTimeout = "timeout"
	BackoffAuth    = "auth"
	BackoffClient  = "client"
)

// BackoffError says that a channel sends nothing until a time.
type BackoffError struct {
	Channel string
	Kind    string
	Reason  string
	Until   time.Time
}

func (e *BackoffError) Error() string {
	return fmt.Sprintf("anidb: %s is in back-off (%s) until %s", e.Channel, e.Kind, e.Until.UTC().Format(time.RFC3339))
}

// IsBanned reports whether err is the back-off after a ban reply.
func IsBanned(err error) bool {
	var b *BackoffError
	return errors.As(err, &b) && b.Kind == BackoffBanned
}

// ServerError is a 6xx reply of the UDP API or a 5xx of the HTTP API.
type ServerError struct {
	Code int
	Text string
}

func (e *ServerError) Error() string { return fmt.Sprintf("anidb: server error %d %s", e.Code, e.Text) }

// Clock is the time source of the limiters. Tests replace it.
type Clock interface {
	Now() time.Time
	// Sleep waits for d or until ctx is done.
	Sleep(ctx context.Context, d time.Duration) error
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// RealClock is the wall clock.
func RealClock() Clock { return realClock{} }

// StateStore persists the limiter state of a channel, so that a restart can
// neither reset a rate limit nor lift a ban.
type StateStore interface {
	// LoadState returns nil when the channel has no stored state.
	LoadState(ctx context.Context, channel string) ([]byte, error)
	SaveState(ctx context.Context, channel string, value []byte) error
}

// StatePeeker is a StateStore that can also read the state for a report,
// without the ordering LoadState has with the writes of a decision. Status
// then waits neither for the store's writes nor for a request that is
// recording itself.
type StatePeeker interface {
	PeekState(ctx context.Context, channel string) ([]byte, error)
}

// MemState is a StateStore in memory, for tests and for one-off use.
type MemState struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (s *MemState) LoadState(_ context.Context, channel string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[channel], nil
}

func (s *MemState) SaveState(_ context.Context, channel string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string][]byte{}
	}
	s.m[channel] = append([]byte(nil), value...)
	return nil
}

// Metrics counts what the clients did, for the metrics endpoint.
type Metrics struct {
	mu       sync.Mutex
	requests map[[2]string]uint64 // channel, outcome
	hits     map[string]uint64    // channel
	backoffs map[[2]string]uint64 // channel, kind
}

// Count is one labelled counter value.
type Count struct {
	Channel string `json:"channel"`
	Label   string `json:"label,omitempty"`
	N       uint64 `json:"n"`
}

func (m *Metrics) request(channel, outcome string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.requests == nil {
		m.requests = map[[2]string]uint64{}
	}
	m.requests[[2]string{channel, outcome}]++
	m.mu.Unlock()
}

func (m *Metrics) cacheHit(channel string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.hits == nil {
		m.hits = map[string]uint64{}
	}
	m.hits[channel]++
	m.mu.Unlock()
}

func (m *Metrics) backoff(channel, kind string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.backoffs == nil {
		m.backoffs = map[[2]string]uint64{}
	}
	m.backoffs[[2]string{channel, kind}]++
	m.mu.Unlock()
}

func sortedCounts(in map[[2]string]uint64) []Count {
	out := make([]Count, 0, len(in))
	for k, n := range in {
		out = append(out, Count{Channel: k[0], Label: k[1], N: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Channel != out[j].Channel {
			return out[i].Channel < out[j].Channel
		}
		return out[i].Label < out[j].Label
	})
	return out
}

// Snapshot returns the counters: requests by channel and outcome, cache
// hits by channel, back-offs by channel and kind.
func (m *Metrics) Snapshot() (requests, cacheHits, backoffs []Count) {
	if m == nil {
		return nil, nil, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	hits := map[[2]string]uint64{}
	for c, n := range m.hits {
		hits[[2]string{c, ""}] = n
	}
	return sortedCounts(m.requests), sortedCounts(hits), sortedCounts(m.backoffs)
}
