package acquire

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// Steps Kura takes about an acquisition its backend keeps reporting broken
// (acquisitions.broken_step).
const (
	BrokenNone      = ""
	BrokenChecked   = "checked"   // a recheck was asked for after the grace period
	BrokenReadded   = "readded"   // still broken: the same release was added again
	BrokenRechecked = "rechecked" // a second recheck was asked for
	BrokenReplace   = "replace"   // still broken: the episodes are wanted again
)

// entryName returns the name the report gives the entry of an info hash,
// or of the first of its season parts the report names.
func (ix *brokenIndex) entryName(backendID int64, infoHash string) string {
	if ix == nil {
		return ""
	}
	entries, _ := ix.entriesOf(backendID, infoHash)
	for _, e := range entries {
		if e.Name != "" {
			return e.Name
		}
	}
	return ""
}

// stepBroken moves on what Kura does about an acquisition that is
// temporarily_unavailable because its backend reports it broken, and that
// this pass's report still lists as broken. Nothing here touches a link or
// an asset: the link stays on the broken file until a replacement is
// imported.
//
//  1. Settings.BrokenGrace after the report first made it unavailable, Kura
//     asks the backend to check the entry again (one POST).
//  2. A later pass reads the entry's own health. Broken: the same release
//     is added again (the stale queue entry is forgotten first, audited),
//     which on a debrid backend asks the provider for a fresh copy. Healthy:
//     the step is cleared and the report's next answer decides. Any other
//     state (repairing, unknown, stale, unsupported) concludes nothing; the
//     check is asked for again after another grace period.
//  3. A grace period after the re-add, still listed broken: a second check.
//  4. Still broken: the step becomes "replace". The episodes are wanted
//     again, the same release is not tried again, and the search's
//     replacement takes the link over once it is imported (an asset of a
//     "replace" acquisition loses to any other available one).
//
// Only the state "broken" leads anywhere. A backend that cannot be asked, a
// call that fails, or a re-add that cannot be made (not managed, not a
// torrent, no longer cached) is never a reason to wait forever: a re-add
// that cannot be made goes to "replace" directly.
func (e *Engine) stepBroken(ctx context.Context, a db.Acquisition, entry string, since time.Time, rep *ReconcileReport) error {
	if e.Settings.BrokenGrace <= 0 || !a.BackendID.Valid || entry == "" || a.BrokenStep == BrokenReplace {
		return nil
	}
	b, cfg, err := e.Backend(ctx, a.BackendID.Int64)
	if err != nil {
		return nil
	}
	hc, ok := b.(HealthChecker)
	if !ok || !b.Capabilities().RepairHealth {
		return nil
	}
	now := e.Store.Clock()
	stepAt, _ := store.ParseTime(a.BrokenStepAt)
	q := e.Store.Q()
	set := func(step, why string) error {
		at := e.Store.Now()
		if err := q.SetAcquisitionBrokenStep(ctx, db.SetAcquisitionBrokenStepParams{BrokenStep: step, BrokenStepAt: at, ID: a.ID}); err != nil {
			return err
		}
		return e.Store.Emit(ctx, q, "acquisition.broken_step", map[string]any{"acquisition_id": a.ID, "aid": a.AnidbAid, "backend": cfg.Name,
			"from": a.BrokenStep, "to": step, "why": why})
	}
	check := func(next string) error {
		if err := hc.CheckEntry(ctx, entry); err != nil {
			e.log().Warn("the backend could not be asked to check a broken entry again; asked again next pass", "acquisition_id", a.ID, "error", err)
			return nil
		}
		rep.BrokenChecks++
		return set(next, "asked the backend to check the entry again")
	}
	switch a.BrokenStep {
	case BrokenNone, BrokenReadded:
		start := since
		if stepAt.After(start) {
			start = stepAt
		}
		if now.Sub(start) < e.Settings.BrokenGrace {
			return nil
		}
		next := BrokenChecked
		if a.BrokenStep == BrokenReadded {
			next = BrokenRechecked
		}
		return check(next)
	case BrokenChecked, BrokenRechecked:
		status, err := hc.EntryHealth(ctx, entry)
		if err != nil {
			e.log().Warn("the backend's health of a broken entry could not be read; nothing is concluded", "acquisition_id", a.ID, "error", err)
			return nil
		}
		switch status {
		case HealthBroken:
			if a.BrokenStep == BrokenRechecked {
				rep.BrokenReplace++
				if err := set(BrokenReplace, "still broken after the same release was added again"); err != nil {
					return err
				}
				e.searchSoon(ctx, a, rep)
				return nil
			}
			if why := e.readdSame(ctx, a, b, cfg); why != "" {
				rep.BrokenReplace++
				if err := set(BrokenReplace, "still broken; "+why); err != nil {
					return err
				}
				e.searchSoon(ctx, a, rep)
				return nil
			}
			rep.BrokenReadded++
			return set(BrokenReadded, "still broken after a check: the same release was added again")
		case HealthHealthy:
			return set(BrokenNone, "the backend's check found the entry healthy")
		default:
			if now.Sub(stepAt) >= e.Settings.BrokenGrace {
				return check(a.BrokenStep)
			}
			return nil // repairing, unknown, stale, unsupported: nothing is concluded
		}
	}
	return nil
}

