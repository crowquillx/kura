# Guidance for coding agents

Read this file first. Then read [docs/development-status.md](docs/development-status.md) for the current state and the next steps. Assume you have no other context.

Kura is an anime-only acquisition and library manager for remotely mounted media. Go module `github.com/crowquillx/kura`. Licence `AGPL-3.0-only`. It is pre-alpha.

## Architectural invariants

These are decided. Each has an ADR in [docs/adr/](docs/adr/). Do not reopen one without a new ADR.

1. **Stack.** Go; SQLite in WAL mode through `modernc.org/sqlite`; sqlc; React, TypeScript, Vite, TanStack and Tailwind, embedded in one binary. A modular monolith. (ADR 0001)
2. **Identity.** The canonical episode identity is the AniDB coordinate `(aid, kind, number)`, `domain.EpisodeRef`. The AniDB eid is an attribute that may arrive later. Seasons exist only in presentations. Anime films are AniDB entries: there is no "movies" code path. (ADR 0002)
3. **Datasets.** Mapping datasets are downloaded at run time, stored as raw files keyed by SHA-256, recorded in `dataset_imports`, and parsed into an in-memory index at start-up. SQL stores import metadata and user overrides only. Authority for AniDB↔TVDB episodes, movies and AniList entries: Animap rank 1, Anime-Lists rank 2; a stated placement beats an inherited default. An Animap download must match its `.sha256` sidecar. Conflicts are surfaced. (ADRs 0003, 0033)
4. **Parser.** Kura has its own deterministic release-name parser. It reports numbers as written and never decides what a number means. (ADR 0004)
5. **Zero content reads.** All media access goes through `fsmeta.FS`, which has `ReadDir`, `Lstat`, `Stat` and `Readlink` and nothing else. `fsmeta.AssertNoContentReads` lints the source. (ADR 0005)
6. **Published library.** Kura owns a symlink tree on local disk. A presentation is in mode `franchise` (the default: one show per franchise, one season per AniDB anime in it) or `anidb` (one show folder per AniDB anime). A show folder and the title in a file name are assigned once, stored, and never changed automatically; renaming a show and converting a presentation are explicit actions that move links. A season number is stored too, and by default follows release date: a plan renumbers a show whose seasons are not in release order, only while every mount its links point at is healthy, unless the presentation's season order is `frozen` or the show's is `manual` (an order a person set). One leaf symlink per episode, named with AniDB numbering and no release details. An upgrade retargets the same path atomically. No `{tvdb-N}`-style tags in any path, and no TVDB, TMDB or IMDb ID in any NFO unless a show's ID mode asks for one: `none` is the default, `synthetic_imdb` writes a stored ID no real title has, `tmdb` the first member's TMDB series and is refused for a franchise a reference library holds. A new show that holds an anime a Sonarr-compatible request asked for is stored in `tmdb` before its first NFO when its seasons are TMDB's (`sonarr_compat.show_id_mode`, `library.TMDBLayoutProblem`); an existing show's mode is never changed automatically. A show's synthetic ID is assigned once, stored and never built again. A plan starts no new show for anime whose relations no source has read yet, for up to `publish.new_show_wait_minutes`, so an OVA or film is not frozen into a show of its own. (ADRs 0006, 0015, 0022, 0026, 0031, 0032)
7. **Identification.** A match is a claim with evidence and a tier: `verified`, `matched`, `inferred`, `weak`. `verified` means an AniDB file record matched exact size and an ED2K supplied by an external index; it is labelled "hash from index" with `content_verified=false`, and "hash from index, file record from ani.zip" when ani.zip's file API relayed the record. Ambiguity goes to the review queue. An obfuscated file may take its grab's one episode or a catalogue name of its exact size; a person may assign a pack in one step. (ADRs 0007, 0023, 0028)
8. **Silo boundary.** Any Silo plugin is limited to metadata-type capabilities (`metadata_provider.v1`, `request_router.v1`, `watch_sync_provider.v1`). It never creates, moves or serves media files or symlinks. Kura itself calls `POST /api/v2/scan`. No `scan_source.v1` plugin. (ADR 0008)
9. **Licence.** `AGPL-3.0-only`. No GPL code is imported or ported. Ideas only. (ADR 0009)
10. **Acquisition.** Decypharr through its qBittorrent-compatible and SABnzbd-compatible APIs with one fixed Kura category. The add is the cache check. Kura reads Decypharr's symlinks with `readlink`, publishes its own, and keeps reference counts itself. (ADR 0010)
11. **Quality.** A release is typed attributes with provenance (`confirmed`, `declared`, `parsed`, `inferred`); no rule reads a title. Typed rejections, then a banded additive score in which every point belongs to a rule. An inferred or unknown value never satisfies a requirement. (ADR 0012)
12. **Cache misses and removal.** A `torrent_not_cached` answer is the acquisition state `not_cached`, followed by the next candidate; a backend instance marked `uncached` replaces a second download client. Removal at a backend is off by default (`acquire.remove_replaced`), only for `managed` acquisitions nothing references, always the backend's API, and always audited. (ADR 0013)
13. **AniDB conduct.** `internal/anidb` is the only package that talks to AniDB, and every request passes its limiter: four seconds between requests, a daily budget, a persistent cache with a 24-hour floor per anime, a persisted 24-hour stop after a ban reply. No caller can override any of it, and nothing retries. Both clients are disabled until an operator registers a client at AniDB. (ADR 0014)
14. **ani.zip first, AniDB as the gap filler.** Metadata is merged per field in the order of `metadata.source_order`, by default ani.zip, AniList, AniDB, with the dataset title last. A file lookup asks ani.zip's file API (`files.ani.zip`, unofficial, never run against by Kura's client) before AniDB's UDP API, and AniDB only about what ani.zip has no record for. An AniDB episode ID from a file record is translated, never guessed. (ADR 0023)

