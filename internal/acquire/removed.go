package acquire

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path"

	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

// Causes of the ways out of permanently_removed.
const (
	// CauseTargetsBack: every file of the acquisition was seen again on a
	// healthy mount. A provider outage longer than two reconciliation
	// passes ends here instead of losing the files for good.
	CauseTargetsBack = "targets_present_again"
	// CauseRemovedAndReplaced: nothing references the acquisition any more;
	// its episodes are held by other files.
	CauseRemovedAndReplaced = "removed_and_replaced"
)

// recheckRemoved looks again, at most every Settings.RemovedRecheck, for the
// files of a permanently_removed acquisition.
//
//   - Nothing references it any more (another file holds each of its
//     episodes and no link points at its files, or a re-grab of the same
//     release took its files over): it is retired, like a replaced
//     acquisition.
//   - Its mount is not healthy, or a call fails for another reason than
//     "not there": nothing is concluded and nothing is recorded.
//   - Every file is there again: it goes back to available and its assets
//     with it, unless another live acquisition holds the same release (a
//     re-grab is on its way and will take the files over).
//   - Otherwise the check is recorded (missing_checks, updated_at) and the
//     next one waits for the interval.
//
// observe is the observation Reconcile makes of every other acquisition.
func (e *Engine) recheckRemoved(ctx context.Context, a db.Acquisition, observe func(db.Acquisition, []db.MediaAsset) observation, rep *ReconcileReport) error {
	if e.Settings.RemovedRecheck <= 0 || a.ImportStep == "" {
		return nil
	}
	q := e.Store.Q()
	if last, err := store.ParseTime(a.UpdatedAt); err == nil && e.Store.Clock().Sub(last) < e.Settings.RemovedRecheck {
		return nil
	}
	rep.RemovedRechecked++
	assets, err := q.ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: a.ID, Valid: true})
	if err != nil {
		return err
	}
	live := 0
	for _, as := range assets {
		if as.State != importer.StateRetired {
			live++
		}
	}
	ref := false
	if live > 0 {
		// With no file left (a re-grab of the same release took them over)
		// there is nothing to look for. Retiring it then never removes
		// content at the backend: runRemovals asks referenced again, which
		// sees the live acquisition of the same release.
		if ref, _, err = e.referenced(ctx, a); err != nil {
			return err
		}
	}
	if !ref {
		if err := e.retire(ctx, a, CauseRemovedAndReplaced); err != nil && !errors.Is(err, ErrStale) {
			return err
		}
		rep.RemovedRetired++
		return nil
	}
	obs := observe(a, assets)
	now := e.Store.Now()
	touch := func() error {
		return q.SetAcquisitionMissingChecks(ctx, db.SetAcquisitionMissingChecksParams{MissingChecks: a.MissingChecks + 1, UpdatedAt: now, ID: a.ID})
	}
	switch {
	case obs.mountDown:
		return nil // nothing can be said; the next pass asks again
	case len(obs.missing) > 0 || len(obs.present) == 0:
		return touch()
	}
	if other, _, err := e.sameReleaseLive(ctx, a); err != nil {
		return err
	} else if other {
		return touch()
	}
	err = e.Store.Tx(ctx, func(q *db.Queries) error {
		if err := e.transition(ctx, q, &a, StAvailable, CauseTargetsBack, map[string]any{"files": len(obs.present), "checks": a.MissingChecks}); err != nil {
			return err
		}
		if err := q.SetAcquisitionMissingChecks(ctx, db.SetAcquisitionMissingChecksParams{MissingChecks: 0, UpdatedAt: now, ID: a.ID}); err != nil {
			return err
		}
		for _, as := range obs.present {
			if as.State == importer.StateAvailable {
				continue
			}
			if err := q.SetAssetState(ctx, db.SetAssetStateParams{State: importer.StateAvailable, LastSeenAt: now, ID: as.ID}); err != nil {
				return err
			}
			if err := e.Store.Emit(ctx, q, "asset.changed", map[string]any{"asset_id": as.ID, "from": as.State, "to": importer.StateAvailable, "size": as.Size}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, ErrStale) {
		return err
	}
	if err == nil {
		rep.Recovered++
		rep.RemovedRecovered++
	}
	return nil
}

// observation is what one reconciliation pass saw of an acquisition's
// files.
type observation struct {
	// mountDown: a mount was not healthy, or a call failed for another
	// reason than "not there". Nothing is concluded about the files.
	mountDown bool
	present   []db.MediaAsset
	missing   []db.MediaAsset
	// job is the state of the acquisition's job in its backend's listing
	// ("" when none was read; gone when the listing does not hold it).
	// Evidence only: it never decides presence.
	job State
}

// statObserve observes files with one Stat each, the root probed first. It
// is the fallback of dirObserve for acquisitions without a backend listing
// (a manual directory, a backend that could not be asked).
func (e *Engine) statObserve(ctx context.Context, probe func(int64) bool, rootOf map[int64]db.StorageRoot, rep *ReconcileReport) func(db.Acquisition, []db.MediaAsset) observation {
	return func(_ db.Acquisition, assets []db.MediaAsset) observation {
		var o observation
		for _, as := range assets {
			if as.State == importer.StateRetired {
				continue
			}
			if !probe(as.StorageRootID) {
				return observation{mountDown: true}
			}
			_, err := e.FS.Stat(ctx, path.Join(rootOf[as.StorageRootID].Path, as.RelPath))
			rep.Stats++
			switch {
			case err == nil:
				o.present = append(o.present, as)
			case errors.Is(err, fs.ErrNotExist):
				o.missing = append(o.missing, as)
			default:
				return observation{mountDown: true} // a timeout or an I/O error is the mount, not the file
			}
		}
		return o
	}
}
