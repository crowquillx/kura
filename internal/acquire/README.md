# internal/acquire

Gets releases into the library: download backends behind one capability-based interface, the acquisition lifecycle in SQL, the import of what a backend made available, and the bookkeeping that decides when something may be retired. The user-facing description is [docs/acquisition.md](../../docs/acquisition.md).

**Not validated against a live service.** No adapter has been run against a real Decypharr, qBittorrent or SABnzbd. The tests run against `internal/testfakes`, written from [docs/research/acquisition-and-storage.md](../../docs/research/acquisition-and-storage.md). Compare `GET /version` of a real Decypharr with `v2.7.2` before relying on a detail.

## Backends

`Backend` is the job-level interface of the research's "Recommended adapter design": `Ping`, `Submit`, `Status`, `List`, `Manifest`, `Cancel`, `Forget`, `Remove`, and `Capabilities`, which is data. The engine asks what an adapter can do and never switches on its type.

| Kind | Adapter | Notes |
|---|---|---|
| `decypharr-torrent` | `qbit`, Decypharr dialect | `Authorization: Bearer <token>` on every request, no login. `torrents/add` with `urls` and the fixed category. 404 is `ErrNotCached`, 451 `ErrBlocked`, 400 `ErrInvalidRelease`, 502 `ErrBusy`, 401 and 403 `ErrAuth`. The job ID is the info hash. Complete is `pausedUP` with progress 1. |
| `qbittorrent` | `qbit`, plain dialect | Login with a session cookie, repeated once on a 403. Complete is a seeding state with progress 1. |
| `decypharr-usenet` | `sab`, Decypharr dialect | `/sabnzbd/api`, `apikey=`. `addfile` (an NZB Kura fetched or was handed) or `addurl` (a link), `queue`, `history`, `get_files`, deletes. The job ID is the `nzo_id`. |
| `sabnzbd` | `sab`, plain dialect | `/api`. No `get_files`: the file list is read from the finished folder. |
| `manual` | `manual` | A directory. No submissions, no removals. |

Several instances of a kind may be configured. Each has one category (default `kura`), a `download_dir` (where its finished jobs appear, as Kura sees the path) and an `uncached` flag.

Deletes, exactly as the research describes them (section 5):

| Call | Decypharr | Plain client |
|---|---|---|
| `Cancel` | `torrents/delete` with `deleteFiles=true`, or `queue` `name=delete`: the queue entry and Decypharr's own symlink folder, and those of the season parts of a split pack. The debrid account is not touched. | The job and its partial data |
| `Forget` | The same call. The library entry and the provider torrent stay. | The job record; the files stay |
| `Remove` | `DELETE /api/torrents/<category>/<id>?removeFromDebrid=true`, then `torrents/delete` of the season parts' entries, whose links would dangle; when the queue entry is gone (the queue route answers 500 then), `DELETE /api/browse/torrents/<id>`, which deletes the library entry and its provider torrents, and whose 500 means there is none (`ErrNotFound`). The only calls that remove content at the provider. | `torrents/delete` with `deleteFiles=true`, or `history` delete with `del_files=1` |

Rules the adapters hold to:

- `hashes` is sent as a repeated parameter, never joined with `|`: Decypharr does not split it.
- `mode=get_config` and `mode=config` are never called. On Decypharr they return every usenet provider's password. `sab.call` refuses them.
- No request is retried inside an adapter. A submit is not idempotent on a SABnzbd-like backend; the acquisition job retries with its own backoff.
- An error never holds the request URL.
- What an add's refusal means comes from Decypharr's code only: `404 torrent_not_cached` is `ErrNotCached`, `502 provider_error` is `ErrRefused` (retried, then the next candidate), `451` `ErrBlocked`, `400` `ErrInvalidRelease`. A 404 or 502 without the code is the route (`ErrUnavailable`, `ErrBusy`), and any other answer than 200 gives no job. A SABnzbd add answered with `status: false` (Decypharr: HTTP 500) is `ErrRefused`; its error text, which quotes the NZB URL, is never kept. A free text Kura keeps from a backend (`last_error`) goes through `cleanBackendText`.
- `sab.Status` asks the queue before the history, so a job that moves between the two requests is found.

