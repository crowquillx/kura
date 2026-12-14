package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/mediaserver"
	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/worker"
)

// Job kinds run by the server's worker. The command line's import is a
// scan_root job with the same dedupe key, which it leases by ID and runs
// itself.
const (
	KindScanRoot       = importer.JobKind
	KindIdentifyRerun  = "identify_rerun"
	KindPublish        = "publish"
	KindDatasetsUpdate = "datasets_update"
	KindNotify         = "notify_media_server"
	KindPrune          = "prune"
)

// JobKinds lists the kinds in a fixed order.
var JobKinds = []string{KindAcquisitionAdvance, KindAcquisitionHealth, KindAcquisitionSweep, KindAniDBFileLookups, KindAniDBKeepAlive, KindAniDBMetadata, KindBackup,
	KindDatasetsUpdate, KindIdentifyRerun,
	KindMonitorSearch, KindNotify, KindPrune, KindPublish, KindRSSSync, KindScanReference, KindScanRoot}

type scanPayload = importer.JobPayload

type publishPayload struct {
	PresentationID int64 `json:"presentation_id"`
	Force          bool  `json:"force,omitempty"`
}

type datasetsPayload struct {
	Sources []string `json:"sources,omitempty"`
}

type notifyPayload struct {
	// PresentationID is the presentation whose publish queued the job.
	PresentationID int64 `json:"presentation_id,omitempty"`
	// Dirs are the directories still to report, in the media server's
	// namespace. A directory the server accepted leaves the list at once
	// (worker.Job.Save), so a retry, in this process or after a restart,
	// sends only what is left, and a later change to an accepted directory
	// that is merged into a job waiting for its retry is reported again.
	Dirs []string `json:"dirs"`
	// Accepted are the server's answers to the directories that left Dirs.
	Accepted []mediaserver.ScanResult `json:"accepted,omitempty"`
}

func (a *App) enqueue(ctx context.Context, kind, key string, payload any, o store.EnqueueOptions) (int64, bool, error) {
	id, created, err := a.Store.EnqueueWith(ctx, kind, key, payload, o)
	if err == nil && created {
		a.wakeWorker()
	}
	return id, created, err
}

// EnqueueScan queues a scan of a library root. created is false when one is
// already queued or running.
func (a *App) EnqueueScan(ctx context.Context, root db.StorageRoot) (int64, bool, error) {
	if root.Kind != "library" {
		return 0, false, fmt.Errorf("storage root %q is a %s root; only library roots are scanned", root.Name, root.Kind)
	}
	return a.enqueue(ctx, KindScanRoot, importer.DedupeKey(root.ID), scanPayload{RootID: root.ID, Root: root.Name}, store.EnqueueOptions{})
}

// EnqueuePublish queues a publish of one presentation. A request made while
// a publish of it runs queues one more after it: the running one planned
// from the state before the change that asked for this one. Two publishes
// of one presentation never overlap (pubLocks).
func (a *App) EnqueuePublish(ctx context.Context, presentationID int64, force bool) (int64, bool, error) {
	return a.enqueue(ctx, KindPublish, fmt.Sprintf("%s:%d", KindPublish, presentationID), publishPayload{PresentationID: presentationID, Force: force},
		store.EnqueueOptions{FollowRunning: true})
}

// EnqueueDatasetsUpdate queues a download of the named datasets, or of all
// of them.
func (a *App) EnqueueDatasetsUpdate(ctx context.Context, sources []string) (int64, bool, error) {
	return a.enqueue(ctx, KindDatasetsUpdate, KindDatasetsUpdate, datasetsPayload{Sources: sources}, store.EnqueueOptions{})
}

// EnqueueIdentifyRerun queues a re-identification of every asset.
func (a *App) EnqueueIdentifyRerun(ctx context.Context) (int64, bool, error) {
	return a.EnqueueIdentifyRerunScope(ctx, importer.Scope{})
}

