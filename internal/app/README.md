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

## Acquisition (added 2026-11-30)

`acquire.go` wires `internal/acquire`:

- **Clients that live longer than a job.** `IndexerClient`, `BackendAdapter`, `SeaDexClient` and the external-index client are kept per row and rebuilt when the row's `updated_at` or `network.allow_private` changes. They hold rate limiters, response caches and a qBittorrent session.
- **`AcquireEngine`** builds an engine over the current settings. The engine holds nothing between calls. Its callbacks are: `Data`, `Indexers`, `SeaDex`, `ExtIndex`, `Backend`, `Importer` (the import engine), `Publish` (every presentation, only when `publish.auto` is on), `Notify` (the directories that hold links to the given content paths, through `NotifyChanged`), `RootHealthy` (the mount probe) and `Wake` (queue the advance job).
- **Interactive searches** are kept in memory for 15 minutes (`KeepSearch`, `KeptSearch`), so a result can be grabbed by its key.

| Kind | Dedupe key | Work | Scheduled |
|---|---|---|---|
| `monitor_search` | `monitor_search:<monitor id>` | `Engine.RunMonitorSearch` | Per enabled monitor every `search.interval_hours` plus the monitor's jitter, while an indexer and a dataset exist |
| `rss_sync` | `rss_sync` | `Engine.RSSSync` over the indexers with RSS on | Every `rss.interval_minutes`, while a monitor and an RSS indexer exist |
| `acquisition_advance` | `acquisition:<id>` | `Engine.Advance`; an error is counted on the acquisition (`NoteError`), which fails it for good at the limit | Queued when an acquisition is created or moved, and by the sweep |
| `acquisition_sweep` | `acquisition_sweep` | Queues the advance job of every acquisition that still has work | Every minute, only while such an acquisition exists |
| `acquisition_health` | `acquisition_health` | `Engine.Reconcile` | Every `acquire.health_interval_minutes`, while any acquisition exists |

An acquisition that waits for its backend is not polled by a job that sleeps: its advance job ends after a few short polls, and the sweep starts the next one. So a waiting acquisition is looked at about once a minute.

Settings added: `acquire.remove_replaced`, `acquire.not_cached_block_hours`, `acquire.failed_block_hours`, `acquire.min_confidence`, `acquire.health_interval_minutes`, `search.interval_hours`, `search.floor_minutes`, `search.max_queries`, `rss.interval_minutes`, `index.animetosho.enabled`, `index.animetosho.base_url` (type `url`). SeaDex is one object under the key `seadex` (`SeaDexConfig`, `SetSeaDexConfig`).

`Options.TuneIndexer`, `TuneIndexerClient`, `TuneSeaDex`, `TuneExtIndex` and `SetAcquireHook` exist for tests: they remove rate-limit waits and stop the engine between steps.

Limits:

- The interactive search result is lost at a restart.
- Outbound requests to backends are not counted in the metrics; indexer, SeaDex and index requests are.
- `Publish` publishes every presentation, as `AutoPublish` does.

## AniDB

Added on 2026-11-30. `anidb.go` (settings, clients, status, test), `anidb_meta.go` (metadata store, refresh, titles, sidecar-only publish), `anidb_lookup.go` (file lookups), `franchise.go`. **Never run against AniDB.**

- **Settings.** One object under the key `anidb` (`AniDBSettings`, `SetAniDBSettings`): the main switch, the two channel switches, the HTTP and UDP client names and versions, the account, the daily budgets (bounded by `MaxHTTPDailyBudget` and `MaxUDPDailyBudget`), the UDP local port, keep-alive, and the two schedule switches. The password is kept when an update does not send it. Two ordinary settings: `metadata.title_language_order` (type `lang_list`, a list or a comma-separated string) and `metadata.anidb_images`.
- **Clients.** `anidbClients` builds the HTTP, UDP and image clients from the settings and keeps each until the part of the configuration that concerns it changes; a replaced UDP client is logged out first. Their limiter state and the HTTP reply cache are in SQL (`anidb_state`, `anidb_http_cache`). The limiter clock is the store's clock. `Close` logs out.
- **Jobs.**

