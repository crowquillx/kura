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
- **Jobs.** `Handlers()` returns the handlers for `scan_root`, `identify_rerun`, `publish`, `datasets_update` and `notify_media_server`; `Schedules` returns the recurring jobs that apply now. `EnqueueScan`, `EnqueuePublish`, `EnqueueDatasetsUpdate` and `EnqueueIdentifyRerun` queue work with a dedupe key.

## What the job handlers do

| Kind | Dedupe key | Work | Follow-up |
|---|---|---|---|
| `scan_root` | `scan_root:<root id>` | `importer.Engine.Run` with the job's heartbeat | When the run changed something: a `scan.completed` event, and a publish of every presentation if `publish.auto` is true |
| `identify_rerun` | `identify_rerun` | `Engine.Reidentify` | A publish of every presentation if something changed and `publish.auto` is true |
| `publish` | `publish:<presentation id>` | `Publish` | The changed directories go to the media-server coalescer |
| `datasets_update` | `datasets_update` | `Manager.Update` for each source | On activation: `Reload` and an `identify_rerun` |
| `notify_media_server` | `notify_media_server:<hash of the batch>` | One scan request per directory | — |

`publish.auto` is false by default: publishing is explicit until the user turns it on. Every presentation draws on the same identifications, so "the affected presentations" is all of them.

A job that cannot succeed by waiting (no dataset imported, a mass-removal gate, a credential the media server refuses) fails at once instead of being retried.

## Media-server notifications

After a publish, `Result.ChangedDirs` is turned into the directories to report: a changed directory that still exists is reported as it is; one that was removed is replaced by its nearest existing ancestor inside the presentation root, because Silo rejects a scan of a missing path and cleans a vanished folder up through its parent. They are translated into the media server's namespace and handed to a `mediaserver.Coalescer`. Each batch becomes one `notify_media_server` job with five attempts.

Limits:

- The coalescer is in memory. A crash inside the debounce window (5 s) loses that batch. `Close` flushes it. Silo's realtime monitoring and its periodic scan are the repair path.
- A retried notify job skips the directories that an earlier attempt of the same job got accepted, but only within one process: after a restart it sends the whole batch again. A repeated scan of an unchanged directory is cheap on the Silo side (`docs/research/silo.md`, section 5).
- The command line's `kura publish` does not notify. Only the server's publish job does.
- The command line's `import` job kind and the server's `scan_root` kind have different dedupe keys, so a command-line import and a server scan of the same root can overlap. Both are idempotent; do not run them together on purpose.