// RerunDedupeKey is the dedupe key of a re-identification: one key for the
// whole library, one per release folder, one per set of assets. Two requests
// for the same scope share a job; requests for different scopes do not block
// each other.
func RerunDedupeKey(sc importer.Scope) string {
	if sc.All() {
		return KindIdentifyRerun
	}
	h := sha256.New()
	fmt.Fprintf(h, "folder=%s\x00", sc.ReleaseFolder)
	ids := append([]int64(nil), sc.AssetIDs...)
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		fmt.Fprintf(h, "%d,", id)
	}
	what := "assets"
	if sc.ReleaseFolder != "" {
		what = "folder"
	}
	return fmt.Sprintf("%s:%s:%s", KindIdentifyRerun, what, hex.EncodeToString(h.Sum(nil)[:8]))
}

// EnqueueIdentifyRerunScope queues a re-identification of the assets a scope
// selects. Manual decisions are never replaced by it.
func (a *App) EnqueueIdentifyRerunScope(ctx context.Context, sc importer.Scope) (int64, bool, error) {
	return a.enqueue(ctx, KindIdentifyRerun, RerunDedupeKey(sc), sc, store.EnqueueOptions{})
}

// Handlers returns the job handlers, by kind.
func (a *App) Handlers() map[string]worker.Handler {
	out := map[string]worker.Handler{
		KindScanRoot:       a.runScan,
		KindIdentifyRerun:  a.runIdentify,
		KindPublish:        a.runPublish,
		KindDatasetsUpdate: a.runDatasets,
		KindNotify:         a.runNotify,
		KindPrune:          a.runPrune,
		KindScanReference:  a.runReferenceScan,
		KindBackup:         a.runBackup,
		KindWebhooks:       a.runWebhooks,
		KindAniListSync:    a.runAniListSync,
		KindArrSync:        a.runArrSync,
	}
	for k, h := range a.acquireHandlers() {
		out[k] = h
	}
	for k, h := range a.anidbHandlers() {
		out[k] = h
	}
	for k, h := range a.metadataHandlers() {
		out[k] = h
	}
	return out
}

func decodePayload(j worker.Job, dst any) error {
	if err := json.Unmarshal(j.Payload, dst); err != nil {
		return worker.Permanent(fmt.Errorf("bad payload: %w", err))
	}
	return nil
}

// noData turns "no dataset imported yet" into a permanent failure: trying
// again a few seconds later cannot help.
func noData(err error) error {
	if errors.Is(err, datasets.ErrNoActive) {
		return worker.Permanent(err)
	}
	return err
}

func (a *App) runScan(ctx context.Context, j worker.Job) (any, error) {
	var p scanPayload
	if err := decodePayload(j, &p); err != nil {
		return nil, err
	}
	e, err := a.Engine(ctx)
	if err != nil {
		return nil, noData(err)
	}
	if p.RootID != 0 {
		// The name may have changed since the job was queued.
		root, err := a.Store.Q().GetStorageRoot(ctx, p.RootID)
		if err != nil {
			return nil, worker.Permanent(fmt.Errorf("storage root %d: %w", p.RootID, err))
		}
		p.Root = root.Name
	}
	e.Beat = j.Beat
	rep, err := e.Run(ctx, p.Root, j.ID)
	if err != nil {
		return nil, err
	}
	// The importer never refuses what an external manager placed; whether
	// a reference library already holds it is raised here.
	a.refreshOwnershipLogged(ctx)
	// A tie between anime may be one the candidates' own titles settle.
	a.metadataForTies(ctx)
	if rep.Changed() {
		if err := a.Store.Emit(ctx, a.Store.Q(), "scan.completed", map[string]any{"root": rep.Root, "job_id": j.ID,
			"assets_new": rep.AssetsNew, "assets_changed": rep.AssetsChanged, "sources_new": rep.SourcesNew, "sources_changed": rep.SourcesChanged,
			"sources_gone": rep.SourcesGone, "identifications_created": rep.Identify.Created, "by_status": rep.Identify.ByStatus}); err != nil {
			return nil, err
		}
		// A new anime gets its metadata first, so that its show and season
		// are named from it; the refresh job publishes when it ends. With
		// no source to ask, or nothing new, the publish is queued now.
		if queued, err := a.metadataBeforePublish(ctx); err != nil {
			return nil, err
		} else if !queued {
			if err := a.AutoPublish(ctx); err != nil {
				return nil, err
			}
		}
	}
	return rep, nil
}