// searchSoon queues a search of the acquisition's monitor now, when its
// files were confirmed lost, instead of leaving it to the scheduled search
// (search.interval_hours). The search keeps search.floor_minutes. The
// sooner a replacement is imported, the likelier it lands at the same
// link path while the media server still keeps the item and its watch
// state (Silo: scanner.file_removal_grace, 24 h by default).
func (e *Engine) searchSoon(ctx context.Context, a db.Acquisition, rep *ReconcileReport) {
	if e.SearchSoon == nil || !a.MonitorID.Valid {
		return
	}
	e.SearchSoon(ctx, a.MonitorID.Int64)
	rep.SearchesQueued++
}

// readdSame adds the release of a broken acquisition to its backend again,
// in place: the acquisition, its assets and its link stay as they are. The
// backend's stale queue entry is forgotten first (audited), because an add
// of a hash the backend already holds is a no-op. It returns why the re-add
// was not made, or "" when it was.
func (e *Engine) readdSame(ctx context.Context, a db.Acquisition, b Backend, cfg Config) string {
	if a.Ownership != Managed || a.Protocol != "torrent" || a.InfoHash == "" || !b.Capabilities().Submit {
		return "the same release cannot be added again (not managed, or not a torrent)"
	}
	cands := e.decodeCandidates(a.Candidates)
	var c *Candidate
	for i := range cands {
		if strings.EqualFold(cands[i].InfoHash, a.InfoHash) {
			c = &cands[i]
			break
		}
	}
	if c == nil {
		return "the release's payload is not stored"
	}
	p, err := c.payload()
	if err != nil {
		return "the release's payload cannot be read"
	}
	if c.Upload != "" {
		if e.Uploads == nil {
			return "the handed-over file is not available"
		}
		data, err := e.Uploads.Get(c.Upload)
		if err != nil {
			return "the handed-over file is not available"
		}
		p.TorrentFile = data
	}
	q := e.Store.Q()
	reason := fmt.Sprintf("acquisition %d is still reported broken after a check; the same release is added again", a.ID)
	if err := e.audit(ctx, q, a, cfg.Name, "forget", reason, "requested", ""); err != nil {
		return "the audit could not be written"
	}
	outcome, errText := "ok", ""
	if ferr := b.Forget(ctx, JobID(a.JobID)); ferr != nil && !errors.Is(ferr, ErrNotFound) {
		outcome, errText = "error", ferr.Error()
	}
	if err := e.audit(ctx, q, a, cfg.Name, "forget", reason, outcome, errText); err != nil || outcome != "ok" {
		return "the stale entry could not be forgotten"
	}
	if _, err := b.Submit(ctx, p, cfg.Category); err != nil {
		if errors.Is(err, ErrNotCached) {
			return "the provider no longer has the release cached"
		}
		return "the same release could not be added again"
	}
	return ""
}