## Never

- Never open, read, hash or probe media content. Never call `ffprobe` on anything.
- Never read a link in a `reference` storage root, never stat what one points at, and never write there. A reference library is listed (`ReadDir`) and nothing else.
- Never store a secret in the database in clear, and never put the key file into a backup unless the operator asked for it (`kura backup --with-key`).
- Never unlink, `rmdir` or rename anything under a mount root. On Decypharr's mount that deletes content at the provider. Removing content at a backend is an API call or nothing.
- Never call a backend's `get_config` or `config`: Decypharr answers with provider passwords. Never log, return or put into an event an indexer key, a backend secret, a magnet or a download URL.
- Never present something tested against a fake as validated against the live service.
- Never let a test contact AniDB, and never send AniDB anything except through `internal/anidb`'s limiter. Never ship or borrow an AniDB client name.
- Never let a test contact AniList, ani.zip, TMDB or an image host. Never call any of them except through its package's polite client and SQL cache.
- Never ship a TMDB key, never read anything from TMDB but season posters, and never write a TMDB ID anywhere because of them (ADR 0029).
- Never let an AniList list delete anything, change a monitor a person made, or get an anime monitored that a reference library holds. Never send AniList a mutation while Kura has no watch data. (ADR 0020)
- Never put an event's payload into a webhook message as it is: a message is built from named fields, and holds no path outside the library-relative form, no URL and no secret. Never return, log or put into an event a webhook's URL or secret, the AniList client secret, an authorization code or the token. (ADR 0019)
- Never let a plan change a stored show folder or file-name title. Only the explicit layout actions do. A plan changes a stored season number only to put a show in season order `release` into release order, never a `manual` order or one in a `frozen` presentation, and never while a mount the show's links point at is not healthy (ADR 0026).
- Never run destructive reconciliation when a mount probe is not `healthy`.
- Never pick automatically between two real episodes. Send the file to review.
- Never present an external or filename-derived checksum as verified content.
- Never store secrets, API tokens, hostnames, IP addresses or personal names in the repository, including in tests, fixtures, documents and commit messages.
- Never vendor or commit a mapping dataset or real AniDB data. Fixtures shaped like AniDB data are synthetic, including the file record of the `files.ani.zip` fake.
- Never pass a file lookup to AniDB that ani.zip's file API holds a record for, and never turn an AniDB episode ID into an episode by anything but a lookup.
- Never import or port GPL code (Sonarr, Seanime, habari, Riven, Scryer, seadexarr).
- Never add a `scan_source.v1` capability, or any file-handling capability, to a Silo plugin in this repository.
- Never claim a Silo behaviour as validated unless it was tested against a running server.

## Package map

