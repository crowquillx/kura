package acquire

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"time"

	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// Causes written by a person's removal and by the stall timeout.
const (
	// CauseRemoved is the cause of the transition to retired that Remove
	// writes. It is what tells a removal a person asked for from the
	// retirement of a replaced acquisition.
	CauseRemoved = "removed"
	// CauseStalled is the cause of leaving a candidate whose backend job
	// made no progress within Settings.StallTimeout.
	CauseStalled = "stalled"
	// CauseUnresolvable is the cause of leaving a candidate whose job the
	// backend reported complete while its files did not appear on the
	// mount within Settings.ResolveTimeout.
	CauseUnresolvable = "unresolvable"
	// CauseRefusedByProvider is the cause of leaving a candidate that the
	// backend's provider refused Settings.RefusedAttempts times in a row.
	CauseRefusedByProvider = "refused_by_provider"
)

// RemoveOptions say what a removal does besides ending the acquisition.
type RemoveOptions struct {
	// Blocklist puts the acquisition's current release on the blocklist
	// until a person removes it, so that no search takes it again.
	Blocklist bool
	// Reason is recorded in the history, the blocklist and the audit.
	Reason string
}

// Backend content outcomes of a removal.
const (
	ContentNone      = "none"      // there was no backend job
	ContentKept      = "kept"      // Kura does not own the content, or something still references it
	ContentRemoved   = "removed"   // the backend deleted it
	ContentError     = "error"     // the backend was asked and answered with an error
	ContentRequested = "requested" // asked for; the call has no outcome yet
)

// RemoveResult reports what a removal did.
type RemoveResult struct {
	ID int64 `json:"id"`
	// From is the state the acquisition was in.
	From        string `json:"from"`
	Blocklisted bool   `json:"blocklisted"`
	// Cancelled: an unfinished backend job was cancelled through the API.
	Cancelled bool `json:"cancelled"`
	// AssetsRetired counts the imported files taken out of the library.
	AssetsRetired int `json:"assets_retired"`
	// Republished: the presentations were applied without those files.
	Republished  bool   `json:"republished"`
	PublishError string `json:"publish_error,omitempty"`
	// Content is what became of the content at the backend, with the
	// reason when it was kept or the call failed.
	Content       string `json:"content"`
	ContentDetail string `json:"content_detail,omitempty"`
	// MonitorID is the monitor the acquisition was made for, 0 for none.
	MonitorID int64 `json:"monitor_id,omitempty"`
}

// removedByPerson reports whether an acquisition was retired by Remove.
func (e *Engine) removedByPerson(ctx context.Context, id int64) bool {
	hist, err := e.Store.Q().ListAcquisitionHistory(ctx, id)
	if err != nil {
		return false
	}
	for i := len(hist) - 1; i >= 0; i-- {
		if hist[i].ToState == StRetired {
			return hist[i].Cause == CauseRemoved
		}
	}
	return false
}

// lastRemoval returns the newest audit row of a removal of an acquisition.
func (e *Engine) lastRemoval(ctx context.Context, id int64) (db.BackendAudit, bool) {
	rows, err := e.Store.Q().ListBackendAuditOfAcquisition(ctx, sql.NullInt64{Int64: id, Valid: true})
	if err != nil {
		return db.BackendAudit{}, false
	}
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].Action == "remove" {
			return rows[i], true
		}
	}
	return db.BackendAudit{}, false
}

// stillUsed reports whether the content of a removed acquisition is still
// needed: a published link points at one of its files (the presentations
// were not applied since), or another library item holds the same release.
// Another live acquisition of the same release is found by referenced.
func (e *Engine) stillUsed(ctx context.Context, a db.Acquisition) (bool, string, error) {
	q := e.Store.Q()
	targets, err := e.assetTargets(ctx, a.ID)
	if err != nil {
		return false, "", err
	}
	for _, t := range targets {
		n, err := q.CountPublishedLinksTo(ctx, t)
		if err != nil {
			return false, "", err
		}
		if n > 0 {
			return true, "a published link still points at " + path.Base(t) + "; publish, then remove again", nil
		}
	}
	if a.InfoHash != "" {
		n, err := q.CountOtherAssetsWithHash(ctx, db.CountOtherAssetsWithHashParams{InfoHash: a.InfoHash, AcquisitionID: sql.NullInt64{Int64: a.ID, Valid: true}})
		if err != nil {
			return false, "", err
		}
		if n > 0 {
			return true, "another library item holds the same release", nil
		}
	}
	return false, "", nil
}

