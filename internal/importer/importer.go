// Package importer discovers assets by walking a library storage root with
// metadata calls only, identifies each against AniDB episode coordinates and
// stores the result.
//
// The Engine holds an fsmeta.FS and nothing else that touches a filesystem,
// so it cannot read file content: it lists directories, reads link targets
// and stats files for their size.
package importer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
)

const batchSize = 500

// VideoExtensions are the file extensions treated as media.
var VideoExtensions = map[string]bool{
	".mkv": true, ".mp4": true, ".avi": true, ".m4v": true, ".webm": true,
	".ts": true, ".mov": true, ".ogm": true, ".wmv": true, ".flv": true,
}

// IsVideo reports whether a file name has a media extension.
func IsVideo(name string) bool { return VideoExtensions[strings.ToLower(path.Ext(name))] }

// Asset states.
const (
	StateAvailable        = "available"
	StateMissing          = "missing"
	StateMountUnavailable = "mount_unavailable"
	StateRetired          = "retired"
)

// Engine imports and identifies. Its only filesystem access is FS.
type Engine struct {
	FS     fsmeta.FS
	Store  *store.Store
	Data   *datasets.Loaded
	Titles *identify.TitleIndex
	Log    *slog.Logger
	// Beat, when set, is called between batches; an error aborts the run. The
	// job runner uses it to extend its lease and to stop a fenced-out worker.
	Beat func(ctx context.Context) error
}

// New builds an Engine. It takes an fsmeta.FS, which has no way to open a
// file, so nothing built on the Engine can read content.
func New(fsys fsmeta.FS, st *store.Store, data *datasets.Loaded) *Engine {
	return &Engine{FS: fsys, Store: st, Data: data, Titles: identify.NewTitleIndex(data.Effective.Anime), Log: slog.Default()}
}

// Report describes one import run.
type Report struct {
	Root           string                   `json:"root"`
	Links          int                      `json:"links"`
	LocalFiles     int                      `json:"local_files"`
	SkippedEntries int                      `json:"skipped_entries"` // not video, or a symlink to something else
	WalkErrors     []string                 `json:"walk_errors,omitempty"`
	UnmappedTarget int                      `json:"unmapped_targets"`  // link target under no storage root
	TargetNotFile  int                      `json:"targets_not_files"` // link target is a directory
	Mounts         map[string]fsmeta.Health `json:"mounts"`
	Assets         int                      `json:"assets"`
	AssetsNew      int                      `json:"assets_new"`
	AssetsChanged  int                      `json:"assets_changed"`
	SourcesNew     int                      `json:"sources_new"`
	SourcesChanged int                      `json:"sources_changed"`
	SourcesGone    int                      `json:"sources_gone"`
	// Unreferenced counts the assets on a healthy mount that no library
	// link points at any more and that this run therefore looked at
	// directly; UnreferencedMissing is how many of them are gone.
	Unreferenced        int                     `json:"unreferenced_checked"`
	UnreferencedMissing int                     `json:"unreferenced_missing"`
	ByState             map[string]int          `json:"observed_by_state"`
	Identify            IdentifyStats           `json:"identify"`
	Events              int64                   `json:"events_written"`
	Duration            time.Duration           `json:"duration_ns"`
	IO                  map[string]fsmeta.Stats `json:"io"`

	emptyRoot bool // the root was listed and holds nothing
}

// Changed reports whether the run wrote anything about the library.
func (r Report) Changed() bool {
	return r.AssetsNew+r.AssetsChanged+r.SourcesNew+r.SourcesChanged+r.SourcesGone+r.Identify.Created > 0
}

type observedSource struct {
	linkPath string // relative to the library root
	target   string // as written; empty for a regular file
}

type observedAsset struct {
	rootID int64
	rel    string
	state  string
	size   int64
	mtime  string
	stated bool // size and mtime were read
	// unreferenced: seen by the sweep of assets without a library link,
	// not through a link.
	unreferenced bool
	sources      []observedSource
}