func (a *App) runIdentify(ctx context.Context, j worker.Job) (any, error) {
	var sc importer.Scope
	if err := decodePayload(j, &sc); err != nil {
		return nil, err
	}
	e, err := a.Engine(ctx)
	if err != nil {
		return nil, noData(err)
	}
	e.Beat = j.Beat
	stats, err := e.ReidentifyScope(ctx, sc)
	if err != nil {
		return nil, err
	}
	a.refreshOwnershipLogged(ctx)
	a.metadataForTies(ctx)
	if stats.Created > 0 {
		if err := a.AutoPublish(ctx); err != nil {
			return nil, err
		}
	}
	return stats, nil
}

// AutoPublish queues a publish of every presentation when the publish.auto
// setting is on. Every presentation draws on the same identifications, so
// each one is affected by a change to them.
func (a *App) AutoPublish(ctx context.Context) error {
	if !a.SettingBool(ctx, SettingPublishAuto) {
		return nil
	}
	pres, err := a.Store.Q().ListPresentations(ctx)
	if err != nil {
		return err
	}
	for _, p := range pres {
		if _, _, err := a.EnqueuePublish(ctx, p.ID, false); err != nil {
			return err
		}
	}
	return nil
}

// PublishJobResult is the stored result of a publish job.
type PublishJobResult struct {
	Presentation string            `json:"presentation"`
	Ops          map[string]int    `json:"planned_ops"`
	Result       publish.Counts    `json:"result"`
	Held         int               `json:"held"`
	Conflicts    int               `json:"conflicts"`
	Drifted      int               `json:"drifted"`
	Foreign      int               `json:"foreign_entries"`
	Recovered    int               `json:"recovered_pending_ops"`
	ChangedDirs  []string          `json:"changed_dirs"`
	Notified     []string          `json:"media_server_dirs"`
	Warnings     []string          `json:"warnings,omitempty"`
	Mounts       map[string]string `json:"mounts"`
	// RemovalsRefused counts the link removals the mass-removal gate held
	// back while the rest of the plan was applied.
	RemovalsRefused int `json:"removals_refused,omitempty"`
}

func (a *App) runPublish(ctx context.Context, j worker.Job) (any, error) {
	var p publishPayload
	if err := decodePayload(j, &p); err != nil {
		return nil, err
	}
	pres, err := a.Store.Q().GetPresentation(ctx, p.PresentationID)
	if err != nil {
		return nil, worker.Permanent(fmt.Errorf("presentation %d: %w", p.PresentationID, err))
	}
	out, err := a.Publish(ctx, pres, PublishOptions{Force: p.Force})
	// Whatever was changed before a failure is still reported to the media
	// server.
	res := PublishJobResult{Presentation: pres.Name, Ops: out.OpCounts, Result: out.Result.Counts, Held: len(out.Plan.Held), Conflicts: len(out.Plan.Conflicts),
		Drifted: len(out.Plan.Drifted), Foreign: len(out.Plan.Foreign), Recovered: out.Recovered, ChangedDirs: ChangedRel(out.Result),
		Warnings: out.Result.Warnings, Mounts: out.Mounts, RemovalsRefused: out.Result.RemovalsRefused}
	if out.Result.RemovalsRefused > 0 {
		res.Warnings = append(res.Warnings, out.Result.Gate+"; the removals were held back and everything else applied; publish with force to remove them")
	}
	if len(out.Result.ChangedDirs) > 0 {
		res.Notified = a.NotifyChanged(ctx, pres.ID, a.scanDirs(ctx, pres.RootPath, out.Result))
	}
	if res.ChangedDirs == nil {
		res.ChangedDirs = []string{}
	}
	if res.Notified == nil {
		res.Notified = []string{}
	}
	if err != nil {
		if errors.Is(err, publish.ErrTooManyRemovals) || errors.Is(err, ErrNoTargets) || errors.Is(err, publish.ErrConfig) || errors.Is(err, publish.ErrRootUnavailable) {
			return nil, worker.Permanent(err)
		}
		return nil, err
	}
	if out.Result.Counts.Failed > 0 {
		return nil, fmt.Errorf("%d operations failed", out.Result.Counts.Failed)
	}
	return res, nil
}

