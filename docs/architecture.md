# Architecture

Kura is a modular monolith: one Go binary, one SQLite database in WAL mode, an embedded web interface. This page describes the components and how data moves between them.

**What exists.** Every package in the package map below exists with tests, as of 2026-11-30: the import and publish pipeline, the job worker, the REST API with SSE, and a Silo scan client. The web interface, webhooks and everything under "acquisition" are planned. The Silo client has not been run against a real Silo. Each section says which.

## Principles

1. The database is the source of truth. The published library is a projection that can be rebuilt.
2. Identity, releases, physical files, storage locations and presentation are separate things. See [data-model.md](data-model.md).
3. Kura never reads media content. See [remote-storage.md](remote-storage.md).
4. Behaviour is deterministic and explainable. Every automatic decision stores the evidence it used.
5. Database and filesystem changes are not atomic together. Every filesystem change is journalled and recoverable.

## Components

```
                       +--------------------------------------------------+
                       |                    Kura                          |
                       |                                                  |
  mapping datasets --->| datasets --> mapping index (in memory)           |
  (HTTP, run time)     |                  |                               |
                       |                  v                               |
  existing library --->| importer --> identify --> claims --+             |
  (fsmeta: readdir,    |     ^            |                 |             |
   lstat, readlink)    |     |            v                 v             |
                       |   parse      review queue <--> user (UI/CLI)     |
                       |                                    |             |
                       |   store (SQLite, WAL) <------------+             |
                       |     |                                            |
                       |     v                                            |
                       |  library (desired state) --> publish --+         |
                       |                               journal  |         |
                       |                                        v         |
                       |  events --> SSE, webhooks      symlink tree      |
                       |     |                          (local disk)      |
                       +-----|--------------------------------|-----------+
                             v                                |
                    media server client                       | leaf symlinks
                    POST /api/v2/scan  ----------> Silo <-----+ + .nfo, images
                                                    |
                                                    v
                                         remote mount (FUSE)  <--- Decypharr etc.
                                         read by Silo at play;
                                         never read by Kura

  Later phases:
  indexers --> search --> score --> submit --> backend job --> manifest --> identify --> publish
  (Prowlarr,              (quality   (Decypharr qBit/SAB API)   (API + Lstat)
   Torznab)                model)
```

## Data flow: import to media server (Phases 1 and 2)

1. **Datasets.** `datasets` downloads Animap and Anime-Lists, checks Animap against its published SHA-256, stores each raw file under its SHA-256, and writes a `dataset_imports` row. At start-up the active files are parsed by `mapping` and merged into one in-memory index, Animap ranked first. A scheduled job checks for new files every `datasets.update_interval_hours` (24). (Exists; ADRs 0003, 0033.)
2. **Import.** `importer` walks a library root through `fsmeta.FS`. For each entry it records the path, size and, for a symlink, the target from `Readlink`. It does not open anything. (Exists.)
3. **Parse.** `parse.ParsePath` reads the library-relative path. Where the entry is a symlink, the target's file name is parsed too, because it carries the release's own numbering. (Parser exists.)
4. **Identify.** `identify` turns parses, ID tags, mapping lookups and sizes into evidence, and evidence into a claim with a tier. Agreement between independent positional evidence is required for automatic application. See [identification.md](identification.md). (Exists.)
5. **Review.** A file with conflicting or insufficient evidence goes to the review queue with its competing readings. A user decision becomes a claim with source `user` and, optionally, a remembered match rule. (Exists through the API and, in part, the command line; the web interface is planned.)
6. **Desired state.** `library` computes the desired symlink tree from applied claims: one folder per AniDB anime, one leaf link per episode, sidecar files. (Exists; `tvshow.nfo` is the only sidecar written.)
7. **Publish.** `publish.Plan` compares the desired state with the owned manifest and the tree, using metadata calls only. `publish.Apply` performs each operation as journal begin, one atomic filesystem change, journal commit. The journal calls are batched: link operations and removals are begun ahead a batch at a time, and finished operations are committed a batch at a time (`internal/publish/README.md`, "Recovery model"). (Exists, with the SQLite-backed journal.)
8. **Notify.** `Result.ChangedDirs` is the smallest set of directories that covers every change. Kura sends each to Silo with `POST /api/v2/scan`, after a short debounce, as a `notify_media_server` job. A directory that was removed is reported as its nearest existing ancestor. (Exists in `internal/mediaserver` and `internal/app`; tested against a fake, not validated against a live Silo.)

