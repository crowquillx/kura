package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/domain"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/store"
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
	// ExpectedRemovals is passed to publish.Options: links a person asked
	// to take away do not count against the removal gate.
	ExpectedRemovals int
	// WholePlanGate is passed to publish.Options: the removal gate refuses
	// the whole plan instead of the removals alone. A conversion sets it.
	WholePlanGate bool
	// StepHook is passed to publish.Apply, for fault injection.
	StepHook func(publish.Step) error
	// Layout, with DryRun, plans against this layout instead of the stored
	// one: the preview of a layout action. It is ignored without DryRun.
	Layout *library.Layout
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

// overlaps reports whether two clean absolute paths are the same or one
// lies beneath the other, by whole components.
func overlaps(a, b string) bool {
	return a == b || strings.HasPrefix(a+"/", b+"/") || strings.HasPrefix(b+"/", a+"/")
}

// RootOverlap says how a presentation root and a storage root overlap, and
// which field of the storage root ("path" or "media_path") does; "" when
// they do not. Each comparison stays in one namespace: the
// presentation root, where Kura writes, against the storage root's path as
// Kura sees it, which must never be written under; and, because published
// links point at media paths, against the storage root's media path, so
// that no link points into the published tree itself.
func RootOverlap(presRoot string, r db.StorageRoot) (field, why string) {
	switch {
	case overlaps(presRoot, r.Path):
		return "path", fmt.Sprintf("the presentation root %s overlaps storage root %q at %s: Kura would write inside a storage root", presRoot, r.Name, r.Path)
	case r.MediaPath != "" && overlaps(presRoot, r.MediaPath):
		return "media_path", fmt.Sprintf("the presentation root %s overlaps the media path %s of storage root %q: links would point into the published tree", presRoot, r.MediaPath, r.Name)
	}
	return "", ""
}