func (a *App) runDatasets(ctx context.Context, j worker.Job) (any, error) {
	var p datasetsPayload
	if err := decodePayload(j, &p); err != nil {
		return nil, err
	}
	names := p.Sources
	if len(names) == 0 {
		for _, s := range datasets.Sources {
			names = append(names, s.Name)
		}
	}
	m := a.Datasets()
	var results []datasets.Result
	activated := false
	// One source failing (a download, a refused checksum sidecar) does not
	// keep the others from updating; the job fails afterwards, and the
	// failed source keeps its last good import.
	var failed []error
	for _, n := range names {
		r, err := m.Update(ctx, n)
		if err != nil {
			a.CountOutbound("datasets", "error")
			if errors.Is(err, datasets.ErrUnknownSource) {
				return nil, worker.Permanent(err)
			}
			if ctx.Err() != nil {
				return nil, err
			}
			failed = append(failed, err)
			continue
		}
		a.CountOutbound("datasets", r.Outcome)
		results = append(results, r)
		switch r.Outcome {
		case datasets.OutcomeActivated:
			activated = true
			if err := a.Store.Emit(ctx, a.Store.Q(), "datasets.activated", map[string]any{"source": r.Source, "import_id": r.ImportID, "row_counts": r.Counts}); err != nil {
				return nil, err
			}
		case datasets.OutcomeRejected:
			if err := a.Store.Emit(ctx, a.Store.Q(), "datasets.rejected", map[string]any{"source": r.Source, "import_id": r.ImportID, "reason": r.Reason}); err != nil {
				return nil, err
			}
		}
	}
	if activated || !a.DataStatus().Loaded {
		if err := a.Reload(ctx); err != nil {
			return nil, err
		}
	}
	if activated {
		if _, _, err := a.EnqueueIdentifyRerun(ctx); err != nil {
			return nil, err
		}
	}
	if len(failed) > 0 {
		return nil, errors.Join(failed...)
	}
	return results, nil
}

// NotifyChanged reports directories of a presentation, in Kura's namespace,
// to the media server. They are translated to the server's namespace and
// stored at once as a notify job that starts after the debounce time. A
// later publish of the same presentation inside that time adds its
// directories to the same job row and pushes the start out, up to
// NotifyMaxWait after the row was created. Nothing is held in memory, so a
// crash inside the debounce window loses nothing: the row is still there at
// the next start. A directory whose ancestor is in the same batch is
// dropped, because a scan of the ancestor covers it.
//
// It returns the translated directories, or nil when no media server is
// enabled.
func (a *App) NotifyChanged(ctx context.Context, presentationID int64, dirs []string) []string {
	cfg, err := a.MediaServer(ctx)
	if err != nil {
		a.Log.Error("read media-server settings", "error", err)
		return nil
	}
	if !cfg.Enabled || len(dirs) == 0 {
		return nil
	}
	mapped := make([]string, 0, len(dirs))
	for _, d := range dirs {
		mapped = append(mapped, cfg.MapPath(d))
	}
	sort.Strings(mapped)
	key := fmt.Sprintf("%s:%d", KindNotify, presentationID)
	res, err := a.Store.EnqueueMerge(ctx, KindNotify, key, a.opts.NotifyDebounce, a.opts.NotifyMaxWait, 5, func(existing []byte) (any, error) {
		p := notifyPayload{PresentationID: presentationID}
		if existing != nil {
			if err := json.Unmarshal(existing, &p); err != nil {
				return nil, fmt.Errorf("pending notify payload: %w", err)
			}
		}
		set := map[string]struct{}{}
		for _, d := range append(p.Dirs, mapped...) {
			set[d] = struct{}{}
		}
		p.Dirs = mediaserver.Minimal(set)
		return p, nil
	})
	if err != nil {
		// The publish itself succeeded; the media server's own periodic
		// scan is the repair path.
		a.Log.Error("queue media-server notification", "dirs", len(mapped), "error", err)
		return mapped
	}
	if res.Created {
		a.wakeWorker()
	}
	return mapped
}