| Package | Role | State |
|---|---|---|
| `internal/domain` | Shared types. No dependencies, no behaviour beyond formatting and validation. | Exists |
| `internal/parse` | Release-name and path parser. | Exists |
| `internal/mapping` | Dataset parsers, merge, index, resolver. Pure: no database, no network. | Exists |
| `internal/fsmeta` | Metadata-only filesystem, `PathMap`, `MountProbe`, `MemFS`, source lint. | Exists |
| `internal/publish` | Plans and applies the symlink library. Journal and recovery. | Exists |
| `internal/store` | SQLite, migrations, sqlc queries, journal, job leases, accounts. | Exists |
| `internal/datasets` | Dataset download, raw store, `dataset_imports`. | Exists |
| `internal/identify` | Evidence to claims. | Exists |
| `internal/importer` | Reads an existing library and records assets and claims. | Exists |
| `internal/library` | Desired library state: naming, layout, owned manifest. | Exists |
| `internal/netguard` | The outbound HTTP rule: address guard, polite client (rate limit, retries, body cap), URL-free errors. | Exists |
| `internal/mediaserver` | `Notifier`, the Silo scan client, coalescer. | Exists; not validated live |
| `internal/notify` | Outbound webhooks: event to message with named fields only, coalescing merge, the `v1` envelope, HMAC signature, Discord embed, one-attempt sender. | Exists; not validated live |
| `internal/release` | The normalised release model; typed attributes with provenance. | Exists |
| `internal/quality` | Profiles, evaluation, comparison, batch optimiser. Pure. | Exists |
| `internal/indexer` | Prowlarr, Torznab and Newznab clients; search planning; resolution to AniDB coordinates. | Exists; not validated live |
| `internal/seadex` | SeaDex client; marks and manifest evidence. | Exists; not validated live |
| `internal/extindex` | AnimeTosho-successor client by info hash: manifest evidence, and `AniDBFile` through a lookup the application installs. Off by default. | Exists; not validated live |
| `internal/anidb` | AniDB HTTP and UDP clients, the limiter, the poster downloader. Disabled until configured. | Exists; never run against AniDB |
| `internal/anilist` | AniList GraphQL client: show metadata and the relations that form a franchise, without an account; and the account part (OAuth code exchange, viewer, lists, the unused progress mutation). | Exists; the anonymous part run by hand against the live API once, the account part never |
| `internal/anizip` | ani.zip clients: episode metadata by AniDB ID, and AniDB file records by ED2K (`files.ani.zip`). Unofficial, undocumented service; one setting switches it off, and the file channel has its own. | Exists; the metadata client run by hand against the live service once, the file client never |
| `internal/tmdb` | TMDB client for one request, a series record by ID, read for season and specials posters. The operator's own key; off without one. | Exists; never run against TMDB |
| `internal/artwork` | Image cache under the data directory: https only, allow-listed hosts, type and size checked. | Exists |
| `internal/secretbox` | Envelope encryption (AES-256-GCM) of the secrets stored in SQLite; the key file. Standard library only. | Exists |
| `internal/backup` | The backup archive: write, extract, verify. Reads and writes Kura's own files only. | Exists |
| `internal/monitor` | Monitor modes and the wanted set. Pure. | Exists |
| `internal/acquire` | Backend adapters, acquisition lifecycle, post-acquisition import, reference counting, audit. | Exists; not validated live |
| `internal/testfakes` | `httptest` fakes of external services and a synthetic dataset. Imported by tests only. | Exists |
| `internal/worker` | Runs `jobs` rows on fenced leases; scheduler. | Exists |
| `internal/app` | Runtime wiring shared by the command line and the server; job handlers; settings. | Exists |
| `internal/api` | REST, SSE, metrics, sessions and API keys, embedded-interface serving. | Exists |
| `api` | `openapi.yaml`, embedded. | Exists |
| `web` | Embed of the built web interface (`web/dist`). | Placeholder only |
| `cmd/kura` | Command-line entry point, `serve`, `healthcheck`. | Exists |

Checked on 2026-12-05, after the TMDB client was added. Check the tree.

### Dependency direction

An arrow points from a package to the packages that may import it. Nothing imports upward.

```
domain  <-  parse, mapping, fsmeta, netguard  <-  publish, identify, release  <-  quality, indexer, seadex, extindex, anidb, anilist, anizip, tmdb, artwork, monitor, importer, library  <-  acquire  <-  app  <-  api, cmd
```

