# Development status

Last updated: 2026-11-30.

This file is the hand-over between sessions. It is updated in the same commit as any behaviour change. If you are starting cold, read [AGENTS.md](../AGENTS.md), then this file, then go to "Next steps for a cold start" at the bottom.

**Summary.** Pre-alpha. Phase 0 is done except CI. Phase 1 has a working slice from the command line and, since 2026-11-30, an HTTP server: `kura serve` runs the REST API, an event stream, a job worker and a scheduler, and after a publish it sends scan requests to Silo. There is no web interface: the server answers `/` with a page that says so. There is no acquisition. **Nothing has been tested against a running Silo**; the Silo client is tested against a fake written from Silo's source.

## Completed

### Research (Phase 0)

- Five source-level reports in `docs/research/`: Silo, AniDB identification, mappings and parsing, acquisition and storage, prior art.
- Synthesis, licensing table and consolidated open questions in [research.md](research.md).
- Ten decisions recorded as ADRs 0001 to 0010.

### Code

| Package | What it does | Tests |
|---|---|---|
| `internal/domain` | `EpisodeRef`, `EpKind`, `Segment`, `AnimeRecord`, `Tier` | Used by the others |
| `internal/parse` | Deterministic release-name and path parser | Golden corpus (346 cases), fuzz |
| `internal/mapping` | Anime-Lists and Animap parsers, merge with authority and conflicts, resolver | Fixtures, fuzz, round trip, optional real-file test |
| `internal/fsmeta` | `FS`, `OSFS`, `Counting`, `PathMap`, `MountProbe`, `MemFS`, `AssertNoContentReads` | Unit |
| `internal/publish` | Plan, apply, journal, recover for the symlink library | Unit, crash injection, benchmark |
| `internal/store` | SQLite (WAL), migrations 0001 to 0003, sqlc queries, publish journal, fenced job leases, accounts | Unit |
| `internal/datasets` | Download, raw store by SHA-256, validation, `dataset_imports`, load | Unit |
| `internal/identify` | Evidence and the decision rule | Table-driven; optional real-data test |
| `internal/importer` | Walk a library through `fsmeta`, record assets and claims; confirm, reject, ignore | Unit on `MemFS`; a synthetic performance test |
| `internal/library` | Naming, layout, desired state | Unit |
| `internal/app` | Runtime wiring shared by the command line and the server: store, datasets, index with atomic swap, per-root counters, publish, job handlers, settings | Unit |
| `internal/worker` | Job runner on fenced leases: heartbeat, backoff, cancel, graceful shutdown; a stateless scheduler | Unit, including lease expiry and stale completion |
| `internal/mediaserver` | `Notifier`, Silo scan client, burst coalescer, outbound address guard | Unit against `httptest`. Not validated against a live Silo |
| `internal/api` | REST API v1, sessions, API keys, CSRF, SSE, metrics, embedded-interface serving | Integration through `httptest` on a real SQLite file and a `MemFS` |
| `cmd/kura` | Command line; `serve` and `healthcheck` | Smoke test in manifest mode; a test that starts and stops the real server |

### Tooling and documents

- `flake.nix` dev shell; `Makefile` that works without Go on `PATH`.
- README, AGENTS, ROADMAP, CHANGELOG, CONTRIBUTING and the documents under `docs/`.
- `Dockerfile` (distroless, non-root, health check through `kura healthcheck`), `compose.yaml` example, `.dockerignore`. Built and started once on 2026-11-30, `linux/amd64` only: the image is 26.5 MB. Multi-architecture builds have not been run.
- `api/openapi.yaml`: hand-written OpenAPI 3.1 for the 54 routes, kept in step with the route table by a test (methods and paths only).

## Current work

Nothing is half-written. The table that stood here on 2026-11-30 described `store`, `datasets`, `identify`, `importer`, `library` and `cmd/kura` as in progress; they exist and their tests pass (see "Completed" and "Test results").

What the HTTP server session of 2026-11-30 added, and did not add:

| Added | Not added |
|---|---|
| `kura serve`, `kura healthcheck` | A web interface (`web/` holds only a placeholder for the embed) |
| REST API v1 with OpenAPI, SSE, Prometheus metrics | Validation of request and response bodies against the OpenAPI schemas |
| First-run setup, password login, sessions, API keys, CSRF check, login rate limit | User management, password change, roles, API-key scopes, TLS listener |
| Job worker and scheduler; `scan_root`, `identify_rerun`, `publish`, `datasets_update`, `notify_media_server` | Pruning of finished jobs and of the event log |
| Silo scan client with coalescing, retries and an outbound address guard | Any run against a real Silo; sidecars beyond `tvshow.nfo`; any plugin |
| Review through the API: confirm (with a remembered rule), reject, ignore, bulk by release folder, candidate search | A way to list, edit or delete match rules through the API |
| Docker image and Compose example | Multi-architecture images, published images, CI |