// FlushNotifications makes every pending notify job runnable now, without
// waiting for the debounce.
func (a *App) FlushNotifications() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := a.Store.RunQueuedNow(ctx, KindNotify); err != nil {
		a.Log.Error("flush media-server notifications", "error", err)
		return
	}
	a.wakeWorker()
}

// NotifyJobResult is the stored result of a notify job.
type NotifyJobResult struct {
	Integration string                   `json:"integration"`
	Accepted    []mediaserver.ScanResult `json:"accepted"`
	Skipped     string                   `json:"skipped,omitempty"`
}

func (a *App) runNotify(ctx context.Context, j worker.Job) (any, error) {
	var p notifyPayload
	if err := decodePayload(j, &p); err != nil {
		return nil, err
	}
	cfg, err := a.MediaServer(ctx)
	if err != nil {
		return nil, err
	}
	if !cfg.Enabled {
		return NotifyJobResult{Integration: cfg.Kind, Accepted: []mediaserver.ScanResult{}, Skipped: "the media server is disabled"}, nil
	}
	n := a.newNotifier(cfg, a.SettingBool(ctx, SettingAllowPrivate), func(at mediaserver.Attempt) {
		outcome := "error"
		if at.OK {
			outcome = "ok"
		}
		a.CountOutbound(at.Integration, outcome)
		// Each attempt is an event. The payload holds the directory and
		// the status, never the credential.
		if err := a.Store.Emit(context.WithoutCancel(ctx), a.Store.Q(), "media_server.request", map[string]any{"job_id": j.ID, "integration": at.Integration,
			"operation": at.Operation, "dir": at.Path, "attempt": at.Number, "status": at.Status, "ok": at.OK, "error": at.Error,
			"duration_ms": at.Duration.Milliseconds()}); err != nil {
			a.Log.Error("record media-server attempt", "error", err)
		}
	})
	todo := append([]string(nil), p.Dirs...)
	var transient, permanent []string
	for _, dir := range todo {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r, err := n.ScanDir(ctx, dir)
		var perm *mediaserver.PermanentError
		switch {
		case err == nil:
			// Accepted: the directory leaves the stored payload before
			// the next one is tried, so nothing that happens to this
			// attempt or this process sends it a second time.
			p.Accepted = append(p.Accepted, r)
			p.Dirs = without(p.Dirs, dir)
			if j.Save != nil {
				if err := j.Save(ctx, p); errors.Is(err, store.ErrStaleLease) {
					return nil, err
				} else if err != nil {
					// The next attempt sends this directory again; a
					// second scan of it costs the server a walk, no more.
					a.Log.Warn("record an accepted media-server scan", "job_id", j.ID, "error", err)
				}
			}
		case errors.As(err, &perm):
			permanent = append(permanent, fmt.Sprintf("%s: %v", dir, err))
		default:
			transient = append(transient, fmt.Sprintf("%s: %v", dir, err))
		}
		_ = j.Beat(ctx)
	}
	switch {
	case len(transient) > 0:
		return nil, fmt.Errorf("%d of %d directories were not accepted: %s", len(transient)+len(permanent), len(todo), strings.Join(append(transient, permanent...), "; "))
	case len(permanent) > 0:
		return nil, worker.Permanent(fmt.Errorf("%d of %d directories were refused: %s", len(permanent), len(todo), strings.Join(permanent, "; ")))
	}
	res := NotifyJobResult{Integration: n.Name(), Accepted: p.Accepted}
	if res.Accepted == nil {
		res.Accepted = []mediaserver.ScanResult{}
	}
	return res, nil
}

