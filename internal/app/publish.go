package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"

	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/store/db"
)

// ErrNoTargets reports that no storage root can hold link targets yet.
var ErrNoTargets = errors.New("no storage root can hold link targets; run an import first")

// PublishOptions controls one Publish.
type PublishOptions struct {
	// DryRun plans only: nothing changes on disk or in the database.
	DryRun bool
	// Force applies even when the plan removes more than a fifth of the
	// published links.
	Force bool
	// StepHook is passed to publish.Apply, for fault injection.
	StepHook func(publish.Step) error
}

// PublishOutcome is everything one Publish learned.
type PublishOutcome struct {
	Presentation db.Presentation
	// FromMode is the mode the presentation had before a conversion; ""
	// for a plain publish.
	FromMode  string
	Library   library.Report
	Plan      publish.Plan
	OpCounts  map[string]int
	Result    publish.Result
	Recovered int
	Mounts    map[string]string
}

// publisher builds the publisher of a presentation. Mount health, probed
// here, decides which link operations are withheld.
func (a *App) publisher(ctx context.Context, pres db.Presentation) (*publish.Publisher, map[string]string, error) {
	roots, err := a.Store.Q().ListStorageRoots(ctx)
	if err != nil {
		return nil, nil, err
	}
	mounts := map[string]string{}
	var allowed []string
	health := map[string]fsmeta.Health{} // by media path
	for _, r := range roots {
		if strings.HasPrefix(pres.RootPath+"/", r.MediaPath+"/") || strings.HasPrefix(r.MediaPath+"/", pres.RootPath+"/") {
			continue // the presentation root itself is never a target
		}
		allowed = append(allowed, r.MediaPath)
		h := fsmeta.HealthHealthy
		if r.Kind == "mount" {
			h = a.ProbeRoot(ctx, r).Health
			mounts[r.Name] = string(h)
		}
		health[r.MediaPath] = h
	}
	if len(allowed) == 0 {
		return nil, mounts, ErrNoTargets
	}
	pub, err := publish.New(publish.Config{Root: pres.RootPath, AllowedTargets: allowed, TargetHealthy: func(target string) fsmeta.Health {
		best, h := "", fsmeta.HealthError
		for mp, v := range health {
			if strings.HasPrefix(target, mp+"/") && len(mp) > len(best) {
				best, h = mp, v
			}
		}
		return h
	}})
	return pub, mounts, err
}

func (a *App) pubLock(presID int64) *sync.Mutex {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pubLocks[presID] == nil {
		a.pubLocks[presID] = &sync.Mutex{}
	}
	return a.pubLocks[presID]
}

// libraryInputs loads what the library planner reads for a presentation:
// the database, the episode counts of the datasets, the merged metadata,
// the cached images and, for a franchise presentation, the stored layout
// and the franchise of every anime.
func (a *App) libraryInputs(ctx context.Context, pres db.Presentation) (library.Inputs, error) {
	return a.libraryInputsFor(ctx, pres, true)
}

func (a *App) libraryInputsFor(ctx context.Context, pres db.Presentation, images bool) (library.Inputs, error) {
	// Episode counts from the datasets fix the zero padding; without
	// datasets the counts in the database are used.
	var last func(int) map[domain.EpKind]int
	data, _, err := a.Data(ctx)
	if err == nil {
		last = func(aid int) map[domain.EpKind]int {
			rec, _ := data.Index.Anime(aid)
			return rec.Last
		}
	} else if !errors.Is(err, datasets.ErrNoActive) {
		return library.Inputs{}, err
	}
	in, err := library.Load(ctx, a.Store, last)
	if err != nil {
		return in, err
	}
	if images {
		a.addPosters(ctx, &in)
	}
	ext, err := a.mergeExternal(ctx, &in, data)
	if err != nil {
		return in, err
	}
	if images {
		a.addImages(ctx, &in)
	}
	in.Mode = pres.Mode
	if pres.Mode != library.ModeFranchise {
		return in, nil
	}
	if pres.ID != 0 {
		if in.Layout, err = library.LoadLayout(ctx, a.Store, pres.ID); err != nil {
			return in, err
		}
	}
	groups, err := a.franchiseGroups(ctx, ext, data)
	if err != nil {
		return in, err
	}
	for i := range in.Anime {
		in.Anime[i].Group = groups[in.Anime[i].AID]
	}
	return in, nil
}