The schema in `internal/store/migrations/` is described in [data-model.md](data-model.md). The constants of the decision rule are quoted in [identification.md](identification.md). Both documents were written from code that was still changing: re-check them.

## Outstanding tasks, in order

### To finish Phase 1

Statuses below marked "not re-checked" were not examined in the 2026-11-30 server session; read the package tests before relying on them.

1. Vertical slice from the command line (`datasets update` → `import` → `publish --dry-run` → `publish`): **done**, covered by `cmd/kura` `TestSmoke`.
2. An `AssertNoContentReads` test in every package that touches the filesystem: **done** for every package, including `app`, `api`, `worker`, `mediaserver`, `mediaserver/silo`, `cmd/kura`, `api` (the OpenAPI embed) and `web`.
3. End-to-end test on `MemFS` with zero content reads: **done** twice, from the command line (`TestSmoke`) and through HTTP (`internal/api` `TestEndToEnd`).
4. A committed synthetic fixture for the library-versus-release disagreement: **done** (the `S01E03` link to file 103 in the importer, command-line and API tests).
5. Restart-recovery test on the SQLite-backed journal: **done** for one crash point (`internal/api` `TestRestartRecovery`: a crash between a link's journal begin and its commit, then a restart). Not done: a crash at every step boundary on the SQLite journal, and any crash during an import.
6. A mapping override and a manual identification survive a dataset refresh: manual identifications survive a re-identification (tested); the override case is **not re-checked**.
7. Reject a bad dataset import and keep the last good one: implemented in `internal/datasets`; **not re-checked**.
8. Review queue: list by reason, show evidence, confirm, reject, ignore, bulk confirm and save a match rule are **done through the API**. The command line has list and confirm only. Match rules cannot be listed or removed through either.
9. Sidecar writing beyond `tvshow.nfo`, and a source for the metadata. Blocked on question I4.
10. CI: build, vet, test, race, the content-read lint. **Not done.**
11. REST API with OpenAPI, SSE from the `events` table, authentication: **done**. Request bodies are validated by hand in each handler, not against the OpenAPI schema.
12. Web interface: **not started**. This is the next large task. The API it needs exists.
13. Performance run at 1,000 anime and 50,000 assets, recorded in [testing.md](testing.md): the importer has a synthetic test; the numbers are **not recorded**, and nothing measures the API at that size.

Smaller follow-ups from the server work, in rough order of value:

- Run the server against a real library, read-only, and against a disposable Silo.
- A `Host` allow-list (DNS rebinding) and an optional setup token for first-run on a non-loopback address.
- Password change, more than one user, API-key scopes (the Silo plugin key must be separate from an administrator's).
- Persist the media-server coalescer's pending batch, or queue per directory with a delayed `run_after`.
- Prune finished jobs; decide on retention for `events`, which cannot be deleted from at all today.
- Endpoints to list and delete match rules.

### Phase 2 onward

See [ROADMAP.md](../ROADMAP.md). The first Phase 2 task is to run the test plan in [silo-integration.md](silo-integration.md#test-plan-against-a-real-silo) against a disposable Silo, because several design choices rest on unverified Silo behaviour.

## Known bugs and weaknesses

No bug tracker exists yet. These are the limitations documented in the package READMEs.

### `internal/parse`

The README lists no open defects. Structural limits:

- It reports numbers as written. Whether a number is absolute or seasonal is decided later; a parse alone identifies nothing.
- Weak keywords are context-dependent, so a word that can be both a title word and a tag can still be misread in an unusual position. Each such case found becomes a corpus entry.
- Episodes, version, CRC and flags never come from a folder name, by design. A batch whose files carry no numbers yields none.
- The corpus is 346 cases. Naming styles not represented in it are untested.

### `internal/mapping`

- No default is emitted for AniDB specials without a row. They appear only when Animap is merged.
- TMDB TV placements are mostly copies of the TVDB ones, marked `default`. Nothing checks them against TMDB.
- Reading several `tmdbid` or `imdbid` values by position is a convention, not something the file states. It conflicts with Animap.
- `<before>` (where a special sits in watch order), `<supplemental-info>` and names beyond the main title are not read.
- Anime-Lists has no episode counts, so its defaults are open ended. The tail rule needs `Last` from Animap.
- Derived absolute numbers count provider episodes per season from mapped segments only. A season with unmapped episodes, a gap in season numbers, or a series spread over several AniDB entries of unknown length yields no answer.
- Franchise-wide absolute numbering across separate series (Boruto 1 as 721) is not attempted.
- `FromProvider` reports each matching segment separately. Two rows of one anime that reach the same provider episode from different AniDB kinds are two matches.
- Stepped rows (other than `1:1`) are not split by `Merge` or by overrides; they take the worst confidence of their episodes.
- MAL entry segments are copied from the AniList entry only when it has exactly one MAL ID.
- The offline database, Fribb, AniBridge and ani.zip have no parser. `Merge` already ranks them by name.
- `pin` overrides, shadow hashes and override review states are not modelled.
- `TgtEnd = 0` means open, so a closed run that ends at provider episode 0 cannot be told from an open one.
- The two datasets disagree on 2,051 ranges in the 2026-11-30 files. Each is a place where identification is penalised or sent to review.

### `internal/fsmeta`

- The source lint is syntactic and per package. It does not follow calls into other packages, does not see `cgo`, `mmap`, raw `syscall.Syscall` or third-party file APIs, and treats a shadowed package name as the package.
- `Stat` follows symlinks, so a `Stat` on a link into a hung mount blocks until the timeout.
- A timed-out call leaves a goroutine and an OS thread blocked until the kernel answers. `MaxInFlight` caps them; it does not free them.
- `MountProbe` lists the root and a sentinel directory in full: one large `getdents` sequence on a mount with a very large root.
- The mountpoint test compares device IDs. A root that is a plain subdirectory of a mount reports `empty` unless `AllowSameDevice` is set.
- `PathMap` is lexical. It does not resolve symlinks.

### `internal/publish`

- It does not check whether a target exists or is readable. That is the caller's job, with `MountProbe`.
- Sidecar content on disk is not re-read. A file edited to the same size is not noticed.
- One process may run `Apply` or `Recover` on a root at a time. Nothing enforces it.
- Between the pre-check and the `rename` of a move or a sidecar, another process could create the destination; `rename` would replace it.
- `Apply` commits before the directory fsync, so a power loss can leave the manifest ahead of the disk. Such entries appear as drifted and need `RepairDrift`.
- `Recover` neither redoes nor undoes. A failed operation reappears in the next plan.
- The benchmark figure is from tmpfs.

### `internal/app`, `internal/worker`

- The media-server coalescer is in memory. A crash inside its 5 s window loses that batch of scan requests.
- A retried notify job remembers accepted directories only in memory; after a restart the whole batch is sent again.
- The command line's `import` job kind and the server's `scan_root` kind do not share a dedupe key, so a command-line import and a server scan of one root can overlap.
- `kura publish` on the command line does not notify the media server; only the server's publish job does.
- An automatic publish (`publish.auto`) publishes every presentation, not only those a change affects.
- Finished jobs are never pruned. A scheduled scan every 15 minutes adds 96 job rows and 96 `io_counters` rows per root per day.
- A handler that ignores its context cannot be stopped; at the shutdown deadline it is abandoned and the process exits around it.
- A cancelled running job is noticed within about two seconds, not at once.

### `internal/mediaserver`

- **Not validated against a live Silo.** The request shape comes from reading Silo's source.
- Kura retries a scan request although Silo documents the operation as non-retryable. The reasoning is in the package README and is not measured.
- A removed show folder is reported as its parent, which for a show is the whole library root: Silo then runs a full library scan. Whether a subtree scan of the vanished folder would be accepted instead has not been tried.
- No TLS options. A Silo behind a private CA needs that CA in the system trust store, and the distroless image has none to add to.
- `network.allow_private=false` also blocks a media server on the same host or LAN. It exists for setups where the media server is reached by a public name.

### `internal/api`

- No web interface uses it yet, so nothing has exercised it from a real browser. The CSRF rule in particular is tested only with requests that imitate a browser's headers.
- The OpenAPI document is checked for routes, not for schemas. A response can drift from its described shape without a test failing.
- One administrator, created by first-run setup. Until setup is done, anyone who can reach the port can create that account.
- No defence against DNS rebinding (`Host` is not checked against an allow-list).
- Login rate limits are in memory and reset at restart.
- The anime list, the anime detail and the dashboard compute episode totals in memory from every anime row on each request. Not measured at 1,000 anime.
- The dashboard and the storage-root health endpoints probe mounts on each request; a hung mount delays them by the filesystem timeout.
- `episodes_missing` is `expected - have`, where `have` counts distinct regular episode numbers. An episode numbered above the known count makes the figure too low.
- Confirm writes the decision and then, separately, the percent ranges and the remembered rule.
- The event log is append-only at the database level and nothing prunes it.

### Project-wide

- The ED2K-from-index path that the `verified` tier depends on is unimplemented and untested against any live service.
- The season 0 number ranges for non-regular AniDB kinds are a proposal, not validated in Silo.
- A provisional anime that turns out to be an existing entry cannot be merged yet.

## Unresolved architectural questions

The full list, with owners, is in [research.md](research.md#unresolved-questions). The ones that can change the design:

| Question | Why it matters |
|---|---|
| Where do AniDB titles, episode titles and air dates come from for sidecars? (I4, I5) | The title dump may not be downloadable automatically, AniDB needs a registered client, and the unofficial mirrors have no terms. Phase 1 can publish with dataset titles only. |
| Does an NFO-only show with no provider ID reach a stable state in Silo? (S1) | The whole metadata plan assumes it does. |
| Should the one AniDB entry that matches TVDB season 1 carry a TVDB tag? (S4) | It would give deterministic Silo IDs and request presence for those shows, at the risk of merges. |
| How does Silo present a film as a one-episode show, multi-episode files and large season 0 numbers? (S9, S11) | Decides the naming contract. |
| Will upstream accept a "defer probe" flag, and do unprobed rows display correctly? (S8) | Without it, Silo reads part of every new file. |
| Will AniDB register a hashless client? (I1) | Without it, the `verified` tier needs an unofficial mirror or does not exist. |
| A source for franchise-wide absolute numbering (M4) | Needed to place releases numbered across sequels. |
| Release identity on usenet (A10) | Needed for deduplication, blocklisting and reference counting. |
| Reference-counting schema and crash safety | Decision made (ADR 0010); design not written. |
| Retention of `events` and `jobs` | `events` refuses `DELETE` by trigger. A retention design needs a new migration and a decision on what the audit trail must keep. |
| How first-run setup is protected off loopback | Today the first caller wins. A setup token printed at start-up is the likely answer. |

## External limitations

Things Kura cannot fix from its side.

| Limitation | Source |
|---|---|
| Silo hashes and probes every new or changed file; no switch or plugin hook avoids it. | `research/silo.md`, section 2 |
| Silo has no AniDB identity. Deterministic IDs, requests and watch sync use TMDB, TVDB and IMDb only. | sections 4 and 7 |
| Silo takes episode numbers from file names and offers alternative orders only for TVDB and TMDB. | section 6 |
| Silo's image cache refuses private addresses for plugin artwork. | section 6 |
| Silo's walk has no timeout; a hung mount may stall a scan (unverified). | section 3 |
| Silo will not support `.strm` or URL media. | section 8 |
| AniDB has no lookup by size, CRC, MD5 or SHA-1; it needs a registered client, a user account and slow request rates. | `research/anidb-identification.md`, section 1 |
| The original AnimeTosho is frozen; its successor has no terms and one operator. | section 2 |
| `files.ani.zip` and `api.ani.zip` are unofficial, with no terms. | sections 2.6 and 7 |
| Anime-Lists has no licence. Animap and the offline-database continuation are young, single-maintainer projects. Courmap was offline. | `research/mappings-and-parsing.md`, section 2 |
| No trustworthy source for AniDB↔TMDB TV episodes. | section 1 |
| Decypharr has no HTTP cache check, no reference counting and no file selection; its manifest has basenames only; `rmdir` in its mount deletes provider content. | `research/acquisition-and-storage.md`, sections 1 to 5 |
| Real-Debrid and AllDebrid document no instant-availability check. | section 7 |
| NZBDav is unmaintained. | section 6 |
| SeaDex is keyed by AniList ID and publishes no terms. | `research/mappings-and-parsing.md`, section 4 |

## Test results known so far

| Test | Result | How known |
|---|---|---|
| `go test` on `parse`, `mapping`, `fsmeta`, `publish` | Pass | Run on 2026-11-30 while writing these documents |
| Parser golden corpus | 346 cases, all passing | Counted in `corpus.json`; test run |
| Mapping round trip over the real datasets | 33,399 episodes | Reported by the lead |
| Mapping parse, merge and index of the real files | About 0.8 s, about 150 MB live heap | `internal/mapping/README.md` |
| Publisher crash injection | Recovery at every step boundary | Reported by the lead |
| Publisher benchmark | 50,000 links in 1.6 s on tmpfs | Reported by the lead |
| First real-library import (about 1,100 files, Sonarr-managed) | 17 library-versus-release disagreements, each a Sonarr mis-import | Reported by the lead; not reproducible from the repository |
| `go vet ./...` | Clean | Run on 2026-11-30 after the server work |
| `go test ./...` | Pass, 15 packages with tests | Run on 2026-11-30 |
| `go test ./... -race` | Pass; the long importer performance test is skipped under the race detector | Run on 2026-11-30 |
| API end to end (`internal/api` `TestEndToEnd`) | Setup, login, CSRF, roots, scan, dashboard, review with both candidates, confirm with a remembered rule, rule applied on the next scan, plan, publish, links on disk, Silo fake called with exactly the changed directories, second publish a no-op with no notification, zero content access on `MemFS` | Run on 2026-11-30 |
| Auth (`TestEveryRouteNeedsAuth`, `TestLoginRateLimit`, `TestSessionExpiryAndLogout`, `TestAPIKeys`) | 49 non-public routes refuse a missing, bad or forged credential; rate limit, idle and absolute expiry, key revocation behave as documented | Run on 2026-11-30 |
| SSE (`TestEventStream`, `TestSlowStreamIsDropped`) | Delivery, heartbeat, resume after `Last-Event-ID`, an unread stream is dropped | Run on 2026-11-30 |
| Worker (`internal/worker`) | Lease expiry and takeover, stale completion rejected, backoff, permanent failure, cancel, graceful and overdue shutdown, scheduler dedupe | Run on 2026-11-30 |
| Restart recovery (`TestRestartRecovery`) | Crash between journal begin and commit, restart, journal settled, next publish converges with no operation left | Run on 2026-11-30 |
| OpenAPI parity (`TestOpenAPIMatchesRoutes`) | 54 routes, 54 documented operations, every `$ref` resolves | Run on 2026-11-30 |
| Docker image | Builds; container reports healthy; answers `/api/v1/health`; exits 0 on `SIGTERM`; 26.5 MB; `linux/amd64` only | Built and run once on 2026-11-30 |
| The server against a real library or a real mount | Not run | — |
| Anything against a live Silo, Decypharr, AniDB or index | Not run | — |

## Next steps for a cold start

Do these in order. Do not skip step 1.

1. **Find out what exists.**
   ```sh
   git status && git log --oneline -15
   ls internal cmd/kura
   make vet && make test
   ```
   If Go is not on `PATH`, the Makefile wraps commands in `nix shell`; or run `nix develop` first. Compare the result with "Current work" above and correct this file before doing anything else.
2. **Read the invariants**: the numbered list and the "Never" list in [AGENTS.md](../AGENTS.md).
3. **Run the server once.** `bin/kura --data-dir /tmp/k serve`, then `curl 127.0.0.1:8484/api/v1/health`. The wiring is in `internal/app`; the route table is `internal/api/server.go`, `table()`; the API description is `api/openapi.yaml`.
4. **Check the open items in "Outstanding tasks"** that are marked "not re-checked", and fix this file where it is wrong.
5. **Start the web interface** (outstanding task 12) or CI (task 10). The interface goes in `web/`, builds into `web/dist`, and is embedded by `web/embed.go`; the Dockerfile needs a Node stage once it exists.
6. **Check the documents against the code**: [data-model.md](data-model.md) against `internal/store/migrations/`, [identification.md](identification.md) against `internal/identify`, and the naming contract in [silo-integration.md](silo-integration.md) against `internal/library`. Fix the document or the code, in the same commit.
7. **Try a real import, read-only**, if a library and the dataset files are available locally: `kura datasets update`, `kura import`, `kura publish --dry-run`. Put private inputs under `local/`. Record counts here, with no paths, hostnames or names.
8. **Update this file, `CHANGELOG.md` and the boxes in `ROADMAP.md`** in the same commit as the change.

The Silo scan client is Phase 2 work that was built early, at the owner's request. It does not make Phase 2 started in the sense of the roadmap: nothing in it is validated live. Do not start Phase 3 work until Phase 1 is complete.