// without returns list with every occurrence of s left out, in a new slice.
func without(list []string, s string) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		if v != s {
			out = append(out, v)
		}
	}
	return out
}

// PruneInterval is how often retention runs.
const PruneInterval = 24 * time.Hour

// EventResumeWindow is the youngest age at which an event may be deleted,
// whatever the retention setting says: a client of the event stream that
// lost its connection can always resume from anything it saw in the last
// hour.
const EventResumeWindow = time.Hour

// PruneJobResult is the stored result of a prune job.
type PruneJobResult struct {
	store.PruneResult
	JobsDays   int64 `json:"retention_jobs_days"`
	EventsDays int64 `json:"retention_events_days"`
	// HeldByStream is true when a connected event stream's resume point
	// kept events that were otherwise old enough to delete.
	HeldByStream bool `json:"held_by_event_stream"`
	// WebhookDeliveries is the number of delivery-log rows deleted.
	WebhookDeliveries int64 `json:"webhook_deliveries"`
	// TMDBSeries is the number of stored TMDB replies deleted for age.
	TMDBSeries int64 `json:"tmdb_series"`
	// IOCountersFolded is the number of io_counters rows that were summed
	// into another row of their storage root.
	IOCountersFolded int64 `json:"io_counters_folded"`
}

// runPrune applies retention: finished jobs older than retention.jobs_days
// and events older than retention.events_days are deleted. 0 keeps
// everything. The I/O counter rows of the deleted jobs are folded into one
// row per storage root, with the same totals.
//
// Events have two more guards. Nothing younger than EventResumeWindow is
// deleted, and nothing at or above the resume point of the slowest connected
// event stream: a stream reads the table with its own cursor, and a row
// deleted ahead of that cursor would be a gap the client cannot see. A
// client that is not connected has no cursor here; when it reconnects with a
// Last-Event-ID older than the retained log it receives what is left, from
// the oldest retained event on.
func (a *App) runPrune(ctx context.Context, _ worker.Job) (any, error) {
	res := PruneJobResult{JobsDays: a.SettingInt(ctx, SettingRetentionJobs), EventsDays: a.SettingInt(ctx, SettingRetentionEvents)}
	now := a.Store.Clock()
	if res.JobsDays > 0 {
		// The newest job of each recurring key stays: the scheduler reads it
		// to decide when the work is next due.
		keep := []string{KindPrune}
		if plan, err := a.Schedules(ctx); err == nil {
			for _, sc := range plan {
				keep = append(keep, sc.DedupeKey)
			}
		}
		cutoff := now.Add(-time.Duration(res.JobsDays) * 24 * time.Hour)
		n, err := a.Store.PruneJobs(ctx, cutoff, keep)
		if err != nil {
			return nil, fmt.Errorf("prune jobs: %w", err)
		}
		res.Jobs = n
		// The I/O counters of the deleted jobs are only ever read as totals
		// per root: the old rows become one row with the same sums.
		if res.IOCountersFolded, err = a.Store.FoldIOCounters(ctx, cutoff); err != nil {
			return nil, fmt.Errorf("fold I/O counters: %w", err)
		}
	}
	if res.EventsDays > 0 {
		age := time.Duration(res.EventsDays) * 24 * time.Hour
		if age < EventResumeWindow {
			age = EventResumeWindow
		}
		var floor int64
		if fn := a.eventFloor.Load(); fn != nil {
			if id, ok := (*fn)(); ok {
				floor = id
			}
		}
		deleted, mark, err := a.Store.PruneEvents(ctx, now.Add(-age), floor)
		if err != nil {
			return nil, fmt.Errorf("prune events: %w", err)
		}
		res.Events, res.EventsBefore = deleted, mark
		// The delivery log goes with the events it was made from.
		if res.WebhookDeliveries, err = a.Store.Q().PruneWebhookDeliveries(ctx, store.FormatTime(now.Add(-age))); err != nil {
			return nil, fmt.Errorf("prune webhook deliveries: %w", err)
		}
		if floor > 0 {
			if last, err := a.Store.Q().LastEventIDBefore(ctx, store.FormatTime(now.Add(-age))); err == nil && last >= floor {
				res.HeldByStream = true
			}
		}
	}
	// TMDB's terms allow no cache of its data longer than six months.
	n, err := a.pruneTMDB(ctx)
	if err != nil {
		return nil, fmt.Errorf("prune TMDB replies: %w", err)
	}
	res.TMDBSeries = n
	if res.Jobs+res.Events > 0 {
		a.Log.Info("retention", "jobs_deleted", res.Jobs, "events_deleted", res.Events)
	}
	return res, nil
}

