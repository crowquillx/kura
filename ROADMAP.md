# Roadmap

Phases follow section 21 of the product specification. A phase is complete when every acceptance criterion is met and tested. A box is checked only when the work exists in the repository.

Status on 2026-11-30: Phase 0 done except CI. Phase 1 in progress. See [docs/development-status.md](docs/development-status.md) for detail.

| Phase | Subject | Status |
|---|---|---|
| 0 | Research and foundation | Done, one item open |
| 1 | Hashless Shoko alternative | In progress |
| 2 | Silo integration | Not started |
| 3 | Acquisition engine | Not started |
| 4 | Advanced automation | Not started |
| 5 | Production hardening | Not started |
| 6 | Optional expansion | Not started |

## Phase 0: research and foundation

- [x] Upstream projects investigated: five reports in `docs/research/`, synthesis in [docs/research.md](docs/research.md).
- [x] Integration contracts read from source: Silo and its SDK, Decypharr, Altmount, NZBDav, Prowlarr, Torznab and Newznab.
- [x] Silo scanning behaviour investigated early (`docs/research/silo.md`, section 2). Not tested against a running server.
- [x] Architectural decisions recorded: ADRs 0001 to 0010.
- [x] Database design at the document level: [docs/data-model.md](docs/data-model.md). The migrations are Phase 1 work.
- [x] Repository structure and package boundaries: [AGENTS.md](AGENTS.md).
- [x] Development tooling: `flake.nix`, `Makefile`.
- [x] Initial scaffolding: `internal/domain`, `parse`, `mapping`, `fsmeta`, `publish`, each with tests.
- [ ] Continuous integration: build, vet, test and the content-read lint on every push.

## Phase 1: hashless Shoko alternative

Must be usable on its own beside an existing Sonarr-managed acquisition stack.

Acceptance criteria:

- [ ] `kura datasets update` downloads Anime-Lists and Animap, stores the raw files by SHA-256, records a `dataset_imports` row, and keeps the last good import when a download fails or is rejected.
- [ ] `kura import` reads an existing remote-mounted library using only `ReadDir`, `Lstat`, `Stat` and `Readlink`. An instrumented test proves zero content opens and zero bytes read.
- [ ] Every imported file has a claim with evidence and a tier, or is in the review queue with the competing readings.
- [ ] A disagreement between the library's numbering and the release's own numbering puts the file in review.
- [ ] AniDB episode identities resolve through the mapping index for one-to-one, one-to-many, many-to-one, absolute, split-cour, special and movie cases, with tests for each.
- [ ] Mapping conflicts between datasets are listed, and a file that depends on one is not applied automatically.
- [ ] Manual overrides (identity and mapping) are stored by AniDB coordinates and survive a dataset refresh. A test refreshes the dataset and checks the override.
- [ ] `kura publish` writes the AniDB-oriented symlink library; `--dry-run` changes nothing. Re-running with no changes performs no operations.
- [ ] A crash at any step of a publish is recovered at the next start. (The publisher already tests this; the criterion is the end-to-end path with the SQLite journal.)
- [ ] Nothing under a mount root is opened, unlinked or removed. Destructive reconciliation is refused when the mount probe is not `healthy`.
- [ ] Import of a library of 1,000 anime and 50,000 assets is measured and recorded.
- [ ] Web interface: library view, import preview with evidence and confidence, review queue, manual identification, mapping overrides. Everything in this phase can be done without the command line.
- [x] REST API with an OpenAPI document for the above, and SSE for live updates. (The OpenAPI document is checked against the route table, not against response bodies.)
- [x] Authentication for the web interface and API. (One administrator; sessions and API keys. The web interface itself does not exist yet.)

## Phase 2: Silo integration

All plugin work stays within the metadata-only boundary (ADR 0008).

Acceptance criteria:

