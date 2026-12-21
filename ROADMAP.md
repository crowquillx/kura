# Roadmap

Phases follow section 21 of the product specification. A phase is complete when every acceptance criterion is met and tested. A box is checked only when the work exists in the repository.

Status on 2026-12-01: Phase 0 done except CI. Phase 1 in progress. The acquisition engine of Phase 3 and the scoring core of Phase 4 were built early and are tested against fakes only; a box in those phases is checked when the code and its test exist, and says so when nothing live has been tried. See [docs/development-status.md](docs/development-status.md) for detail.

| Phase | Subject | Status |
|---|---|---|
| 0 | Research and foundation | Done, one item open |
| 1 | Hashless Shoko alternative | In progress |
| 2 | Silo integration | Not started |
| 3 | Acquisition engine | Built against fakes; not validated against a live service |
| 4 | Advanced automation | Quality model, SeaDex, batch planning and upgrades built against fakes; the rest not started |
| 5 | Production hardening | Not started |
| 6 | Optional expansion | Not started |

## Phase 0: research and foundation

- [x] Upstream projects investigated: five reports in `docs/research/`, synthesis in [docs/research.md](docs/research.md).
- [x] Integration contracts read from source: Silo and its SDK, Decypharr, Altmount, NZBDav, Prowlarr, Torznab and Newznab.
- [x] Silo scanning behaviour investigated early (`docs/research/silo.md`, section 2). Not tested against a running server.
- [x] Architectural decisions recorded: ADRs 0001 to 0010.
- [x] Database design at the document level: [docs/data-model.md](docs/data-model.md). The migrations are Phase 1 work.
- [x] Repository structure and package boundaries: [docs/overview.md](docs/overview.md).
- [x] Development tooling: `flake.nix`, `Makefile`.
- [x] Initial scaffolding: `internal/domain`, `parse`, `mapping`, `fsmeta`, `publish`, each with tests.
- [ ] Continuous integration: build, vet, test and the content-read lint on every push.

## Phase 1: hashless Shoko alternative

Must be usable on its own beside an existing Sonarr-managed acquisition stack.

Acceptance criteria:

- [x] `kura datasets update` downloads Anime-Lists and Animap, stores the raw files by SHA-256, records a `dataset_imports` row, and keeps the last good import when a download fails or is rejected. (Since 2026-12-08 Animap is the primary source and must match its published SHA-256; a scheduled update runs daily. Run once against the live sources.)
- [ ] `kura import` reads an existing remote-mounted library using only `ReadDir`, `Lstat`, `Stat` and `Readlink`. An instrumented test proves zero content opens and zero bytes read.
- [ ] Every imported file has a claim with evidence and a tier, or is in the review queue with the competing readings. (Since 2026-12-01 a release-folder consensus settles the file whose only link is wrong, and stored AniList, ani.zip and AniDB titles break ties between anime.)
- [ ] A disagreement between the library's numbering and the release's own numbering puts the file in review.
- [ ] AniDB episode identities resolve through the mapping index for one-to-one, one-to-many, many-to-one, absolute, split-cour, special and movie cases, with tests for each.
- [ ] Mapping conflicts between datasets are listed, and a file that depends on one is not applied automatically.
- [ ] Manual overrides (identity and mapping) are stored by AniDB coordinates and survive a dataset refresh. A test refreshes the dataset and checks the override.
- [ ] `kura publish` writes the AniDB-oriented symlink library; `--dry-run` changes nothing. Re-running with no changes performs no operations.
- [ ] A crash at any step of a publish is recovered at the next start. (The publisher already tests this; the criterion is the end-to-end path with the SQLite journal.)
- [ ] Nothing under a mount root is opened, unlinked or removed. Destructive reconciliation is refused when the mount probe is not `healthy`.
- [x] Import of a library of 1,000 anime and 50,000 assets is measured and recorded. (A synthetic library on a `MemFS`: 18.7 s, 154 MB. [docs/testing.md](docs/testing.md#store-size-and-route-timings). A real library of that size has not been imported.)
- [ ] Web interface: library view, import preview with evidence and confidence, review queue, manual identification, mapping overrides. Everything in this phase can be done without the command line.
- [x] REST API with an OpenAPI document for the above, and SSE for live updates. (The OpenAPI document is checked against the route table, not against response bodies.)
- [x] Authentication for the web interface and API. (One administrator; sessions and API keys. The web interface itself does not exist yet.)

## Phase 2: Silo integration

All plugin work stays within the metadata-only boundary (ADR 0008).

Acceptance criteria:

- [ ] The naming contract in [docs/silo-integration.md](docs/silo-integration.md) is tested against a running Silo: shows, specials, films and multi-episode files appear as intended.
- [ ] Sidecar `tvshow.nfo`, `season.nfo`, episode `.nfo` and images are written as regular files, and Silo displays AniDB titles, episode titles and artwork from them. (Written since 2026-11-30 once AniDB metadata was fetched, with element and file names checked against Silo's source; the poster is optional and off by default. Not shown to a running Silo yet, and the metadata source has never run against AniDB.)
- [ ] Kura calls `POST /api/v2/scan` with the smallest set of changed directories after each publish. Requests are queued, retried and not sent while a mount is unhealthy. (Implemented in `internal/mediaserver` and tested against a fake; the box stays open until it has run against a real Silo.)
- [ ] A release upgrade that retargets a link keeps the Silo file row, episode and watch state. Tested live.
- [ ] Mount outage test: with the remote mount down, a Silo scan does not remove items. Tested live.
- [ ] Scan-time probing is documented with measured bytes read per new file. The "defer probe" change is proposed upstream, and kept as a documented patch until merged.
- [ ] A metadata-only companion plugin exists if NFO sidecars prove too limited: `metadata_provider.v1`, `request_router.v1`, `watch_sync_provider.v1`. It talks to Kura through a versioned, authenticated API.
- [ ] Watch state is mirrored into Kura so it can be restored if a Silo item is lost.
- [ ] Every open question in [docs/silo-integration.md](docs/silo-integration.md) is answered or carried forward with a reason.

## Phase 3: acquisition engine

Acceptance criteria:

"Fake only" means: the code and its tests exist, the tests run against `internal/testfakes`, and nothing was run against the live service.

- [x] Prowlarr search through `GET /api/v1/search`, and direct Torznab and Newznab with `t=caps` read and cached per indexer. (Fake only.)
- [x] Search results normalised into one release model; original titles and source identifiers kept; deduplicated by info hash.
- [x] Decypharr torrent adapter: submit under one fixed category; map `404 torrent_not_cached`, `451`, `400` and `502` to typed errors; status; manifest; forget. (Fake only. `Forget` exists and is not called after an import: ADR 0013.)
- [ ] SABnzbd-family adapter with dialects for Decypharr usenet, Altmount and plain SABnzbd. NZBDav through the same adapter. NZBs deduplicated by Kura before submit. (Decypharr usenet and plain SABnzbd exist, fake only. No Altmount or NZBDav dialect. NZBs are not hashed; a submitted and unrecorded NZB is found again by name.)
- [x] Manually mounted directories as a storage backend with no acquisition backend. (`manual` backend; `POST /acquisitions`.)
- [x] The manifest is checked twice: from the API, and by a stat of each resolved target. A size mismatch is a hard failure.
- [x] Acquisition state machine with durable, idempotent, leased jobs. A crash between submit and record is recovered by adopting the backend job. (Tested by stopping the engine at 12 points and reopening the application.)
- [ ] Reference counting: backend content is removed only when no Kura library item references it. Tested with shared references. (Exists; removal is off by default and audited. Tested for a replaced single and for a batch that stays referenced; not for two acquisitions sharing one hash, which the schema forbids.)
- [ ] Lifecycle states from [docs/remote-storage.md](docs/remote-storage.md) implemented, with a test per transition. (All 13 states exist. Tested: the main chain, `not_cached` and the next candidate, the uncached backend, `auth_failure` and its return, the three health states, cancel, retry, replacement pending, retire. Not every edge the machine allows has its own test, for example `processing` to `searching` after a backend failure.) (Since 2026-12-01 Decypharr's repair report moves an acquisition to `temporarily_unavailable`; on a fake.)
- [x] Wanted queue, monitoring modes, scheduled and interactive search, acquisition history, failed-release blocklist. (Also RSS sync.)
- [ ] Automatic import and publication of acquired files, then a targeted Silo scan. (Exists against the fake Silo; open until it has run against a real one.)
- [x] Contract tests for each adapter against recorded or hand-written fixtures. No paid credentials needed. (Hand-written fakes; no recorded fixtures.)

## Phase 4: advanced automation

Acceptance criteria:

- [x] Anime-native quality model: typed attributes with provenance (`confirmed`, `declared`, `parsed`, `inferred`), typed hard rejections, stored score contributions. (ADR 0012. Nothing produces `confirmed`.)
- [ ] The interface shows why release A beat release B from the stored evaluation. (The API returns the decision, the contributions and the optimiser's explanation; the interface does not show them.)
- [ ] TRaSH anime group tiers shipped as editable default tier data, with the MIT notice. (Changed: the default tier table is written for Kura and cites TRaSH and SeaDex as inspiration; nothing of TRaSH is shipped, so there is no notice to carry.)
- [x] SeaDex as a release-preference source, keyed through AniList IDs; behaviours: prefer, require, upgrade target, alternates, fallback. (Fake only. Modes `ignore`, `prefer`, `require`, `upgrade_target`; alternates score below the best pick.)
- [ ] Release upgrades follow the eight steps in specification section 14, with a one-step revert while the old reference is retained. (The order is implemented and tested with restarts between the steps. No revert.)
- [x] Batch planning by episode coverage: a batch is not taken to obtain one missing episode unless the profile says so. (Greedy set cover with a cost per needlessly covered episode.)
- [ ] AniList authentication and list sync, with a stated source of truth per field and outbound changes separately switchable. (Built on 2026-12-01 against a fake: OAuth connect, a rule per list, dry run, scheduled sync, sequel and prequel suggestions; the table of owners is in [docs/anilist.md](docs/anilist.md). Outbound has its switch and cannot be switched on until Kura has watch data. **Never run against AniList**: the box stays open until an account was connected to the live service.)
- [ ] Outbound webhooks and notifications. (Specification item; built on 2026-12-01 against a fake receiver: signed `v1` messages, a Discord format, coalescing, retries, a delivery log. [docs/notifications.md](docs/notifications.md). Open until a message reached a real receiver.)
- [ ] Franchise monitoring, storage fallback and automatic recovery of unavailable media. (A first piece on 2026-12-01: reference libraries and the ownership guard keep Kura from acquiring a franchise another library already holds.)
- [ ] External identification evidence: the index lookup by info hash and AniDB UDP `FILE`, each behind an explicit setting. See [docs/identification.md](docs/identification.md). (Both exist: the index behind `index.animetosho.enabled`, the AniDB lookup behind the AniDB settings, which need a client the operator registers. Fakes only: the box stays open until both have run against the live services. The heuristic tier `matched` is not started.)
- [ ] Franchise presentation: one show per franchise, one season per AniDB anime, names and season numbers assigned once (ADR 0015). (Built ahead of its phase at the owner's request, as the default mode: layout after the owner's Shoko-based library, explicit renumber, rename and place, conversion by moving links. Checked against Silo's own parsing code; the box stays open until it has been scanned by a running Silo.)
- [ ] Metadata and artwork without an AniDB account: AniList for shows and franchise relations, ani.zip for episodes, an image cache; per-field provenance. (Built; each client was run against its live service once, by hand. The box stays open until Silo has shown the result, and until the terms questions M6 and M10 in [docs/research.md](docs/research.md) are settled.)
- [ ] AniDB metadata for sidecars and titles, within AniDB's rules (ADR 0014). (Built on fakes: HTTP API client, stored metadata, `season.nfo` and episode `.nfo`, optional posters, richer titles, relations and a derived franchise ID. Never run against AniDB. See [docs/anidb.md](docs/anidb.md).)

## Phase 5: production hardening

Acceptance criteria:

- [ ] Automated tests cover every core workflow, including restart recovery and failure injection.
- [x] Performance measured at 1,000 anime, 25,000 episodes and 50,000 assets; results recorded. (Import, plan, database size before and after the store pass, and the API routes, on a synthetic library: [docs/testing.md](docs/testing.md#store-size-and-route-timings). Not measured: a real mount, a real disk for the published tree, the web interface.)
- [ ] Security review against [docs/security.md](docs/security.md); dependency vulnerability scanning in CI.
- [ ] Backup and restore of the database, configuration and overrides; documented rebuild of the library from a restored database. (Built on 2026-12-01: `kura backup`, `kura restore`, `kura library rebuild`, a scheduled job, API routes; stored secrets encrypted with a key file. Tested on temporary directories only; open until it has been used on a real deployment.)
- [ ] Docker images for `amd64` and `arm64`; Docker Compose example; release automation.
- [ ] Migration tooling for an existing Sonarr-managed anime library.
- [ ] First-run onboarding and operational diagnostics in the interface.
- [ ] Documentation complete; every known external limitation listed.

## Phase 6: optional expansion

Evaluate only. Start substantial storage-engine work only when a demonstrated limitation justifies it.

- [ ] Native debrid integrations (TorBox and Premiumize have documented cache checks; Real-Debrid and AllDebrid do not).
- [ ] Additional storage providers.
- [ ] Native HTTP media serving. Silo lists `.strm` and URL media as a permanent non-goal, so this would not serve Silo.
- [ ] Alternative virtual filesystem implementations.
- [ ] Jellyfin, Plex and Emby integrations.

## Definition of done for the first production release

From specification section 24. A user can deploy with Docker Compose, complete onboarding, connect remote acquisition backends, import an existing library, identify episodes without hashing, organise the library by AniDB identity, and expose it to Silo. The user can also add anime, monitor episodes, discover and acquire releases, import them automatically, upgrade safely, resolve ambiguous matches, change presentation ordering, recover from storage outages, keep watch history across replacements, inspect remote I/O, and do all of it in the web interface. The acceptance target is the complete acquisition-to-playback workflow, not a compiled API or a visible frontend.
