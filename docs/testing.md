# Testing

**State.** Unit, property, fuzz, crash-injection and benchmark tests exist for the foundation packages; database, end-to-end, API, worker and media-server-client tests exist for the layers above them. Frontend unit and browser end-to-end tests exist in `web/`. Backend-adapter and live integration tests do not exist, because the code or the environment they need does not exist yet. The "Exists" column below is the honest inventory on 2026-11-30.

## Running

Go is provided by the nix dev shell. The Makefile works without it on `PATH`.

```sh
make test                                               # go test ./...
make vet

nix shell nixpkgs#go -c go test ./internal/parse/...
nix shell nixpkgs#go -c go test -race ./...
nix shell nixpkgs#go -c go test -bench . ./internal/publish/

# Fuzzing (one target at a time)
nix shell nixpkgs#go -c go test -run XXX -fuzz FuzzParse            -fuzztime 30s ./internal/parse/
nix shell nixpkgs#go -c go test -run XXX -fuzz FuzzParseAnimeLists  -fuzztime 30s ./internal/mapping/
nix shell nixpkgs#go -c go test -run XXX -fuzz FuzzParseAnimap      -fuzztime 30s ./internal/mapping/
nix shell nixpkgs#go -c go test -run XXX -fuzz FuzzArrLiterals      -fuzztime 30s ./internal/quality/
```

Rules for the standard suite: no network, no paid credentials, no dependence on files outside the repository, deterministic.

## Continuous integration

`.github/workflows/ci.yml` runs on every pull request. A push to `main` runs it through `nightly.yml`, which calls it with every job on, builds the image beside it and moves the `nightly` tag when both pass, so `main`'s CI result is the Nightly run's `CI` job; a push that changes documents alone starts nothing. It ran first on GitHub on 2026-12-03; before that every step below was run by hand on one machine, through `scripts/check.sh`.

| Job | What it runs | Local equivalent |
|---|---|---|
| Workflows and scripts | `actionlint`, `shellcheck -x scripts/*.sh` | `scripts/check.sh meta` |
| Go | `gofmt -l`, `go mod tidy -diff`, `go vet ./...`, a strict parse of `api/openapi.yaml` | `scripts/check.sh go` |
| Go test -race | `go test -race ./...` in five parts on five machines (`scripts/go-test-shard.sh`); a package no shard names runs in `rest` | `scripts/check.sh go` |
| golangci-lint | `golangci-lint run` with [`.golangci.yml`](../.golangci.yml) | `make lint` |
| Generated code | `sqlc diff` (is `internal/store/db` what `sqlc generate` writes?), `sqlc vet` | `scripts/check.sh go` |
| govulncheck | Known vulnerabilities in the code paths Kura calls. Needs the network | `scripts/check.sh go` |
| Web | `pnpm install --frozen-lockfile`, `pnpm gen:api` with a diff of `src/api/schema.d.ts`, `typecheck`, `lint`, `test`, `build` | `scripts/check.sh web` |
| Browser end-to-end | Playwright, project `synthetic`, Chromium, against the built binary; traces uploaded when it fails | `scripts/check.sh e2e` |
| Container image | `docker buildx build` for `linux/amd64` and `linux/arm64` without pushing, then `scripts/smoke.sh` on the `amd64` image | `scripts/check.sh docker`, `make smoke` |
| CI result | Passes when every job that ran passed. The one check to require | |

```sh
make check                          # all of it
make check ARGS="go web"            # some groups
make check ARGS="--skip e2e,docker"
```

What keeps it cheap: a push to `main` that changes Markdown, `docs/`, `deploy/` or `LICENSE` alone starts no run. On a pull request a first job looks at the changed paths: such a change runs only that job and `CI result`, which must always report because it is the required check; the Go jobs are skipped for a change under `web/` only, the web job for a change to Go only. A newer push to a branch cancels the run of the older one. The Go module and build caches, the pnpm store, the Playwright browser and the image layers are cached.

Things to know:

- **`-race` and the performance test.** `internal/importer`'s synthetic performance test skips itself under the race detector, and the timing assertion in `internal/mapping` is off under it. CI runs the suite with `-race` only, so **CI does not run the performance test**; run `go test ./internal/importer/ -run Perf` without `-race` when changing the importer. The whole suite with `-race` took about 100 seconds on the development machine with a cold test cache (2026-12-01); `cmd/kura` is the slowest package.
- **Databases in tests.** Applying every migration under `-race` takes seconds, so a test that only needs a store opens a copy of an already migrated one: `storetest.Path(t)`, or `storetest.Dir(t)` for a whole data directory (`internal/store/storetest`). Tests about migrations or a first start open an empty directory.
- **The linter set is small on purpose**: `errcheck`, `govet`, `staticcheck`, `ineffassign`, `unused`, `gosec`, `misspell`. Every exclusion in `.golangci.yml` has its reason beside it. gosec is off for tests and `internal/testfakes`.
- **The e2e job runs the `synthetic` project only.** The `real` project needs private files that are never in CI.
- **The smoke test** is the only test of the container image: non-default UID, bind-mounted `/data`, read-only root, health, `/`, the CSP header, an answer for any `Host` by default, a clean stop. It does not exercise a library or a mount.
- **Nothing in CI contacts AniDB, AniList, ani.zip or an image host**, for the reasons below. The image smoke test starts the server with its scheduler, which asks the dataset sources (`raw.githubusercontent.com`, `github.com`) once.
- `release.yml` and `nightly.yml` call the same workflow with every job on, and publish nothing unless it passes. `nightly.yml` runs on every push to `main`.

Known on 2026-12-01, found by the first local run and not fixed here because the files belong to other work:

| Check | Finding |
|---|---|
| golangci-lint | 5 issues: `internal/indexer/plan.go:203` assigns `ordered` and then overwrites it on both branches (ineffassign); `internal/importer/session.go:428` field `bad` is never used; `internal/app/app_test.go:185` a value of `plan` is never used (SA4006); `internal/api/harness_test.go:73` field `apiKey` unused; `internal/monitor/monitor_test.go:30` type `w` unused |
| `gen:api` drift | `web/src/api/schema.d.ts` lacks the `unreferenced` field that `api/openapi.yaml` describes: `pnpm gen:api` was not run after the document changed |
| govulncheck | Clean for the module's dependencies. With Go 1.27.3 it reports GO-2026-6859 in `net/http`, fixed in 1.27.4; CI installs the latest 1.27 patch release |

Until the first two are fixed, the `golangci-lint` and `Web` jobs fail.

## Taxonomy