`Library.MissingHashes` holds the info hashes of `missing` assets; they are left out of `Library.Hashes`, so a release whose files went missing can be grabbed again, and `SameReleaseFirst` puts it first among a choice's candidates. `forgetStale` drops the stale backend entry of such a release (a `permanently_removed`, managed acquisition on the same backend, listed in Kura's category), and an entry of the hash in Kura's category that the backend failed, with an audited `Forget` before the add. `heldElsewhere` asks the backend for the hash first: an entry in another manager's category is read and never added, and the acquisition is `external`; `locate` looks for its folder under that category.

Errors: `NoteError` does not count `ErrUnavailable` or `ErrBusy` while the backend holds the job (`submitted`, `processing`, `available`); it shows them as the reason. A transition that is not a failure, and a new candidate, reset `errors`. A `StateGone` answer is given up only after `Settings.GoneGrace` (10 minutes) of such answers (`acquisitions.gone_at`). `importWait` shows why the import's files do not resolve and fails the acquisition after the resolve deadline. `Remove` skips the cancel of an unfinished job whose content the removal will delete (`removalEndsJob`).

**Split packs.** Unless `skip_multi_season` is set, Decypharr splits a pack whose files span seasons into one queue entry per season, with the ID `md5("<info hash>-<season>")` (`generateSeasonHash`, `pkg/manager/multiseason.go`, v2.7.2) and its own symlink folder named after the part; the pack's entry is marked complete and never gets a folder. Seen on a running Decypharr on 2026-12-05: four parts of a 112-file pack, IDs matching the formula. When the pack is complete, `qbit.Status` asks `torrents/info` for the 100 possible part IDs (seasons 0 to 99) and reports the ones it holds as `Status.Parts`; the job is complete only when every part is, and failed when one is. `stepPoll` uses the pack's own folder when it exists and otherwise one folder per part (`locateAll`); every folder must resolve. More than one folder is stored in `acquisitions.content_dirs` (JSON, migration 0025), with the first in `content_path`; the import resolves them all (`contentDirs`, `resolveFolders`). `Cancel`, `Forget` and `Remove` delete the parts' entries with the pack's. The repair report is read the same way: `brokenIndex.entriesOf` takes the entries under the pack's hash and under every part ID. The parts appear in `List` as entries of Kura's category that no acquisition records; nothing adopts them.

While a completed job does not resolve, the reason (the folder that has not appeared, or the file that points at nothing) is kept in `last_error` (`SetAcquisitionWaitReason`), so the queue shows it; it does not count as an error and is cleared by the next transition.

`ResolveFolder` lists a finished job's media files with `ReadDir`, `Readlink` and `Stat` only. A symlink's target is written in the backend's namespace: since 2026-12-03 it is translated with `import.path_map` (`Engine.PathMap`) and the translated path is stat'ed, the order the library importer uses. Before, the link itself was stat'ed, which followed the untranslated target in Kura's namespace and never resolved when Kura and Decypharr see the mount at different paths. `CheckManifest` compares them with the backend's manifest by base name; a listed file of another size is `ErrSizeMismatch`, a hard failure.

## Lifecycle

`lifecycle.go` holds the state machine. A transition is a compare-and-swap on `acquisitions.state` together with a row in `acquisition_history`, the in-flight flags of the acquisition's episodes and an `acquisition.transition` event, in one transaction. A step that runs twice moves the acquisition once.

```
pending -> searching -> submitted -> processing -> available
              |  ^          |            |
              v  |          +------------+--> searching (next candidate) or failed
          not_cached --> submitted (uncached backend) or failed
available -> temporarily_unavailable | mount_unavailable | auth_failure
           | permanently_removed | replacement_pending | retired | failed
permanently_removed -> available (files back) | retired (replaced)
failed -> pending (retry)
```

