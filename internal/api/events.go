package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// hub tells the open streams that the events table has grown. The table is
// the queue and the only source of truth: each stream reads it with its own
// cursor, so an event written by any code path, in any transaction, reaches
// every stream in ID order, and a burst cannot overflow anything. The hub
// notices new rows on a short poll and at once when poked.
type hub struct {
	st   *store.Store
	log  *slog.Logger
	wake chan struct{}
	done chan struct{}
	once sync.Once

	mu   sync.Mutex
	subs map[*subscriber]struct{}
	last int64
}

// subscriber is one open stream. wake holds at most one pending signal:
// "there is something after your cursor".
type subscriber struct {
	wake chan struct{}
	// cursor is the ID of the last event sent on the stream.
	cursor atomic.Int64
}

func newHub(st *store.Store, log *slog.Logger) *hub {
	h := &hub{st: st, log: log, wake: make(chan struct{}, 1), done: make(chan struct{}), subs: map[*subscriber]struct{}{}}
	h.last, _ = maxEventID(context.Background(), st)
	go h.run()
	return h
}

func maxEventID(ctx context.Context, st *store.Store) (int64, error) {
	var id int64
	err := st.ReadDB().QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM events`).Scan(&id)
	return id, err
}

func (h *hub) poke() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

// close ends every stream: their handlers watch done.
func (h *hub) close() { h.once.Do(func() { close(h.done) }) }

func (h *hub) run() {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-h.done:
			return
		case <-t.C:
		case <-h.wake:
		}
		id, err := maxEventID(context.Background(), h.st)
		if err != nil {
			h.log.Error("read the head of the event log", "error", err)
			continue
		}
		h.mu.Lock()
		if id > h.last {
			h.last = id
			for s := range h.subs {
				select {
				case s.wake <- struct{}{}:
				default: // a signal is already waiting
				}
			}
		}
		h.mu.Unlock()
	}
}

// subscribe registers a stream and returns the newest event ID the hub has
// announced. The stream is woken for everything after it.
func (h *hub) subscribe() (*subscriber, int64) {
	s := &subscriber{wake: make(chan struct{}, 1)}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.subs[s] = struct{}{}
	return s, h.last
}

// floor returns the lowest event ID that some connected stream has not been
// sent yet. Retention never deletes at or above it. ok is false when no
// stream is connected.
func (h *hub) floor() (id int64, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		if c := s.cursor.Load() + 1; !ok || c < id {
			id, ok = c, true
		}
	}
	return id, ok
}

func (h *hub) unsubscribe(s *subscriber) {
	h.mu.Lock()
	delete(h.subs, s)
	h.mu.Unlock()
}

func eventDTO(e db.Event) M {
	return M{"id": e.ID, "ts": e.Ts, "kind": e.Kind, "payload": rawJSON(e.Payload)}
}

// handleListEvents pages through the event log, newest first by default.
func (s *Server) handleListEvents(w http.ResponseWriter, r *http.Request) error {
	p, err := pageOf(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	where, args := []string{"1=1"}, []any{}
	if v := q.Get("kind"); v != "" {
		where, args = append(where, "kind = ?"), append(args, v)
	}
	for name, op := range map[string]string{"after": ">", "before": "<"} {
		if q.Get(name) == "" {
			continue
		}
		n, err := strconv.ParseInt(q.Get(name), 10, 64)
		if err != nil || n < 0 {
			return errField(name, "must be an event ID")
		}
		where, args = append(where, "id "+op+" ?"), append(args, n)
	}
	order := "DESC"
	switch q.Get("order") {
	case "", "desc":
	case "asc":
		order = "ASC"
	default:
		return errField("order", "must be asc or desc")
	}
	cond := strings.Join(where, " AND ")
	rd, ctx := s.app.Store.ReadDB(), r.Context()
	var total int
	if err := rd.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE `+cond, args...).Scan(&total); err != nil {
		return err
	}
	rows, err := rd.QueryContext(ctx, `SELECT id, ts, kind, payload FROM events WHERE `+cond+` ORDER BY id `+order+` LIMIT ? OFFSET ?`, append(args, p.Limit, p.Offset)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	items := []M{}
	for rows.Next() {
		var e db.Event
		if err := rows.Scan(&e.ID, &e.Ts, &e.Kind, &e.Payload); err != nil {
			return err
		}
		items = append(items, eventDTO(e))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, p.envelope(items, total))
}

// handleEventStream is the Server-Sent Events endpoint. The SSE id is the
// event's row ID, so a client that reconnects with Last-Event-ID resumes
// exactly after the last event it saw. Without that header the stream
// starts at the present.
func (s *Server) handleEventStream(w http.ResponseWriter, r *http.Request) error {
	lastID := int64(-1)
	raw := r.Header.Get("Last-Event-ID")
	if raw == "" {
		raw = r.URL.Query().Get("last_event_id")
	}
	if raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 {
			return errBadRequest("Last-Event-ID must be an event ID")
		}
		lastID = n
	}
	rc := http.NewResponseController(w)
	sub, head := s.hub.subscribe()
	defer s.hub.unsubscribe(sub)
	s.streams.Add(1)
	defer s.streams.Add(-1)
	if lastID < 0 {
		lastID = head
	}
	sub.cursor.Store(lastID)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	write := func(text string) error {
		// A slow client is dropped: a write that the client does not take
		// within the timeout ends the stream, instead of holding a
		// goroutine and a growing backlog. The client reconnects with
		// Last-Event-ID and loses nothing.
		_ = rc.SetWriteDeadline(time.Now().Add(s.cfg.StreamWriteTimeout))
		if _, err := w.Write([]byte(text)); err != nil {
			return err
		}
		return rc.Flush()
	}
	send := func(e db.Event) error {
		b, err := json.Marshal(eventDTO(e))
		if err != nil {
			return err
		}
		kind := strings.NewReplacer("\n", " ", "\r", " ").Replace(e.Kind)
		return write(fmt.Sprintf("id: %d\nevent: %s\ndata: %s\n\n", e.ID, kind, b))
	}
	if err := write("retry: 3000\n: connected\n\n"); err != nil {
		return nil
	}
	ctx := r.Context()
	beat := time.NewTicker(s.cfg.Heartbeat)
	defer beat.Stop()
	for {
		// Send everything after the cursor. The first pass is the replay
		// after Last-Event-ID; later passes follow a wake-up.
		for {
			rows, err := s.app.Store.R().ListEventsAfter(ctx, db.ListEventsAfterParams{ID: lastID, Limit: 500})
			if err != nil {
				return nil
			}
			for _, e := range rows {
				if err := send(e); err != nil {
					return nil
				}
				lastID = e.ID
				sub.cursor.Store(lastID)
			}
			if len(rows) < 500 {
				break
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.hub.done:
			return nil
		case <-sub.wake:
		case <-beat.C:
			if err := write(": heartbeat\n\n"); err != nil {
				return nil
			}
		}
	}
}
