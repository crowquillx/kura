# internal/acquire

Gets releases into the library: download backends behind one capability-based interface, the acquisition lifecycle in SQL, the import of what a backend made available, and the bookkeeping that decides when something may be retired. The user-facing description is [docs/acquisition.md](../../docs/acquisition.md).

**Not validated against a live service.** No adapter has been run against a real Decypharr, qBittorrent or SABnzbd. The tests run against `internal/testfakes`, written from [docs/research/acquisition-and-storage.md](../../docs/research/acquisition-and-storage.md). Compare `GET /version` of a real Decypharr with `v2.7.2` before relying on a detail.

## Backends

`Backend` is the job-level interface of the research's "Recommended adapter design": `Ping`, `Submit`, `Status`, `List`, `Manifest`, `Cancel`, `Forget`, `Remove`, and `Capabilities`, which is data. The engine asks what an adapter can do and never switches on its type.

| Kind | Adapter | Notes |
|---|---|---|
| `decypharr-torrent` | `qbit`, Decypharr dialect | `Authorization: Bearer <token>` on every request, no login. `torrents/add` with `urls` and the fixed category. 404 is `ErrNotCached`, 451 `ErrBlocked`, 400 `ErrInvalidRelease`, 502 `ErrBusy`, 401 and 403 `ErrAuth`. The job ID is the info hash. Complete is `pausedUP` with progress 1. |
| `qbittorrent` | `qbit`, plain dialect | Login with a session cookie, repeated once on a 403. Complete is a seeding state with progress 1. |
| `decypharr-usenet` | `sab`, Decypharr dialect | `/sabnzbd/api`, `apikey=`. `addurl` or `addfile`, `queue`, `history`, `get_files`, deletes. The job ID is the `nzo_id`. |
| `sabnzbd` | `sab`, plain dialect | `/api`. No `get_files`: the file list is read from the finished folder. |
| `manual` | `manual` | A directory. No submissions, no removals. |

Several instances of a kind may be configured. Each has one category (default `kura`), a `download_dir` (where its finished jobs appear, as Kura sees the path) and an `uncached` flag.

Deletes, exactly as the research describes them (section 5):

| Call | Decypharr | Plain client |
|---|---|---|
| `Cancel` | `torrents/delete` with `deleteFiles=true`, or `queue` `name=delete`: the queue entry and Decypharr's own symlink folder. The debrid account is not touched. | The job and its partial data |
| `Forget` | The same call. The library entry and the provider torrent stay. | The job record; the files stay |
| `Remove` | `DELETE /api/torrents/<category>/<id>?removeFromDebrid=true`. The only call that removes content at the provider. | `torrents/delete` with `deleteFiles=true`, or `history` delete with `del_files=1` |

Rules the adapters hold to:

- `hashes` is sent as a repeated parameter, never joined with `|`: Decypharr does not split it.
- `mode=get_config` and `mode=config` are never called. On Decypharr they return every usenet provider's password. `sab.call` refuses them.
- No request is retried inside an adapter. A submit is not idempotent on a SABnzbd-like backend; the acquisition job retries with its own backoff.
- An error never holds the request URL.

`ResolveFolder` lists a finished job's media files with `ReadDir`, `Readlink` and `Stat` only. `CheckManifest` compares them with the backend's manifest by base name; a listed file of another size is `ErrSizeMismatch`, a hard failure.

## Lifecycle

`lifecycle.go` holds the state machine. A transition is a compare-and-swap on `acquisitions.state` together with a row in `acquisition_history`, the in-flight flags of the acquisition's episodes and an `acquisition.transition` event, in one transaction. A step that runs twice moves the acquisition once.

```
pending -> searching -> submitted -> processing -> available
              |  ^          |            |
              v  |          +------------+--> searching (next candidate) or failed
          not_cached --> submitted (uncached backend) or failed
available -> temporarily_unavailable | mount_unavailable | auth_failure
           | permanently_removed | replacement_pending | retired | failed
failed -> pending (retry)
```

`Engine.Advance(id)` moves one acquisition as far as it can go now and may be interrupted anywhere. `Engine.Hook` is called at named points between steps; the tests stop there, reopen the application and check that it converges.

What "searching" means here: choosing the next candidate release of the acquisition and a backend for it. The search of the indexers happens before the acquisition exists, in `RunMonitorSearch`, `RSSSync` or an interactive search.

Restart: a job that was submitted and not recorded is found again with `List(category)`, by info hash for a torrent and by name for an NZB (`adopt`), before anything is submitted.

## Import and the upgrade sequence

`acquisitions.import_step` records how far an available acquisition came: `imported`, `published`, `notified`, `settled`. Each step is safe to repeat.

1. Resolve the job folder; record each media file as an asset with the info hash, the exact size, the acquisition and the quality score; identify it from the release name, the file name, the search context and the manifest evidence (`importer.ImportAcquired`). Give a score to unscored assets of the same episodes.
2. When `publish.auto` is on, publish every presentation. The planner prefers the higher score, so the link is retargeted; `publish.Apply` does it with one atomic rename inside a journal entry.
3. Queue the media-server notification for the directories that hold links to the acquisition's files. The directories are computed from the stored links, so the step can be repeated after a stop.
4. Settle: every acquisition of the anime that waits for a replacement is retired when nothing references it, and goes back to `available` when something does.

"References" are: a published link that points at one of its files; an episode for which one of its files is the only present asset; another live acquisition with the same info hash.

Retiring sets the acquisition and its assets to `retired`. Whether the backend is asked to delete the content is separate: only for a `managed` acquisition, only with `acquire.remove_replaced` on (off by default), always through `Backend.Remove`. The request is written to `backend_audit` in the same transaction as the retirement and the outcome after the call; a request without an outcome is sent again by `Reconcile`.

## Not done

- A torrent without an info hash cannot be grabbed. Kura does not download the `.torrent` to compute it.
- NZBs are not hashed. Duplicates are prevented by the release key, the in-flight index and adoption by name.
- `Forget` is not called after an import. The queue entry stays so that the job can still be found and its status read; ADR 0010's "then removes the queue entry" is not done. See [ADR 0013](../../docs/adr/0013-not-cached-and-the-uncached-backend.md).
- No health adapter (`/api/repair/health`), no completion callback, no file selection.
- No pre-add check of Decypharr's library (`/api/browse`). The check is Kura's own record: one live acquisition per info hash.
- Altmount and NZBDav are reachable only through the plain `sabnzbd` kind and are untested even against a fake.
- No revert of an upgrade.