## Data flow: acquisition (Phases 3 and 4)

Exists since 2026-11-30, tested end to end against fakes and against no live service. The description for users is [acquisition.md](acquisition.md); the quality decision is [quality.md](quality.md). The design follows `research/acquisition-and-storage.md`, "Recommended adapter design".

1. **Wanted.** `monitor.Wanted` computes the wanted episodes of a monitored anime from its mode, the dataset's episode counts and the library.
2. **Search.** `indexer.Plan` builds the queries; `indexer.Search` sends them to Prowlarr (`GET /api/v1/search`) or to Torznab and Newznab indexers and normalises the results into `release.Release`, deduplicated by info hash.
3. **Resolve.** `indexer.Resolve` places each result on AniDB coordinates with `identify.Identify`, with the search context as a second origin of evidence.
4. **Decide.** `quality.Evaluate` gives typed rejections and a score with attributed contributions; `quality.Compare` says grab, upgrade or skip against the library; `quality.Optimise` picks the releases to take. SeaDex marks come from `seadex`.
5. **Submit.** `acquire.Engine` sends the chosen release to a backend under its one category. With Decypharr the response to the add is the cache verdict; a miss is the state `not_cached` and the next candidate follows.
6. **Manifest.** `acquire.ResolveFolder` reads the finished job's folder with `ReadDir`, `Readlink` and `Stat`; `CheckManifest` compares the sizes with the backend's own list. A mismatch is a hard failure.
7. **Identify.** `importer.ImportAcquired` records the files as assets and identifies them: release name, file name, search context, manifest evidence.
8. **Publish and notify.** As above. The planner prefers the higher quality score, so an upgrade retargets the existing link.
9. **Retire.** What was replaced is retired when nothing references it. Backend content is removed only through the backend's API, only for managed acquisitions, and only with `acquire.remove_replaced` on. The backend job record is kept (ADR 0013).

## Package map

| Package | Responsibility | Imports (Kura) | State |
|---|---|---|---|
| `domain` | `EpisodeRef`, `Segment`, `AnimeRecord`, `Tier` | none | Exists |
| `parse` | Release-name and path parsing | none | Exists |
| `mapping` | Dataset parsers, merge, index, resolver | `domain` | Exists |
| `fsmeta` | `FS`, `OSFS`, `Counting`, `PathMap`, `MountProbe`, `MemFS`, lint | none | Exists |
| `publish` | Plan, apply, journal, recover | `fsmeta` | Exists |
| `identify` | Evidence and claims | `domain`, `parse`, `mapping` | Exists |
| `store` | SQLite, migrations, sqlc queries, the SQLite-backed publish journal, jobs, accounts | `publish` (it implements the journal interface) | Exists |
| `datasets` | Download, raw store, import records | `mapping`, `store` | Exists |
| `importer` | Library walk to assets and claims | `fsmeta`, `parse`, `identify`, `store` | Exists |
| `library` | Naming, layout, desired state, owned manifest | `publish`, `store`, `mapping` | Exists |
| `netguard` | The outbound HTTP rule: address guard, polite client with rate limit, retries and body cap, URL-free errors | none | Exists |
| `mediaserver` | `Notifier`, Silo scan client (the pending batch of changed directories is a job row, kept by `app`) | `netguard` | Exists; not validated live |
| `release` | The normalised release model; typed attributes with provenance | `domain`, `parse` | Exists |
| `quality` | Profiles, evaluation, comparison with the library, batch optimiser. Pure | `domain`, `release` | Exists |
| `indexer` | Prowlarr, Torznab and Newznab clients; search planning; resolution to AniDB coordinates | `netguard`, `release`, `identify`, `mapping` | Exists; not validated live |
| `seadex` | SeaDex client; marks and manifest evidence | `netguard`, `release`, `identify`, `mapping` | Exists; not validated live |
| `extindex` | AnimeTosho-successor client by info hash; manifest evidence only | `netguard`, `release`, `identify` | Exists; off by default; not validated live |
| `monitor` | Monitor modes and the wanted set. Pure | `domain` | Exists |
| `acquire` | Backend adapters, the acquisition lifecycle, post-acquisition import, reference counting, audit | `netguard`, `fsmeta`, `store`, `importer`, `indexer`, `quality`, `seadex`, `extindex`, `monitor` | Exists; not validated live |
| `testfakes` | `httptest` fakes of the external services and the synthetic dataset. Tests only | `identify`, `mapping` | Exists |
| `worker` | Runs jobs on fenced leases; scheduler | `store` | Exists |
| `app` | Runtime wiring: store, datasets, index, filesystem counters, publish, job handlers, settings | everything above | Exists |
| `api` | REST, OpenAPI, SSE, metrics, sessions, API keys | `app` and the packages whose types it returns | Exists |
| `cmd/kura` | CLI, `serve`, `healthcheck` | `app`, `api`, `worker` | Exists |