`permanently_removed` is not terminal (since 2026-12-03). `recheckRemoved` (`removed.go`) looks at such an acquisition again every `Settings.RemovedRecheck` (24 h) during `Reconcile`, with the same observation as every other acquisition: a mount that is not healthy concludes nothing; files still gone are noted (`missing_checks`, `updated_at`); every file back makes it `available` again with cause `targets_present_again` and its assets `available`, unless another live acquisition holds the same release (a re-grab will take the files over). When nothing references it any more (other files hold its episodes and no link points at its files, or a re-grab of the same release took its files over), it is retired with cause `removed_and_replaced`; a removal at the backend that follows is refused while another live acquisition holds the same release (`referenced` now asks that also for an acquisition with no asset left).

`Reconcile` observes every imported acquisition before it moves any (`seen`), so it can brake (since 2026-12-03): when more than `Settings.MissingBrake` (0.5) of a storage root's acquisitions, and at least `brakeMinimum` (3), miss files on a healthy mount, `RootHealthy` probes the root again past the pass's cache. Unhealthy: the usual `mount_unavailable`. Healthy: the root is braked for the pass, its misses count against nothing (no transition, no `missing_checks`), an `acquisition.reconcile_braked` event is emitted, and the report counts `BrakedRoots` and `BrakeHeld`. Tested by `internal/app` `TestReconcileBrake`.

Observation (`observe.go`, since 2026-12-03): `pollListings` reads one `List(category)` per backend that submits jobs, and `dirObserve` lists each acquisition folder once per pass (`ReadDir`, shared between acquisitions) instead of stat'ing every file. The job list never decides presence; its answer for the job (`complete`, `gone`, ...) goes into the transition's detail as `backend_job`. `statObserve`, one Stat per file, is the fallback for a manual backend and for a backend whose list could not be read. Tested by `internal/app` `TestHealthObservation` and, for a job the list no longer holds whose files are there, `TestReconcileBrake`.

`Engine.Advance(id)` moves one acquisition as far as it can go now and may be interrupted anywhere. `Engine.Hook` is called at named points between steps; the tests stop there, reopen the application and check that it converges.

`Engine.LibraryOf(aid, profileID, seaDex)` is the library view `WantedOf` builds, for any anime and profile (the default one when `profileID` is null); `Library.ByAsset` holds every present asset scored, not only the best one of each episode. With `seaDex` false no SeaDex listing is asked for, so it reads the database only; the anime page uses it that way for an unmonitored anime. It runs once per monitor, so nothing in it may read the whole library: the hints and whether a link points at the file come with the rows of `ListEpisodeAssets`, and `TestLibraryScansNoAssets` checks the plan of every query and that their number does not grow with the episodes.

`WantedOf` computes a monitor's wanted set from the library, the datasets' counts and, when `Engine.Airing` is set, the air dates stored metadata gives (the application sets it to `App.AiringSchedule`): a missing episode is wanted once it aired plus `Settings.AirDelay`. `WantedForFeed` is the same without the delay; `RSSSync` uses it, since an item in a feed was released. `Input` returns a monitor's input without reading the library. `RunMonitorSearchWith` is `RunMonitorSearch` with `SearchOptions`: `Want` (`missing`, `upgrades` or `all`; a search limited to a kind with nothing wanted sends nothing and is not recorded), `Indexers` (the indexers to ask; the wanted sweep leaves out those at their hourly cap) and `Cause` (written into the grab's history and the report).

Packs first: when the anime has finished airing (`monitor.Schedule.Finished`) and at least `Settings.PackMin` (3) of its grabbable wants are missing regular episodes, a monitor search sends the batch queries alone (`indexer.OnlyBatch`) and plans over what they return. A plan that chooses a release covering more than one episode found a pack; what the plan leaves uncovered is then searched with the usual plan, or with the episode queries alone when no pack was found. The outcome is `SearchReport.Pack` (`pack_search`: when, and whether a pack was found), carried from report to report on the monitor's `last_search`; a pack search that found none is not repeated for `Settings.PackRetry` (7 days), unless an indexer failed to answer it or was left out at its hourly cap, and the searches meanwhile send episode queries only. Singles the pack search happened to find are taken like any other plan choice.

What "searching" means here: choosing the next candidate release of the acquisition and a backend for it. The search of the indexers happens before the acquisition exists, in `RunMonitorSearch`, `RSSSync` or an interactive search.

Restart: a job that was submitted and not recorded is found again with `List(category)`, by info hash for a torrent and by name for an NZB (`adopt`), before anything is submitted.

