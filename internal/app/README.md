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
- **Filesystem.** `FS()` is the metadata-only filesystem for library roots and mounts (`Options.FS` replaces it; the command line's manifest mode and the tests do). On the real filesystem it is an `fsmeta.Router` with one `OSFS` per storage root path, so each root has its own in-flight cap; `RootsChanged` re-registers the paths after a root is created, changed or deleted, and `ProbeRoot` registers the root it probes. `RootFS(id)` wraps it in one `fsmeta.Counting` per storage root for probes and path checks made outside an import; `LiveIO` returns those counters. An import counts its own calls per root and stores them in `io_counters`, so the two never count the same call. `LocalFS()` is always the real filesystem: a presentation root is a real directory even when `FS` is replaced.
- **Publish.** `Publish` is the sequence the command line used to hold: load the planner's inputs, plan the tree, probe the mounts, build the publisher, and unless `DryRun` is set recover the journal, store new folder names and apply. One apply runs per presentation at a time (a mutex per presentation). `RecoverAll` settles the journal of every presentation; the server runs it before any job.
- **Settings.** `SettingDefs` lists the typed settings the API exposes. `SetSettings` stores all or nothing. The media-server configuration is separate (`MediaServer`, `SetMediaServer`) because it holds a secret.
- **Jobs.** `Handlers()` returns the handlers for `scan_root`, `identify_rerun`, `publish`, `datasets_update`, `notify_media_server` and `prune`; `Schedules` returns the recurring jobs that apply now. `EnqueueScan`, `EnqueuePublish`, `EnqueueDatasetsUpdate`, `EnqueueIdentifyRerun` and `EnqueueIdentifyRerunScope` queue work with a dedupe key. `SystemTasks` lists the recurring work for the System page (the plan, a fixed catalogue of names and of what schedules each task, and the newest job per dedupe key); `RunSystemTask` queues one under the scheduler's own key and payload (`systemtasks.go`).

## What the job handlers do

| Kind | Dedupe key | Work | Follow-up |
|---|---|---|---|
| `scan_root` | `scan_root:<root id>` (`importer.DedupeKey`; the command line's `import` queues the same kind under the same key) | `importer.Engine.Run` with the job's heartbeat | When the run changed something: a `scan.completed` event, and a publish of every presentation if `publish.auto` is true |
| `identify_rerun` | `identify_rerun` for everything; `identify_rerun:folder:<hash>` for one release folder; `identify_rerun:assets:<hash>` for a set of assets (`RerunDedupeKey`) | `Engine.ReidentifyScope` | A publish of every presentation if something changed and `publish.auto` is true |
| `publish` | `publish:<presentation id>`; a request while one runs queues one follow-up, `publish:<presentation id>:follow-up` (`store.EnqueueOptions.FollowRunning`), because the running one planned from the state before the change | `Publish`, one at a time per presentation | The changed directories are stored as a `notify_media_server` job |
| `datasets_update` | `datasets_update` | `Manager.Update` for each source | On activation: `Reload` and an `identify_rerun` |
| `notify_media_server` | `notify_media_server:<presentation id>` (and `…:2` while the first is running) | One scan request per directory | — |
| `prune` | `prune` | Retention: see below | — |

`publish.auto` is false by default: publishing is explicit until the user turns it on. Every presentation draws on the same identifications, so "the affected presentations" is all of them.

A job that cannot succeed by waiting (no dataset imported, a mass-removal gate that refuses a whole conversion, a credential the media server refuses) fails at once instead of being retried. A publish over the mass-removal gate applies everything but the removals, reports `removals_refused` in its result and writes a `publish.removals_refused` event.

## Media-server notifications

After a publish, `Result.ChangedDirs` is turned into the directories to report: a changed directory that still exists is reported as it is; one that was removed is replaced by its nearest existing ancestor inside the presentation root, because Silo rejects a scan of a missing path and cleans a vanished folder up through its parent. They are translated into the media server's namespace and stored at once (`NotifyChanged`) as a `notify_media_server` job with five attempts that becomes runnable after the debounce time (5 s).

The job row is the pending batch. A later publish of the same presentation inside the window adds its directories to the same row (`store.EnqueueMerge`) and pushes the start out by another 5 s, up to 30 s after the row was created; a directory whose ancestor is in the batch is dropped. Nothing is held in memory, so a crash inside the debounce window loses nothing: the row is still queued at the next start. While a batch is being sent, new directories collect in a second row.

Limits:

- The row is written when `Publish` returns, not inside the publisher's own transactions. A crash in the instant between the last journal commit and that insert loses the batch: the re-run publish finds nothing left to do and reports no change. Silo's realtime monitoring and its periodic scan are the repair path.
- A directory the media server accepted leaves the row's `dirs` at once and its answer goes to `accepted` in the same payload (`worker.Job.Save`, fenced by the lease). A retry therefore sends only what is left, also after a restart; and a directory that was accepted and changes again while the job waits for its retry is merged back into `dirs` and reported again. Until 2026-12-14 the accepted directories were remembered in memory per job ID: a restart sent the whole batch again, and a directory changed again during the wait was skipped. If the save itself fails for another reason than a lost lease, the handler goes on and the next attempt may send that one directory twice; a repeated scan of an unchanged directory is cheap on the Silo side (`docs/research/silo.md`, section 5).
- The command line's `kura publish` and `kura presentation convert` send nothing themselves. They queue the same job row (`NotifyChanged`), which a running `kura serve` on the data directory sends, or the next one to start. `kura library rebuild` queues nothing.

## Retention

The `prune` job runs once a day while a retention setting is on (`PruneInterval`), and applies:

| Setting | Default | Deletes |
|---|---|---|
| `retention.jobs_days` | 30 | Finished jobs (succeeded, failed, cancelled) that finished longer ago. 0 keeps every job. |
| `retention.events_days` | 90 | Events written longer ago. 0 keeps every event. |

Rules that hold whatever the settings say:

- The newest job of each recurring key (every schedule's key, and `prune`) is kept. The scheduler reads it to decide when the work is next due; without it, a retention shorter than an interval would make the work run again at once.
- `io_counters` rows of a deleted job keep their numbers, so the metrics totals do not drop. Those rows are then folded: per storage root, the rows older than `retention.jobs_days` that no job refers to become one row with their sums and, in `snapshots`, the number of scans they stood for (`Store.FoldIOCounters`; `io_counters_folded` in the job's result). Every total a reader sees stays what it was. A row whose job is kept is kept.
- No event younger than one hour is deleted (`EventResumeWindow`), so a client of the event stream that lost its connection can resume from anything it saw in the last hour.
- No event at or above the resume point of the slowest **connected** event stream is deleted. Each stream reads the table with its own cursor; the HTTP server reports the lowest one through `SetEventFloor`. A row deleted ahead of a cursor would be a gap the client cannot see.

What this does not do: a client that is not connected has no cursor here. If it reconnects with a `Last-Event-ID` older than the retained log, it receives what is left, from the oldest retained event on. Since 2026-12-14 the stream tells it first, with a `stream.gap` message (`internal/api/README.md`, "Events"). `events_retention.prune_before_id` says how far the log has been cut. With `retention.jobs_days` at 0 no `io_counters` row is folded.

## Acquisition (added 2026-11-30)

`acquire.go` wires `internal/acquire`:

- **Clients that live longer than a job.** `IndexerClient`, `BackendAdapter`, `SeaDexClient` and the external-index client are kept per row and rebuilt when the row's `updated_at` or `network.allow_private` changes. They hold rate limiters, response caches and a qBittorrent session.
- **`AcquireEngine`** builds an engine over the current settings. The engine holds nothing between calls. Its callbacks are: `Data`, `Indexers`, `SeaDex`, `ExtIndex`, `Backend`, `Importer` (the import engine), `Publish` (every presentation, only when `publish.auto` is on), `Notify` (the directories that hold links to the given content paths, through `NotifyChanged`), `RootHealthy` (the mount probe) and `Wake` (queue the advance job). `Observed` records each backend status answer in memory (`queue.go`): `AcquisitionProgress(id)` returns the last one with the downloaded share, size and an ETA at the average rate since the first poll of that backend job. Nothing is stored; a restart forgets it until the next poll.
- **Interactive searches** are kept in memory for 15 minutes (`KeepSearch`, `KeptSearch`), so a result can be grabbed by its key.

| Kind | Dedupe key | Work | Scheduled |
|---|---|---|---|
| `monitor_search` | `monitor_search:<monitor id>` | `Engine.RunMonitorSearch` | Per enabled monitor every `search.interval_hours` plus the monitor's jitter, while an indexer and a dataset exist |
| `rss_sync` | `rss_sync` | `Engine.RSSSync` over the indexers with RSS on | Every `rss.interval_minutes`, while a monitor and an RSS indexer exist |
| `acquisition_advance` | `acquisition:<id>` | `Engine.Advance`; an error is counted on the acquisition (`NoteError`), which fails it for good at the limit | Queued when an acquisition is created or moved, and by the sweep |
| `acquisition_sweep` | `acquisition_sweep` | Queues the advance job of every acquisition that still has work | Every minute, only while such an acquisition exists |
| `acquisition_health` | `acquisition_health` | `Engine.Reconcile` | Every `acquire.health_interval_minutes`, while any acquisition exists |

An acquisition that waits for its backend is not polled by a job that sleeps: its advance job ends after a few short polls, and the sweep starts the next one. So a waiting acquisition is looked at about once a minute.

`RemoveAcquisition` is the removal a person asks for (`acquire.Engine.Remove`) plus a forced search of the acquisition's monitor; the API route and `kura acquisition remove` both call it. The engine's `Republish` callback publishes every presentation with the links to the removed files exempt from the removal gate (`PublishOptions.ExpectedRemovals`) and reports the changed directories. `AnimeFacts` gives the engine an anime's first year and episode count from what is stored (datasets, title index, AniDB record, ani.zip cache); the title index takes its years from AniList, AniDB and ani.zip. Setting added on 2026-12-01: `acquire.stall_timeout_hours`; on 2026-12-03: `acquire.resolve_timeout_hours`.

Settings added: `acquire.remove_replaced`, `acquire.not_cached_block_hours`, `acquire.failed_block_hours`, `acquire.min_confidence`, `acquire.health_interval_minutes`, `search.interval_hours`, `search.floor_minutes`, `search.max_queries`, `rss.interval_minutes`, `index.animetosho.enabled`, `index.animetosho.base_url` (type `url`). SeaDex is one object under the key `seadex` (`SeaDexConfig`, `SetSeaDexConfig`).

`Options.TuneIndexer`, `TuneIndexerClient`, `TuneSeaDex`, `TuneExtIndex` and `SetAcquireHook` exist for tests: they remove rate-limit waits and stop the engine between steps.

Limits:

- The interactive search result is lost at a restart.
- Outbound requests to backends are not counted in the metrics; indexer, SeaDex and index requests are.
- `Publish` publishes every presentation, as `AutoPublish` does.

## Reference libraries and ownership (added 2026-12-01)

`ownership.go`. A storage root of kind `reference` is listed by the job `scan_reference` (`importer.ScanReference` through the root's counting filesystem), scheduled at `scan.interval_minutes` with the library scans and needing no dataset.

- `OwnershipIndex` builds `library.OwnershipIndex` from `reference_entries` and from `franchiseGroups`, the same membership `planInputs` gives a franchise presentation. With no reference entry it reads nothing else. `OwnedElsewhere(aid)` is one lookup in it.
- `RefreshOwnership` makes `ownership_conflicts` equal to the library anime (an AniDB anime with an episode that a file which is not retired is identified as) that are owned elsewhere. A new row emits `ownership.conflict`, a removed one `ownership.resolved`; an unchanged state writes nothing. It runs after a library scan, a reference scan, a re-identification, a metadata refresh and a successful acquisition step, and from `kura import` and `kura ownership list`.
- The setting `acquire.owned_elsewhere` (`allow`, `warn`, `refuse`; type `enum`, the first setting of that type) reaches the acquisition engine as `Settings.OwnedElsewhere`; `AcquireEngine` gives each engine one snapshot of the index.

The membership is as good as the stored relations: an anime Kura holds no metadata for joins a franchise only where another anime's stored record, or an override, names it. A confirm through the API does not refresh the conflicts by itself; the next scan does.

## Titles for identification, and ties between anime (added 2026-12-01)

`titleIndex` builds `identify.NewTitleIndexMeta` from the dataset titles plus every stored title: AniDB's, and the English, romanised and native titles and the synonyms (longer than three characters) of AniList, and ani.zip's titles, with AniList's start year. An AniList record is used for an anime only when it is that anime's single record and no other anime with metadata shares it. `RefreshTitles` rebuilds the index; a metadata refresh that changed something calls it.

`ties.go`: after a scan and after a re-identification, `metadataForTies` lists the candidates of the current reviews that have no metadata state (or a failed one that is due), at most 20, and queues one ordinary `metadata_refresh` job for them (dedupe key `metadata_refresh:ties`, payload field `reidentify` with the assets of the `ambiguous_anime` ones). For any other review the metadata only tells the person in Review what each candidate is (2026-12-10); a library anime is left to its own refresh unless it is part of a tie. When that job ends it rebuilds the title index and queues `identify_rerun` for those assets. A candidate is asked once: the state row the refresh writes, also on failure, is the guard, so the loop scan, refresh, rerun ends. `kura metadata refresh --ties` does the same from the command line. Tests: `TestTitleIndexUsesEveryStoredTitle`, `TestMetadataForTieCandidates`, `TestTieCandidatesAfterAFailure`; the tie-break itself is tested in `internal/identify`. No test drives a real tie through both halves at once, and nothing was run against the live services in a test.

A candidate that is not in the library gets a metadata state row and, when images are on, its poster is queued like any other.

## Secrets at rest (added 2026-12-01)

`secrets.go`. `Open` loads or creates the key file (`KeyPath`: `Options.SecretKeyFile`, else `<data>/secret.key`), loads or creates the wrapped data key (settings row `secrets.data_key`, which is not a setting anyone edits) and runs `sealExisting`, which encrypts every secret still stored in clear: `indexers.api_key`, `backends.secret`, the media-server key and the AniDB password inside their settings rows, and the `magnet` and `download_url` of every stored acquisition candidate. It is idempotent and runs at every start; when it sealed something it emits `secrets.sealed`.

Read and write sites: `MediaServer`/`SetMediaServer`, `AniDBSettings`/`SetAniDBSettings`, `IndexerClient`, `BackendAdapter`, the API's indexer and backend handlers, and the acquisition engine's `SealPayload`/`OpenPayload` (candidates are sealed in `Grab` and opened in `decodeCandidates`). `OpenSecret` returns an unsealed value unchanged, so a row a test or an older version wrote in clear still works until the next start seals it. Redaction of logs and API answers is unchanged.

When the key file does not fit the database (`SecretsStatus().State == "locked"`: a restore without the key, a replaced key file), `Open` still succeeds: stored secrets read as empty, each use logged once, and nothing new can be sealed (`ErrSecretsLocked`, `409 secrets_locked` from the API) so that no secret is ever stored in clear instead. Putting the original key file back unlocks everything. `ResetSecrets` (`kura secrets reset --yes`) is the way out when the key is gone: it removes every sealed value, makes a new data key for the key file that is there, and the secrets are entered again. While the secrets can be read it refuses (`ErrSecretsReadable`).

Not sealed: a candidate's `guid` and `info_url` (they are shown in the interface; an indexer that puts a key into them leaks it as before), the blocklist's keys, and anything in `jobs` and `events`, which by rule hold no secret. Tests: `TestSecretsAtRest`, `TestSecretKeyFileElsewhere`, and the locked and reset cases in `TestBackupRestoreRebuild`.

## Backup, restore and rebuild (added 2026-12-01)

`backup.go`. `Backup` streams an archive (`internal/backup`): a snapshot of the database made online with `VACUUM INTO` into `<data>/backups/.snapshot-*.db` (removed afterwards), the dataset files, the image cache with `WithImages`, the key file with `WithKey`. `BackupToFile` writes beside the target and renames. The job `backup` (`BackupNow`) writes `<data>/backups/kura-<UTC time>.tar` every `backup.schedule_hours` (24; 0 is off) and then deletes all but the newest `backup.keep` (7) of the files whose names match that pattern; nothing else in the directory is listed, served or removed. A scheduled or API backup never holds the key.

`Restore(dataDir, reader, force)` is a function, not a method: it runs before anything opens the database (`kura restore`). It refuses a directory that is not empty unless `force`, extracts into `.restore-*` inside the data directory, verifies everything against the manifest, refuses a backup from a newer schema, moves the database that is there (with `-wal` and `-shm`) and a key file the archive replaces aside as `<name>.replaced-<time>`, puts the files in place and opens the store once so the migrations run forward. It writes nothing else to the restored database: the state after a restore is the state that was backed up (`TestBackupRestoreRebuild` compares every state table).

`RebuildPresentation` re-creates a published tree on an empty root: it drops the presentation's records of published links, files, directories and journal (they describe a tree that is not there) and publishes. Stored show folders, season numbers and file-name titles make the result identical; the test compares every link target and every sidecar byte. It refuses a root that holds anything. Sidecars that are images need the image cache: restore it (`--with-images`) or let the image job download them again.

Weak: no check that a server is running on the data directory during a restore; the old database files moved aside are never cleaned up; a backup holds the whole event log and job table; `VACUUM INTO` holds the writer for its duration (not measured on a large database).

## AniDB

Added on 2026-11-30. `anidb.go` (settings, clients, status, test), `anidb_meta.go` (metadata store, refresh, titles, sidecar-only publish), `anidb_lookup.go` (file lookups), `franchise.go`. **Never run against AniDB.**

- **Settings.** One object under the key `anidb` (`AniDBSettings`, `SetAniDBSettings`): the main switch, the two channel switches, the HTTP and UDP client names and versions, the account, the daily budgets (bounded by `MaxHTTPDailyBudget` and `MaxUDPDailyBudget`), the UDP local port, keep-alive, and the two schedule switches. The password is kept when an update does not send it. Two ordinary settings: `metadata.title_language_order` (type `lang_list`, a list or a comma-separated string) and `metadata.anidb_images`.
- **Clients.** `anidbClients` builds the HTTP, UDP and image clients from the settings and keeps each until the part of the configuration that concerns it changes; a replaced UDP client is logged out first. Their limiter state and the HTTP reply cache are in SQL (`anidb_state`, `anidb_http_cache`). The limiter clock is the store's clock. `Close` logs out.
- **Jobs.**

| Kind | Dedupe key | Work | Scheduled |
|---|---|---|---|
| `anidb_metadata` | `anidb_metadata`, or `anidb_metadata:<aid>` for one anime | Up to 8 anime: library anime first (never fetched, then oldest fetch), then monitored anime outside the library. Stores metadata, fills `episodes.anidb_eid` and titles, rebuilds the title index, rewrites sidecars and queues the media-server notification | Every 15 minutes while the HTTP client is configured and `metadata_backfill` is on |
| `anidb_file_lookups` | `anidb_file_lookups` | Creates a lookup per `(ED2K, exact size)` an index supplied for a file no person decided; asks ani.zip's file API about up to 20 due ones (`anizip_files.go`), then AniDB about up to 10 of those ani.zip has no record for; a lookup whose files are gone or were decided by a person is passed over and not counted; queues `identify_rerun` for the assets of every hit. The result has the UDP counters at the top and ani.zip's under `anizip` | Every 5 minutes while the ani.zip file channel is on, or the UDP client is configured and `file_lookups` is on |
| `anidb_keepalive` | `anidb_keepalive` | One `PING` on a quiet session | Every 10 minutes, only with `udp_keepalive` on |

  A job that meets a budget, a back-off or a missing configuration ends without an error and says why in `stopped`; retrying it seconds later could only repeat the refusal. Each is scheduled with one attempt.
- **ani.zip's file channel** (`anizip_files.go`, ADR 0023). On when `Options.Metadata.AniZipFilesURL` is set (tests leave it empty unless they bring `testfakes.AniZipFiles`), `metadata.anizip.enabled` and `metadata.anizip.file_lookups`. `runAniZipFileLookups` decides per row: a record of the file's size and hash whose episode IDs all translate is stored as the lookup's result (`source` `anizip-files`); another size or hash is `mismatch`; a 404 is `not_found` on `FileLookupSchedule`, then `no_record`; an ID that does not translate is `unresolved`, the record kept and tried again after an hour. `anizipMatch` translates an episode ID from `anidb_episodes`, `episodes.anidb_eid` and the datasets, then from ani.zip's mapping of the record's anime (`anizipEID`, which fetches on demand through the anime client and its twelve-hour floor); an ID Kura's data puts under another anime than the record does is not accepted. `AniZipFilesStatus` is in `AniDBStatus`.
- **`metadataCandidates`** orders the AniDB backfill; while `anizip` is ahead of `anidb` in `metadata.source_order` the anime `anizipCovers` accepts come last.
- **`AniDBFile(ed2k, size)`** asks ani.zip first when its channel is on, and stores nothing. It is the lookup behind `identify.ExternalIndex.AniDBFile`; the index client gets it as `extindex.Client.AniDB`. Episode IDs become coordinates from `anidb_episodes`, `episodes.anidb_eid`, the datasets, or the record's own episode number; one `EPISODE` packet is spent on an ID none of them knows. A record whose episodes could not be resolved yet is stored on its pending lookup, so `FILE` is not sent twice for it.
- **`PublishMetadata(aids)`** plans each presentation and applies only the `write_file` operations inside the show folders of those anime that are already published (an episode `.nfo` only beside a link that exists), then reports the changed directories with `NotifyChanged`. It never applies a link operation, whatever a full publish would have to do, and it runs whether or not `publish.auto` is on. It plans with the season order frozen, so the sidecars describe the stored layout; when dates that arrived put a show in release order out of order, it queues a full publish of every presentation if `publish.auto` is on (ADR 0026), and otherwise the next publish renumbers.
- **Titles.** `Data` returns a title index built from the dataset titles and `anidb_titles`; `RefreshTitles` rebuilds it after a refresh. `SearchTitles` is the search planner's title source.
- **Franchise.** `FranchiseOf`, `FranchiseIDs`, `Related`, `SetFranchiseOverride`: connected components over `FranchiseRelations`, read in both directions, overrides applied last.
- **`Open`** sets the database files to mode 0600.

`Options.TuneAniDB` exists for tests: it points the clients at fakes and replaces the limiter clock.

Limits: the session is per process; a lookup whose files were all decided by a person stays `pending` and counts as due; `PublishMetadata` holds the presentation's publish lock while it plans the whole tree.

## Metadata without AniDB, and the franchise layout (added 2026-11-30)

`metadata.go` wires `internal/anilist`, `internal/anizip` and `internal/artwork`: their SQL caches (`anilist_media`, `anizip_cache`), the per-anime state (`metadata_state`), the image queue (`metadata_images`), and the conversion of their answers into `library.Facts`, which `library.MergeOrdered` combines with AniDB's metadata in the order of `metadata.source_order` (`sourceOrder`, `orderLayers`; ani.zip, AniList, AniDB by default). `libraryInputsFor` is the one place the planner's inputs are assembled: `library.Load`, AniDB posters, the merge, the cached images, and for a franchise presentation the stored layout and the group of every anime.

`Options.Metadata` names the three services. **Its zero value disables them**, whatever the settings say, so a test that does not set it reaches no network. The command line passes `DefaultMetadataServices()`.

| Function | What it does |
|---|---|
| `RefreshMetadata(aid, force)` | ani.zip for the episodes; AniList for the anime and, over the relation types of `metadata.franchise_relations`, everything reachable from it; queues the images; records when the anime is due again: a month when finished, six hours after a failure, and while airing a day or two hours after its next known episode airs, whichever is sooner, never inside twelve hours. A source that is off or down is skipped |
| `DownloadImages(maxThumbs, beat)` | Posters, backdrops and banners first, then stills; a failure is recorded and tried again later, three times in all |
| `QueueMissingImages()` | Queues, from stored replies only, the images the current settings want that were never queued; the scheduler runs it once per process and after a change of the image settings. One poster per anime is downloaded; one refused or failed for good gives way to the next source's |
| `queueLinkedImages(aids)` (`publish.go`) | After a publish that created or retargeted episode links, queues the images of those anime from stored replies and starts `metadata_images`. A refresh queues stills only for the episodes the library holds then, and an anime with fresh metadata is not refreshed when a file arrives, so without this a later episode's still waited for the next refresh or restart |
| `PosterOf(aid)` | The first cached poster of the anime's sources, preferred source first |
| `tmdb.go` | TMDB for season posters (ADR 0029): the `tmdb` setting with its sealed key (`TMDBSettings`, `SetTMDBSettings`), the client rebuilt when the key changes (`tmdbClient`), the SQL cache `tmdb_series`, `tmdbTarget` (the series of the TMDB season holding an anime's first regular episode, and that season only when no other AniDB anime has regular episodes in it), `tmdbFacts` (a `library.Facts` with `SeasonPosterURL` and `SpecialsPosterURL`, merged after every other source), and `pruneTMDB` (replies older than 180 days, run by `prune`). A key that starts to apply queues `EnqueueMetadataAll`. `RefreshMetadata` asks TMDB after AniList; `SourceRefresh.TMDB` says what happened, and a TMDB failure does not make the refresh fail |
| `DueMetadata` | Library anime never fetched, then those past `next_at` |
| `AiringSchedule(aid)` (`airing.go`) | From stored metadata only: per episode its air time or day (source order; ani.zip's `airDateUtc` where it agrees with the date; AniList's next episode when there is one AniList entry) and whether the anime has finished. The monitor's wanted set and the refresh cadence read it |
| `runMetadataRefresh` | The job: due library anime and enabled monitored anime the library does not hold yet, a batch of 40 within three minutes (an airing anime that is due asks again for its own ani.zip reply and AniList entries, not its franchise), show-level images, then `PublishMetadata` for what changed, then the automatic publish when a scan asked for it. Stills are left to `metadata_images` |
| `metadataBeforePublish` | Called by the scan job instead of `AutoPublish` when a source can be asked and something is due: the refresh job publishes when it ends, whatever it achieved |
| `franchiseRoots`, `franchiseGroups` (`franchise.go`) | The connected components over AniDB's relations and AniList's, and the planner's group per anime with the overrides resolved |
| `PresentationShows`, `RenumberShow`, `RenameShow`, `PlaceSeason`, `ConvertPresentation` (`layout.go`); `SetSeasonOrder`, `SetShowSeasonOrder`, `PreviewShowSeasonOrder` (`seasonorder.go`) | The stored layout and the explicit actions on it. Each of them but the conversion changes rows only; the next publish moves links. `RenumberShow` and `SetShowSeasonOrder` with `Release` return a show to release order; `SetShowSeasonOrder` with anime IDs sets a manual order, and so does `PlaceSeason` with a season number. `Publish` passes the presentation's season order and a lazily probed `TargetHealthy` to the planner, stores the plan's `Reordered` with its new seasons, writes `presentation.seasons_reordered` per show and, after the apply, reports each reordered show folder to the media server (ADR 0026) |

`PublishMetadata` works in both modes: in mode `franchise` the folders it may write into are the shows the given anime are placed in. It applies `write_file` operations only, and a still, like an episode's `.nfo`, only beside a link that is already published.

**New shows wait for relations** (`pending.go`, [ADR 0032](../../docs/adr/0032-new-shows-wait-for-relations.md)): `markPending` marks an anime pending while it has no `metadata_state` row (or, with AniList and ani.zip off and AniDB's HTTP API configured, no `anidb_anime` row) and arrived less than `publish.new_show_wait_minutes` ago; the planner then starts no show for a group of pending anime. `followDeferred` emits `publish.new_show_deferred`, queues a metadata refresh of them that publishes the presentation when it ends (`metadataPayload.PublishPresentation`), and a publish at the end of the wait. `PresentationShows` flags a season in a show that does not hold its franchise's first-released anime (`SeasonView.FranchiseShowID`, not for a season a person placed); the Shows page offers the move. `TestNewShowWaitsForRelations`, `TestWaitEndsAndTheShowIsFlagged`, `TestNoWait`.

Not done: the per-minute AniList limit is per process; stills are held in memory for a plan.

## Show IDs (added 2026-12-01, ADR 0022)

`showid.go`. `SetShowIDMode` stores a presentation's show ID mode and `SetShowIDModeOfShow` a show's own (`inherit` removes it); both then call `assignShowIDs`, which gives every show whose mode is `synthetic_imdb` and that has no ID one, built from the salt and the show's row ID. The salt is the setting `publish.show_id_salt` (0 to 999), drawn with `crypto/rand` at first use; it is not in `SettingDefs`, because changing it changes nothing: `SetShowSyntheticIMDb` writes only where the column is empty.

`Publish` calls `requestedShowIDModes` and then `assignShowIDs` after `StoreLayout`. The first gives a show the plan created mode `tmdb` when one of its anime has a monitor of origin `sonarr_compat` and `sonarr_compat.show_id_mode` is `tmdb` (ADR 0031), unless `library.TMDBLayoutProblem` finds a problem (no TMDB series, a reference library's franchise, or seasons TMDB numbers otherwise); `libraryInputsFor` fills `Anime.TMDBSeason`, `TMDBPlaced` and `TMDBSeasons` for it from the datasets. `tmdbLayoutWarnings` emits `presentation.show_tmdb_layout_mismatch` for a stored show in mode `tmdb` that a new season puts out of TMDB's layout. When either changed anything (a show the plan created now has a row), the layout is read again and the tree planned a second time, so the first `tvshow.nfo` of a new show already carries its ID. A dry run assigns nothing: a show without a stored ID is reported in `show_id_errors`.

`libraryInputsFor` fills `Anime.TMDBSeries` from the datasets and `Anime.OwnedBy` from the ownership index, for mode `tmdb`. `ResolvePublishedEpisode` translates a synthetic show ID, a season and an episode number to the AniDB episode from `presentation_shows` and `presentation_seasons` on the read pool.

## Webhooks (added 2026-12-01)

`webhooks.go`. The job `webhooks` runs every 15 s while a webhook is on or a message is waiting. `DispatchWebhooks` reads the events after the cursor (`settings` row `webhooks.cursor`) in batches of 2,000, asks `notify.FromEvent` what each stands for, and writes a `webhook_deliveries` row per message and webhook, or merges the event into the unsent message of the same kind and subject whose 30-second window is still open; cursor and rows in one transaction. `DeliverWebhooks` sends at most 50 due messages a run and records each outcome; `notify.Backoff` schedules the next attempt. A webhook's `since_event_id` is the head of the log when it was created or switched on, and the cursor jumps to the head when the first webhook is switched on, so the past is not walked. `SaveWebhook` seals the URL and the secret; `TestWebhook` sends at once and logs nothing. The prune job deletes settled deliveries with the events.

`publish.go` writes `library.entry_changed` and `library.entry_removed` per anime after a publish that changed links (one summary event beyond 50 anime); the importer writes `anime.added`. `eventkinds.go` is the list of every kind, checked against the source by `TestEventKindsAreRegistered`.

## AniList account (added 2026-12-01)

`anilist.go`. The account is the `settings` row `anilist` (client secret and token sealed). `StartAniListConnect` and `CompleteAniListConnect` are the two halves of the OAuth flow; the state is stored as a hash and cleared before the exchange. `SyncAniList` reads the lists, `planAniListSync` works out the report (the same for a dry run and a real run), `applyAniListSync` applies it in one transaction. `RefreshAniListRelated` walks `SEQUEL` and `PREQUEL` from the monitored anime through the client's cache and, with `anilist.auto_monitor_sequels`, creates monitors for direct sequels. The job `anilist_sync` runs both; a failed list sync does not stop the related step. `watchProgress` is the empty source of the outbound half.

## Sonarr profiles as scoring source (added 2026-12-01, ADR 0024)

`arr.go`. `SaveArrSource` and `RemoveArrSource` keep the registered instances; the key is sealed under the use `arr.api_key` and covered by the start-up sealing and by `ResetSecrets`. `SyncArrProfile` fetches the instance's profile and custom formats through `internal/arr`, builds the `arr` section, compares it with the stored one and, unless it is a dry run or nothing changed, writes the profile document and the event `quality_profile.arr_synced`; the document is only rewritten when the content hash or a setting changed, so `arr.source.synced_at` is when the content last changed and `quality_profile_arr.last_success_at` is when it was last checked. `CreateProfileFromArr` does the same on a new profile made from `quality.Default()`. The job `arr_sync` (every `arr.sync_interval_hours`, default 24, 0 for never) syncs every linked profile; the job itself succeeds, a failed profile is in its result, in `quality_profile_arr.last_error`, in `ArrLinks` and `ArrHealth`, and the first failure in a row writes `quality_profile.arr_sync_failed`. The stored section is never replaced by a failed fetch. `UnlinkArrProfile` ends the sync and optionally removes the section. Tests: `internal/api` `TestArrSyncFlow`, `cmd/kura` `TestArrCLI`.

## Image routes and previews (added 2026-12-01)

`images.go`: `imageIndex` maps anime to poster URL and episode to still URL, from the merged metadata, so a page of stills does not merge the library once per image. `imageindex.go` builds it, one build at a time for every request that waits, on the application's context: a request that is cancelled does not end the build, a failed build is tried again by the next request, and `Close` cancels it and waits. An announced change drops the index at once, and a request that starts afterwards never sees the state before it, also when a build was running: a metadata refresh, a run of the image download, a change of `metadata.source_order`, and `Reload` (a dataset or a mapping override). Every other change (another process on the same data directory, the pruning of old TMDB replies, an AniList reply stored outside a refresh) is found by age: an index older than 15 s is still served and renewed behind the request, so the first request after such a change may still show the image from before it. `layout.go`: each layout action is worked out as a `layoutEdit` (the layout before and after, and the writes); `applyLayoutEdit` stores it, `previewLayoutEdit` plans a publish against the layout after it (`PublishOptions.Layout`, dry run only) and stores nothing.

## Air dates, air-time searches and the wanted sweep (added 2026-12-03)

`airing.go`: `AiringSchedule(aid)` (above) and `monitor.air_delay_hours`. The acquisition engine's `Airing` is set to it, so every wanted set reads stored air dates.

`wanted.go`: the job `wanted_sweep` (scheduled every `search.sweep_interval_minutes` while a monitor is enabled and an indexer exists). A scheduled run queues the air-time searches that are due (`monitor.AirSearchAt` over the last 26 hours, `EnqueueAirSearch`, the monitor's own search dedupe key), then searches up to `search.sweep_batch` monitors, oldest-searched first, past `search.sweep_cooldown_hours`. `SearchWanted(kind)` queues a person's sweep (`POST /wanted/search`), which goes past the cooldown and the batch size. `IndexerRequests(id)` is the in-memory count of requests sent to an indexer in the last hour, fed by each indexer client's `OnAttempt`; the sweep leaves out an indexer that a search of `search.max_queries` more would take past `search.indexer_hourly_cap`, and a person's sweep that no indexer has room for goes on in a delayed job. The count is lost at a restart. `search.interval_hours` defaults to 0 since this was added: the uncapped per-monitor timer is off unless an operator sets it.

## Requests by TVDB series (added 2026-12-03, ADR 0027)

`requests.go` is shared by the Sonarr-compatible API and the Sonarr import. `SeriesOfTVDB` reads a TVDB series out of the mapping index (seasons with the anime placed there; anime only in absolute order; anime only linked); `TVDBSeries.Resolve` maps requested seasons to anime and reports `unmapped`, `ambiguous` and `conflict` instead of guessing; `TVDBSeriesOf` is the reverse. `SeriesOfRequest`, used by the Sonarr-compatible API only, adds the layout of the series' one TMDB series: `Resolve` then reads each number in both layouts, takes TMDB's anime where TVDB has no such season (`tmdb_season`) and picks nothing where they name different anime (`ambiguous`); `Holders` lists the anime of both readings, which a change of monitored seasons keeps; `TMDBOnlySeasons` are the numbers the facade lists in addition (ADR 0031). The Sonarr import reads TVDB's layout only (`SeriesOfTVDB`), as a real Sonarr numbers by TVDB. Test: `TestResolveReadsTMDBNumbers`. `RequestMonitors` creates one monitor per anime that has none, with an origin (`monitors.origin`, `origin_ref`; migration 0021), refuses an anime a reference library holds while `acquire.owned_elsewhere` is `refuse`, never changes a monitor that exists (one of the same origin that was off is switched on), and queues metadata and, when asked, a search. `SetOriginMonitorsEnabled` and `DeleteOriginMonitors` touch only the monitors of one origin and reference. The setting `sonarr_compat.mode` (`all` or `missing`) is the mode of a facade monitor (`sonarrcompat.go`).

`sonarrimport.go`: `PreviewSonarrImport` reads a Sonarr instance's series (`arr.Client.AllSeries`, `Tags`), filters them by type and tag, and proposes one row per AniDB anime with a mode (the import's for a monitored season, `none` otherwise), a profile (the Kura profile synced from the series' Sonarr profile on that source, or the import's), and a status (`new`, `already_monitored`, `owned_elsewhere`, `no_profile`, `unmapped`, `ambiguous`); it writes nothing. `ApplySonarrImport` recomputes the preview and passes the selected `new` rows to `RequestMonitors` with origin `sonarr_import`; other keys are returned as skipped. Tests: `internal/api` `TestSonarrImport`, `cmd/kura` `TestArrImportCLI`.
