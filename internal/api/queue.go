package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/crowquillx/kura/internal/acquire"
	"github.com/crowquillx/kura/internal/app"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// The queue: what the acquisitions list adds so that it reads as a download
// queue. Progress comes from the polls the engine makes anyway
// (app.AcquisitionProgress); nothing here asks a backend.

// Thresholds of the "why stuck" codes. They name a state that has lasted
// long enough to be worth a sentence, not a failure.
const (
	stuckNoProgress = time.Hour
	stuckSearching  = time.Hour
	stuckNoFiles    = 15 * time.Minute
)

// inQueue reports whether an acquisition in this state belongs in the
// queue: on its way, or waiting for a person (a failure, a refused
// credential, an unhealthy mount, a file missing once).
func inQueue(state string) bool {
	switch state {
	case acquire.StFailed, acquire.StAuthFailure, acquire.StMountUnavailable, acquire.StTempUnavailable:
		return true
	}
	return acquire.InFlight(state)
}

// stateSince returns, per acquisition, when it entered its current state:
// the time of its newest transition.
func (s *Server) stateSince(ctx context.Context, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, len(ids))
	marks := make([]string, len(ids))
	for i, id := range ids {
		args[i], marks[i] = id, "?"
	}
	rows, err := s.app.Store.ReadDB().QueryContext(ctx, `SELECT acquisition_id, MAX(ts) FROM acquisition_history
		WHERE acquisition_id IN (`+strings.Join(marks, ",")+`) GROUP BY acquisition_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var ts string
		if err := rows.Scan(&id, &ts); err != nil {
			return nil, err
		}
		out[id] = ts
	}
	return out, rows.Err()
}

// addQueueFields adds the queue's fields to a list item: the current
// candidate's display title and size, the progress the last poll reported,
// when the acquisition entered its state, and a code for why it is stuck
// when it has been in a state long enough to say so.
func (s *Server) addQueueFields(out M, a db.Acquisition, since string) {
	var cands []acquire.Candidate
	_ = json.Unmarshal([]byte(a.Candidates), &cands)
	var cur acquire.Candidate
	if a.CandidateIndex >= 0 && int(a.CandidateIndex) < len(cands) {
		cur = cands[a.CandidateIndex]
	}
	title := cur.DisplayTitle
	if title == "" {
		title = cur.Title
	}
	out["candidate_title"], out["size"], out["progress"] = optStr(title), nil, nil
	if cur.Size > 0 {
		out["size"] = cur.Size
	}
	prog, polled := s.app.AcquisitionProgress(a.ID)
	polled = polled && acquire.InFlight(a.State)
	if !polled && acquire.InFlight(a.State) && a.Progress >= 0 {
		// Not polled since start-up: the last progress the engine stored
		// (for its stall clock) stands in, without a size or an ETA.
		prog = app.Progress{Fraction: min(max(a.Progress, 0), 1)}
		if at, err := store.ParseTime(a.ProgressAt); err == nil {
			prog.At = at
		}
		polled = true
	}
	if polled {
		out["progress"] = prog
		if out["size"] == nil && prog.Size > 0 {
			out["size"] = prog.Size
		}
	}
	out["state_since"] = optStr(since)
	out["stuck"] = stuckOf(a, since, s.app.Store.Clock(), prog, polled)
}

// stuckOf names why an acquisition is not moving, or returns nil. The
// interface turns the code into a sentence; detail is the stored error.
func stuckOf(a db.Acquisition, since string, now time.Time, p app.Progress, polled bool) any {
	age := time.Duration(-1)
	if at, err := store.ParseTime(since); err == nil {
		age = now.Sub(at)
	}
	stuck := func(code string) M { return M{"code": code, "since": optStr(since), "detail": optStr(a.LastError)} }
	switch a.State {
	case acquire.StNotCached:
		return stuck("not_cached")
	case acquire.StAuthFailure:
		return stuck("backend_auth")
	case acquire.StMountUnavailable:
		return stuck("mount_unavailable")
	case acquire.StTempUnavailable:
		return stuck("file_missing")
	case acquire.StFailed:
		return stuck("failed")
	case acquire.StPending, acquire.StSearching:
		if age >= stuckSearching {
			return stuck("slow_search")
		}
	case acquire.StSubmitted, acquire.StProcessing:
		switch {
		case !polled:
		case p.BackendState == string(acquire.StateComplete) && age >= stuckNoFiles:
			// Finished at the backend, and its files are not visible on
			// the mount yet.
			return stuck("waiting_for_files")
		case p.BackendState != string(acquire.StateComplete) && p.Fraction == 0 && age >= stuckNoProgress:
			return stuck("no_progress")
		}
	}
	return nil
}

// --- Bulk actions ---

type bulkAcquisitionInput struct {
	IDs    []int64 `json:"ids"`
	Action string  `json:"action"`
	Reason string  `json:"reason"`
	// Blocklist, with action remove, also blocks each release.
	Blocklist bool `json:"blocklist"`
}

var bulkAcquisitionActions = map[string]bool{"retry": true, "cancel": true, "blocklist": true, "remove": true}

// handleBulkAcquisitions applies one action to many acquisitions, each on
// its own: one refusal does not stop the others, and the answer lists the
// outcome of every ID in the order given.
func (s *Server) handleBulkAcquisitions(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in bulkAcquisitionInput
	if err := decode(r, &in); err != nil {
		return err
	}
	fields := map[string]string{}
	if !bulkAcquisitionActions[in.Action] {
		fields["action"] = "one of retry, cancel, blocklist, remove"
	}
	if len(in.IDs) == 0 || len(in.IDs) > 200 {
		fields["ids"] = "from 1 to 200 acquisition IDs"
	}
	seen := map[int64]bool{}
	for _, id := range in.IDs {
		if id <= 0 || seen[id] {
			fields["ids"] = "positive acquisition IDs, each once"
		}
		seen[id] = true
	}
	if utf8.RuneCountInString(in.Reason) > 500 {
		fields["reason"] = "at most 500 characters"
	}
	if in.Blocklist && in.Action != "remove" {
		fields["blocklist"] = "only with action remove; action blocklist blocks by itself"
	}
	if len(fields) > 0 {
		return errInvalid(fields)
	}
	e, err := s.app.AcquireEngine(ctx)
	if err != nil {
		return err
	}
	results := make([]M, 0, len(in.IDs))
	ok := 0
	for _, id := range in.IDs {
		res := M{"id": id, "ok": false, "code": nil, "message": nil}
		err := s.bulkOne(ctx, e, id, in)
		var ae *Error
		switch {
		case err == nil:
			res["ok"] = true
			ok++
		case errors.As(err, &ae):
			res["code"], res["message"] = ae.Code, ae.Message
		default:
			return err
		}
		results = append(results, res)
	}
	return writeJSON(w, http.StatusOK, M{"action": in.Action, "results": results, "succeeded": ok, "failed": len(in.IDs) - ok})
}

func (s *Server) bulkOne(ctx context.Context, e *acquire.Engine, id int64, in bulkAcquisitionInput) error {
	if _, err := s.app.Store.Q().GetAcquisition(ctx, id); errors.Is(err, sql.ErrNoRows) {
		return errNotFound("acquisition")
	} else if err != nil {
		return err
	}
	var err error
	switch in.Action {
	case "retry":
		err = e.Retry(ctx, id)
	case "cancel":
		reason := in.Reason
		if reason == "" {
			reason = "cancelled by a person"
		}
		err = e.Cancel(ctx, id, reason)
	case "blocklist":
		err = e.Blocklist(ctx, id, in.Reason)
	case "remove":
		_, err = s.app.RemoveAcquisition(ctx, id, acquire.RemoveOptions{Blocklist: in.Blocklist, Reason: in.Reason})
	}
	switch {
	case errors.Is(err, acquire.ErrNotAllowed):
		return errConflict("state_conflict", err.Error())
	case errors.Is(err, acquire.ErrDuplicate):
		return errConflict("already_in_flight", "an acquisition for one of these episodes is already under way")
	}
	return err
}
