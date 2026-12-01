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
	"github.com/crowquillx/kura/internal/mediaserver"
	"github.com/crowquillx/kura/internal/publish"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/worker"
)

// Job kinds run by the server's worker. The command line's own "import"
// kind is leased only by the command line.
const (
	KindScanRoot       = "scan_root"
	KindIdentifyRerun  = "identify_rerun"
	KindPublish        = "publish"
	KindDatasetsUpdate = "datasets_update"
	KindNotify         = "notify_media_server"
)

// JobKinds lists the kinds in a fixed order.
var JobKinds = []string{KindDatasetsUpdate, KindIdentifyRerun, KindNotify, KindPublish, KindScanRoot}

type scanPayload struct {
	RootID int64  `json:"root_id"`
	Root   string `json:"root"`
}

type publishPayload struct {
	PresentationID int64 `json:"presentation_id"`
	Force          bool  `json:"force,omitempty"`
}

type datasetsPayload struct {
	Sources []string `json:"sources,omitempty"`
}

type notifyPayload struct {
	// Dirs are directories in the media server's namespace.
	Dirs []string `json:"dirs"`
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
	return a.enqueue(ctx, KindScanRoot, fmt.Sprintf("%s:%d", KindScanRoot, root.ID), scanPayload{RootID: root.ID, Root: root.Name}, store.EnqueueOptions{})
}

// EnqueuePublish queues a publish of one presentation.
func (a *App) EnqueuePublish(ctx context.Context, presentationID int64, force bool) (int64, bool, error) {
	return a.enqueue(ctx, KindPublish, fmt.Sprintf("%s:%d", KindPublish, presentationID), publishPayload{PresentationID: presentationID, Force: force}, store.EnqueueOptions{})
}

// EnqueueDatasetsUpdate queues a download of the named datasets, or of all
// of them.
func (a *App) EnqueueDatasetsUpdate(ctx context.Context, sources []string) (int64, bool, error) {
	return a.enqueue(ctx, KindDatasetsUpdate, KindDatasetsUpdate, datasetsPayload{Sources: sources}, store.EnqueueOptions{})
}

// EnqueueIdentifyRerun queues a re-identification of every asset.
func (a *App) EnqueueIdentifyRerun(ctx context.Context) (int64, bool, error) {
	return a.enqueue(ctx, KindIdentifyRerun, KindIdentifyRerun, struct{}{}, store.EnqueueOptions{})
}

// Handlers returns the job handlers, by kind.
func (a *App) Handlers() map[string]worker.Handler {
	return map[string]worker.Handler{
		KindScanRoot:       a.runScan,
		KindIdentifyRerun:  a.runIdentify,
		KindPublish:        a.runPublish,
		KindDatasetsUpdate: a.runDatasets,
		KindNotify:         a.runNotify,
	}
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
	if rep.Changed() {
		if err := a.Store.Emit(ctx, a.Store.Q(), "scan.completed", map[string]any{"root": rep.Root, "job_id": j.ID,
			"assets_new": rep.AssetsNew, "assets_changed": rep.AssetsChanged, "sources_new": rep.SourcesNew, "sources_changed": rep.SourcesChanged,
			"sources_gone": rep.SourcesGone, "identifications_created": rep.Identify.Created, "by_status": rep.Identify.ByStatus}); err != nil {
			return nil, err
		}
		if err := a.autoPublish(ctx); err != nil {
			return nil, err
		}
	}
	return rep, nil
}

func (a *App) runIdentify(ctx context.Context, j worker.Job) (any, error) {
	e, err := a.Engine(ctx)
	if err != nil {
		return nil, noData(err)
	}
	stats, err := e.Reidentify(ctx)
	if err != nil {
		return nil, err
	}
	if stats.Created > 0 {
		if err := a.autoPublish(ctx); err != nil {
			return nil, err
		}
	}
	return stats, nil
}