// Schedules returns the recurring jobs that apply now: a dataset update per
// interval, one scan per library root and one listing per reference root
// per interval, and retention once a
// day while a retention setting is on. Scans are not scheduled while no
// dataset is loaded, because they could only fail.
func (a *App) Schedules(ctx context.Context) ([]worker.Schedule, error) {
	var out []worker.Schedule
	if a.SettingInt(ctx, SettingRetentionJobs) > 0 || a.SettingInt(ctx, SettingRetentionEvents) > 0 {
		out = append(out, worker.Schedule{Kind: KindPrune, DedupeKey: KindPrune, Payload: struct{}{}, Every: PruneInterval})
	}
	if h := a.SettingInt(ctx, SettingDatasetsInterval); h > 0 {
		out = append(out, worker.Schedule{Kind: KindDatasetsUpdate, DedupeKey: KindDatasetsUpdate, Payload: datasetsPayload{}, Every: time.Duration(h) * time.Hour})
	}
	out = append(out, a.backupSchedules(ctx)...)
	out = append(out, a.webhookSchedules(ctx)...)
	out = append(out, a.aniListSchedules(ctx)...)
	out = append(out, a.arrSchedules(ctx)...)
	out = append(out, a.anidbSchedules(ctx)...)
	out = append(out, a.metadataSchedules(ctx)...)
	if more, err := a.acquireSchedules(ctx); err != nil {
		return out, err
	} else {
		out = append(out, more...)
	}
	m := a.SettingInt(ctx, SettingScanInterval)
	if m <= 0 {
		return out, nil
	}
	roots, err := a.Store.Q().ListStorageRoots(ctx)
	if err != nil {
		return out, err
	}
	out = append(out, a.referenceSchedules(ctx, roots, time.Duration(m)*time.Minute)...)
	if _, _, err := a.Data(ctx); err != nil {
		return out, nil
	}
	for _, r := range roots {
		if r.Kind == "library" {
			out = append(out, worker.Schedule{Kind: KindScanRoot, DedupeKey: importer.DedupeKey(r.ID),
				Payload: scanPayload{RootID: r.ID, Root: r.Name}, Every: time.Duration(m) * time.Minute})
		}
	}
	return out, nil
}

// Wake nudges the worker, for callers that changed a job row themselves.
func (a *App) Wake() { a.wakeWorker() }

// CheckMediaServer tests a media-server configuration without storing it.
func (a *App) CheckMediaServer(ctx context.Context, cfg mediaserver.Config) (mediaserver.CheckResult, error) {
	n := a.newNotifier(cfg, a.SettingBool(ctx, SettingAllowPrivate), func(at mediaserver.Attempt) {
		outcome := "error"
		if at.OK {
			outcome = "ok"
		}
		a.CountOutbound(at.Integration, outcome)
	})
	return n.Check(ctx)
}
