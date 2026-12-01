# Development status

Last updated: 2026-11-30.

This file is the hand-over between sessions. It is updated in the same commit as any behaviour change. If you are starting cold, read [AGENTS.md](../AGENTS.md), then this file, then go to "Next steps for a cold start" at the bottom.

**Summary.** Pre-alpha. Phase 0 is done except CI. Phase 1 is in progress: the five foundation packages exist and pass their tests; the storage, dataset, identification, import and library layers and the command line are being written. There is no web interface, no API, no acquisition and no Silo integration. Nothing has been tested against a running Silo.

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

### Tooling and documents

- `flake.nix` dev shell; `Makefile` that works without Go on `PATH`.
- README, AGENTS, ROADMAP, CHANGELOG, CONTRIBUTING and the documents under `docs/`.

## Current work

**In progress — verify against the tree.** A code agent was building these on 2026-11-30 while this file was written. The "seen" column is what was on disk at 17:10 that day; it will be out of date.

| Package | Purpose | Seen on disk |
|---|---|---|
| `internal/store` | SQLite (WAL) through `modernc.org/sqlite`, migrations, sqlc queries, SQLite-backed publish journal, jobs | `migrations/0001_init.sql`, `0002_events_append_only.sql`; `queries/`; generated `db/`; `store.go`, `jobs.go`, `journal.go`. No tests seen. |
| `internal/datasets` | Download datasets, store raw files by SHA-256, record `dataset_imports` | `datasets.go`. No tests seen. |
| `internal/identify` | Evidence and the decision rule | `identify.go`, `decide.go`, `titles.go`. No tests or README seen; the code refers to a README. |
| `internal/importer` | Walk an existing library through `fsmeta`, record assets and claims | Not present |
| `internal/library` | Naming, layout, desired state for the publisher | Not present |
| `cmd/kura` | CLI: `datasets update`, `import`, `publish --dry-run` | Empty directory |

`go.mod` now requires `modernc.org/sqlite`; a `sqlc.yaml` exists. `make build` cannot succeed until `cmd/kura` has a `main` package.

The schema in `0001_init.sql` is described in [data-model.md](data-model.md). The constants of the decision rule are quoted in [identification.md](identification.md). Both documents were written from code that was still changing: re-check them.

## Outstanding tasks, in order

### To finish Phase 1

1. Finish `store`, `datasets`, `identify`, `importer`, `library` and `cmd/kura` so that `datasets update` → `import` → `publish --dry-run` → `publish` works end to end from the command line.
2. Tests for each new package, including an `AssertNoContentReads` test in every package that touches the filesystem.
3. End-to-end test on `MemFS`: a Sonarr-shaped tree in, claims and a published tree out, with `ContentOpens == 0`, `ContentBytesRead == 0` and no `MemFS` violations.
4. A committed synthetic fixture that reproduces the library-versus-release disagreement found in the first real run.
5. Restart-recovery test on the SQLite-backed publish journal.
6. Test that a mapping override and a manual identification survive a dataset refresh.
7. Reject a bad dataset import (schema, row-count drop) and keep the last good one.
8. Review queue from the command line: list by reason, show evidence, confirm, assign, reject, ignore, save a match rule.
9. Sidecar writing (`tvshow.nfo`, episode `.nfo`, images) and a source for the metadata. Blocked on question I4 (AniDB title and episode data access).
10. CI: build, vet, test, race, the content-read lint.
11. REST API with OpenAPI, SSE from the `events` table, authentication.
12. Web interface: library, import preview, review queue, manual identification, mapping overrides.
13. Performance run at 1,000 anime and 50,000 assets; record the numbers in [testing.md](testing.md).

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
| Password-hash algorithm | Needs an ADR; may add a dependency. |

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
| `store`, `datasets`, `identify` | Not run | Still being written |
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
3. **Get the vertical slice building.** If `cmd/kura` has no `main`, that is the first gap: wire `store` → `datasets` → `mapping` → `importer` → `identify` → `library` → `publish` behind `datasets update`, `import` and `publish --dry-run`.
4. **Add the missing tests** for `store`, `datasets` and `identify`, each with an `AssertNoContentReads` test where the package touches the filesystem. Pin `ConfAgreed`, `ConfSingle`, the penalties and the threshold with table-driven cases, including a positional conflict that must go to review.
5. **Write the end-to-end `MemFS` test** (outstanding task 3). It is the Phase 1 proof of zero content reads.
6. **Check the documents against the code**: [data-model.md](data-model.md) against `internal/store/migrations/`, [identification.md](identification.md) against `internal/identify`, and the naming contract in [silo-integration.md](silo-integration.md) against `internal/library`. Fix the document or the code, in the same commit.
7. **Try a real import, read-only**, if a library and the dataset files are available locally: `kura datasets update`, `kura import`, `kura publish --dry-run`. Put private inputs under `local/`. Record counts here, with no paths, hostnames or names.
8. **Update this file, `CHANGELOG.md` and the boxes in `ROADMAP.md`** in the same commit as the change.

Do not start Phase 2 or 3 work until the Phase 1 slice runs end to end and its zero-read test passes.