Direction: `domain` ← `parse`, `mapping`, `fsmeta`, `netguard` ← `publish`, `identify`, `release` ← `quality`, `indexer`, `seadex`, `extindex`, `monitor`, `importer`, `library` ← `acquire` ← `app` ← `api`, `cmd`. Nothing imports upward.

Planned package: `anidb`. The earlier plan named a `backend` package; the adapters are in `acquire` with the engine that drives them. It also named `jobs` and `events` packages; the job runner became `worker`, and the event log is `store.Emit` plus the stream in `api`.

## Job system

The `jobs` table exists in the first migration (`internal/store/migrations/0001_init.sql`). `kura serve` runs jobs through `internal/worker`; the command line still runs each step in the foreground. The handlers and their dedupe keys are listed in `internal/app/README.md`.

Design, from the lessons in `research/acquisition-and-storage.md`, section 10:

- **The database is the queue.** The `jobs` table holds every job. No in-memory queue is authoritative.
- **Idempotent enqueue.** `dedupe_key` is unique among `queued` and `running` jobs. Enqueuing the same work twice is a no-op, except for a publish requested while one runs: that queues one follow-up publish (`publish:<id>:follow-up`), since the running one may have planned before the change. The key for an acquisition is `(backend, info hash or NZB content hash)`.
- **Fenced leases.** A claim sets `lease_owner` and `lease_until` and increments `lease_epoch`. A heartbeat extends the lease. A completion write must present the epoch it was given, so a worker that lost its lease matches no row and cannot record a result. A separate pass reclaims expired leases.
- **Small steps.** Each state transition is one job, so a crash loses at most one step. Jobs are safe to run twice.
- **Retries** use `attempts`, `max_attempts` and `run_after`, with exponential backoff and a visible terminal state (`failed`). Nothing retries forever.
- **Scheduling.** Recurring work (dataset refresh, library scan, and since 2026-11-30 the search of each monitor, the RSS sync, the sweep over waiting acquisitions and their health check) is enqueued by a stateless scheduler: a schedule is due when the newest job with its dedupe key is older than the interval. This replaces the earlier plan of a job that enqueues its own next run, which loses the schedule when one run fails for good.
- **Start-up.** Before any job is leased, the publish journal of every presentation is recovered, and running jobs whose leases have expired are queued again.
- **Shutdown.** Leasing stops, running jobs get a deadline, and a job still running then keeps its lease and is run again after the next start.
- **Kept records.** Finished jobs are kept for audit and for the activity view.

Job states are `queued`, `running`, `succeeded`, `failed` and `cancelled`. Kura is one process on SQLite, so a claim is a single conditional `UPDATE` inside a transaction, not a row lock.

## Event log

The `events` table exists in the migrations. The importer, the publisher, the job handlers and the API write to it. The API reads it for `GET /api/v1/events` and for the event stream. Webhooks are planned.

- `events` is append-only: an `AUTOINCREMENT` ID, a timestamp, a kind and a JSON payload. Triggers refuse `UPDATE` and `DELETE` at the database level (`0002_events_append_only.sql`).
- An event is written in the same transaction as the state change it describes.
- The payload carries its own version field, so a consumer can tell old shapes from new. (Planned convention; not enforced by the schema.)
- Event types follow specification section 18: anime added, episode available, episode upgraded, media unavailable, acquisition failed, library entry changed, library entry removed, import completed. Internal types cover identification, review, publishing, mount health and media-server sync.
- The log is the audit trail for destructive operations: what was removed, why, and on whose instruction.

