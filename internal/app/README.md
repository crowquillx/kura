# internal/app

The one place that wires Kura's runtime. The command line and the HTTP server both build on `App`, so a behaviour exists once.

```go
rt, _ := app.Open(ctx, app.Options{DataDir: "data"})   // opens data/kura.db, applies migrations
defer rt.Close()
rt.Reload(ctx)                 // parse active datasets + overrides, swap the index in
e, _ := rt.Engine(ctx)         // import engine over the current index
out, _ := rt.Publish(ctx, pres, app.PublishOptions{DryRun: true})
```

- **Store** (`rt.Store`) and **dataset manager** (`rt.Datasets()`).
- **Mapping index.** `Data` returns the current generation: the `datasets.Loaded` and the title index built from it. A generation is immutable and is replaced as a whole through an atomic pointer, so a reader sees the old index or the new one, never a mixture. `Reload` builds the next generation; call it after a dataset import and after a mapping override changes. When a reload fails, the previous generation stays in use and `DataStatus` reports the error.
- **Filesystem.** `FS()` is the metadata-only filesystem for library roots and mounts (`Options.FS` replaces it; the command line's manifest mode and the tests do). `RootFS(id)` wraps it in one `fsmeta.Counting` per storage root for probes and path checks made outside an import; `LiveIO` returns those counters. An import counts its own calls per root and stores them in `io_counters`, so the two never count the same call. `LocalFS()` is always the real filesystem: a presentation root is a real directory even when `FS` is replaced.
- **Publish.** `Publish` is the sequence the command line used to hold: load the planner's inputs, plan the tree, probe the mounts, build the publisher, and unless `DryRun` is set recover the journal, store new folder names and apply. One apply runs per presentation at a time (a mutex per presentation). `RecoverAll` settles the journal of every presentation; the server runs it before any job.
- **Settings.** `SettingDefs` lists the typed settings the API exposes. `SetSettings` stores all or nothing. The media-server configuration is separate (`MediaServer`, `SetMediaServer`) because it holds a secret.
- **Jobs.** `Handlers()` returns the handlers for `scan_root`, `identify_rerun`, `publish`, `datasets_update`, `notify_media_server` and `prune`; `Schedules` returns the recurring jobs that apply now. `EnqueueScan`, `EnqueuePublish`, `EnqueueDatasetsUpdate`, `EnqueueIdentifyRerun` and `EnqueueIdentifyRerunScope` queue work with a dedupe key.

## What the job handlers do

| Kind | Dedupe key | Work | Follow-up |
|---|---|---|---|
| `scan_root` | `scan_root:<root id>` (`importer.DedupeKey`; the command line's `import` queues the same kind under the same key) | `importer.Engine.Run` with the job's heartbeat | When the run changed something: a `scan.completed` event, and a publish of every presentation if `publish.auto` is true |
| `identify_rerun` | `identify_rerun` for everything; `identify_rerun:folder:<hash>` for one release folder; `identify_rerun:assets:<hash>` for a set of assets (`RerunDedupeKey`) | `Engine.ReidentifyScope` | A publish of every presentation if something changed and `publish.auto` is true |
| `publish` | `publish:<presentation id>` | `Publish` | The changed directories are stored as a `notify_media_server` job |
| `datasets_update` | `datasets_update` | `Manager.Update` for each source | On activation: `Reload` and an `identify_rerun` |
| `notify_media_server` | `notify_media_server:<presentation id>` (and `…:2` while the first is running) | One scan request per directory | — |
| `prune` | `prune` | Retention: see below | — |

`publish.auto` is false by default: publishing is explicit until the user turns it on. Every presentation draws on the same identifications, so "the affected presentations" is all of them.

A job that cannot succeed by waiting (no dataset imported, a mass-removal gate, a credential the media server refuses) fails at once instead of being retried.

## Media-server notifications

After a publish, `Result.ChangedDirs` is turned into the directories to report: a changed directory that still exists is reported as it is; one that was removed is replaced by its nearest existing ancestor inside the presentation root, because Silo rejects a scan of a missing path and cleans a vanished folder up through its parent. They are translated into the media server's namespace and stored at once (`NotifyChanged`) as a `notify_media_server` job with five attempts that becomes runnable after the debounce time (5 s).

The job row is the pending batch. A later publish of the same presentation inside the window adds its directories to the same row (`store.EnqueueMerge`) and pushes the start out by another 5 s, up to 30 s after the row was created; a directory whose ancestor is in the batch is dropped. Nothing is held in memory, so a crash inside the debounce window loses nothing: the row is still queued at the next start. While a batch is being sent, new directories collect in a second row.

Limits:

- The row is written when `Publish` returns, not inside the publisher's own transactions. A crash in the instant between the last journal commit and that insert loses the batch: the re-run publish finds nothing left to do and reports no change. Silo's realtime monitoring and its periodic scan are the repair path.
- A retried notify job skips the directories that an earlier attempt of the same job got accepted, but only within one process: after a restart it sends the whole batch again. A repeated scan of an unchanged directory is cheap on the Silo side (`docs/research/silo.md`, section 5).
- The command line's `kura publish` does not notify. Only the server's publish job does.

## Retention

The `prune` job runs once a day while a retention setting is on (`PruneInterval`), and applies:

| Setting | Default | Deletes |
|---|---|---|
| `retention.jobs_days` | 30 | Finished jobs (succeeded, failed, cancelled) that finished longer ago. 0 keeps every job. |
| `retention.events_days` | 90 | Events written longer ago. 0 keeps every event. |

Rules that hold whatever the settings say:

- The newest job of each recurring key (every schedule's key, and `prune`) is kept. The scheduler reads it to decide when the work is next due; without it, a retention shorter than an interval would make the work run again at once.
- `io_counters` rows of a deleted job keep their numbers, so the metrics totals do not drop.
- No event younger than one hour is deleted (`EventResumeWindow`), so a client of the event stream that lost its connection can resume from anything it saw in the last hour.
- No event at or above the resume point of the slowest **connected** event stream is deleted. Each stream reads the table with its own cursor; the HTTP server reports the lowest one through `SetEventFloor`. A row deleted ahead of a cursor would be a gap the client cannot see.

What this does not do: a client that is not connected has no cursor here. If it reconnects with a `Last-Event-ID` older than the retained log, it receives what is left, from the oldest retained event on, with no marker that events in between are gone. `events_retention.prune_before_id` says how far the log has been cut. `io_counters` rows themselves are not pruned.