// Publish plans the tree of a presentation and, unless DryRun is set,
// recovers the journal, stores new folder names and applies the plan. One
// apply runs per presentation at a time.
func (a *App) Publish(ctx context.Context, pres db.Presentation, opts PublishOptions) (PublishOutcome, error) {
	out := PublishOutcome{Presentation: pres, OpCounts: map[string]int{}, Mounts: map[string]string{}}
	if !opts.DryRun {
		l := a.pubLock(pres.ID)
		l.Lock()
		defer l.Unlock()
	}
	in, err := a.libraryInputs(ctx, pres)
	if err != nil {
		return out, err
	}
	desired, lrep := library.Plan(in)
	out.Library = lrep

	pub, mounts, err := a.publisher(ctx, pres)
	if mounts != nil {
		out.Mounts = mounts
	}
	if err != nil {
		return out, err
	}
	journal := a.Store.Journal(ctx, pres.ID)
	if !opts.DryRun {
		rec, err := pub.Recover(ctx, journal)
		if err != nil {
			return out, fmt.Errorf("recover: %w", err)
		}
		out.Recovered = len(rec.Committed) + len(rec.Failed)
		if err := library.StoreFolderNames(ctx, a.Store, lrep.NewFolderNames); err != nil {
			return out, err
		}
		if err := library.StoreLayout(ctx, a.Store, pres.ID, lrep); err != nil {
			return out, err
		}
	}
	owned, err := a.Store.Owned(ctx, pres.ID)
	if err != nil {
		return out, err
	}
	plan, err := pub.Plan(ctx, desired, owned)
	if err != nil {
		return out, err
	}
	out.Plan = plan
	for _, op := range plan.Ops {
		out.OpCounts[string(op.Kind)]++
	}
	res, err := pub.Apply(ctx, plan, journal, publish.Options{DryRun: opts.DryRun, Force: opts.Force, StepHook: opts.StepHook})
	out.Result = res
	if err != nil {
		return out, err
	}
	if !opts.DryRun && res.Counts.Changed > 0 {
		if err := a.Store.Emit(ctx, a.Store.Q(), "publish.applied", map[string]any{"presentation": pres.Name, "ops": out.OpCounts,
			"result": res.Counts, "changed_dirs": ChangedRel(res)}); err != nil {
			return out, err
		}
	}
	return out, nil
}

// ChangedRel lists the changed directories of a result relative to the
// library root.
func ChangedRel(res publish.Result) []string {
	var out []string
	for _, d := range res.ChangedDirs {
		out = append(out, d.Rel)
	}
	return out
}

// RecoverAll settles the pending journal entries of every presentation. The
// server runs it at start-up before any job. A presentation that cannot be
// recovered is reported and skipped: Apply refuses to touch it while its
// journal has a pending entry.
func (a *App) RecoverAll(ctx context.Context) error {
	pres, err := a.Store.Q().ListPresentations(ctx)
	if err != nil {
		return err
	}
	for _, p := range pres {
		journal := a.Store.Journal(ctx, p.ID)
		pending, err := journal.Pending()
		if err != nil {
			return err
		}
		pub, _, err := a.publisher(ctx, p)
		if err != nil {
			if len(pending) > 0 || !errors.Is(err, ErrNoTargets) {
				a.Log.Error("cannot recover presentation", "presentation", p.Name, "pending_ops", len(pending), "error", err)
			}
			continue
		}
		rec, err := pub.Recover(ctx, journal)
		if err != nil {
			a.Log.Error("recover presentation", "presentation", p.Name, "error", err)
			continue
		}
		if n := len(rec.Committed) + len(rec.Failed) + len(rec.TempsRemoved); n > 0 {
			a.Log.Info("recovered presentation", "presentation", p.Name, "committed", len(rec.Committed), "failed", len(rec.Failed), "temps_removed", len(rec.TempsRemoved))
			if err := a.Store.Emit(ctx, a.Store.Q(), "publish.recovered", map[string]any{"presentation": p.Name,
				"committed": len(rec.Committed), "failed": len(rec.Failed), "temps_removed": len(rec.TempsRemoved)}); err != nil {
				return err
			}
		}
	}
	return nil
}

// scanDirs turns the changed directories of a publish into the directories
// to report to the media server. A directory that no longer exists cannot
// be scanned (the server rejects a missing path), so its nearest existing
// ancestor inside the presentation root is reported instead. Only metadata
// calls on Kura's own tree are made.
func (a *App) ScanDirs(ctx context.Context, root string, res publish.Result) []string {
	return a.scanDirs(ctx, root, res)
}

func (a *App) scanDirs(ctx context.Context, root string, res publish.Result) []string {
	set := map[string]struct{}{}
	for _, d := range res.ChangedDirs {
		dir := d.Abs
		for dir != root && strings.HasPrefix(dir, root+"/") {
			info, err := a.realFS.Lstat(ctx, dir)
			if err == nil && info.Type == fsmeta.TypeDir {
				break
			}
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				break
			}
			dir = filepath.Dir(dir)
		}
		set[dir] = struct{}{}
	}
	out := make([]string, 0, len(set))
	for d := range set {
		out = append(out, d)
	}
	return out
}