- [ ] The naming contract in [docs/silo-integration.md](docs/silo-integration.md) is tested against a running Silo: shows, specials, films and multi-episode files appear as intended.
- [ ] Sidecar `tvshow.nfo`, `season.nfo`, episode `.nfo` and images are written as regular files, and Silo displays AniDB titles, episode titles and artwork from them.
- [ ] Kura calls `POST /api/v2/scan` with the smallest set of changed directories after each publish. Requests are queued, retried and not sent while a mount is unhealthy. (Implemented in `internal/mediaserver` and tested against a fake; the box stays open until it has run against a real Silo.)
- [ ] A release upgrade that retargets a link keeps the Silo file row, episode and watch state. Tested live.
- [ ] Mount outage test: with the remote mount down, a Silo scan does not remove items. Tested live.
- [ ] Scan-time probing is documented with measured bytes read per new file. The "defer probe" change is proposed upstream, and kept as a documented patch until merged.
- [ ] A metadata-only companion plugin exists if NFO sidecars prove too limited: `metadata_provider.v1`, `request_router.v1`, `watch_sync_provider.v1`. It talks to Kura through a versioned, authenticated API.
- [ ] Watch state is mirrored into Kura so it can be restored if a Silo item is lost.
- [ ] Every open question in [docs/silo-integration.md](docs/silo-integration.md) is answered or carried forward with a reason.

## Phase 3: acquisition engine

Acceptance criteria:

- [ ] Prowlarr search through `GET /api/v1/search`, and direct Torznab and Newznab with `t=caps` read and cached per indexer.
- [ ] Search results normalised into one release model; original titles and source identifiers kept; deduplicated by info hash.
- [ ] Decypharr torrent adapter: submit under one fixed category; map `404 torrent_not_cached`, `451`, `400` and `502` to typed errors; status; manifest; forget.
- [ ] SABnzbd-family adapter with dialects for Decypharr usenet, Altmount and plain SABnzbd. NZBDav through the same adapter. NZBs deduplicated by Kura before submit.
- [ ] Manually mounted directories as a storage backend with no acquisition backend.
- [ ] The manifest is checked twice: from the API, and by `Lstat` on each resolved target. A size mismatch is a hard failure.
- [ ] Acquisition state machine with durable, idempotent, leased jobs. A crash between submit and record is recovered by adopting the backend job.
- [ ] Reference counting: backend content is removed only when no Kura library item references it. Tested with shared references.
- [ ] Lifecycle states from [docs/remote-storage.md](docs/remote-storage.md) implemented, with a test per transition.
- [ ] Wanted queue, monitoring modes, scheduled and interactive search, acquisition history, failed-release blocklist.
- [ ] Automatic import and publication of acquired files, then a targeted Silo scan.
- [ ] Contract tests for each adapter against recorded or hand-written fixtures. No paid credentials needed.

## Phase 4: advanced automation

Acceptance criteria:

- [ ] Anime-native quality model: typed attributes with provenance (`confirmed`, `declared`, `parsed`, `inferred`), typed hard rejections, stored score contributions.
- [ ] The interface shows why release A beat release B from the stored evaluation.
- [ ] TRaSH anime group tiers shipped as editable default tier data, with the MIT notice.
- [ ] SeaDex as a release-preference source, keyed through AniList IDs; behaviours: prefer, require, upgrade target, alternates, fallback.
- [ ] Release upgrades follow the eight steps in specification section 14, with a one-step revert while the old reference is retained.
- [ ] Batch planning by episode coverage: a batch is not taken to obtain one missing episode unless the profile says so.
- [ ] AniList authentication and list sync, with a stated source of truth per field and outbound changes separately switchable.
- [ ] Franchise monitoring, storage fallback and automatic recovery of unavailable media.
- [ ] External identification evidence: the index lookup by info hash and AniDB UDP `FILE`, each behind an explicit setting. See [docs/identification.md](docs/identification.md).

## Phase 5: production hardening

Acceptance criteria:

- [ ] Automated tests cover every core workflow, including restart recovery and failure injection.
- [ ] Performance measured at 1,000 anime, 25,000 episodes and 50,000 assets; results recorded.
- [ ] Security review against [docs/security.md](docs/security.md); dependency vulnerability scanning in CI.
- [ ] Backup and restore of the database, configuration and overrides; documented rebuild of the library from a restored database.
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
