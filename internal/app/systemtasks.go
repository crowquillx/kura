package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/worker"
)

// ErrNoSuchTask reports a task key that is neither in the scheduler's plan
// nor one of the tasks that can be run by hand.
var ErrNoSuchTask = errors.New("no such task")

// ErrTaskNotRunnable reports a known task that does not apply now (its
// setting is 0, or nothing needs it), so running it could only do nothing
// or fail.
var ErrTaskNotRunnable = errors.New("task does not apply now")

// SystemTask is one kind of recurring work as the System page shows it:
// what the scheduler's plan holds for it now and what the jobs table says
// about its newest run. It is read, never stored: the plan and the jobs
// table stay the only state (worker.Scheduler keeps none of its own).
type SystemTask struct {
	// Key is the dedupe key the scheduler queues the work under. It names
	// the task in POST /system/tasks/{key}/run.
	Key         string
	Kind        string
	Name        string
	Description string
	// Scheduled is true when the plan holds the task now; Every is then its
	// interval. OffReason says, when it is not, what would schedule it.
	Scheduled bool
	Every     time.Duration
	OffReason string
	// Runnable: "Run now" queues it. Everything in the plan is runnable,
	// and a few tasks that do something useful even while their schedule is
	// off (a dataset update, a backup, a scan of a root).
	Runnable bool
	// Last is the newest job with the key, or nil.
	Last *db.Job
	// NextAt is when the scheduler queues it next: zero while it is not
	// scheduled or a run is queued or running; the current time when it is
	// due at the next tick.
	NextAt time.Time

	run func(context.Context) (int64, bool, error)
}

// taskInfo is what the catalogue says about a kind of task. off is the
// sentence shown while the plan does not hold the task.
type taskInfo struct {
	name, description, off string
}

// taskCatalogue names the recurring work in the order the System page lists
// it. A kind the plan holds that is missing here is still listed, under its
// kind; monitor_search is left out on purpose (one row per monitor, and
// off by default since search.interval_hours became 0).
var taskCatalogue = []struct {
	kind string
	info taskInfo
}{
	{KindDatasetsUpdate, taskInfo{"Dataset update", "Downloads the mapping datasets (Animap, then Anime-Lists) and activates them when they parse; Animap must match its published checksum.", "Off: datasets.update_interval_hours is 0."}},
	{KindScanRoot, taskInfo{"Library scan", "Lists a library root and identifies what its links point at. Reads names, sizes and link targets only.", "Off: scan.interval_minutes is 0, or no dataset is loaded."}},
	{KindScanReference, taskInfo{"Reference listing", "Lists a reference library's folders so that Kura knows which anime it already holds. Nothing in it is opened or followed.", "Off: scan.interval_minutes is 0."}},
	{KindRSSSync, taskInfo{"RSS sync", "Reads the newest releases of every indexer with RSS on and grabs what a monitor wants.", "Runs while an enabled indexer has RSS on, something is monitored, a dataset is loaded and rss.interval_minutes is above 0."}},
	{KindWantedSweep, taskInfo{"Wanted search", "Searches a few monitored anime that still want episodes or upgrades, under the hourly cap per indexer.", "Runs while something is monitored, an indexer exists, a dataset is loaded and search.sweep_interval_minutes is above 0."}},
	{KindAcquisitionSweep, taskInfo{"Download progress", "Asks the download backends how each download in flight is doing and moves it on.", "Runs while a download is in flight."}},
	{KindAcquisitionHealth, taskInfo{"Download file check", "Checks that the files of finished downloads are still on their mount.", "Runs while an acquisition exists and acquire.health_interval_minutes is above 0."}},
	{KindMetadataRefresh, taskInfo{"Metadata refresh", "Refreshes titles, dates and episode details of anime whose metadata is due, from ani.zip and AniList.", "Runs while AniList or ani.zip may be asked (Settings → Metadata)."}},
	{KindMetadataImages, taskInfo{"Image downloads", "Downloads the posters and stills the metadata named into Kura's image cache.", "Runs while images are waiting and metadata.images is on."}},
	{KindAniListSync, taskInfo{"AniList sync", "Reads the connected AniList account's lists and the sequels of monitored anime.", "Runs while an AniList account is connected or something is monitored, and anilist.sync_interval_hours is above 0."}},
	{KindArrSync, taskInfo{"Sonarr profile sync", "Copies the scoring of quality profiles linked to a Sonarr instance.", "Runs while a quality profile is linked to a Sonarr instance and arr.sync_interval_hours is above 0."}},
	{KindAniDBMetadata, taskInfo{"AniDB metadata", "Fills gaps in metadata from AniDB's HTTP API, within AniDB's limits.", "Runs while the AniDB HTTP client is configured and switched on."}},
	{KindAniDBFileLookups, taskInfo{"File record lookups", "Asks ani.zip, then AniDB, for the file records of files whose hash an index supplied.", "Runs while ani.zip's file API or AniDB's UDP client may be asked."}},
	{KindAniDBKeepAlive, taskInfo{"AniDB session keep-alive", "Keeps the AniDB UDP session open while lookups wait.", "Runs while an AniDB UDP session is open."}},
	{KindWebhooks, taskInfo{"Webhook deliveries", "Sends the messages waiting for the configured webhooks.", "Runs while a webhook is switched on or a message is waiting."}},
	{KindBackup, taskInfo{"Backup", "Writes the database and the dataset files into the backups folder. The key file is never in it.", "Off: backup.schedule_hours is 0."}},
	{KindPrune, taskInfo{"Retention clean-up", "Deletes finished jobs and events older than the retention settings.", "Off: retention.jobs_days and retention.events_days are both 0."}},
}