// publisher builds the publisher of a presentation. Mount health, probed
// here, decides which link operations are withheld. A storage root that
// overlaps the presentation root is a configuration error: it is refused,
// never skipped, so that the problem is seen.
func (a *App) publisher(ctx context.Context, pres db.Presentation) (*publish.Publisher, map[string]string, error) {
	roots, err := a.Store.Q().ListStorageRoots(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, r := range roots {
		if _, why := RootOverlap(pres.RootPath, r); why != "" {
			return nil, nil, fmt.Errorf("%w: %s", publish.ErrConfig, why)
		}
	}
	mounts := map[string]string{}
	var allowed []string
	health := map[string]fsmeta.Health{} // by media path
	for _, r := range roots {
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
	groups, err := a.franchiseGroups(ctx, a.Store.Q(), ext, data)
	if err != nil {
		return in, err
	}
	// What show ID mode "tmdb" reads: the TMDB series of each anime, and
	// whether a reference library holds its franchise.
	in.ShowIDMode = pres.ShowIDMode
	in.SeasonOrder, in.TargetHealthy = pres.SeasonOrder, a.lazyTargetHealth(ctx, pres)
	var owned *library.OwnershipIndex
	if entries, err := a.referenceEntries(ctx, a.Store.Q()); err != nil {
		return in, err
	} else if len(entries) > 0 {
		owned = library.NewOwnershipIndex(groups, entries)
	}
	if err := a.markPending(ctx, &in, ext); err != nil {
		return in, err
	}
	for i := range in.Anime {
		an := &in.Anime[i]
		an.Group = groups[an.AID]
		if an.AID == 0 {
			continue
		}
		if data != nil {
			an.TMDBSeries = data.Index.TMDBSeries(an.AID)
			if an.TMDBSeries != "" {
				if s, season, ok := data.Index.TMDBSeasonExact(an.AID, an.Last[domain.KindRegular]); ok && s == an.TMDBSeries {
					an.TMDBSeason = season
				}
				an.TMDBSeasons, an.TMDBPlaced = data.Index.TMDBSeriesSeasons(an.TMDBSeries, an.AID)
			}
		}
		if owned != nil {
			if o := owned.Of(an.AID); o != nil {
				an.OwnedBy = o.Root
			}
		}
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
	if opts.DryRun && opts.Layout != nil && pres.Mode == library.ModeFranchise {
		in.Layout = *opts.Layout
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
		if err := a.reorderEvents(ctx, pres, lrep.Reordered); err != nil {
			return out, err
		}
		// A show gets its synthetic ID once it has a row, which for a new
		// show is now. The tree is then planned again over the stored
		// layout, so the first tvshow.nfo of a new show already carries
		// the ID; what the first plan assigned stays in the report. A new
		// show a request asked for takes its mode first (ADR 0031), so it
		// gets no synthetic ID it would not use.
		requested, err := a.requestedShowIDModes(ctx, pres, in, lrep)
		if err != nil {
			return out, err
		}
		if err := a.tmdbLayoutWarnings(ctx, pres, in, lrep); err != nil {
			return out, err
		}
		if err := a.followDeferred(ctx, pres, lrep.Deferred); err != nil {
			return out, err
		}
		assigned, err := a.assignShowIDs(ctx, pres)
		if err != nil {
			return out, err
		}
		if assigned+requested > 0 {
			if in.Layout, err = library.LoadLayout(ctx, a.Store, pres.ID); err != nil {
				return out, err
			}
			newShows, newSeasons, newFolders, reordered := lrep.NewShows, lrep.NewSeasons, lrep.NewFolderNames, lrep.Reordered
			desired, lrep = library.Plan(in)
			lrep.NewShows, lrep.NewSeasons, lrep.NewFolderNames, lrep.Reordered = newShows, newSeasons, newFolders, reordered
			out.Library = lrep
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
	res, err := pub.Apply(ctx, plan, journal, publish.Options{DryRun: opts.DryRun, Force: opts.Force, ExpectedRemovals: opts.ExpectedRemovals,
		WholePlanGate: opts.WholePlanGate, StepHook: opts.StepHook})
	out.Result = res
	if err != nil {
		return out, err
	}
	if !opts.DryRun && res.RemovalsRefused > 0 {
		// The rest of the plan was applied; the removals wait for a person
		// (a forced publish) or for the plan to shrink below the gate.
		a.Log.Warn("publish: the mass-removal gate refused the removals; the rest of the plan was applied",
			"presentation", pres.Name, "refused", res.RemovalsRefused, "gate", res.Gate)
		if err := a.Store.Emit(ctx, a.Store.Q(), "publish.removals_refused", map[string]any{"presentation": pres.Name,
			"refused": res.RemovalsRefused, "owned_links": plan.OwnedLinks, "reason": res.Gate}); err != nil {
			return out, err
		}
	}
	if !opts.DryRun && res.Counts.Changed > 0 {
		if err := a.Store.Emit(ctx, a.Store.Q(), "publish.applied", map[string]any{"presentation": pres.Name, "ops": out.OpCounts,
			"result": res.Counts, "changed_dirs": ChangedRel(res)}); err != nil {
			return out, err
		}
		if err := a.emitEntryEvents(ctx, pres, in.Anime, res); err != nil {
			return out, err
		}
		a.notifyReordered(ctx, pres, lrep.Reordered)
		a.queueLinkedImages(ctx, linkedAIDs(res))
	}
	return out, nil
}

// linkedAIDs lists the AniDB anime a publish created or retargeted an
// episode link of.
func linkedAIDs(res publish.Result) []int {
	seen := map[int]bool{}
	var out []int
	for _, r := range res.Ops {
		if !r.Changed || r.Outcome != publish.OutcomeDone || (r.Op.Kind != publish.OpCreateLink && r.Op.Kind != publish.OpRetargetLink) {
			continue
		}
		parts := strings.SplitN(r.Op.Key, ":", 3)
		if len(parts) < 3 || parts[0] != "ep" {
			continue
		}
		if aid, err := strconv.Atoi(parts[1]); err == nil && aid > 0 && !seen[aid] {
			seen[aid] = true
			out = append(out, aid)
		}
	}
	sort.Ints(out)
	return out
}

// queueLinkedImages queues the images of anime that just got episode
// links, and starts the image job when any was queued. A metadata refresh
// queues stills only for the episodes the library holds at the time, and
// an anime whose metadata is fresh is not refreshed when a file arrives:
// without this, the stills of episodes imported later were queued only at
// the next refresh or restart. A failure is logged; the publish stands.
func (a *App) queueLinkedImages(ctx context.Context, aids []int) {
	if len(aids) == 0 || !a.SettingBool(ctx, SettingMetadataImages) {
		return
	}
	ext, err := a.loadExternal(ctx)
	if err != nil {
		a.Log.Warn("images of new episodes not queued", "error", err)
		return
	}
	var data *datasets.Loaded
	if d, _, derr := a.Data(ctx); derr == nil {
		data = d
	}
	n, err := a.queueStoredImages(ctx, ext, data, aids)
	if err != nil {
		a.Log.Warn("images of new episodes not queued", "error", err)
		return
	}
	if n == 0 {
		return
	}
	if _, _, err := a.enqueue(ctx, KindMetadataImages, KindMetadataImages, struct{}{}, store.EnqueueOptions{MaxAttempts: 1}); err != nil {
		a.Log.Warn("image job not queued", "error", err)
	}
}

// entryEventAnime bounds the per-anime events of one publish. A publish
// that touches more anime (the first one, a conversion) writes one summary
// event instead: the event log is not the place for a row per anime of a
// whole library.
const entryEventAnime = 50

// entryPaths bounds the paths one entry event lists.
const entryPaths = 5

type entryChange struct {
	created, retargeted, moved, removed             int
	createdPaths, retargetedPaths, paths, removedAt []string
}

func addPath(list []string, p string) []string {
	if len(list) < entryPaths {
		list = append(list, p)
	}
	return list
}

// emitEntryEvents writes what a publish did to the links of each anime:
// library.entry_changed for links created, retargeted or moved, and
// library.entry_removed for links removed. Paths are relative to the
// presentation's root. Sidecars and directories are not entries.
func (a *App) emitEntryEvents(ctx context.Context, pres db.Presentation, anime []library.Anime, res publish.Result) error {
	by := map[string]*entryChange{}
	var order []string
	for _, r := range res.Ops {
		if !r.Changed || r.Outcome != publish.OutcomeDone {
			continue
		}
		parts := strings.SplitN(r.Op.Key, ":", 3)
		if len(parts) < 3 || parts[0] != "ep" {
			continue
		}
		c := by[parts[1]]
		if c == nil {
			c = &entryChange{}
			by[parts[1]] = c
			order = append(order, parts[1])
		}
		switch r.Op.Kind {
		case publish.OpCreateLink:
			c.created++
			c.createdPaths, c.paths = addPath(c.createdPaths, r.Op.RelPath), addPath(c.paths, r.Op.RelPath)
		case publish.OpRetargetLink:
			c.retargeted++
			c.retargetedPaths, c.paths = addPath(c.retargetedPaths, r.Op.RelPath), addPath(c.paths, r.Op.RelPath)
		case publish.OpMoveLink:
			c.moved++
			c.paths = addPath(c.paths, r.Op.RelPath)
		case publish.OpRemoveLink:
			c.removed++
			c.removedAt = addPath(c.removedAt, r.Op.RelPath)
		}
	}
	if len(by) == 0 {
		return nil
	}
	return a.Store.Tx(ctx, func(q *db.Queries) error {
		if len(by) > entryEventAnime {
			var sum entryChange
			for _, c := range by {
				sum.created, sum.retargeted, sum.moved, sum.removed = sum.created+c.created, sum.retargeted+c.retargeted, sum.moved+c.moved, sum.removed+c.removed
			}
			if sum.created+sum.retargeted+sum.moved > 0 {
				if err := a.Store.Emit(ctx, q, "library.entry_changed", map[string]any{"presentation": pres.Name, "anime": len(by),
					"created": sum.created, "retargeted": sum.retargeted, "moved": sum.moved, "paths": []string{}, "created_paths": []string{}, "retargeted_paths": []string{}}); err != nil {
					return err
				}
			}
			if sum.removed > 0 {
				return a.Store.Emit(ctx, q, "library.entry_removed", map[string]any{"presentation": pres.Name, "anime": len(by), "removed": sum.removed, "paths": []string{}})
			}
			return nil
		}
		titles := map[string]*library.Anime{}
		for i := range anime {
			an := &anime[i]
			titles[strings.TrimSuffix(strings.TrimPrefix(domain.EpisodeKeyPrefix(an.AID, an.ID), "ep:"), ":")] = an
		}
		for _, key := range order {
			c := by[key]
			base := map[string]any{"presentation": pres.Name}
			if an := titles[key]; an != nil {
				base["anime_id"], base["title"] = an.ID, an.Title
				if an.AID > 0 {
					base["aid"] = an.AID
				}
			}
			if c.created+c.retargeted+c.moved > 0 {
				ev := map[string]any{"created": c.created, "retargeted": c.retargeted, "moved": c.moved, "paths": orEmptyStrings(c.paths),
					"created_paths": orEmptyStrings(c.createdPaths), "retargeted_paths": orEmptyStrings(c.retargetedPaths)}
				for k, v := range base {
					ev[k] = v
				}
				if err := a.Store.Emit(ctx, q, "library.entry_changed", ev); err != nil {
					return err
				}
			}
			if c.removed > 0 {
				ev := map[string]any{"removed": c.removed, "paths": orEmptyStrings(c.removedAt)}
				for k, v := range base {
					ev[k] = v
				}
				if err := a.Store.Emit(ctx, q, "library.entry_removed", ev); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func orEmptyStrings(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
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