| Kind | Dedupe key | Work | Scheduled |
|---|---|---|---|
| `anidb_metadata` | `anidb_metadata`, or `anidb_metadata:<aid>` for one anime | Up to 8 anime: library anime first (never fetched, then oldest fetch), then monitored anime outside the library. Stores metadata, fills `episodes.anidb_eid` and titles, rebuilds the title index, rewrites sidecars and queues the media-server notification | Every 15 minutes while the HTTP client is configured and `metadata_backfill` is on |
| `anidb_file_lookups` | `anidb_file_lookups` | Creates a lookup per `(ED2K, exact size)` an index supplied for a file no person decided; asks about up to 10 due ones; queues `identify_rerun` for the assets of every hit | Every 5 minutes while the UDP client is configured and `file_lookups` is on |
| `anidb_keepalive` | `anidb_keepalive` | One `PING` on a quiet session | Every 10 minutes, only with `udp_keepalive` on |

  A job that meets a budget, a back-off or a missing configuration ends without an error and says why in `stopped`; retrying it seconds later could only repeat the refusal. Each is scheduled with one attempt.
- **`AniDBFile(ed2k, size)`** is the lookup behind `identify.ExternalIndex.AniDBFile`; the index client gets it as `extindex.Client.AniDB`. Episode IDs become coordinates from `anidb_episodes`, `episodes.anidb_eid`, the datasets, or the record's own episode number; one `EPISODE` packet is spent on an ID none of them knows. A record whose episodes could not be resolved yet is stored on its pending lookup, so `FILE` is not sent twice for it.
- **`PublishMetadata(aids)`** plans each presentation and applies only the `write_file` operations inside the show folders of those anime that are already published (an episode `.nfo` only beside a link that exists), then reports the changed directories with `NotifyChanged`. It never applies a link operation, whatever a full publish would have to do, and it runs whether or not `publish.auto` is on.
- **Titles.** `Data` returns a title index built from the dataset titles and `anidb_titles`; `RefreshTitles` rebuilds it after a refresh. `SearchTitles` is the search planner's title source.
- **Franchise.** `FranchiseOf`, `FranchiseIDs`, `Related`, `SetFranchiseOverride`: connected components over `FranchiseRelations`, read in both directions, overrides applied last.
- **`Open`** sets the database files to mode 0600.

`Options.TuneAniDB` exists for tests: it points the clients at fakes and replaces the limiter clock.

Limits: the session is per process; a lookup whose files were all decided by a person stays `pending` and counts as due; `PublishMetadata` holds the presentation's publish lock while it plans the whole tree.

## Metadata without AniDB, and the franchise layout (added 2026-11-30)

`metadata.go` wires `internal/anilist`, `internal/anizip` and `internal/artwork`: their SQL caches (`anilist_media`, `anizip_cache`), the per-anime state (`metadata_state`), the image queue (`metadata_images`), and the conversion of their answers into `library.Facts`, which `library.Merge` combines behind AniDB's metadata. `libraryInputsFor` is the one place the planner's inputs are assembled: `library.Load`, AniDB posters, the merge, the cached images, and for a franchise presentation the stored layout and the group of every anime.

`Options.Metadata` names the three services. **Its zero value disables them**, whatever the settings say, so a test that does not set it reaches no network. The command line passes `DefaultMetadataServices()`.

| Function | What it does |
|---|---|
| `RefreshMetadata(aid, force)` | ani.zip for the episodes; AniList for the anime and, over the relation types of `metadata.franchise_relations`, everything reachable from it; queues the images; records when the anime is due again. A source that is off or down is skipped |
| `DownloadImages(limit, maxThumbs, beat)` | Posters, backdrops and banners first, then stills; a failure is recorded and tried again later, three times in all |
| `DueMetadata` | Library anime never fetched, then those past `next_at` |
| `runMetadataRefresh` | The job: a batch of 40 within three minutes, show-level images, then `PublishMetadata` for what changed, then the automatic publish when a scan asked for it. Stills are left to `metadata_images` |
| `metadataBeforePublish` | Called by the scan job instead of `AutoPublish` when a source can be asked and something is due: the refresh job publishes when it ends, whatever it achieved |
| `franchiseRoots`, `franchiseGroups` (`franchise.go`) | The connected components over AniDB's relations and AniList's, and the planner's group per anime with the overrides resolved |
| `PresentationShows`, `RenumberShow`, `RenameShow`, `PlaceSeason`, `ConvertPresentation` (`layout.go`) | The stored layout and the explicit actions on it. Each of the first four changes rows only; the next publish moves links |

`PublishMetadata` works in both modes: in mode `franchise` the folders it may write into are the shows the given anime are placed in. It applies `write_file` operations only, and a still, like an episode's `.nfo`, only beside a link that is already published.

Not done: the per-minute AniList limit is per process; stills are held in memory for a plan; nothing proposes joining two published shows when relations arrive late.