### Where SSE and webhooks attach

Both read the event log. Neither is a second source of truth.

- **SSE.** `GET /api/v1/events/stream` streams events in ID order (`GET /api/v1/events` is the paged list). The event ID is the SSE `id`, so a client that reconnects with `Last-Event-ID` resumes without a gap. Each stream reads the table with its own cursor; an in-process broadcaster only wakes the streams when the table grows. (Exists.)
- **Webhooks.** Each subscription has a cursor into the log and a delivery job. Deliveries carry the event ID as an idempotency key and are signed. A failing endpoint is retried with backoff and does not block other subscribers.
- **Media-server sync.** A publish result becomes scan-request jobs. The `mediaserver` package is the only caller of Silo's API. (Exists; not validated live.)

## Failure model

| Failure | What Kura observes | What Kura does | State |
|---|---|---|---|
| Remote mount down or unmounted | `MountProbe` returns `empty`, `missing`, `timeout` or `error` | Holds every operation whose target is on that mount (`Plan.Held`). Refuses destructive reconciliation. Marks assets "mount unavailable", not missing. Sends no scan requests for those paths. | Probe and hold exist; state marking planned |
| Hung FUSE mount | A metadata call exceeds its timeout | `OSFS` gives up on the call and returns `ErrTimeout`. At most `MaxInFlight` calls stay blocked per mount. One `OSFS` per mount keeps a dead mount from starving another. | Exists |
| One file missing, mount healthy | `Lstat` fails for one target; probe is `healthy` | Counts an observation. Two consecutive failed observations with a healthy probe mark the file lost. The link is kept until a replacement exists. | Planned |
| Provider outage or expiry | Backend health reports broken files; reads would fail but `stat` succeeds | Marks "temporarily unavailable", waits a grace period, then optionally re-acquires. Never removes the library entry. | Planned |
| Authentication failure at a backend | Typed error from the adapter | Marks the backend unhealthy, stops submitting, surfaces it. Does not blocklist releases. | Planned |
| Crash mid-publish | A journal entry is pending at start-up | `publish.Recover` inspects the tree with metadata calls and marks the operation committed or failed. It removes leftover `.kura-tmp-` entries. A failed operation appears again in the next plan. `Apply` refuses to run while an entry is pending. | Exists |
| Power loss after commit, before directory fsync | The manifest is ahead of the disk | Entries show as `Plan.Drifted`. `RepairDrift` lets the planner act on those that still look like Kura's own. | Exists |
| Crash between backend submit and record | A backend job exists with no Kura record | At restart, list jobs in Kura's category and adopt any whose hash matches a planned row. | Planned |
| Dataset download fails or looks wrong | HTTP error, parse error, or a large drop in row counts | Keeps the last good import active and reports the rejection. | Exists |
| Mass removal planned | A plan removes more than `MaxRemoveFraction` (default 0.2) of owned links | `Apply` refuses before any change unless forced. | Exists |
| Foreign file in the library tree | A path Kura did not create | Listed in `Plan.Foreign`; a desired path it blocks is in `Plan.Conflicts`. Never modified. | Exists |
| Media server unreachable | Scan request fails | Three tries per request, then the job is retried with backoff, five attempts in all; after that it is `failed` and visible. A periodic full scan on the Silo side is the repair path. | Exists; not validated live |
| Crash or shutdown while a job runs | A `running` job with an expired lease at the next start | The job is queued again. A worker that comes back late presents a stale lease epoch and its write is refused. | Exists |

Two rules hold in every row: a missing mount never deletes anything, and Kura removes only entries in its owned manifest, after re-checking that each is still what it recorded.

## Configuration and state on disk

As implemented by `cmd/kura`.

| Location | Contents |
|---|---|
| Data directory | The SQLite database (`kura.db`); raw dataset files at `datasets/<source>/<sha256>`. Logs go to standard error. |
| Library root | The published symlink tree and sidecars. On local disk, never on the remote mount. |
| Mount roots | Remote mounts. Read-only to Kura in practice: metadata calls only. |

Secrets (API tokens for backends, indexers and the media server) live in configuration or the database, never in the repository. Today the only one is the media-server API key, in the `settings` table. See [security.md](security.md).