// retireAssets retires the assets of an acquisition in the caller's
// transaction. A retired asset is in no plan of the publisher and counts for
// no episode; only a person brings one back.
func (e *Engine) retireAssets(ctx context.Context, q *db.Queries, id int64) (int, error) {
	assets, err := q.ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: id, Valid: true})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, as := range assets {
		if as.State == importer.StateRetired {
			continue
		}
		if err := q.SetAssetState(ctx, db.SetAssetStateParams{State: importer.StateRetired, LastSeenAt: e.Store.Now(), ID: as.ID}); err != nil {
			return n, err
		}
		if err := e.Store.Emit(ctx, q, "asset.changed", map[string]any{"asset_id": as.ID, "from": as.State, "to": importer.StateRetired, "size": as.Size}); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// cancelAtBackend asks the backend to stop an unfinished managed job, with
// an audit row before and after. It reports whether the call was made and
// succeeded.
func (e *Engine) cancelAtBackend(ctx context.Context, a db.Acquisition, reason string) (bool, error) {
	if a.JobID == "" || !a.BackendID.Valid || a.Ownership != Managed {
		return false, nil
	}
	b, cfg, err := e.Backend(ctx, a.BackendID.Int64)
	if err != nil {
		return false, nil
	}
	if err := e.audit(ctx, e.Store.Q(), a, cfg.Name, "cancel", reason, "requested", ""); err != nil {
		return false, err
	}
	outcome, errText := "ok", ""
	if cerr := b.Cancel(ctx, JobID(a.JobID)); cerr != nil {
		outcome, errText = "error", cerr.Error()
	}
	return outcome == "ok", e.audit(ctx, e.Store.Q(), a, cfg.Name, "cancel", reason, outcome, errText)
}

// Remove ends an acquisition for good, whatever state it is in, because a
// person asked: a wrong release, a failed one that should not stay in the
// list as retryable, or one that hangs at its backend.
//
//   - With Blocklist, its current release goes on the blocklist first.
//   - An unfinished managed job is cancelled at its backend.
//   - The acquisition becomes retired with cause "removed", which frees its
//     episodes for another grab, and the files it imported are retired: the
//     publisher plans without them, so a link moves to another asset of the
//     same episode or goes away. With automatic publishing on that happens
//     here; otherwise at the next publish.
//   - The backend is asked to delete the content only for a managed
//     acquisition, only through its API, and only when nothing uses it any
//     more: no published link points at its files, no other library item
//     and no other live acquisition holds the same release. An explicit
//     removal does not need acquire.remove_replaced, which is about
//     replaced acquisitions only. Kura removes nothing under a mount itself.
//
// Every backend call has its audit rows. Remove may be repeated on an
// acquisition it already removed whose content was kept or whose backend
// call failed: it then asks the backend again.
func (e *Engine) Remove(ctx context.Context, id int64, opt RemoveOptions) (RemoveResult, error) {
	e.Settings.defaults()
	res := RemoveResult{ID: id, Content: ContentNone}
	a, err := e.Store.Q().GetAcquisition(ctx, id)
	if err != nil {
		return res, err
	}
	res.From = a.State
	if a.MonitorID.Valid {
		res.MonitorID = a.MonitorID.Int64
	}
	reason := opt.Reason
	if reason == "" {
		reason = "removed by a person"
	}
	removable := a.Ownership == Managed && a.BackendID.Valid && a.JobID != ""
	backendName := ""
	if a.BackendID.Valid {
		if row, err := e.Store.Q().GetBackend(ctx, a.BackendID.Int64); err == nil {
			backendName = row.Name
		}
	}
	if a.State == StRetired {
		last, asked := e.lastRemoval(ctx, id)
		switch {
		case !e.removedByPerson(ctx, id):
			return res, fmt.Errorf("%w: it is retired already", ErrNotAllowed)
		case opt.Blocklist:
			return res, fmt.Errorf("%w: it was removed already; add its release to the blocklist from the blocklist page", ErrNotAllowed)
		case !removable || (asked && (last.Outcome == "ok" || last.Outcome == "requested")):
			return res, fmt.Errorf("%w: it was removed already", ErrNotAllowed)
		}
		if err := e.audit(ctx, e.Store.Q(), a, backendName, "remove", reason, "requested", ""); err != nil {
			return res, err
		}
		if err := e.runRemovals(ctx); err != nil {
			return res, err
		}
		e.contentOutcome(ctx, a, &res)
		return res, nil
	}
	cands := e.decodeCandidates(a.Candidates)
	if opt.Blocklist {
		if int(a.CandidateIndex) >= len(cands) {
			return res, fmt.Errorf("%w: it has no release to blocklist", ErrNotAllowed)
		}
		if err := e.Store.Tx(ctx, func(q *db.Queries) error { return e.block(ctx, q, cands[a.CandidateIndex], a.ID, "manual", reason, 0) }); err != nil {
			return res, err
		}
		res.Blocklisted = true
	}
	if (InFlight(a.State) || (a.State == StAuthFailure && InFlight(a.ResumeState))) && !e.removalEndsJob(ctx, a, removable) {
		if res.Cancelled, err = e.cancelAtBackend(ctx, a, reason); err != nil {
			return res, err
		}
	}
	targets, err := e.assetTargets(ctx, a.ID)
	if err != nil {
		return res, err
	}
	err = e.Store.Tx(ctx, func(q *db.Queries) error {
		detail := map[string]any{"reason": reason, "content": "kept at the backend"}
		if removable {
			detail["content"] = "removal requested from the backend"
		}
		if err := e.transition(ctx, q, &a, StRetired, CauseRemoved, detail); err != nil {
			return err
		}
		n, err := e.retireAssets(ctx, q, a.ID)
		if err != nil {
			return err
		}
		res.AssetsRetired = n
		if removable {
			return e.audit(ctx, q, a, backendName, "remove", reason, "requested", "")
		}
		return nil
	})
	if errors.Is(err, ErrStale) {
		return res, fmt.Errorf("%w: it changed state meanwhile; try again", ErrNotAllowed)
	}
	if err != nil {
		return res, err
	}
	if res.AssetsRetired > 0 && e.PublishAuto != nil && e.PublishAuto(ctx) {
		publish := e.Publish
		if e.Republish != nil {
			publish = func(ctx context.Context) error { return e.Republish(ctx, targets) }
		}
		if publish != nil {
			if perr := publish(ctx); perr != nil {
				// The removal stands. The links are corrected by the next
				// publish, and the content stays at the backend until then.
				res.PublishError = perr.Error()
				e.log().Warn("publish after a removal", "acquisition_id", id, "error", perr)
			} else {
				res.Republished = true
			}
		}
	}
	// settle returns what this acquisition was replacing to available and
	// performs the removal that was requested above.
	if err := e.settle(ctx, int(a.AnidbAid)); err != nil {
		return res, err
	}
	e.contentOutcome(ctx, a, &res)
	return res, nil
}

// removalEndsJob reports whether the removal that follows will end an
// unfinished job by itself, so that it must not be cancelled first. On
// Decypharr a cancel deletes the queue entry, and the queue entry is what
// names the provider torrents of a job that has not finished: removed
// first, the torrent stayed on the provider account (seen on a running
// Decypharr on 2026-12-05, where the removal after a cancel answered 500).
// It holds when the content will be removed: a managed job, a backend that
// can remove content, and nothing that uses the release.
func (e *Engine) removalEndsJob(ctx context.Context, a db.Acquisition, removable bool) bool {
	if !removable {
		return false
	}
	b, _, err := e.Backend(ctx, a.BackendID.Int64)
	if err != nil || !b.Capabilities().RemoveContent {
		return false
	}
	if ref, _, err := e.referenced(ctx, a); err != nil || ref {
		return false
	}
	if used, _, err := e.stillUsed(ctx, a); err != nil || used {
		return false
	}
	return true
}

// contentOutcome fills in what the audit says became of the content.
func (e *Engine) contentOutcome(ctx context.Context, a db.Acquisition, res *RemoveResult) {
	last, ok := e.lastRemoval(ctx, a.ID)
	switch {
	case !ok && a.JobID == "":
		res.Content = ContentNone
	case !ok:
		res.Content, res.ContentDetail = ContentKept, "the acquisition is external; Kura only reads it"
	case last.Outcome == "ok":
		res.Content, res.ContentDetail = ContentRemoved, last.Error
	case last.Outcome == "refused":
		res.Content, res.ContentDetail = ContentKept, last.Error
	case last.Outcome == "error":
		res.Content, res.ContentDetail = ContentError, last.Error
	default:
		res.Content = ContentRequested
	}
}

// stalled reports whether a backend job's progress has not changed for
// longer than the stall timeout, however far it came: a download stuck at
// 40 % is as stuck as one at 0 %. The clock starts when the backend accepted
// the job and starts again whenever the reported progress changes; the
// progress and the time it was first seen are stored with the acquisition,
// so the clock survives a restart.
func (e *Engine) stalled(ctx context.Context, a db.Acquisition, st Status) (bool, time.Duration, error) {
	now := e.Store.Clock()
	start := a.ProgressAt
	if start == "" {
		start = e.submittedAt(ctx, a) // a row from before progress was stored
	}
	q := e.Store.Q()
	switch {
	case a.Progress >= 0 && st.Progress != a.Progress:
		// It moved: the clock starts again.
		start = store.FormatTime(now)
		if err := q.SetAcquisitionProgress(ctx, db.SetAcquisitionProgressParams{Progress: st.Progress, ProgressAt: start, ID: a.ID}); err != nil {
			return false, 0, err
		}
	case a.Progress < 0 || a.ProgressAt == "":
		// The first report since the submission.
		if start == "" {
			start = store.FormatTime(now)
		}
		if err := q.SetAcquisitionProgress(ctx, db.SetAcquisitionProgressParams{Progress: st.Progress, ProgressAt: start, ID: a.ID}); err != nil {
			return false, 0, err
		}
	}
	if e.Settings.StallTimeout <= 0 {
		return false, 0, nil
	}
	at, err := store.ParseTime(start)
	if err != nil {
		return false, 0, nil
	}
	age := now.Sub(at)
	return age >= e.Settings.StallTimeout, age, nil
}

// submittedAt returns when the current candidate was accepted by its
// backend, from the history; "" when no submission is recorded.
func (e *Engine) submittedAt(ctx context.Context, a db.Acquisition) string {
	hist, err := e.Store.Q().ListAcquisitionHistory(ctx, a.ID)
	if err != nil {
		return ""
	}
	for i := len(hist) - 1; i >= 0; i-- {
		if hist[i].ToState == StSubmitted {
			return hist[i].Ts
		}
	}
	return ""
}