type sourceRow struct {
	id      int64
	assetID int64
	target  string
	present bool
}

type walkEntry struct {
	rel    string
	isLink bool
}

// walk lists every video link and file under root, in name order.
func walk(ctx context.Context, fsys fsmeta.FS, root string, rep *Report) ([]walkEntry, error) {
	var out []walkEntry
	var visit func(rel string) error
	visit = func(rel string) error {
		entries, err := fsys.ReadDir(ctx, path.Join(root, rel))
		if err != nil {
			if rel == "" {
				return err
			}
			rep.WalkErrors = append(rep.WalkErrors, fmt.Sprintf("%s: %v", rel, err))
			return nil
		}
		if rel == "" {
			rep.emptyRoot = len(entries) == 0
		}
		for _, e := range entries {
			child := path.Join(rel, e.Name)
			switch {
			case e.Type == fsmeta.TypeDir:
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := visit(child); err != nil {
					return err
				}
			case (e.Type == fsmeta.TypeSymlink || e.Type == fsmeta.TypeFile) && IsVideo(e.Name):
				out = append(out, walkEntry{rel: child, isLink: e.Type == fsmeta.TypeSymlink})
			default:
				rep.SkippedEntries++
			}
		}
		return nil
	}
	return out, visit("")
}

// rootFor returns the storage root that contains an absolute path, the
// longest match winning, and the path relative to it.
func rootFor(roots map[int64]db.StorageRoot, abs string) (db.StorageRoot, string, bool) {
	var best db.StorageRoot
	found := false
	for _, r := range roots {
		if strings.HasPrefix(abs, r.Path+"/") && (!found || len(r.Path) > len(best.Path)) {
			best, found = r, true
		}
	}
	if !found {
		return best, "", false
	}
	return best, abs[len(best.Path)+1:], true
}