| Kind | Purpose | Exists |
|---|---|---|
| Unit, table-driven | Behaviour of one function or type | Yes: all five packages |
| Golden corpus | Parser output for known release names | Yes: `internal/parse/testdata/corpus.json`, 346 cases |
| Fuzz | No input panics; parse, merge, index and resolve stay consistent | Yes: `FuzzParse`, `FuzzParseAnimeLists`, `FuzzParseAnimap`; a custom-format pattern skipped for a title does not match it: `FuzzArrLiterals` |
| Property | Round trip: AniDB episode → provider → AniDB | Yes: `internal/mapping`, including over the real files when present |
| Content-read lint | Source of a package contains no content I/O | Yes: `fsmeta.AssertNoContentReads` |
| Instrumented filesystem | A test double that records any attempt to open content | Yes: `fsmeta.MemFS` |
| Crash injection | A crash at every step boundary of a publish is recovered | Yes: `internal/publish` |
| Benchmark | Publishing speed at library scale | Yes: `internal/publish/bench_test.go` |
| Local real-data | Parser and mapping against private real files | Yes, optional and skipped by default |
| Database integration | Migrations and queries against a real SQLite file | Yes: `internal/store`, and every API and worker test runs on a real SQLite file |
| Migration | Every migration applies to the previous schema with data | Planned |
| End-to-end import | Library tree in `MemFS` → claims → published tree, zero content reads | Yes: `cmd/kura` `TestSmoke` and `internal/api` `TestEndToEnd` |
| Restart recovery | Kill between any two steps of import and publish; restart converges | Partly: one crash point of a publish on the SQLite journal (`internal/api` `TestRestartRecovery`), and job lease expiry (`internal/worker`). Not every step, and no crash during an import |
| API integration | Handlers through `httptest` | Yes: `internal/api`. Routes are compared with the OpenAPI document; response bodies are not validated against its schemas |
| Access control | Every non-public route refuses a missing, bad or forged credential | Yes: `TestEveryRouteNeedsAuth` walks the route table |
| Event stream | Delivery, heartbeat, resume, slow client dropped | Yes: `TestEventStream`, `TestSlowStreamIsDropped` |
| Job worker | Lease expiry, fencing, backoff, cancel, shutdown, scheduler | Yes: `internal/worker` |
| Media-server client | Request shape, retries, permanent failures, outbound address guard | Yes, against `httptest`: `internal/mediaserver`. The fake was written from Silo's source, so these tests cannot catch a misreading of it |
| Adapter contract | Each backend and indexer adapter against recorded or hand-written responses | Planned (Phase 3) |
| Failure injection | Mount loss, provider outage, slow backend, auth failure, duplicate submit | Partly: mount loss and latency in `MemFS`; the rest planned |
| Frontend unit and component | API client, token highlighter, review keyboard flow, plan preview, theme; quality profile editor (reordering, server validation), explain panel, search table (flags, off-target confirmation), acquisition timeline and state badges | Yes: Vitest and Testing Library in `web/src`, 79 tests |
| Browser end-to-end | The interface against a real server under its CSP | Yes: Playwright in `web/e2e`, headless Chromium only |
| Performance | 1,000 anime, 25,000 episodes, 50,000 assets | Yes, on a synthetic library: import, plan, database size, and the API routes (`internal/importer` `TestPerformanceSynthetic`, `internal/api` `TestRoutePerformance`; see "Store size and route timings"). Skipped under `-short` and `-race` |
| Live Silo | The test plan in [silo-integration.md](silo-integration.md#test-plan-against-a-real-silo) | Not run |

## AniDB is never contacted by a test

AniDB bans clients that ask too fast or ask twice, and a test suite does both. So:

- No test opens a connection to AniDB, in any package, in any mode. There is no "live" build tag for it and no optional local test.
- `internal/testfakes` has `AniDBUDP`, a server on a loopback UDP socket, and `AniDBHTTP`, an `httptest` server, both written from `docs/research/anidb-identification.md` and, where that document says nothing, from the same recollection of AniDB's documentation as the client (`internal/anidb/README.md` lists which). The UDP fake keeps its own copy of the `FILE` mask tables, so a wrong bit in the client's copy fails a test; for everything else a shared misreading passes.
- The rules are proved on `testfakes.FakeClock`, whose `Sleep` advances it and returns: six requests take exactly twenty fake seconds, a budget of three refuses the fourth request until the UTC day turns, and a ban reply stops a channel for twenty-four fake hours across a rebuild of the clients, during which the fakes count zero further packets or requests.
- A change to an AniDB client is checked against these fakes and, when someone has a registered client, by hand against AniDB with `kura anidb status` and `kura anidb test`. What differs is recorded in `docs/research.md` and then in the fake.

## AniList, ani.zip and image hosts are never contacted by a test

- `app.Options.Metadata` names the three services. Its zero value disables them, so a test that does not set it cannot reach them. The tests that exercise metadata set it to `testfakes.AniList`, `testfakes.AniZip` and `testfakes.ImageHost` (a TLS server, because the image cache accepts `https` only; the test trusts its certificate).
- `cmd/kura` is the only place the real addresses are passed. Its tests replace them in an `init` (`offline_test.go`), and `TestSmoke` checks that `kura metadata refresh` then fails for want of a source.
- The clients' rules are proved on a fake clock: 33 AniList requests take more than a fake minute, five ani.zip requests take exactly four fake seconds, nothing is asked twice within twelve hours.
- The fakes were written from AniList's published schema and from ani.zip replies seen by hand. Both clients were run against the live services once, by hand, on 2026-11-30, for the six anime of the reference library; the fakes agree with what that run returned. A change to either client is checked the same way: against the fake, and by hand with `kura metadata refresh --aid N` in a scratch data directory.

- **The AniList account** (since 2026-12-01): `testfakes.AniList` also serves the token endpoint (`/oauth/token`) and the queries that need a token (`Viewer`, `MediaListCollection` in chunks, `SaveMediaListEntry`). `app.Options.Metadata` names the two OAuth addresses beside the endpoint, and its zero value leaves them empty, so no test can start a real authorization. **This part was never run against AniList**; the fake is the only thing the account code has met.

## Webhook receivers are `httptest` servers

`app.Options.TuneWebhooks` hands the sender the client of an `httptest` server; `internal/app/webhooks_test.go` has a receiver that records every request and answers what the test tells it to. The tests move the store's clock by hand, so a 30-second window and an hour of back-off take no time. Nothing is sent to Discord or to any other service by a test, and nothing was by hand either. The Playwright journey creates a Discord-format webhook to `127.0.0.1:9`, where nothing listens.

## The content-read lint


Kura's central promise is that it never reads media content. Three mechanisms test it.

**1. `fsmeta.AssertNoContentReads(t, dirs...)`.** Parses the non-test Go source in the given directories and fails the test on any of:

- `os.Open`, `os.OpenFile`, `os.ReadFile`, `os.Create`, `os.CreateTemp`, `os.OpenRoot`, `os.OpenInRoot`, `os.DirFS`, `os.CopyFS`, `os.NewFile`;
- `io.ReadAll`, `ioutil.ReadFile`, `ioutil.ReadAll`, `ioutil.TempFile`, `fs.ReadFile`;
- `syscall` or `unix` `Open`, `Openat`, `Read`, `Pread`;
- `exec.Command`, `exec.CommandContext`;
- any method named `Open`, `OpenFile`, `ReadFile`, `Create` or `OpenRoot` called on something that is not an imported package.

**Every package that touches the filesystem must call it from a test.** A new package without that test is a review failure.

A deliberate exception needs a directive with a reason on the same line:

```go
f, err := root.OpenFile(tmp, flags, 0o644) //kura:allow-content-io writes Kura's own sidecar
```

A directive with no reason, or one that excuses nothing, fails the test. Reviewers should treat each directive as a claim to check: the file being opened must be one Kura itself wrote, never something under a mount.

**2. `fsmeta.MemFS`.** An in-memory filesystem whose files have sizes and no content. It supports directories, symlinks, mountpoints with their own device ID, per-path errors, latency, and a "mount down" switch that makes a subtree vanish or hang. `MemFS.Open` is not part of the `FS` interface; calling it records a violation and fails. End-to-end tests assert `Violations()` is empty.

**3. `fsmeta.Counting`.** Wraps any `FS` and counts calls per operation. `ContentOpens` and `ContentBytesRead` are always 0. An import test asserts both, so the guarantee is a number in a test result.

Limits: the lint is syntactic and per package. It does not follow calls into other packages, and does not see `cgo`, `mmap`, raw `syscall.Syscall` or third-party file APIs. A new dependency that does file I/O needs a manual review; that is one reason dependencies need an ADR.

Seen on 2026-12-01: the lint matches a method selector by name, so a struct field called `Create` on a value that has nothing to do with a file was reported ("method .Create is forbidden here"). The field is named `ToCreate` (`app.AniListSyncReport`); a deliberate exception would have needed the annotation on every line that reads it.

## Web interface tests

```sh
cd web
pnpm typecheck && pnpm lint
pnpm test                                  # Vitest, jsdom
pnpm exec playwright install chromium      # once
pnpm e2e                                   # Playwright
pnpm e2e:screenshots                       # only the screenshot run
```

`pnpm e2e` builds the interface, builds the Go binary with it embedded into `web/.e2e/kura` (through `go` on `PATH`, or `nix shell nixpkgs#go`), seeds a temporary data directory with the command line in manifest mode, starts `kura serve --no-scheduler` on a free loopback port and drives it: setup, sign-in, dashboard totals compared with `kura report --json`, library, anime detail, the review queue by keyboard, a second tab that must follow through the event stream without a reload, and the publish plan preview. It fails on any Content-Security-Policy violation or page error.

A second journey covers the acquisition screens, on the synthetic seed only: an indexer and a backend created through their forms (with the server's validation errors first), a quality profile created from the default and reordered by keyboard, "Explain a release" on `[SubsPlease] Sousou no Frieren - 03 (1080p) [8C5B2A1F].mkv`, a monitor, the Wanted page, an interactive search with the off-target confirmation, one grab, and the acquisition page it leads to.

**What that journey runs against.** `internal/testfakes` holds `httptest` fakes for Go tests and has no command, so a browser test cannot start one. The indexer is `web/e2e/torznab-fake.ts`, a Torznab stand-in of about a hundred lines written from the same research section as the Go fake (`t=caps`, `t=search`, `t=tvsearch`, an `<error>` document for a wrong key); it listens on loopback, so the test turns `network.allow_private` on. The backend is of kind `manual`. Nothing takes torrents, so the grabbed release ends in `failed` with cause `no_backend`, and the test expects exactly that. The Decypharr form is driven only as far as a validation error. No Prowlarr, Newznab, Decypharr, qBittorrent, SABnzbd or SeaDex exchange happens in any browser test, and none of this says anything about a live service.

The component tests of the search table, the explain panel and the acquisition page use answers captured from that same run (`web/src/test/fixtures.ts`); the cases the run cannot produce (cache misses, a multi-candidate history, SeaDex flags, assumed coverage) are written by hand in the tests.

There are two seeds, one Playwright project each. `synthetic` always runs: a few links written by the test against the fixtures in `internal/mapping/testdata`. `real` uses the private manifest and datasets under `local/` and is reported as skipped when they are absent. Expected counts come from `kura report`, not from constants, so the suite follows the identifier; on 2026-11-30 the real seed gave 6 anime and 6 review items (18 before wrong links became findings).

Environment: `KURA_E2E_BIN` tests an existing binary, `KURA_E2E_SKIP_UI_BUILD` reuses `web/dist`, `KURA_E2E_CHROME` names another Chrome executable, `KURA_E2E_LOCAL` points at another private directory. Screenshots (dark and light, 1440 and 390 wide) go to `local/screenshots/`, which Git ignores; the screenshot run also fails when a page scrolls sideways. The acquisition screens (profile editor, explain panel, search results, acquisition detail and seven more) are taken in the dark theme only, always from the synthetic seed and the stand-in indexer.

## Fixtures policy

| Data | Policy |
|---|---|
| **AniDB-derived data** (file records, episode lists, title dumps, UDP or HTTP replies) | **Synthetic only.** Hand-write records in the documented shape with made-up IDs. AniDB's data licence is unconfirmed and its API rules forbid building a copy. (`research/anidb-identification.md`, section 7) |
| **Mapping datasets** (Anime-Lists, Animap, offline database) | Never committed. Anime-Lists has no licence; the others are share-alike. The fixtures in `internal/mapping/testdata/` are hand-written in the two formats, with deliberately broken rows. |
| **Release names and file names** | Fine to use, including real ones. A title, a group name and a number are facts. Invent checksums. |
| **Third-party API responses** (index, SeaDex, backends, indexers) | A few trimmed records, or synthetic ones in the same shape. Remove tokens, account names and private-tracker identifiers. |
| **Private library data** | Never committed. Goes under `local/`, which Git ignores. |
| **Hostnames, IP addresses, tokens, personal names** | Never, anywhere. |
| **Media files** | None are needed. `MemFS` files have a size and no content. |

When a real case exposes a bug, reduce it to the smallest synthetic case that still fails and commit that.

## Optional local tests

These read private files and are skipped unless enabled. They print statistics; they are for the developer, not for CI.

| Test | Enabled by | What it does |
|---|---|---|
| `internal/mapping` `real_test.go` | `local/anime-list-master.xml` and `local/animap.json` at the repository root, or the directory named by `KURA_LOCAL_DATA` | Parses the real files, logs counts, warnings, timings and ten conflicts, checks real lookups and the round-trip property. |
| `internal/parse` `TestLocal` | `KURA_PARSE_LOCAL=<tsv of link and target paths>` | Parses a private library listing and prints statistics. |
| `internal/parse` `TestDump` | `KURA_PARSE_DUMP=<file of names>` | Prints the parse of each line. |
| `internal/library` `TestWriteTreeForSilo` | `KURA_SILO_TREE=<empty directory>` | Writes an invented franchise tree with every kind of sidecar through the real publisher into `<directory>/library`, with link targets that exist under `<directory>/targets`. It is the input of the check against Silo's own code, below. |

### Checking a Kura tree against Silo's code

This is not a test of this repository and not a test against a running Silo. It runs Silo's own path parser and NFO provider over a tree Kura wrote.

1. `KURA_SILO_TREE=/some/empty/dir go test ./internal/library/ -run TestWriteTreeForSilo`.
2. In a clone of `silo-server` (AGPL; read it, do not copy from it), add a test in `internal/metadata/nfo` (package `nfo`) that walks `$KURA_TREE`, calls `naming.ParseFilename(path, "series", root)` and `naming.DetectSeriesRoot` on every symlink, builds the season-directory and episode-file maps from the answers, and calls `NewProvider().GetMetadata`, `GetImages`, `GetSeasons` and `GetEpisodes` with them, as `internal/metadata/service.go` does. Assert the titles, plots, dates and image paths. Do not commit it anywhere.
3. `KURA_TREE=/some/empty/dir/library go test ./internal/metadata/nfo/ -run TestKuraTree -v`. The package links libvips through cgo: with Nix, `nix-shell -p go vips pkg-config gcc glib --run "…"`.

Run on 2026-11-30 against commit `a78b690f137e`: pass. The findings are in [silo-integration.md](silo-integration.md), "Checked against Silo's own code".

## Results known so far

Recorded on 2026-11-30. Re-run before relying on them.

| Test | Result |
|---|---|
| `go test` on `parse`, `mapping`, `fsmeta`, `publish` | Pass (run while writing this document; `store` was not included) |
| Parser golden corpus | 346 cases, all passing |
| Mapping round trip over the real datasets | 33,399 episodes (reported by the lead) |
| Mapping parse + merge + index, real files | About 0.8 s and about 150 MB live heap on the 2026-11-30 files; about 1.0 s and 192 MB, read after a collection, on the 2026-12-07 files (`internal/mapping/README.md`) |
| Dataset disagreement, real files | 2,051 ranges: 1,923 TVDB episodes, 128 TMDB movies |
| Publisher crash injection | A crash at every step boundary recovers (reported by the lead) |
| Publisher benchmark | 50,000 links published in 1.6 s on tmpfs (reported by the lead). tmpfs is not a disk: expect slower on real storage with directory fsync. |
| Reference library, identification (run 2026-11-30, `internal/identify` `TestRealLibrary`, no sizes) | 1,114 files from 1,127 links. 1,109 applied (1,096 at 0.95, 13 at 0.90 with a `wrong_link` finding each); 5 in review (4 `positional_conflict`, 1 `ambiguous_anime`). The 17 links Sonarr created under the wrong episode are the 13 findings plus the 4 conflicts. Needs the private files under `local/`. |
| Reference library, full flow with sizes (run 2026-11-30, `cmd/kura` `TestRealManifest`) | 1,108 applied (1,095 at 0.95, 13 at 0.90); 6 in review (4 `positional_conflict`, 1 `ambiguous_anime`, 1 `implausible_range`: a 294 MB file named as episodes 1 to 26); 13 open source findings; 1,108 links published in 6 shows; a second import, rerun and publish change nothing. |

| Franchise layout, metadata clients, merge, sidecars, layout actions, conversion (run 2026-11-30) | Pass, on fakes. See development-status.md, "Franchise presentation and metadata added on 2026-11-30" |
| Kura tree against Silo's own parser and NFO provider (run 2026-11-30) | Pass. Not a test against a running Silo |
| Reference library in mode `franchise` with the live AniList and ani.zip, by hand (run once, 2026-11-30) | 3 shows, 1,108 links, 1,144 sidecars, 0 failed; second publish plans nothing |

## Store size and route timings

Measured on 2026-12-01 on the development machine, on the synthetic library both tests build: 1,000 anime, 25,000 episodes, 50,000 files (two releases of every episode), a `MemFS` for the media and SQLite on the machine's temporary directory. Run them without `-race` and without `-short`:

```sh
nix shell nixpkgs#go -c go test ./internal/importer/ -run TestPerformanceSynthetic -v
nix shell nixpkgs#go -c go test ./internal/api/ -run TestRoutePerformance -v
KURA_PERF_DB=/tmp/perf.db nix shell nixpkgs#go -c go test ./internal/importer/ -run TestPerformanceSynthetic   # keeps the database for the sqlite3 shell
```

One machine, one run each, a synthetic library whose names are all alike: read the figures as orders of magnitude and as a before and after, not as a promise for a real library.

**Import and database size** (`TestPerformanceSynthetic`), before and after the store pass of 2026-12-01 ([ADR 0021](adr/0021-compact-stored-parses-evidence-and-capped-events.md)):

| | Before | After |
|---|---|---|
| Import and identification of 50,000 files | 21.0 s (2,380 files/s) | 18.7 s (2,680 files/s) |
| Second import, nothing changed | 2.03 s | 0.68 s |
| Load and plan, 25,000 links and 25,000 alternates | 257 ms | 238 ms |
| Database after a checkpoint | **269.3 MB (5.4 KB a file)** | **154.0 MB (3.1 KB a file)** |
| Allocations during the import | 55.3 million, 4,177 MB | 54.6 million, 3,925 MB |
| Content opens | 0 | 0 |

By table, in MB (`dbstat`):

| Table or index | Before | After | What changed |
|---|---|---|---|
| `identification_evidence` | 77.4 | 47.0 | The link path and the release name once per identification, not once per row |
| `media_assets` | 65.3 | 19.6 | The release-name parse without its empty fields and without the name the row holds |
| `asset_sources` | 65.3 | 39.2 | The same for the parse of each library link |
| `events` and its index | 25.4 | 0.2 | 500 events of a per-file kind per run, then one count |
| `identifications` | 13.1 | 24.5 | Gains the origins list the evidence refers to |
| Every other table and index | 22.8 | 23.5 | The index on current identifications carries reason and tier |

**Routes** (`TestRoutePerformance`): median of five requests each, through the real handlers and the authentication, after a scan and a publish of the whole library and with 25 monitors. Scan through the API: 20.0 s. Publish of 25,000 links: 5.4 s; 2.2 s since the journal was batched on 2026-12-14 (5.4 s and 5.6 s before, 2.2 s twice after, on one machine; the test polls the job every 200 ms).

| Route | Before | After | Note |
|---|---|---|---|
| `POST /presentations/{id}/plan` | 343 ms (nothing published yet) | 489 ms (against the published tree) | The plan of the whole library; not comparable across the two columns |
| `GET /identifications?status=auto&limit=100&offset=40000` | 188 ms | 182 ms | Offset paging sorts 50,000 rows; the review queue itself uses a cursor |
| `GET /identifications?status=auto&limit=100` | 64 ms | 93 ms | See below |
| `GET /dashboard` | 94 ms | 83 ms | The identification counts read an index alone |
| `GET /anime?limit=500` | 62 ms | 61 ms | Totals for every anime are computed per request |
| `GET /anime?limit=50` | 54 ms | 55 ms | The same |
| `GET /monitors/{id}/wanted` | 195 ms (published tree) | 14 ms | `published_links (target)` |
| `GET /metadata/status` | 82 ms | 29 ms | "Which anime does the library hold" stops at the first file of each |
| `GET /anime/{id}` | 55 ms | 10 ms | Totals for the one anime |
| `GET /anime/{id}/episodes?limit=500` | 57 ms | 9 ms | The same, and a range over the link keys instead of `substr` over every link |
| `GET /anime/by-aid/{aid}` | 56 ms | 8 ms | The same |
| `GET /identifications?status=review`, `/assets?state=missing`, `/events`, `/events/kinds`, `/monitors`, `/jobs`, `/acquisitions`, `/source-findings` | at most 1 ms | at most 2 ms | |

The five heaviest after the pass: the plan, the two list requests over `auto` identifications, the dashboard and `GET /anime?limit=500`. The test fails when a read takes more than 2 s or the plan more than 20 s; it guards against a route that stops scaling, not against small changes.

`GET /identifications?status=auto&limit=100` was measured at 64 ms before the tree was published and at 92 to 103 ms after, with and without the new indexes. In the `sqlite3` shell its query takes 23 to 25 ms with the old index and with the new one, so the index is not the cause; the cause was not found. A page cache of 16 MiB a connection was tried and changed nothing that could be measured, and was not kept.

Since 2026-12-24 the two `auto` requests above no longer sort every match (`internal/api/identpage.go`): a page of a reason that many files share is read along `(storage_root_id, rel_path)`, merged over the storage roots. The walk is bounded: when it has read half as many files as the reason has matches and the page is not full, the matches are sorted as before. Medians of five interleaved pairs of runs, three requests each, on a synthetic library of 204,000 files (42,000 in review), on a machine with other load:

| Route | Before | After |
|---|---|---|
| `status=auto&limit=100` | 340 ms | 51 ms |
| The same, `offset=60000` | 582 ms | 178 ms |
| The same, `offset=120000` (sorted) | 691 ms | 368 ms |
| `status=review&limit=100` | 55 ms | 24 ms |
| `status=review&limit=100`, every review at the end of the path order (the walk gives up) | 244 ms | 180 ms |

**Decisions and small imports** (measured 2026-12-24 on two synthetic libraries, five interleaved pairs, other work on the machine; the importer call alone, not the HTTP request). Medians, before and after they stopped loading the library:

| Operation | 73,000 files | 204,000 files |
|---|---|---|
| Confirm | 196 ms → 0.7 ms | 581 ms → 13 ms |
| Reopen | 162 ms → 1.3 ms | 567 ms → 1.9 ms |
| Reopen of a positional conflict | 385 ms → 5.1 ms | 1,990 ms → 28 ms |
| Import of 24 acquired files | 134 ms → 10 ms | 634 ms → 14 ms |
| Manual import of 24 files | 136 ms → 7.9 ms | 539 ms → 9.3 ms |
| `ConfirmMany`, 1,000 files | 424 ms → 306 ms | 2,024 ms → 1,185 ms |
| Confirm during a re-identification | 1,568 ms → 322 ms | 1,459 ms → 329 ms |

`TestDecisionsDoNotReadTheLibrary` (allocations) and `TestPointLookupsUseAnIndex` (query plans) in `internal/importer` guard this without a clock.

What the library of a monitored anime costs (`acquire.library`), before and after it stopped reading the hints of every asset and counting the links once per episode. Medians of five alternating runs on two cores of a busy machine (load 6 to 46), so the wall times are high and only the ratios mean something; synthetic libraries, offline, fakes for the feed:

| Operation | 73,000 files | 204,000 files |
|---|---|---|
| `GET /wanted`, 899 monitors, processor time | 33.9 s → 7.2 s | |
| `GET /calendar`, 899 monitors, processor time | 37.2 s → 6.6 s | |
| `GET /wanted`, 50 monitors, processor time | 4.4 s → 2.6 s | 10.2 s → 5.3 s |
| `GET /calendar`, 50 monitors, processor time | 5.0 s → 4.1 s | 14.8 s → 9.6 s |
| RSS sync, 100 items, wall time | 5.2 s → 0.6 s | 10.5 s → 0.5 s |
| Longest write transaction while monitors are read | 870 ms → 57 ms | 1,927 ms → 20 ms |

`GET /anime/{id}` reads one anime's library and did not change measurably. `TestLibraryScansNoAssets` in `internal/acquire` guards this with the query plans and the number of queries, without a clock.

What `EXPLAIN QUERY PLAN` showed, and what was done (migration `0015`, and three queries):

| Query | Before | Change |
|---|---|---|
| Dashboard: current identifications by status and tier | Index on `(status)`, then every row for `tier`, then a sort | Index `(status, reason, tier) WHERE current = 1`: answered from the index |
| Review: current reviews by reason | The same index, every row for `reason` | The same new index, in order |
| Wanted, search, retire: `published_links WHERE target = ?` | Scan of every published link, once per file | Index `published_links (target)` |
| Anime page: `published_links WHERE substr(key, …) = prefix` | Scan of every published link | A range over `key` per presentation, on the existing index `(presentation_id, key)` |
| Library anime (`ListLibraryAIDs`) | Scan of `asset_episodes` with four lookups a row | `EXISTS` per anime, which stops at the first file |
| Anime detail, by-aid, episodes | Totals of every anime, then one picked | Totals of the one anime |
| Review queue page, assets by state, events by kind, wanted assets of an anime | Already on an index | None |
| Anime totals for the list and the dashboard (`asset_episodes` joined to episodes, identifications and assets) | 125,000 lookups, about 31 ms | None: a covering index on `asset_episodes` was tried and gained nothing |

## What still has to be proved

From specification section 20, in the order they become possible:

1. Metadata-only import performs zero content reads, end to end, with the counters asserted.
2. Mount disappearance during import, during publish and during reconciliation changes nothing destructively.
3. Restart recovery across the SQLite-backed journal.
4. Manual overrides survive a dataset refresh.
5. Import, incremental import and publish at 1,000 anime, 25,000 episodes and 50,000 assets, with duration and memory recorded.
6. Shared references and deletion safety (Phase 3).
7. Duplicate acquisition attempts (Phase 3).
8. Everything in the Silo test plan (Phase 2).

Mocked tests establish that Kura speaks a contract as Kura understands it. They do not establish that a live service agrees. A feature tested only against mocks is documented as such.
