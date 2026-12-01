package acquire

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path"

	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/store/db"
)

// ReconcileReport counts what a reconciliation pass changed.
type ReconcileReport struct {
	Checked            int `json:"checked"`
	Recovered          int `json:"recovered"`
	MountUnavailable   int `json:"mount_unavailable"`
	TempUnavailable    int `json:"temporarily_unavailable"`
	PermanentlyRemoved int `json:"permanently_removed"`
	AuthRestored       int `json:"auth_restored"`
}

// Reconcile compares what Kura believes with what is there, with metadata
// calls only.
//
// For each imported acquisition it probes the storage root its files live
// on. A root that is not healthy makes the acquisition mount_unavailable
// and says nothing about the files: an unmounted FUSE path looks exactly
// like a mass deletion. On a healthy root every file is stat'ed. A file
// that is missing once makes the acquisition temporarily_unavailable; a
// second consecutive pass that still misses it makes it permanently_removed
// and marks its assets missing, so the monitor wants the episodes again.
//
// An acquisition in auth_failure returns to the state it was in when its
// backend answers again. Acquisitions that wait for a replacement are
// settled, and removals that were requested and never answered are sent.
func (e *Engine) Reconcile(ctx context.Context) (ReconcileReport, error) {
	var rep ReconcileReport
	q := e.Store.Q()
	roots, err := q.ListStorageRoots(ctx)
	if err != nil {
		return rep, err
	}
	rootOf := map[int64]db.StorageRoot{}
	for _, r := range roots {
		rootOf[r.ID] = r
	}
	healthy := map[int64]bool{}
	probe := func(id int64) bool {
		if h, ok := healthy[id]; ok {
			return h
		}
		h := e.RootHealthy == nil || e.RootHealthy(ctx, id)
		healthy[id] = h
		return h
	}
	settle := map[int64]bool{}
	// Read every acquisition once, before anything is moved: one pass must
	// make one observation of each, and a pass that moved an acquisition
	// into the next state it reads would count the same missing file twice.
	byState := map[string][]db.Acquisition{}
	states := []string{StAvailable, StTempUnavailable, StMountUnavailable, StReplacementPending, StAuthFailure}
	for _, state := range states {
		list, err := q.ListAcquisitionsByState(ctx, state)
		if err != nil {
			return rep, err
		}
		byState[state] = list
	}
	for _, state := range states {
		for _, a := range byState[state] {
			if err := ctx.Err(); err != nil {
				return rep, err
			}
			switch state {
			case StReplacementPending:
				settle[a.AnidbAid] = true
				continue
			case StAuthFailure:
				if !a.BackendID.Valid || a.ResumeState == "" {
					continue
				}
				b, _, err := e.Backend(ctx, a.BackendID.Int64)
				if err != nil {
					continue
				}
				if _, err := b.Ping(ctx); err != nil {
					continue
				}
				resume := a.ResumeState
				if err := e.move(ctx, &a, resume, "backend_auth_restored", nil); err != nil && !errors.Is(err, ErrStale) && !errors.Is(err, ErrDuplicate) {
					return rep, err
				}
				rep.AuthRestored++
				e.wake(ctx, a.ID)
				continue
			}
			if a.ImportStep == "" {
				continue // not imported yet: Advance owns it
			}
			assets, err := q.ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: a.ID, Valid: true})
			if err != nil {
				return rep, err
			}
			rep.Checked++
			mountDown, missing := false, []db.MediaAsset{}
			var present []db.MediaAsset
			for _, as := range assets {
				if as.State == importer.StateRetired {
					continue
				}
				if !probe(as.StorageRootID) {
					mountDown = true
					break
				}
				_, err := e.FS.Stat(ctx, path.Join(rootOf[as.StorageRootID].Path, as.RelPath))
				switch {
				case err == nil:
					present = append(present, as)
				case errors.Is(err, fs.ErrNotExist):
					missing = append(missing, as)
				default:
					mountDown = true // a timeout or an I/O error is the mount, not the file
				}
				if mountDown {
					break
				}
			}
			now := e.Store.Now()
			switch {
			case mountDown:
				if a.State != StMountUnavailable {
					if err := e.move(ctx, &a, StMountUnavailable, "mount_probe_unhealthy", nil); err != nil && !errors.Is(err, ErrStale) {
						return rep, err
					}
					rep.MountUnavailable++
				}
			case len(missing) == 0:
				if a.MissingChecks != 0 {
					if err := q.SetAcquisitionMissingChecks(ctx, db.SetAcquisitionMissingChecksParams{MissingChecks: 0, UpdatedAt: now, ID: a.ID}); err != nil {
						return rep, err
					}
				}
				if a.State != StAvailable {
					if err := e.move(ctx, &a, StAvailable, "targets_present", nil); err != nil && !errors.Is(err, ErrStale) {
						return rep, err
					}
					rep.Recovered++
				}
				for _, as := range present {
					if as.State != importer.StateAvailable {
						if err := q.SetAssetState(ctx, db.SetAssetStateParams{State: importer.StateAvailable, LastSeenAt: now, ID: as.ID}); err != nil {
							return rep, err
						}
					}
				}
			default:
				checks := a.MissingChecks + 1
				if err := q.SetAcquisitionMissingChecks(ctx, db.SetAcquisitionMissingChecksParams{MissingChecks: checks, UpdatedAt: now, ID: a.ID}); err != nil {
					return rep, err
				}
				detail := map[string]any{"missing_files": len(missing), "consecutive_checks": checks, "first": path.Base(missing[0].RelPath)}
				if checks < 2 || a.State != StTempUnavailable {
					if a.State != StTempUnavailable {
						if err := e.move(ctx, &a, StTempUnavailable, "target_missing", detail); err != nil && !errors.Is(err, ErrStale) {
							return rep, err
						}
						rep.TempUnavailable++
					}
					continue
				}
				// Two consecutive observations on a healthy mount.
				err := e.Store.Tx(ctx, func(q *db.Queries) error {
					if err := e.transition(ctx, q, &a, StPermanentlyRemoved, "target_missing_twice", detail); err != nil {
						return err
					}
					for _, as := range missing {
						if as.State == importer.StateMissing {
							continue
						}
						if err := q.SetAssetState(ctx, db.SetAssetStateParams{State: importer.StateMissing, MissingSince: sql.NullString{String: now, Valid: true}, LastSeenAt: now, ID: as.ID}); err != nil {
							return err
						}
						if err := e.Store.Emit(ctx, q, "asset.changed", map[string]any{"asset_id": as.ID, "from": as.State, "to": importer.StateMissing, "size": as.Size}); err != nil {
							return err
						}
					}
					return nil
				})
				if err != nil && !errors.Is(err, ErrStale) {
					return rep, err
				}
				rep.PermanentlyRemoved++
			}
		}
	}
	for aid := range settle {
		if err := e.settle(ctx, int(aid)); err != nil {
			return rep, err
		}
	}
	return rep, e.runRemovals(ctx)
}
