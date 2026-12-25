package acquire

import (
	"context"
	"database/sql"
	"errors"
	"path"

	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/store"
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
	// BackendBroken counts acquisitions moved to temporarily_unavailable
	// because their backend reports them broken; BackendReports the
	// backends whose health report was read in this pass.
	BackendBroken  int `json:"backend_reports_broken"`
	BackendReports int `json:"backend_health_reports"`
	// RemovedRechecked counts permanently_removed acquisitions looked at
	// again in this pass; RemovedRecovered those whose files were back,
	// RemovedRetired those nothing referenced any more.
	RemovedRechecked int `json:"removed_rechecked"`
	RemovedRecovered int `json:"removed_recovered"`
	RemovedRetired   int `json:"removed_retired"`
	// BrakedRoots counts the storage roots on which too many acquisitions
	// missed files at once; BrakeHeld the acquisitions whose missing files
	// were not counted against them in this pass because of it.
	BrakedRoots int `json:"braked_roots"`
	BrakeHeld   int `json:"brake_held"`
	// Listings counts the backend job lists read (one per backend that
	// submits jobs); DirReads the folders listed; Stats the files stat'ed
	// one by one, for acquisitions without a listing.
	// BrokenChecks counts the checks Kura asked a backend for on an entry
	// it kept reporting broken past acquire.broken_grace_hours;
	// BrokenReadded the releases added again in place; BrokenReplace the
	// acquisitions whose episodes are wanted again because the entry stayed
	// broken.
	BrokenChecks  int `json:"broken_checks"`
	BrokenReadded int `json:"broken_readded"`
	BrokenReplace int `json:"broken_replace"`
	// SearchesQueued counts the monitor searches queued at once because
	// files were confirmed lost, instead of waiting for the schedule.
	SearchesQueued int `json:"searches_queued"`
	Listings       int `json:"listings"`
	DirReads       int `json:"dir_reads"`
	Stats          int `json:"stats"`
}

// brakeMinimum is the least number of acquisitions of one root that must
// miss files in one pass before the brake can trip: one or two missing
// files are an ordinary loss, not a mount that lies.
const brakeMinimum = 3

// seen is one acquisition's files and what this pass saw of them.
type seen struct {
	assets []db.MediaAsset
	obs    observation
	roots  []int64
}

