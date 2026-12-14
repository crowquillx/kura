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

	// Job-state changes are not rows of the event log (a sweep job a minute
	// would fill it): the hub watches the jobs table and tells the open
	// streams. jobSince is the newest updated_at it has seen, jobAtCursor
	// the changes already announced at exactly that time, jobState the
	// last announced state of every job that has not ended.
	jobSince    string
	jobAtCursor map[string]bool
	jobState    map[int64]string
}

// jobChange is one change of a job's state, as a stream announces it.
type jobChange struct {
	JobID     int64  `json:"job_id"`
	Kind      string `json:"kind"`
	State     string `json:"state"`
	Attempts  int64  `json:"attempts"`
	UpdatedAt string `json:"updated_at"`
	Failed    bool   `json:"has_error"`
}

// maxPendingJobs bounds the job changes waiting for one stream. They are a
// convenience signal: a stream that cannot keep up loses the oldest.
const maxPendingJobs = 256

// subscriber is one open stream. wake holds at most one pending signal:
// "there is something after your cursor".
type subscriber struct {
	wake chan struct{}
	// cursor is the ID of the last event sent on the stream.
	cursor atomic.Int64

	mu   sync.Mutex
	jobs []jobChange
}

// takeJobs returns and clears the job changes waiting for the stream.
func (s *subscriber) takeJobs() []jobChange {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.jobs
	s.jobs = nil
	return out
}

func newHub(st *store.Store, log *slog.Logger) *hub {
	h := &hub{st: st, log: log, wake: make(chan struct{}, 1), done: make(chan struct{}), subs: map[*subscriber]struct{}{},
		jobAtCursor: map[string]bool{}, jobState: map[int64]string{}}
	h.last, _ = maxEventID(context.Background(), st)
	// Job changes are announced from now on; what happened before is in
	// GET /jobs.
	_ = st.ReadDB().QueryRowContext(context.Background(), `SELECT COALESCE(MAX(updated_at), '') FROM jobs`).Scan(&h.jobSince)
	if rows, err := h.jobRows(context.Background()); err == nil {
		for _, c := range rows {
			h.jobAtCursor[jobKey(c)] = true
		}
	}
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
		changes := h.jobChanges(context.Background())
		h.mu.Lock()
		if id > h.last || len(changes) > 0 {
			if id > h.last {
				h.last = id
			}
			for s := range h.subs {
				if len(changes) > 0 {
					s.mu.Lock()
					s.jobs = append(s.jobs, changes...)
					if over := len(s.jobs) - maxPendingJobs; over > 0 {
						s.jobs = append([]jobChange(nil), s.jobs[over:]...)
					}
					s.mu.Unlock()
				}
				select {
				case s.wake <- struct{}{}:
				default: // a signal is already waiting
				}
			}
		}
		h.mu.Unlock()
	}
}

func jobKey(c jobChange) string {
	return fmt.Sprintf("%d|%s|%d|%s", c.JobID, c.State, c.Attempts, c.UpdatedAt)
}