Usenet (`nzb.go`, since 2026-12-03, ADR 0028): before a usenet candidate an indexer listed is submitted, `nzbFor` fetches its NZB through the candidate's indexer client (`indexer.Client.Download`; the row comes from `indexer_id`), reads it with `ParseNZB` and hands `submitTo` the bytes, which go as `Payload.NZB` (`addfile`). Any failure writes `acquisition.nzb_fetch_failed` and leaves the link (`addurl`), as before. `ObfuscatedPack` is true for an NZB with at least two video files (`importer.IsVideo`) of which at least two are flagged `Obfuscated` by `parse.Parse`. `Settings.ObfuscatedPacks` (`search.obfuscated_packs`): `avoid` passes such a candidate over (`failOrNext`, cause and outcome `obfuscated_pack`) and `goBack` returns to the best one passed over once nothing else is left (`last_resort`, cause `obfuscated_last_resort`); `reject` only passes over; `allow`, and every acquisition with action `manual`, submits. The NZB's files are stored in order on `acquisitions.nzb_files` with the job.

## Import and the upgrade sequence

`acquisitions.import_step` records how far an available acquisition came: `imported`, `published`, `notified`, `settled`. Each step is safe to repeat.

1. Resolve the job folder; record each media file as an asset with the info hash, the exact size, the acquisition and the quality score; identify it from the release name, the file name, the search context and the manifest evidence (`importer.ImportAcquired`). Give a score to unscored assets of the same episodes.
2. When `publish.auto` is on, publish every presentation. The planner prefers the higher score, so the link is retargeted; `publish.Apply` does it with one atomic rename inside a journal entry.
3. Queue the media-server notification for the directories that hold links to the acquisition's files. The directories are computed from the stored links, so the step can be repeated after a stop.
4. Settle: every acquisition of the anime that waits for a replacement is retired when nothing references it, and goes back to `available` when something does.

`Remove` (`remove.go`) is the removal a person asks for, from any state: optional blocklist, a cancel at the backend when the job is unfinished, the transition to `retired` with cause `removed` (the one edge allowed from every state), the assets retired in the same transaction, a publish through `Republish` when `PublishAuto` says so, and the audited `Backend.Remove` when the acquisition is managed and nothing uses the content (`referenced`, `stillUsed`). `runRemovals` lets that removal through without `acquire.remove_replaced`. A job whose reported progress has not changed for `Settings.StallTimeout`, at whatever value, is given up in `stepPoll` with cause `stalled` (since 2026-12-03; before, only a progress of 0 counted). The last progress and the time it was first seen are stored with the acquisition (`progress`, `progress_at`, migration 0022), so the clock survives a restart, and are reset when a job is submitted. A job the backend reports complete whose folder does not appear, or whose links point at nothing, is given up after `Settings.ResolveTimeout`, counted from `complete_at`, with cause `unresolvable` and a detail that says which; the job is left at the backend.

"References" are: a published link that points at one of its files; an episode for which one of its files is the only present asset; another live acquisition with the same info hash.

Retiring sets the acquisition and its assets to `retired`. Whether the backend is asked to delete the content is separate: only for a `managed` acquisition, only with `acquire.remove_replaced` on (off by default), always through `Backend.Remove`. The request is written to `backend_audit` in the same transaction as the retirement and the outcome after the call; a request without an outcome is sent again by `Reconcile`.

## Anime a reference library already holds

`Engine.Owned` (set by `internal/app`) answers whether an AniDB anime, or a member of its franchise, is in a reference library; `Settings.OwnedElsewhere` is the policy `allow`, `warn` or `refuse` (the default, also for an empty value). Without `Owned` nothing is owned elsewhere.