// SystemTasks lists the recurring work: every task the scheduler's plan
// holds now, and the catalogued tasks it does not hold, with the reason.
func (a *App) SystemTasks(ctx context.Context) ([]SystemTask, error) {
	plan, err := a.Schedules(ctx)
	if err != nil {
		return nil, fmt.Errorf("schedules: %w", err)
	}
	roots, err := a.Store.R().ListStorageRoots(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage roots: %w", err)
	}
	byKey := map[string]worker.Schedule{}
	for _, sc := range plan {
		byKey[sc.DedupeKey] = sc
	}
	var out []SystemTask
	seen := map[string]bool{}
	add := func(key, kind string, info taskInfo, fallback func(context.Context) (int64, bool, error)) {
		t := SystemTask{Key: key, Kind: kind, Name: info.name, Description: info.description}
		if sc, ok := byKey[key]; ok && sc.Every > 0 {
			t.Scheduled, t.Every, t.Runnable = true, sc.Every, true
			t.run = func(ctx context.Context) (int64, bool, error) {
				return a.enqueue(ctx, sc.Kind, sc.DedupeKey, sc.Payload, store.EnqueueOptions{MaxAttempts: sc.MaxAttempts})
			}
		} else {
			t.OffReason = info.off
			if fallback != nil {
				t.Runnable, t.run = true, fallback
			}
		}
		seen[key] = true
		out = append(out, t)
	}
	for _, c := range taskCatalogue {
		switch c.kind {
		case KindScanRoot, KindScanReference:
			want := "library"
			if c.kind == KindScanReference {
				want = importer.RootReference
			}
			for _, r := range roots {
				if r.Kind != want {
					continue
				}
				info := c.info
				info.name = info.name + ": " + r.Name
				root := r
				if c.kind == KindScanRoot {
					add(importer.DedupeKey(r.ID), c.kind, info, func(ctx context.Context) (int64, bool, error) { return a.EnqueueScan(ctx, root) })
				} else {
					add(importer.ReferenceDedupeKey(r.ID), c.kind, info, func(ctx context.Context) (int64, bool, error) { return a.EnqueueReferenceScan(ctx, root) })
				}
			}
		case KindDatasetsUpdate:
			add(c.kind, c.kind, c.info, func(ctx context.Context) (int64, bool, error) { return a.EnqueueDatasetsUpdate(ctx, nil) })
		case KindBackup:
			add(c.kind, c.kind, c.info, func(ctx context.Context) (int64, bool, error) { return a.EnqueueBackup(ctx, false) })
		default:
			add(c.kind, c.kind, c.info, nil)
		}
	}
	// What the plan holds and the catalogue does not know, so that a new
	// schedule is never invisible here.
	for _, sc := range plan {
		if seen[sc.DedupeKey] || sc.Kind == KindMonitorSearch || sc.Every <= 0 {
			continue
		}
		add(sc.DedupeKey, sc.Kind, taskInfo{name: strings.ReplaceAll(sc.Kind, "_", " ")}, nil)
	}

	now := a.Store.Clock()
	for i := range out {
		t := &out[i]
		last, err := a.Store.R().LatestJobByDedupeKey(ctx, t.Key)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return nil, fmt.Errorf("latest job of %s: %w", t.Key, err)
		default:
			t.Last = &last
		}
		if !t.Scheduled {
			continue
		}
		if t.Last == nil {
			t.NextAt = now
			continue
		}
		if t.Last.State == "queued" || t.Last.State == "running" {
			continue
		}
		// The scheduler's own rule (worker.Scheduler.RunOnce): due once the
		// newest job was created at least Every ago.
		if created, err := store.ParseTime(t.Last.CreatedAt); err == nil {
			t.NextAt = created.Add(t.Every)
			if t.NextAt.Before(now) {
				t.NextAt = now
			}
		} else {
			t.NextAt = now
		}
	}
	return out, nil
}

// RunSystemTask queues a task now, under the key and with the payload the
// scheduler would use. created is false when a run is already queued or
// running; the job ID is then that run's.
func (a *App) RunSystemTask(ctx context.Context, key string) (int64, bool, error) {
	tasks, err := a.SystemTasks(ctx)
	if err != nil {
		return 0, false, err
	}
	for _, t := range tasks {
		if t.Key != key {
			continue
		}
		if !t.Runnable || t.run == nil {
			return 0, false, ErrTaskNotRunnable
		}
		return t.run(ctx)
	}
	return 0, false, ErrNoSuchTask
}