- `domain` imports nothing from Kura.
- `parse`, `mapping` and `fsmeta` import only `domain` and the standard library. They do not import each other.
- `publish` and `identify` may import the layer below.
- `store` and `datasets` are infrastructure for `importer` and `library`. `store` implements the journal interface that `publish` defines, so it imports `publish`; `datasets` imports `mapping` and `store`. Keep SQL types out of `parse`, `mapping`, `fsmeta`, `publish` and `identify`.
- `netguard` imports nothing from Kura. Every outbound HTTP client is built on it.
- `mediaserver`, `notify` and `worker` are infrastructure for `app`: `mediaserver` and `notify` import only `netguard`, and `worker` imports only `store`.
- `release`, `quality` and `monitor` are pure: no database, no network, no clock. `quality` never reads a release title.
- `acquire` is the only package that calls a download backend, and `indexer`, `seadex`, `extindex`, `anidb`, `anilist`, `anizip`, `tmdb` and `artwork` the only ones that call their services. `anidb` imports only `domain` and `netguard`; it reaches the database through two small interfaces that `app` implements. `anilist`, `anizip`, `tmdb` and `artwork` import only `netguard`; `app` implements their caches in SQL and turns their answers into `library.Facts`, so `library` stays free of them.
- `app.Options.Metadata` names the services AniList, ani.zip, TMDB and the image hosts are reached at. Its zero value disables all of them: a test that does not set it cannot reach the network. Only `cmd/kura` passes the real addresses, and its tests replace them. Each has an `httptest` fake in `internal/testfakes`, written from `docs/research/`, and a README that says it is not validated against a live service.
- `secretbox` and `backup` import nothing from Kura. `app` wires both; `api` uses `backup` only to check an archive name.
- `app` is the only package that wires the others together. `cmd` and `api` build on it.
- Every API route is declared once, in the table in `internal/api/server.go`, with its access rule, and must also be in `api/openapi.yaml`; a test compares the two.

## Coding conventions

- **Standard library first.** No new dependency without an ADR that states why the standard library is not enough and what the licence is.
- **Errors** are wrapped with context: `fmt.Errorf("read dataset %s: %w", name, err)`. Use sentinel errors and `errors.Is` for cases a caller must handle.
- **Logging** uses `log/slog` with structured fields. Never log credentials, tokens or signed URLs.
- **Context** is the first parameter of every function that does I/O. Honour cancellation and set timeouts.
- **Tests** are table-driven. The parser has a golden corpus (`internal/parse/testdata/corpus.json`): add a case for what a rule reads and for the nearest thing it must not read.
- **No network in tests.** Tests that need real datasets read files under `local/` and skip when they are absent.
- **Filesystem access** to anything that may be media goes through `fsmeta.FS`. Every package that touches the filesystem has a test that calls `fsmeta.AssertNoContentReads`. A deliberate exception needs `//kura:allow-content-io <reason>` on the same line.
- **Untrusted input.** File names, dataset rows, indexer responses and API replies are untrusted. Parsers return warnings instead of panicking, and have fuzz tests.
- **Determinism.** No randomness and no wall-clock dependence in `parse`, `mapping` or `identify`.
- **Comments** say what the code cannot: constraints, reasons, sources. Keep package READMEs current when a package's behaviour changes.

## Running things

Go is not assumed to be on `PATH`. Either enter the dev shell or let the Makefile wrap commands.

```sh
nix develop                                   # Go, sqlc, golangci-lint, Node, pnpm, sqlite
make build                                    # bin/kura
make test                                     # go test ./...
make vet
make generate                                 # sqlc generate
make run                                      # build, then bin/kura serve on 127.0.0.1:8484

# Without the dev shell:
nix shell nixpkgs#go -c go test ./...
nix shell nixpkgs#go -c go test ./internal/parse/...
nix shell nixpkgs#go -c go test -run XXX -fuzz FuzzParse -fuzztime 30s ./internal/parse/
nix shell nixpkgs#go -c go test -bench . ./internal/publish/
```

Optional local tests use private files under `local/` (ignored by Git). See [docs/testing.md](docs/testing.md).

## Documentation rule

`docs/development-status.md` is updated **in the same commit** as any behaviour change: move the item between "current" and "completed", record new test results, and add any weakness you found. A change that makes a document wrong must fix the document in the same commit.

Other rules:

- A significant decision gets an ADR in `docs/adr/`, numbered in sequence.
- A claim that comes from research points to the file and section in `docs/research/` instead of repeating it.
- Mark anything not verified as unverified. Mark anything not tested against a live service as not validated live.
- `docs/research/*.md` are finished inputs. Do not edit them; record corrections in `docs/research.md`.

## Commits

- One logical change per commit. The tree builds and `make test` passes at every commit.
- Subject line in the imperative, at most 72 characters, with a scope prefix: `parse: read Cour N as a part`, `docs: record Silo scan test`.
- The body says why, and names the tests that support the change.
- No secrets, hostnames, IP addresses or personal names in messages or content.
- Add an entry under `Unreleased` in `CHANGELOG.md` for anything a user would notice.