- `Judge` describes a result whose info hash is a SeaDex torrent record from that record's file list (`seadex_overlay.go`): size, file count, coverage at confidence 0.95, attributes and a `DisplayTitle`. The indexer's title and payload are kept. See [docs/acquisition.md](../../docs/acquisition.md#seadex-records-as-the-description-of-a-result).
- `Judge` marks every candidate whose anime is owned with the flag `owned_elsewhere`, under every policy, and reports the searched anime's finding as `SearchResult.OwnedElsewhere`. Under `refuse` such a candidate is not grabbable for the optimiser, so no automatic path plans it.
- `Grab` is the one place every grab passes. Under `refuse` it fails with `ErrOwnedElsewhere` unless `GrabInput.OverrideOwned` is set, which only `GrabFound` (a person, from an interactive search) can do. A grab of an owned anime that does go through (an override, or the policies `warn` and `allow`) records the finding in the acquisition's first history row and emits `acquisition.owned_elsewhere`.
- `RunMonitorSearch` under `refuse` sends no query: it stores the reason on the monitor (`SearchReport.Skipped`, `OwnedElsewhere`) and emits `monitor.skipped`.
- `RSSSync` under `refuse` passes over the items of such a monitor and counts them (`owned_elsewhere_skipped`).
- A failure of the ownership check is an error, not "not owned".

Tests: `internal/app` `TestOwnedElsewhereRefuse`, `TestOwnedElsewhereWarnAndAllow`. `AddManual` (adopting a folder that is already at a backend) is not held back: like the importer, it records what is there, and the conflict is raised afterwards.

## Repair awareness (added 2026-12-01)

**Not validated against a running Decypharr.** `BrokenReporter` is an optional interface of a backend: `Broken(ctx)` lists the entries the backend itself found broken. The Decypharr torrent adapter implements it with one `GET /api/repair/health?status=broken` (bearer token) and declares the capability `repair_health`; plain qBittorrent and the SABnzbd-style adapters do not. Reading the report is read-only. Since 2026-12-03 the adapter also implements `HealthChecker`: `EntryHealth` (`GET /api/repair/health/{name}`) and `CheckEntry` (`POST /api/repair/health/{name}/check`), the only write Kura sends to a repair API; it never calls a repair, fix or clear route. The per-entry routes and the states (`healthy`, `broken`, `repairing`, `unknown`, `stale`, `unsupported`) are taken from the task that added them, which cites Decypharr v2.7.2's `docs/src/content/docs/guides/repair.mdx`; they are not in `docs/research/` and were not read against a running Decypharr. A state Kura does not know is read as `unknown`. The fields read are the `EntryHealth` fields of `docs/research/acquisition-and-storage.md`, "Repair" (`entry_name`, `status`, `broken_files[]` with `file_name`, `info_hash`, `reason`, `size`); the research does not state the envelope of the reply, so a bare list and an object wrapping one under `entries`, `items`, `data`, `health` or `results` are both accepted, and an entry-level `info_hash` is read when present. A `404` means a version without the route and is not an error.

`Reconcile` (the `acquisition_health` job) asks each such backend once per pass and maps broken info hashes to the acquisitions, and through them the assets, that carry that hash. A report that names files marks only the assets with those file names; one that names none marks the entry.

| Before | Report | Files on the mount | After |
|---|---|---|---|
| `available` | broken | present | `temporarily_unavailable`, cause `backend_reports_broken`; event `asset.backend_broken` per asset |
| `temporarily_unavailable` (reported) | still broken | present | unchanged |
| `temporarily_unavailable` (reported) | cleared | present | `available`, cause `backend_cleared_and_targets_present` |
| `temporarily_unavailable` (reported) | could not be read | present | unchanged |
| any | any | missing | the two-observation rule, as before |

What follows a report that does not go away (`brokenstep.go`, since 2026-12-03; `acquisitions.broken_step`, `broken_step_at`). Only the state `broken` ever acts; `unknown`, `repairing`, `stale` and `unsupported` conclude nothing, and Kura asks for a check again a grace period later. The link and the assets are not touched at any step.

| Step | When | What Kura does | Next |
|---|---|---|---|
| `''` | `Settings.BrokenGrace` (`acquire.broken_grace_hours`, 24) after the report made it unavailable | `CheckEntry` | `checked` |
| `checked` | the next pass | `EntryHealth`. `broken`: the same release is added again in place: the stale queue entry is forgotten (audited `forget`) and the stored payload submitted again; on a debrid backend that asks the provider for a fresh copy. `healthy`: back to `''`. Anything else: wait, and check again after the grace period | `readded`; `replace` when the re-add cannot be made (not managed, not a torrent, not cached any more) |
| `readded` | a grace period after the re-add, still reported broken | `CheckEntry` | `rechecked` |
| `rechecked` | the next pass | `EntryHealth`. `broken` | `replace` |
| `replace` | | `library()` leaves the acquisition's episodes out of `Have` but keeps them in `AcquisitionOf`, so the scheduled search wants them and the grab names the broken acquisition in `Replaces` (it becomes `replacement_pending`); its hash stays in `Hashes`, so the same release is not grabbed again. The publisher prefers any other available asset over a `replace` one, so the link moves when the replacement is imported, and `settle` retires the broken acquisition. | |

Reaching `replace`, like a `permanently_removed` transition, calls `Engine.SearchSoon` (the app queues a non-forced `monitor_search`), so the replacement does not wait for the schedule. The step is cleared when the backend stops reporting the entry broken. Each step emits `acquisition.broken_step`. Tests: `internal/app` `TestBrokenReacquire` (re-add heals, still broken through to the replacement taking the link, `unknown` and `repairing` wait), `internal/acquire` `TestEntryHealth`, `internal/library` `TestReferenceAndReplacement`.
| any | any | mount not healthy | `mount_unavailable`, as before |

The report never marks an asset `missing` and never leads to `permanently_removed`; the asset rows keep their state, so the published link stays while the backend repairs the entry. Nothing is searched again on the strength of a report. `internal/app` `TestBackendReportsBroken`.

## Hand-off (`handoff.go`, `handfiles.go`, since 2026-12-02)

`Engine.Handoff` takes a release a person found elsewhere, for an AniDB anime they name: exactly one of a magnet link, a `.torrent`, an NZB link (http or https) or an `.nzb`, at most `MaxHandFile` (16 MiB).

- A `.torrent` is read by `ParseTorrent`, a bencode reader with a depth limit: the v1 info hash (SHA-1 of the raw `info` value), the name, the files and their sizes, up to 50 trackers, and the private flag. A v2-only torrent is refused. An `.nzb` is read by `ParseNZB` (`encoding/xml`, not strict): the name from `head/meta`, the file names from the quoted part of each subject, the sizes from the segments. Both return `ErrBadFile` and never panic; both have fuzz tests.
- The name is resolved with `indexer.Resolve` like a search result. The episodes are the ones the person gives (all of the named anime), or else the ones the name resolves to for that anime; a name that resolves to another anime gives a warning and no episodes. Without episodes the hand-off is `ErrNeedEpisodes`.
- The release is judged by `Engine.Judge` under the monitor's profile. The decision is advisory and reported. It is refused when the library already holds every episode, when no enabled backend takes its protocol, and when a reference library owns the anime (unless overridden).
- `DryRun` stops before anything is stored or sent. Otherwise an uploaded file goes to `Engine.Uploads` (the application's store under `<data>/uploads`, named by SHA-256) and the candidate carries its reference in `Upload`; `submitTo` reads it back and sends the bytes as `Payload.TorrentFile` or `Payload.NZB`. The acquisition is `Grab` with action `manual` and indexer `hand-off`. Its import identifies the files with the named anime as context, as for any grab.
- Tested against the Decypharr fake only (`internal/api` `TestHandoffThroughTheAPI`).

## Not done

- A torrent search result without an info hash cannot be grabbed. Kura does not download the `.torrent` to compute it; only a `.torrent` a person hands over is read.
- Uploaded hand-off files are never deleted and are not in a backup.
- NZBs are not hashed. Duplicates are prevented by the release key, the in-flight index and adoption by name.
- `Forget` is not called after an import. The queue entry stays so that the job can still be found and its status read; ADR 0010's "then removes the queue entry" is not done. See [ADR 0013](../../docs/adr/0013-not-cached-and-the-uncached-backend.md).
- No health adapter (`/api/repair/health`), no completion callback, no file selection.
- No pre-add check of Decypharr's library (`/api/browse`). The check is Kura's own record: one live acquisition per info hash.
- Altmount and NZBDav are reachable only through the plain `sabnzbd` kind and are untested even against a fake.
- No revert of an upgrade.