// jobRows reads the jobs changed at or after the cursor time.
func (h *hub) jobRows(ctx context.Context) ([]jobChange, error) {
	rows, err := h.st.ReadDB().QueryContext(ctx, `SELECT id, kind, state, attempts, updated_at, last_error <> '' FROM jobs
		WHERE updated_at >= ? ORDER BY updated_at, id LIMIT 1000`, h.jobSince)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []jobChange
	for rows.Next() {
		var c jobChange
		if err := rows.Scan(&c.JobID, &c.Kind, &c.State, &c.Attempts, &c.UpdatedAt, &c.Failed); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// jobChanges returns the jobs whose state or attempt count changed since
// the last call. A heartbeat moves updated_at and changes neither: it is
// not announced. Only the run loop calls it.
func (h *hub) jobChanges(ctx context.Context) []jobChange {
	rows, err := h.jobRows(ctx)
	if err != nil {
		h.log.Error("read job changes for the event streams", "error", err)
		return nil
	}
	if len(rows) == 0 {
		return nil
	}
	newest := rows[len(rows)-1].UpdatedAt
	at := map[string]bool{}
	var out []jobChange
	for _, c := range rows {
		key := jobKey(c)
		if c.UpdatedAt == newest {
			at[key] = true
		}
		if c.UpdatedAt == h.jobSince && h.jobAtCursor[key] {
			continue // announced in an earlier pass
		}
		state := fmt.Sprintf("%s|%d", c.State, c.Attempts)
		ended := c.State == "succeeded" || c.State == "failed" || c.State == "cancelled"
		if h.jobState[c.JobID] == state && !ended {
			continue // a heartbeat
		}
		if ended {
			delete(h.jobState, c.JobID)
		} else {
			h.jobState[c.JobID] = state
		}
		out = append(out, c)
	}
	h.jobSince, h.jobAtCursor = newest, at
	return out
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

// streamGapKind is the kind of the message a resuming stream starts with
// when events after its Last-Event-ID were deleted by retention.
const streamGapKind = "stream.gap"

// handleEventStream is the Server-Sent Events endpoint. The SSE id is the
// event's row ID, so a client that reconnects with Last-Event-ID resumes
// exactly after the last event it saw. Without that header the stream
// starts at the present. When retention has deleted events after that ID,
// the stream says so first (stream.gap) and then sends what is left.
func (s *Server) handleEventStream(w http.ResponseWriter, r *http.Request) error {
	lastID := int64(-1)
	resumeID := int64(-1) // what the client asked to resume after; -1 when it did not ask
	raw := r.Header.Get("Last-Event-ID")
	if raw == "" {
		raw = r.URL.Query().Get("last_event_id")
	}
	if raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 {
			return errBadRequest("Last-Event-ID must be an event ID")
		}
		lastID, resumeID = n, n
	}
	// format selects which of the two forms of a message is sent: "named"
	// (event: <kind>), "message" (event: message), or both, the default,
	// which is what the stream sent before the parameter existed.
	named, plain := true, true
	switch r.URL.Query().Get("format") {
	case "", "both":
	case "named":
		plain = false
	case "message":
		named = false
	default:
		return errBadRequest("format must be named, message or both")
	}
	// frame writes one message in the selected forms. id is empty for a
	// message that is not a row of the event log.
	frame := func(id, kind string, data []byte) string {
		var b strings.Builder
		one := func(name string) {
			if id != "" {
				b.WriteString("id: " + id + "\n")
			}
			b.WriteString("event: " + name + "\ndata: ")
			b.Write(data)
			b.WriteString("\n\n")
		}
		if named {
			one(kind)
		}
		if plain {
			one("message")
		}
		return b.String()
	}
	rc := http.NewResponseController(w)
	sub, head := s.hub.subscribe()
	defer s.hub.unsubscribe(sub)
	s.streams.Add(1)
	defer s.streams.Add(-1)
	if lastID < 0 {
		// "The present" is the head of the log now, read from the table:
		// the hub's own view can be one poll behind, and an event written
		// just before the stream opened is not news to this client.
		lastID = head
		if now, err := maxEventID(r.Context(), s.app.Store); err == nil && now > lastID {
			lastID = now
		}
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
		// Every event goes out twice: under its kind, for a client that
		// listens for the kinds it knows, and as a plain "message" with the
		// kind in the data, for a client that wants every event without a
		// list of kinds. Both carry the same id; a client uses one of the
		// two forms, and can ask for that one alone with ?format=.
		return write(frame(strconv.FormatInt(e.ID, 10), kind, b))
	}
	// A job-state change is not a row of the event log: it has no id, is
	// not replayed after a reconnect, and never moves Last-Event-ID.
	sendJob := func(c jobChange) error {
		b, err := json.Marshal(M{"id": nil, "ts": c.UpdatedAt, "kind": "job.state", "payload": c})
		if err != nil {
			return err
		}
		return write(frame("", "job.state", b))
	}
	if err := write("retry: 3000\n: connected\n\n"); err != nil {
		return nil
	}
	ctx := r.Context()
	// A client that resumes after an event retention has passed cannot get
	// the events in between: they are deleted. It is told so before the
	// replay of what is left, so it can read its state again instead of
	// trusting a log with a hole it cannot see. Like job.state, the
	// message is not a row of the log and carries no id.
	if resumeID >= 0 {
		if mark, err := s.app.Store.R().GetEventsPruneMark(ctx); err == nil && resumeID+1 < mark {
			b, err := json.Marshal(M{"id": nil, "ts": s.app.Store.Now(), "kind": streamGapKind,
				"payload": M{"last_event_id": resumeID, "first_retained_id": mark, "missed": mark - resumeID - 1}})
			if err != nil {
				return nil
			}
			if err := write(frame("", streamGapKind, b)); err != nil {
				return nil
			}
		}
	}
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
		for _, c := range sub.takeJobs() {
			if err := sendJob(c); err != nil {
				return nil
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
