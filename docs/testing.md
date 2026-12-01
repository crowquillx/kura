# Testing

**State.** Unit, property, fuzz, crash-injection and benchmark tests exist for the foundation packages; database, end-to-end, API, worker and media-server-client tests exist for the layers above them. Frontend, backend-adapter and live integration tests do not exist, because the code or the environment they need does not exist yet. The "Exists" column below is the honest inventory on 2026-11-30.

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
```

Rules for the standard suite: no network, no paid credentials, no dependence on files outside the repository, deterministic.

## Taxonomy

| Kind | Purpose | Exists |
|---|---|---|
| Unit, table-driven | Behaviour of one function or type | Yes: all five packages |
| Golden corpus | Parser output for known release names | Yes: `internal/parse/testdata/corpus.json`, 346 cases |
| Fuzz | No input panics; parse, merge, index and resolve stay consistent | Yes: `FuzzParse`, `FuzzParseAnimeLists`, `FuzzParseAnimap` |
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
| Frontend component, browser end-to-end | Interface behaviour | Planned |
| Performance | 1,000 anime, 25,000 episodes, 50,000 assets | Partly: publishing only |
| Live Silo | The test plan in [silo-integration.md](silo-integration.md#test-plan-against-a-real-silo) | Not run |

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

**2. `fsmeta.MemFS`.** An in-memory filesystem whose files have sizes and no content. It supports directories, symlinks, mountpoints with their own device ID, per-path and per-subtree errors, latency, and a "mount down" switch that makes a subtree vanish or hang. `MemFS.Open` is not part of the `FS` interface; calling it records a violation and fails. End-to-end tests assert `Violations()` is empty.

**3. `fsmeta.Counting`.** Wraps any `FS` and counts calls per operation. `ContentOpens` and `ContentBytesRead` are always 0. An import test asserts both, so the guarantee is a number in a test result.

Limits: the lint is syntactic and per package. It does not follow calls into other packages, and does not see `cgo`, `mmap`, raw `syscall.Syscall` or third-party file APIs. A new dependency that does file I/O needs a manual review; that is one reason dependencies need an ADR.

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

## Results known so far

Recorded on 2026-11-30. Re-run before relying on them.

| Test | Result |
|---|---|
| `go test` on `parse`, `mapping`, `fsmeta`, `publish` | Pass (run while writing this document; `store` was not included) |
| Parser golden corpus | 346 cases, all passing |
| Mapping round trip over the real datasets | 33,399 episodes (reported by the lead) |
| Mapping parse + merge + index, real files | About 0.8 s, about 150 MB live heap (`internal/mapping/README.md`) |
| Dataset disagreement, real files | 2,051 ranges: 1,923 TVDB episodes, 128 TMDB movies |
| Publisher crash injection | A crash at every step boundary recovers (reported by the lead) |
| Publisher benchmark | 50,000 links published in 1.6 s on tmpfs (reported by the lead). tmpfs is not a disk: expect slower on real storage with directory fsync. |
| First real-library import | About 1,100 files; 17 disagreements between library numbering and release numbering, each a Sonarr mis-import (reported by the lead; not reproducible from the repository) |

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