// Run imports one library storage root. A second run over an unchanged tree
// writes nothing but the run records (storage_roots.last_scan_at and
// io_counters).
func (e *Engine) Run(ctx context.Context, rootName string, jobID int64) (Report, error) {
	started := time.Now()
	rep := Report{Root: rootName, Mounts: map[string]fsmeta.Health{}, ByState: map[string]int{}, IO: map[string]fsmeta.Stats{}}
	s, err := e.newSession(ctx)
	if err != nil {
		return rep, err
	}
	if err := s.loadAll(ctx); err != nil {
		return rep, err
	}
	s.deferFolder = true
	if err := s.capEvents(ctx); err != nil {
		return rep, err
	}
	q := e.Store.Q()
	var lib db.StorageRoot
	for _, r := range s.roots {
		if r.Name == rootName {
			lib = r
		}
	}
	if lib.ID == 0 || lib.Kind != "library" {
		return rep, fmt.Errorf("importer: %q is not a library storage root", rootName)
	}
	var pairs []fsmeta.Mapping
	if _, err := e.Store.Setting(ctx, SettingPathMap, &pairs); err != nil {
		return rep, fmt.Errorf("setting %s: %w", SettingPathMap, err)
	}
	pathMap, err := fsmeta.NewPathMap(pairs...)
	if err != nil {
		return rep, err
	}
	// The newest event ID, not the row count: retention may delete old
	// events while a run is in progress.
	eventsBefore, err := q.MaxEventID(ctx)
	if err != nil {
		return rep, err
	}

	// One counter per storage root, all over the same metadata-only FS.
	counters := map[int64]*fsmeta.Counting{}
	fsOf := func(rootID int64) *fsmeta.Counting {
		if counters[rootID] == nil {
			counters[rootID] = fsmeta.NewCounting(e.FS)
		}
		return counters[rootID]
	}
	health := map[int64]fsmeta.Health{lib.ID: fsmeta.HealthHealthy}
	for _, r := range s.roots {
		if r.Kind != "mount" {
			continue
		}
		pr := fsmeta.MountProbe{FS: fsOf(r.ID), AllowSameDevice: r.AllowSameDevice != 0}.CheckDetail(ctx, r.Path, r.Sentinel)
		health[r.ID] = pr.Health
		rep.Mounts[r.Name] = pr.Health
		if !pr.Health.OK() {
			e.Log.Warn("mount is not healthy; assets on it are not downgraded", "mount", r.Name, "health", pr.Health, "reason", pr.Reason)
		}
	}

	entries, err := walk(ctx, fsOf(lib.ID), lib.Path, &rep)
	if err != nil {
		return rep, fmt.Errorf("importer: library root %s: %w", lib.Path, err)
	}

	// Observe: one readlink per link, one stat per distinct target.
	observed := map[string]*observedAsset{}
	var order []string
	for _, en := range entries {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		linkAbs := path.Join(lib.Path, en.rel)
		var key string
		var oa observedAsset
		src := observedSource{linkPath: en.rel}
		if !en.isLink {
			rep.LocalFiles++
			key = fmt.Sprintf("%d\x00%s", lib.ID, en.rel)
			if observed[key] == nil {
				oa = observedAsset{rootID: lib.ID, rel: en.rel, state: StateAvailable}
				info, err := fsOf(lib.ID).Lstat(ctx, linkAbs)
				if err != nil {
					rep.WalkErrors = append(rep.WalkErrors, fmt.Sprintf("%s: %v", en.rel, err))
					continue
				}
				oa.size, oa.mtime, oa.stated = info.Size, store.FormatTime(info.ModTime), true
			}
		} else {
			rep.Links++
			target, err := fsOf(lib.ID).Readlink(ctx, linkAbs)
			if err != nil {
				rep.WalkErrors = append(rep.WalkErrors, fmt.Sprintf("%s: %v", en.rel, err))
				continue
			}
			src.target = target
			abs := target
			if !path.IsAbs(abs) {
				abs = path.Join(path.Dir(linkAbs), abs)
			}
			abs = path.Clean(abs)
			if mapped, err := pathMap.Forward(abs); err == nil {
				abs = mapped
			} else if !errors.Is(err, fsmeta.ErrNoMapping) {
				rep.UnmappedTarget++
				continue
			}
			root, rel, ok := rootFor(s.roots, abs)
			if !ok {
				rep.UnmappedTarget++
				e.Log.Warn("link target is under no storage root", "link", en.rel, "target", target)
				continue
			}
			key = fmt.Sprintf("%d\x00%s", root.ID, rel)
			if observed[key] == nil {
				oa = observedAsset{rootID: root.ID, rel: rel, state: StateMountUnavailable}
				if h, known := health[root.ID]; !known || h.OK() {
					info, err := fsOf(root.ID).Stat(ctx, abs)
					switch {
					case err == nil && info.Type != fsmeta.TypeFile:
						rep.TargetNotFile++
						continue
					case err == nil:
						oa.state, oa.size, oa.mtime, oa.stated = StateAvailable, info.Size, store.FormatTime(info.ModTime), true
					case errors.Is(err, fs.ErrNotExist):
						oa.state = StateMissing
					}
				}
			}
		}
		if observed[key] == nil {
			observed[key] = &oa
			order = append(order, key)
		}
		observed[key].sources = append(observed[key].sources, src)
	}
	rep.Assets = len(order)

	// What is already recorded.
	existing := map[string]assetRow{}
	byID := map[int64]assetRow{}
	assets, err := q.ListAssets(ctx)
	if err != nil {
		return rep, err
	}
	for _, a := range assets {
		row := assetRow{id: a.ID, rootID: a.StorageRootID, rel: a.RelPath, size: a.Size, mtime: a.Mtime.String, state: a.State, missing: a.MissingSince.String,
			hints: a.IdentHints, unref: a.Unreferenced != 0}
		existing[fmt.Sprintf("%d\x00%s", a.StorageRootID, a.RelPath)] = row
		byID[a.ID] = row
	}
	sources := map[string]sourceRow{}
	linksOf := map[int64][]string{} // present links per asset, all library roots
	recorded := false               // a link of this root is on record as present
	srcRows, err := q.ListAssetSources(ctx)
	if err != nil {
		return rep, err
	}
	for _, r := range srcRows {
		if r.StorageRootID == lib.ID {
			sources[r.LinkPath] = sourceRow{id: r.ID, assetID: r.AssetID, target: r.LinkTarget, present: r.Present != 0}
			recorded = recorded || r.Present != 0
		} else if r.Present != 0 {
			linksOf[r.AssetID] = append(linksOf[r.AssetID], r.LinkPath)
		}
	}
	// A root that is empty while links are on record is what a library on a
	// mount that is down looks like: not a complete walk.
	if rep.emptyRoot && recorded {
		rep.WalkErrors = append(rep.WalkErrors, "the library root is empty; the links on record are kept")
	}

	seen := map[string]bool{}
	obsLinks := map[int64][]string{} // links seen in this walk, per asset
	for _, key := range order {
		for _, src := range observed[key].sources {
			seen[src.linkPath] = true
			if row, ok := existing[key]; ok {
				obsLinks[row.id] = append(obsLinks[row.id], src.linkPath)
			}
		}
	}
	if len(rep.WalkErrors) > 0 {
		// A link the walk did not reach still counts for its asset.
		for _, r := range srcRows {
			if r.StorageRootID == lib.ID && r.Present != 0 && !seen[r.LinkPath] {
				linksOf[r.AssetID] = append(linksOf[r.AssetID], r.LinkPath)
			}
		}
	}
	decided := map[int64]bool{}
	// reidentify identifies assets that lost a link again, from the links
	// that remain. An asset with no link left keeps its identification.
	reidentify := func(q *db.Queries, lost map[int64]bool) error {
		for _, id := range slices.Sorted(maps.Keys(lost)) {
			links := append(append([]string(nil), linksOf[id]...), obsLinks[id]...)
			row, ok := byID[id]
			if !ok || len(links) == 0 || decided[id] {
				continue
			}
			if err := s.decide(ctx, q, row, links); err != nil {
				return err
			}
			decided[id] = true
		}
		return nil
	}
	for start := 0; start < len(order); start += batchSize {
		if e.Beat != nil {
			if err := e.Beat(ctx); err != nil {
				return rep, err
			}
		}
		end := min(start+batchSize, len(order))
		s.nextBatch()
		moved := map[int64]bool{} // assets a link of this batch moved away from
		err := e.Store.Tx(ctx, func(q *db.Queries) error {
			for _, key := range order[start:end] {
				oa := observed[key]
				rep.ByState[oa.state]++
				row, err := e.applyAsset(ctx, q, s, existing[key], oa, &rep)
				if err != nil {
					return err
				}
				// A size that became known, or changed, is new evidence for
				// the size_plausibility check.
				changed := row.id != existing[key].id || row.size != existing[key].size
				for _, src := range oa.sources {
					old, had := sources[src.linkPath]
					// Rendered only when a row is written: most scans change
					// nothing.
					parsed := func() string { return stored(s.parse(src.linkPath), src.linkPath) }
					now := e.Store.Now()
					switch {
					case !had:
						if _, err := q.InsertAssetSource(ctx, db.InsertAssetSourceParams{AssetID: row.id, StorageRootID: lib.ID,
							LinkPath: src.linkPath, LinkTarget: src.target, Parsed: parsed(), FirstSeenAt: now, LastSeenAt: now}); err != nil {
							return fmt.Errorf("source %s: %w", src.linkPath, err)
						}
						rep.SourcesNew++
						changed = true
					case old.assetID != row.id || old.target != src.target || !old.present:
						if err := q.UpdateAssetSource(ctx, db.UpdateAssetSourceParams{AssetID: row.id, LinkTarget: src.target, Parsed: parsed(), Present: 1, LastSeenAt: now, ID: old.id}); err != nil {
							return err
						}
						rep.SourcesChanged++
						changed = true
						if old.assetID != row.id {
							moved[old.assetID] = true
							if err := s.resolveFindingsOfSource(ctx, q, old.assetID, old.id, src.linkPath); err != nil {
								return err
							}
						}
						if err := e.Store.Emit(ctx, q, "source.changed", map[string]any{"link": src.linkPath, "asset_id": row.id, "previous_asset_id": old.assetID}); err != nil {
							return err
						}
					}
				}
				if _, known := existing[key]; !known {
					for _, src := range oa.sources {
						obsLinks[row.id] = append(obsLinks[row.id], src.linkPath)
					}
				}
				byID[row.id] = row
				if _, has := s.idents[row.id]; !changed && has {
					continue
				}
				links := append(append([]string(nil), linksOf[row.id]...), obsLinks[row.id]...)
				if err := s.decide(ctx, q, row, links); err != nil {
					return err
				}
				decided[row.id] = true
			}
			// In the transaction that moved the links: the next scan sees them
			// as unchanged.
			return reidentify(q, moved)
		})
		if err != nil {
			return rep, err
		}
	}

	// Links that are gone. Only a complete walk may conclude that; rows are
	// kept and marked, never deleted.
	if len(rep.WalkErrors) == 0 {
		var gone []string
		for linkPath, r := range sources {
			if r.present && !seen[linkPath] {
				gone = append(gone, linkPath)
			}
		}
		sort.Strings(gone)
		if len(gone) > 0 {
			lost := map[int64]bool{}
			err := e.Store.Tx(ctx, func(q *db.Queries) error {
				for _, linkPath := range gone {
					r := sources[linkPath]
					if err := q.UpdateAssetSource(ctx, db.UpdateAssetSourceParams{AssetID: r.assetID, LinkTarget: r.target, Parsed: stored(s.parse(linkPath), linkPath), Present: 0, LastSeenAt: e.Store.Now(), ID: r.id}); err != nil {
						return err
					}
					rep.SourcesGone++
					lost[r.assetID] = true
					if err := s.resolveFindingsOfSource(ctx, q, r.assetID, r.id, linkPath); err != nil {
						return err
					}
					if err := e.Store.Emit(ctx, q, "source.removed", map[string]any{"link": linkPath, "asset_id": r.assetID}); err != nil {
						return err
					}
				}
				return reidentify(q, lost)
			})
			if err != nil {
				return rep, err
			}
		}
	}

	// Positional conflicts wait for this point: whether the rest of a
	// release folder settles one can be said only now that every file of
	// the folder is recorded.
	if err := s.consensusPass(ctx); err != nil {
		return rep, err
	}
	if err := s.flushCapped(ctx, "scan:"+rootName); err != nil {
		return rep, err
	}

	// Assets no link led to. The walk above stats only what a library link
	// points at, so an asset whose last link was removed or pointed at
	// another file would otherwise never be looked at again and stay
	// available for ever. Like the links that are gone, only a complete walk
	// may conclude that an asset has none.
	if len(rep.WalkErrors) == 0 {
		if err := e.sweepUnreferenced(ctx, s, lib, assets, observed, health, fsOf, &rep); err != nil {
			return rep, err
		}
	}

	// Run records.
	now := e.Store.Now()
	err = e.Store.Tx(ctx, func(q *db.Queries) error {
		if len(rep.WalkErrors) == 0 {
			if err := q.SetStorageRootScanned(ctx, db.SetStorageRootScannedParams{LastScanAt: store.NullString(now), ID: lib.ID}); err != nil {
				return err
			}
		}
		for rootID, c := range counters {
			st := c.Snapshot()
			rep.IO[s.roots[rootID].Name] = st
			ops := []fsmeta.OpStats{st.ReadDir, st.Lstat, st.Stat, st.Readlink}
			var errs, notExist, timeouts uint64
			var latency time.Duration
			for _, o := range ops {
				errs, notExist, timeouts, latency = errs+o.Errors, notExist+o.NotExist, timeouts+o.Timeouts, latency+o.Latency
			}
			if err := q.InsertIOCounters(ctx, db.InsertIOCountersParams{StorageRootID: rootID, JobID: store.NullInt(jobID), TakenAt: now,
				ReaddirCalls: int64(st.ReadDir.Calls), LstatCalls: int64(st.Lstat.Calls), StatCalls: int64(st.Stat.Calls), ReadlinkCalls: int64(st.Readlink.Calls),
				Errors: int64(errs), NotExist: int64(notExist), Timeouts: int64(timeouts), LatencyNs: int64(latency),
				ContentOpens: int64(st.ContentOpens), ContentBytesRead: int64(st.ContentBytesRead)}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return rep, err
	}
	// Event IDs are assigned without gaps, so the difference is the number
	// written since the run began (by anyone: an event of a request served
	// in between is counted too).
	eventsAfter, err := q.MaxEventID(ctx)
	if err != nil {
		return rep, err
	}
	rep.Identify, rep.Events, rep.Duration = s.stats, eventsAfter-eventsBefore, time.Since(started)
	return rep, nil
}

// sweepUnreferenced looks at every asset on a healthy mount that the walk of
// lib did not reach and that no library link points at: one Stat each. A
// file that is gone becomes missing, on this one observation: the mount's
// probe is healthy, which is the rule the walk applies to a link target,
// and with no link left nothing else would ever look again. A file that is
// there stays available. Either way the asset is marked unreferenced, which
// the planner reads. Nothing is written for an asset whose row already says
// what was seen.
//
// Left alone: an asset of an acquisition (the acquisition engine's health
// check owns it and asks for two observations), a retired asset, an asset
// that still has a link in any library root, an asset whose only recorded
// links belong to another library root (that root's scan looks at it), and
// everything on a mount that is not healthy.
func (e *Engine) sweepUnreferenced(ctx context.Context, s *session, lib db.StorageRoot, assets []db.ListAssetsRow, observed map[string]*observedAsset,
	health map[int64]fsmeta.Health, fsOf func(int64) *fsmeta.Counting, rep *Report) error {
	// Read again: the walk moved and marked source rows.
	srcRows, err := e.Store.Q().ListAssetSources(ctx)
	if err != nil {
		return err
	}
	live, here, elsewhere := map[int64]bool{}, map[int64]bool{}, map[int64]bool{}
	for _, r := range srcRows {
		if r.Present != 0 {
			live[r.AssetID] = true
		}
		if r.StorageRootID == lib.ID {
			here[r.AssetID] = true
		} else {
			elsewhere[r.AssetID] = true
		}
	}
	type seen struct {
		old assetRow
		oa  observedAsset
	}
	var found []seen
	stats := 0
	for _, a := range assets {
		root := s.roots[a.StorageRootID]
		switch {
		case root.Kind != "mount" || !health[root.ID].OK():
			continue
		case a.State == StateRetired || a.AcquisitionID.Valid || live[a.ID]:
			continue
		case elsewhere[a.ID] && !here[a.ID]:
			continue
		case observed[fmt.Sprintf("%d\x00%s", a.StorageRootID, a.RelPath)] != nil:
			continue
		}
		if stats++; stats%batchSize == 1 {
			if err := ctx.Err(); err != nil {
				return err
			}
			if e.Beat != nil {
				if err := e.Beat(ctx); err != nil {
					return err
				}
			}
		}
		oa := observedAsset{rootID: a.StorageRootID, rel: a.RelPath, unreferenced: true}
		info, err := fsOf(root.ID).Stat(ctx, path.Join(root.Path, a.RelPath))
		switch {
		case err == nil && info.Type == fsmeta.TypeFile:
			oa.state, oa.size, oa.mtime, oa.stated = StateAvailable, info.Size, store.FormatTime(info.ModTime), true
		case errors.Is(err, fs.ErrNotExist):
			oa.state = StateMissing
			rep.UnreferencedMissing++
		default:
			// A timeout, an I/O error or a directory in the file's place
			// says nothing about the file.
			continue
		}
		rep.Unreferenced++
		old := assetRow{id: a.ID, rootID: a.StorageRootID, rel: a.RelPath, size: a.Size, mtime: a.Mtime.String, state: a.State,
			missing: a.MissingSince.String, hints: a.IdentHints, unref: a.Unreferenced != 0}
		if e.observe(old, &oa, "") != old {
			found = append(found, seen{old: old, oa: oa})
		}
	}
	if len(found) == 0 {
		return nil
	}
	return e.Store.Tx(ctx, func(q *db.Queries) error {
		for i := range found {
			if _, err := e.applyAsset(ctx, q, s, found[i].old, &found[i].oa, rep); err != nil {
				return err
			}
		}
		return nil
	})
}

// observe returns the row of a known asset after an observation. An
// unhealthy mount never downgrades an asset: an available asset becomes
// mount_unavailable and keeps its size, and a missing one stays missing so
// its grace period keeps running.
func (e *Engine) observe(old assetRow, oa *observedAsset, now string) assetRow {
	next := old
	switch oa.state {
	case StateAvailable:
		next.state, next.size, next.mtime, next.missing = StateAvailable, oa.size, oa.mtime, ""
	case StateMissing:
		if old.state != StateMissing {
			next.state, next.missing = StateMissing, now
		}
	case StateMountUnavailable:
		if old.state == StateAvailable {
			next.state = StateMountUnavailable
		}
	}
	next.unref = oa.unreferenced
	if old.state == StateRetired {
		next = old // a retired asset is brought back only by a person
	}
	return next
}

// applyAsset inserts a new asset or updates what was observed about a known
// one (observe); it writes only when the row differs.
func (e *Engine) applyAsset(ctx context.Context, q *db.Queries, s *session, old assetRow, oa *observedAsset, rep *Report) (assetRow, error) {
	now := e.Store.Now()
	if old.id == 0 {
		in := s.input(assetRow{rootID: oa.rootID, rel: oa.rel}, nil)
		rel := in.Release
		if !in.HasRelease && len(in.Sources) > 0 {
			rel = in.Sources[0].Parsed
		}
		missing := ""
		if oa.state == StateMissing {
			missing = now
		}
		id, err := q.InsertAsset(ctx, db.InsertAssetParams{StorageRootID: oa.rootID, RelPath: oa.rel, Size: oa.size, Mtime: store.NullString(oa.mtime),
			State: oa.state, FirstSeenAt: now, LastSeenAt: now, MissingSince: store.NullString(missing), Release: stored(rel, ReleaseName(s.roots[oa.rootID], oa.rel)),
			Resolution: int64(rel.Resolution), ReleaseVersion: int64(rel.Version)})
		if err != nil {
			return old, fmt.Errorf("asset %s: %w", oa.rel, err)
		}
		rep.AssetsNew++
		row := assetRow{id: id, rootID: oa.rootID, rel: oa.rel, size: oa.size, mtime: oa.mtime, state: oa.state, missing: missing}
		return row, s.emit(ctx, q, "asset.discovered", map[string]any{"asset_id": id, "root": s.roots[oa.rootID].Name, "rel_path": oa.rel, "state": oa.state, "size": oa.size})
	}
	next := e.observe(old, oa, now)
	if next == old {
		return old, nil
	}
	if err := q.UpdateAssetObserved(ctx, db.UpdateAssetObservedParams{Size: next.size, Mtime: store.NullString(next.mtime), State: next.state,
		MissingSince: store.NullString(next.missing), Unreferenced: store.Bool(next.unref), LastSeenAt: now, ID: old.id}); err != nil {
		return old, err
	}
	rep.AssetsChanged++
	return next, e.Store.Emit(ctx, q, "asset.changed", map[string]any{"asset_id": old.id, "from": old.state, "to": next.state, "size": next.size,
		"unreferenced": next.unref})
}

// MediaPath returns the path of an asset in the media server's namespace.
func MediaPath(root db.StorageRoot, rel string) string { return filepath.Join(root.MediaPath, rel) }
