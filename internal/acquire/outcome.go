package acquire

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/crowquillx/kura/internal/store/db"
)

// Outcomes of a candidate.
const (
	OutcomeNotCached = "not_cached" // the debrid cache did not hold it
	OutcomeRejected  = "rejected"   // a backend refused it, or failed on it
	OutcomeSubmitted = "submitted"  // a backend took it
	OutcomeSkipped   = "skipped"    // never sent: blocklisted, no payload, already acquired elsewhere
	// OutcomeObfuscated: never sent, or sent only as a last resort, because
	// its NZB is an obfuscated pack (search.obfuscated_packs).
	OutcomeObfuscated = "obfuscated_pack"
)

// Outcome is what became of one candidate of an acquisition. It is stored
// with the candidate, so the history of an acquisition does not have to be
// matched to its candidates by title. A candidate that was never reached
// has none.
type Outcome struct {
	State  string `json:"state"`
	Reason string `json:"reason"`
	At     string `json:"at"`
}

// outcomeOf maps the cause of leaving a candidate to its outcome.
func outcomeOf(cause string, detail map[string]any) (state, reason string) {
	text := func(key string) string {
		if v, ok := detail[key].(string); ok {
			return v
		}
		return ""
	}
	switch cause {
	case "candidate_blocklisted":
		return OutcomeSkipped, "blocklisted: " + text("reason")
	case "candidate_not_grabbable":
		return OutcomeSkipped, text("error")
	case "candidate_already_acquired":
		return OutcomeSkipped, "another acquisition holds this release"
	case "next_candidate", "every_candidate_missed_the_cache":
		return OutcomeNotCached, "the debrid cache does not hold it"
	case "refused_by_backend":
		return OutcomeRejected, text("error")
	case CauseObfuscatedPack:
		return OutcomeObfuscated, text("reason")
	}
	// A failure after the backend took it (a download that errored, a job
	// that vanished): the backend rejected it in the end.
	reason = cause
	if e := text("error"); e != "" {
		reason += ": " + e
	}
	return OutcomeRejected, reason
}

// setOutcome records the outcome of candidate idx on the stored candidate
// list. It edits the stored JSON in place, so that everything else about
// the candidate, its sealed download link included, stays byte for byte as
// it was. A not_cached or skipped outcome is not overwritten: what follows
// it happens to the next candidate. An obfuscated_pack outcome is always
// written: it is what was just read from the candidate's NZB, and the last
// resort looks for it.
func (e *Engine) setOutcome(ctx context.Context, q *db.Queries, a *db.Acquisition, idx int, state, reason string) error {
	var list []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(a.Candidates), &list); err != nil || idx < 0 || idx >= len(list) {
		return nil // an acquisition without stored candidates (adopted by hand)
	}
	if raw, ok := list[idx]["outcome"]; ok {
		var cur Outcome
		// A candidate that missed the cache or was skipped keeps that
		// outcome when the acquisition moves on; it changes only when the
		// candidate itself is submitted after all (the uncached fallback).
		if json.Unmarshal(raw, &cur) == nil && cur.State != "" && cur.State != OutcomeSubmitted && state != OutcomeSubmitted && state != OutcomeObfuscated {
			return nil
		}
	}
	if len(reason) > 500 {
		reason = reason[:500]
	}
	b, err := json.Marshal(Outcome{State: state, Reason: reason, At: e.Store.Now()})
	if err != nil {
		return err
	}
	list[idx]["outcome"] = b
	out, err := json.Marshal(list)
	if err != nil {
		return err
	}
	if err := q.SetAcquisitionCandidates(ctx, db.SetAcquisitionCandidatesParams{Candidates: string(out), ID: a.ID}); err != nil {
		return fmt.Errorf("acquisition %d: store the candidate outcome: %w", a.ID, err)
	}
	a.Candidates = string(out)
	return nil
}