// authRestored reports whether an acquisition in auth_failure can go on:
// the backend it needs next accepts its credential. An acquisition stopped
// before a submission has no backend recorded; the one that refused is the
// one the submission would choose again.
func (e *Engine) authRestored(ctx context.Context, a db.Acquisition) (bool, error) {
	id := a.BackendID
	cands := e.decodeCandidates(a.Candidates)
	switch a.ResumeState {
	case "":
		return false, nil
	case StSearching:
		if int(a.CandidateIndex) >= len(cands) {
			return true, nil // nothing left to submit
		}
		rows, err := e.backendsFor(ctx, cands[a.CandidateIndex].Protocol, false, e.profileOf(ctx, a.ProfileID))
		if err != nil || len(rows) == 0 {
			return false, err
		}
		id = store.NullInt(rows[0].ID)
	case StNotCached:
		choices, err := e.uncachedChoices(ctx, a, cands)
		if err != nil {
			return false, err
		}
		if len(choices) == 0 {
			return true, nil // no uncached download any more: the next candidate
		}
		id = store.NullInt(choices[0].backend.ID)
	}
	if !id.Valid {
		return false, nil
	}
	b, _, err := e.Backend(ctx, id.Int64)
	if err != nil {
		return false, nil
	}
	_, err = b.Ping(ctx)
	return err == nil, nil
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
// A backend that publishes the health of its entries (Decypharr's repair
// worker) is asked once per pass, with one GET. An acquisition whose info
// hash it lists as broken becomes temporarily_unavailable with the cause
// backend_reports_broken while its files are still on the mount, without
// waiting for a stat to fail: the backend knows before the mount shows it.
// It returns to available only when the backend no longer lists it and its
// files are there. A report that could not be read concludes nothing: an
// available acquisition stays available, and one the backend had reported
// broken stays where it is. The report never makes an acquisition
// permanently_removed and never marks an asset missing; only two missing
// observations on a healthy mount do that. A report that stays past
// Settings.BrokenGrace leads to a recheck at the backend, a re-add of the
// same release, and at last a replacement (stepBroken); the link stays on
// the broken file until the replacement is imported.
//
// Before anything moves, every imported acquisition is observed. When more
// than Settings.MissingBrake of a storage root's acquisitions (and at least
// brakeMinimum of them) miss files in the same pass, the root is probed
// again: a restart of the backend, a changed folder layout or a partial
// listing looks exactly like a mass deletion, and two such passes would
// otherwise make every acquisition permanently_removed. Still unhealthy:
// the usual mount_unavailable. Healthy: the root is braked for this pass;
// its missing files count against no acquisition (no transition toward
// removal, no missing check), and an acquisition.reconcile_braked event
// says so. Acquisitions whose files are there are handled as usual.
//
// A permanently_removed acquisition is looked at again every
// Settings.RemovedRecheck (recheckRemoved): back to available when its
// files are there again, retired when nothing references it any more.
//
// An acquisition in auth_failure returns to the state it was in when its
// backend answers again. Acquisitions that wait for a replacement are
// settled, and removals that were requested and never answered are sent.
func (e *Engine) Reconcile(ctx context.Context) (ReconcileReport, error) {
	var rep ReconcileReport
	q := e.Store.Q()
	rootOf, err := rootsByID(ctx, q)
	if err != nil {
		return rep, err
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
	states := []string{StAvailable, StTempUnavailable, StMountUnavailable, StReplacementPending, StAuthFailure, StPermanentlyRemoved}
	for _, state := range states {
		list, err := q.ListAcquisitionsByState(ctx, state)
		if err != nil {
			return rep, err
		}
		byState[state] = list
	}
	// One question per backend that publishes health, for the acquisitions
	// whose files Kura holds.
	asked := map[int64]bool{}
	var backendIDs []int64
	for _, state := range []string{StAvailable, StTempUnavailable} {
		for _, a := range byState[state] {
			if a.ImportStep != "" && a.BackendID.Valid && a.InfoHash != "" && !asked[a.BackendID.Int64] {
				asked[a.BackendID.Int64] = true
				backendIDs = append(backendIDs, a.BackendID.Int64)
			}
		}
	}
	broken := e.pollBroken(ctx, backendIDs)
	// One job list per backend that submits jobs, then one ReadDir per
	// folder; a Stat per file only where no listing was read.
	listed := map[int64]bool{}
	var listIDs []int64
	for _, state := range []string{StAvailable, StTempUnavailable, StMountUnavailable, StPermanentlyRemoved} {
		for _, a := range byState[state] {
			if a.ImportStep != "" && a.BackendID.Valid && !listed[a.BackendID.Int64] {
				listed[a.BackendID.Int64] = true
				listIDs = append(listIDs, a.BackendID.Int64)
			}
		}
	}
	listings := e.pollListings(ctx, listIDs, &rep)
	observe := e.dirObserve(ctx, probe, rootOf, listings, e.statObserve(ctx, probe, rootOf, &rep), &rep)
	// Observe first, decide after: the brake needs the whole pass.
	seenOf := map[int64]seen{}
	checkedBy, missingBy := map[int64]int{}, map[int64]int{}
	for _, state := range []string{StAvailable, StTempUnavailable, StMountUnavailable} {
		for _, a := range byState[state] {
			if a.ImportStep == "" {
				continue
			}
			assets, err := q.ListAssetsOfAcquisition(ctx, sql.NullInt64{Int64: a.ID, Valid: true})
			if err != nil {
				return rep, err
			}
			s := seen{assets: assets, obs: observe(a, assets)}
			has := map[int64]bool{}
			for _, as := range assets {
				if as.State != importer.StateRetired && !has[as.StorageRootID] {
					has[as.StorageRootID] = true
					s.roots = append(s.roots, as.StorageRootID)
				}
			}
			for _, r := range s.roots {
				checkedBy[r]++
				if !s.obs.mountDown && len(s.obs.missing) > 0 {
					missingBy[r]++
				}
			}
			seenOf[a.ID] = s
		}
	}
	braked := map[int64]bool{}
	for r, n := range missingBy {
		if e.Settings.MissingBrake <= 0 || n < brakeMinimum || float64(n) <= e.Settings.MissingBrake*float64(checkedBy[r]) {
			continue
		}
		// Ask the mount again, past this pass's cache.
		if e.RootHealthy != nil && !e.RootHealthy(ctx, r) {
			healthy[r] = false
			for id, s := range seenOf {
				for _, sr := range s.roots {
					if sr == r {
						s.obs = observation{mountDown: true}
						seenOf[id] = s
					}
				}
			}
			continue
		}
		braked[r] = true
		rep.BrakedRoots++
		e.log().Warn("reconciliation braked: too many acquisitions of one storage root miss files at once; treated as a mount or backend problem",
			"root", rootOf[r].Name, "missing", n, "checked", checkedBy[r])
		if err := e.Store.Emit(ctx, q, "acquisition.reconcile_braked", map[string]any{"root_id": r, "root": rootOf[r].Name, "missing": n,
			"checked": checkedBy[r], "share": e.Settings.MissingBrake}); err != nil {
			return rep, err
		}
	}
	rep.BackendReports = broken.reports
	// lastCause is why an acquisition is in its present state.
	lastCause := func(id int64) string {
		hist, err := q.ListAcquisitionHistory(ctx, id)
		if err != nil || len(hist) == 0 {
			return ""
		}
		return hist[len(hist)-1].Cause
	}
	for _, state := range states {
		for _, a := range byState[state] {
			if err := ctx.Err(); err != nil {
				return rep, err
			}
			switch state {
			case StPermanentlyRemoved:
				if err := e.recheckRemoved(ctx, a, observe, &rep); err != nil {
					return rep, err
				}
				continue
			case StReplacementPending:
				settle[a.AnidbAid] = true
				continue
			case StAuthFailure:
				if back, err := e.authRestored(ctx, a); err != nil {
					return rep, err
				} else if !back {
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
			s := seenOf[a.ID]
			rep.Checked++
			mountDown, missing, present := s.obs.mountDown, s.obs.missing, s.obs.present
			held := false
			for _, r := range s.roots {
				held = held || braked[r]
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
				// Every file is on the mount. What does the backend say?
				names := make([]string, 0, len(present))
				for _, as := range present {
					names = append(names, as.RelPath)
				}
				files, isBroken := broken.brokenFor(a.BackendID.Int64, a.InfoHash, names)
				cause := "targets_present"
				reported := a.State == StTempUnavailable && lastCause(a.ID) == CauseBackendBroken
				switch {
				case isBroken && a.State == StAvailable:
					detail := map[string]any{"backend_id": a.BackendID.Int64, "broken_files": len(files)}
					var assetIDs []int64
					hit := map[string]BrokenFile{}
					for _, f := range files {
						hit[path.Base(f.Name)] = f
					}
					err := e.Store.Tx(ctx, func(q *db.Queries) error {
						if err := e.transition(ctx, q, &a, StTempUnavailable, CauseBackendBroken, detail); err != nil {
							return err
						}
						for _, as := range present {
							f, named := hit[path.Base(as.RelPath)]
							if len(files) > 0 && !named {
								continue // the report singles out other files of the entry
							}
							assetIDs = append(assetIDs, as.ID)
							if err := e.Store.Emit(ctx, q, "asset.backend_broken", map[string]any{"asset_id": as.ID, "acquisition_id": a.ID,
								"backend_id": a.BackendID.Int64, "file": path.Base(as.RelPath), "reason": f.Reason}); err != nil {
								return err
							}
						}
						return nil
					})
					if err != nil && !errors.Is(err, ErrStale) {
						return rep, err
					}
					rep.BackendBroken++
					rep.TempUnavailable++
					continue
				case isBroken && reported:
					// Still reported broken: it stays where it is, and after
					// the grace period Kura asks again and then acts.
					hist, err := q.ListAcquisitionHistory(ctx, a.ID)
					if err != nil {
						return rep, err
					}
					since, _ := store.ParseTime(hist[len(hist)-1].Ts)
					if err := e.stepBroken(ctx, a, broken.entryName(a.BackendID.Int64, a.InfoHash), since, &rep); err != nil {
						return rep, err
					}
					continue
				case isBroken:
					continue // still reported broken: it stays where it is
				case reported && broken.unknown[a.BackendID.Int64]:
					continue // the report could not be read: not cleared, as far as Kura knows
				case reported:
					cause = CauseBackendCleared
				}
				if a.State != StAvailable {
					if err := e.move(ctx, &a, StAvailable, cause, nil); err != nil && !errors.Is(err, ErrStale) {
						return rep, err
					}
					rep.Recovered++
				}
				if a.BrokenStep != BrokenNone && !isBroken && !broken.unknown[a.BackendID.Int64] {
					// The backend no longer reports it broken: whatever Kura
					// did about it is over.
					if err := q.SetAcquisitionBrokenStep(ctx, db.SetAcquisitionBrokenStepParams{BrokenStep: BrokenNone, BrokenStepAt: "", ID: a.ID}); err != nil {
						return rep, err
					}
				}
				for _, as := range present {
					if as.State != importer.StateAvailable {
						if err := q.SetAssetState(ctx, db.SetAssetStateParams{State: importer.StateAvailable, LastSeenAt: now, ID: as.ID}); err != nil {
							return rep, err
						}
					}
				}
			case held:
				rep.BrakeHeld++ // the root is braked: this miss counts against nothing
			default:
				checks := a.MissingChecks + 1
				if err := q.SetAcquisitionMissingChecks(ctx, db.SetAcquisitionMissingChecksParams{MissingChecks: checks, UpdatedAt: now, ID: a.ID}); err != nil {
					return rep, err
				}
				detail := map[string]any{"missing_files": len(missing), "consecutive_checks": checks, "first": path.Base(missing[0].RelPath)}
				if s.obs.job != "" {
					detail["backend_job"] = string(s.obs.job) // what the backend's listing said; evidence only
				}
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
				if err == nil {
					e.searchSoon(ctx, a, &rep)
				}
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