// autoPublish queues a publish of every presentation when the publish.auto
// setting is on. Every presentation draws on the same identifications, so
// each one is affected by a change to them.
func (a *App) autoPublish(ctx context.Context) error {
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
		Warnings: out.Result.Warnings, Mounts: out.Mounts}
	if len(out.Result.ChangedDirs) > 0 {
		res.Notified = a.NotifyChanged(ctx, a.scanDirs(ctx, pres.RootPath, out.Result))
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
	for _, n := range names {
		r, err := m.Update(ctx, n)
		if err != nil {
			a.CountOutbound("datasets", "error")
			if errors.Is(err, datasets.ErrUnknownSource) {
				return nil, worker.Permanent(err)
			}
			return nil, err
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
	return results, nil
}

// NotifyChanged reports directories of a presentation, in Kura's namespace,
// to the media server. They are translated to the server's namespace and
// handed to the coalescer, which queues one notify job per burst. It returns
// the translated directories, or nil when no media server is enabled.
func (a *App) NotifyChanged(ctx context.Context, dirs []string) []string {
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
	a.coalescer.Add(mapped...)
	return mapped
}

// FlushNotifications queues whatever the coalescer is holding, without
// waiting for the debounce.
func (a *App) FlushNotifications() { a.coalescer.FlushNow() }

// flushNotifications is the coalescer's sink: one durable job per batch.
func (a *App) flushNotifications(dirs []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	sum := sha256.Sum256([]byte(strings.Join(dirs, "\x00")))
	key := KindNotify + ":" + hex.EncodeToString(sum[:8])
	if _, _, err := a.enqueue(ctx, KindNotify, key, notifyPayload{Dirs: dirs}, store.EnqueueOptions{MaxAttempts: 5}); err != nil {
		a.Log.Error("queue media-server notification", "dirs", len(dirs), "error", err)
	}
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
	res := NotifyJobResult{Integration: n.Name(), Accepted: []mediaserver.ScanResult{}}
	done := a.notifiedDirs(j.ID)
	var transient, permanent []string
	for _, dir := range p.Dirs {
		if done[dir] {
			continue // accepted in an earlier attempt of this job
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r, err := n.ScanDir(ctx, dir)
		var perm *mediaserver.PermanentError
		switch {
		case err == nil:
			res.Accepted = append(res.Accepted, r)
			a.markNotified(j.ID, dir)
		case errors.As(err, &perm):
			permanent = append(permanent, fmt.Sprintf("%s: %v", dir, err))
		default:
			transient = append(transient, fmt.Sprintf("%s: %v", dir, err))
		}
		_ = j.Beat(ctx)
	}
	switch {
	case len(transient) > 0:
		return nil, fmt.Errorf("%d of %d directories were not accepted: %s", len(transient)+len(permanent), len(p.Dirs), strings.Join(append(transient, permanent...), "; "))
	case len(permanent) > 0:
		a.forgetNotified(j.ID)
		return nil, worker.Permanent(fmt.Errorf("%d of %d directories were refused: %s", len(permanent), len(p.Dirs), strings.Join(permanent, "; ")))
	}
	a.forgetNotified(j.ID)
	return res, nil
}

func (a *App) notifiedDirs(jobID int64) map[string]bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[string]bool{}
	for d := range a.notified[jobID] {
		out[d] = true
	}
	return out
}

func (a *App) markNotified(jobID int64, dir string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.notified[jobID] == nil {
		a.notified[jobID] = map[string]bool{}
	}
	a.notified[jobID][dir] = true
}

func (a *App) forgetNotified(jobID int64) {
	a.mu.Lock()
	delete(a.notified, jobID)
	a.mu.Unlock()
}

// Schedules returns the recurring jobs that apply now: a dataset update per
// interval and one scan per library root per interval. Scans are not
// scheduled while no dataset is loaded, because they could only fail.
func (a *App) Schedules(ctx context.Context) ([]worker.Schedule, error) {
	var out []worker.Schedule
	if h := a.SettingInt(ctx, SettingDatasetsInterval); h > 0 {
		out = append(out, worker.Schedule{Kind: KindDatasetsUpdate, DedupeKey: KindDatasetsUpdate, Payload: datasetsPayload{}, Every: time.Duration(h) * time.Hour})
	}
	m := a.SettingInt(ctx, SettingScanInterval)
	if m <= 0 {
		return out, nil
	}
	if _, _, err := a.Data(ctx); err != nil {
		return out, nil
	}
	roots, err := a.Store.Q().ListStorageRoots(ctx)
	if err != nil {
		return out, err
	}
	for _, r := range roots {
		if r.Kind == "library" {
			out = append(out, worker.Schedule{Kind: KindScanRoot, DedupeKey: fmt.Sprintf("%s:%d", KindScanRoot, r.ID),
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
