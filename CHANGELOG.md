# Changelog

All notable changes to Kura are recorded here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Kura follows [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- **ani.zip before AniDB for file records.** For a file whose ED2K hash an index supplied, Kura asks ani.zip's file-record API (`files.ani.zip`) first and AniDB's UDP API only when ani.zip has no record. A record with the file's exact size identifies the file as `verified`, labelled "hash from index, file record from ani.zip". On by default while ani.zip is on; settings `metadata.anizip.file_lookups`, `metadata.anizip.files_url`, `metadata.anizip.files_daily_budget` (500 a day, one request a second). The API is unofficial and has no published terms; Kura sends it the ED2K hash of a release. It does nothing until the external index (`index.animetosho.enabled`) is on. `GET /api/v1/anidb/status` gained `anizip_files`, `file_lookups_found_by` and `metadata.due_covered`. See [docs/anidb.md](docs/anidb.md#anizip-comes-first).
- Setting `metadata.source_order`: the order the metadata sources are read in, per field. `GET /api/v1/metadata/status` gained `source_order`.
- **API keys from the command line.** `kura apikey create --name NAME [--scope read:mapping ...]` makes an API key before any web account exists and prints it once on standard output; `kura apikey list` and `kura apikey revoke --id N` manage every key. A running server on the same data directory accepts a new key and refuses a revoked one at once. Such a key belongs to no user (a "system" key; migration `0017` lets `api_keys.user_id` be empty); the administrator sees it under Settings → API keys and can revoke it. An API key object gained `system`.
- **Show IDs for media-server integrations.** Silo asks marker providers (intros, credits) about a show only when the show has a TMDB, TVDB or IMDb ID, and Kura's shows have none. A franchise presentation now has a show ID mode, and a show can have its own: `none` (the default, nothing changes), `synthetic_imdb` (an IMDb-shaped ID no real title has, such as `tt9417000012`, assigned once per show and kept) and `tmdb` (the TMDB series of the show's first member). `tmdb` lets Silo merge the show with the same TMDB show in another library, and is refused for a show whose franchise a reference library holds. Changing the mode rewrites `tvshow.nfo` files at the next publish and moves nothing. Set it under Storage → Presentations → Shows, with `kura presentation show-id --presentation NAME [--show ID] --mode none|synthetic_imdb|tmdb|inherit`, with `PATCH /api/v1/presentations/{id}` (`show_id_mode`) or `PUT /api/v1/presentations/{id}/shows/{show_id}/show-id`. **Not tried on a running Silo**; what Silo's source says an ID does to an already-scanned show is in `docs/silo-integration.md`, "Markers and the show ID". ADR 0022.
- `GET /api/v1/episodes/resolve?aid=&label=&provider=`: where an AniDB episode sits at TMDB and TVDB, as one normalised answer per provider with a `shape` (`one_to_one`, `one_to_many`, `many_to_one`, `ambiguous`, `none`) that also accounts for episodes of other anime in the same provider episode, and the TMDB movie when the episode is one.
- `GET /api/v1/presentations/resolve-episode?show_imdb=&season=&episode=`: the AniDB episode behind a show's synthetic ID and the season and episode number of a published file name.
- **API key scopes.** A key can be created with the scope `read:mapping` (Settings → API keys → Access), which allows only the two routes above, `GET /mapping/lookup`, `GET /presentations/{id}/shows` and `GET /health`. Use it for the key a media-server plugin stores. Existing keys and keys created without a scope keep full access.
- `GET /api/v1/presentations/{id}/shows` returns each show's show ID mode, its stored synthetic ID and the ID its `tvshow.nfo` carries; a plan lists the shows whose mode gives them no ID under `show_id_errors`. Event `presentation.show_id_mode_changed`.
- **Notifications.** Outbound webhooks under Settings → Notifications and `/api/v1/webhooks`: a signed JSON message (`v1`, HMAC-SHA256 over the body in `X-Kura-Signature`, the event ID as `Idempotency-Key`) or a compact Discord embed, for anime added, episode available, episode upgraded, media unavailable, acquisition failed, library entry changed or removed, import completed, review needed and ownership conflict. A burst of one kind for one anime within 30 seconds arrives as one message with a count. Failed deliveries are retried up to eight times with growing waits, and every message is in a delivery log. The URL and the secret are write-only and stored encrypted. Tested against a stand-in receiver only. See `docs/notifications.md`.
- **AniList account.** Settings → AniList connects one account by OAuth (needs `--base-url` and an API client you create at AniList). A rule per list says what happens to the anime on it: ignore, add unmonitored, or monitor with a quality profile and a mode. A dry run shows exactly what a sync would change; the sync runs every `anilist.sync_interval_hours`. Removing an entry on AniList never deletes anything: at most it switches off a monitor the rule created, and only if nothing was grabbed for that anime since. An anime a reference library holds is listed as owned elsewhere and not monitored. Entries no dataset maps are listed. Sending progress to AniList is not possible yet and its switch is shown disabled. **Never run against the live service.** See `docs/anilist.md`.
- Settings → AniList also lists sequels and prequels of monitored anime that Kura does not have, with their air status, and adds a monitor with one click. Nothing is monitored by itself unless `anilist.auto_monitor_sequels` is switched on (default off), and then only direct sequels.
- Web interface: episode stills in the episode list and season posters in the Shows view, served by Kura from its image cache (`GET /api/v1/episodes/{id}/still`, `GET /api/v1/presentations/{id}/shows/{show_id}/seasons/{season}/poster`).
- Web interface: converting a presentation between `franchise` and `anidb`, with the plan shown first; a control for the manual franchise override on the anime page; "Test these values" on the AniDB screen, which tries a client name or a password before it is saved.
- `POST /api/v1/metadata/refresh` queues a metadata refresh of the whole library; `GET /api/v1/events/kinds` lists every kind of event; `dry_run` on the renumber, rename and place actions answers with what would be stored and what the next publish would do; `POST /api/v1/presentations/{id}/shows/{show_id}/place`.
- Events `anime.added`, `library.entry_changed`, `library.entry_removed`, `webhook.changed`, `anilist.connected`, `anilist.synced`, `anilist.disconnected` and `scan.events_capped`.
- Setting `import.events_per_run` (500): the most per-file events of one kind a scan writes to the event log before it counts the rest in one `scan.events_capped` event. 0 writes every event.

- Web interface: Settings → Metadata (AniList and ani.zip switches, title language order, image options, refresh status, "Refresh now"), Settings → AniDB (configuration with a write-only password, test, and a status panel that puts a back-off or a ban above everything else) and Settings → Backups (list, create now, download, schedule and retention).
- Web interface: ownership. A badge and an explanation on an anime a reference library already holds, a conflict list at `/ownership` linked from the dashboard, storage roots of kind `reference`, the `acquire.owned_elsewhere` policy, and in interactive search an explicit override that must be ticked before such a release is grabbed.
- Web interface: undo of a review decision, from its notification and from a new "Decided" tab; a release-folder filter in the review queue; `folder_consensus` and AniDB file-record ("hash from index") evidence shown in words; the "unreferenced" flag on a file.
- Web interface: a "Shows" view per franchise presentation with the stored shows and seasons, and renumber, rename and place actions, each behind a preview; delete a presentation, with unpublish only after the server said what it owns.
- Web interface: "Refresh metadata", related anime and the franchise on the anime page; air dates, and per episode the preferred title, air date, length and summary where metadata has them; a form for manual-directory acquisitions; removal of the stored media-server key; editing and switching a mapping override.

### Changed

- **Metadata is merged with ani.zip first and AniDB last** (before: AniDB first, then AniList, then ani.zip). Per field the first source that has a value supplies it, in the order ani.zip, AniList, AniDB; `metadata.source_order` changes it. The title in `tvshow.nfo` and the poster of a show can change at the next publish or metadata refresh; folders, season numbers and file names do not. `anilist,anizip,anidb` keeps AniList's titles and covers.
- The AniDB metadata backfill fetches the anime ani.zip already covers after all the others.
- Migration `0018`: columns on `anidb_file_lookups` for ani.zip's side of a lookup.
- **The database is about 43% smaller for the same library** (154 MB instead of 269 MB for 50,000 files in the synthetic test). Stored name parses leave out empty fields, evidence stores a link path once per identification instead of once per row, and a first import no longer writes two events per file. This holds for what is written from now on. Rows of an existing database are read as before and are not rewritten, so an existing database does not shrink by upgrading; nothing converts it yet. Migrations `0012` to `0015` run at the first start.
- A first import of a large library writes 500 `asset.discovered` and 500 `identification.decided` events and then one count, where it wrote one of each per file. A client that followed the event stream to see every file of an import sees the first 500. Set `import.events_per_run` to 0 for the old behaviour.
- Anime pages, the wanted list and the metadata status answer several times faster on a large library (`docs/testing.md`, "Store size and route timings").
- Web interface: "Refresh now" under Settings → Metadata is one request for the whole library, without the limit of 500 anime; the previews of renumber, rename and place come from the server; the Events filter lists every kind; links from Wanted, search and acquisitions to an anime page no longer stop at the first 500 anime.
- Web interface: the event stream is read through one `message` listener, and job lists follow `job.state` messages instead of being polled. They are polled only while the stream is disconnected.
- Web interface: the review queue is read by cursor, 100 files at a time, without the limit of 500.
- Web interface: the dashboard's acquisition counts come from the server, and it warns when stored secrets are locked. The outcome of each candidate of an acquisition is the one the server recorded.
- Web interface: metadata and backup settings moved from Settings → General to their own tabs.

## [0.1.0] - 2026-12-01

### Added

- The binary reports the commit it was built from and its build date beside its version: `kura version` and `kura --version` (new), the start-up log line, and `commit` and `build_date` on `GET /api/v1/health`. A build that was not told them reports `unknown`. The `Dockerfile` takes the build arguments `COMMIT` and `DATE`; `make build` and `make image` pass them.
- `GET /api/v1/events/stream?format=named` sends each event only under its kind, `?format=message` only as a plain `message`. Without the parameter the stream is unchanged: both forms.
- **Reference libraries: Kura warns before it holds an anime another library already has.** A storage root of kind `reference` is a library another tool owns, such as a Shoko-driven symlink tree. Kura only lists it (it never reads a link in it, stats what one points at, or writes there) and reads the AniDB IDs in its file and folder names. An anime is "owned elsewhere" when it, or a member of its franchise, is in such a root. That is shown on every anime (`owned_elsewhere`), on the dashboard (`ownership_conflicts`), in `GET /api/v1/ownership?aid=N`, `GET /api/v1/ownership/conflicts`, `kura ownership list` and `kura report`, and as the events `ownership.conflict` and `ownership.resolved`. Define one with `kura import --reference-name NAME --reference-path PATH` or `POST /api/v1/storage/roots` with `kind: reference`.
- Setting `acquire.owned_elsewhere`: `refuse` (default), `warn` or `allow`. Under `refuse`, monitors skip such an anime and say why, RSS never grabs it, and an interactive grab needs `override_owned_elsewhere: true`. An existing library is still imported as it is; the conflict is reported, nothing is refused.
- **Fewer files in the review queue.** A file whose only library link names another episode than the file's own name is now identified by its own name when the rest of its release folder shows the name is right: at least 8 files of the folder identified under one reading of their numbers, and at least 95% of the linked ones agreeing with their links. Confidence 0.85, reason `folder_consensus`, and the link is listed as a wrong link. Settings `identify.folder_consensus_min_files` (0 switches it off) and `identify.folder_consensus_min_agreement`.
- A tie between two anime (a film against a special of its series) is broken when the release title matches a title of exactly one of them, using every stored title: English, romanised, native and synonyms from AniDB, AniList and ani.zip. Kura fetches metadata for the candidates of such a tie in the background and identifies the file again. A year in the release name counts only next to a title match.
- `kura settings list | get | set | unset`: the typed settings, and the media-server, AniDB and SeaDex configurations, from the command line before a web account exists. Secrets are write-only (`--value-file`).
- **Backup and restore.** `kura backup --out FILE [--with-images] [--with-key]`, `kura restore --from FILE [--force]`, `kura library rebuild --presentation NAME`. A backup is made online; a restore verifies every file against the archive's manifest before it puts anything in place and moves an existing database aside instead of deleting it. The server writes a backup into `<data>/backups` every `backup.schedule_hours` (24) and keeps `backup.keep` (7). `GET` and `POST /api/v1/backups`, `GET /api/v1/backups/{name}`.
- **Stored secrets are encrypted.** Indexer keys, backend secrets, the media-server key, the AniDB password and stored download links are sealed with AES-256-GCM under a key file, `secret.key` in the data directory (or `KURA_SECRET_KEY_FILE`). Existing installations are converted at the first start. **Keep a copy of the key file**: a backup does not contain it unless `--with-key` is given, and without it stored secrets must be entered again (`kura secrets status`, `kura secrets reset --yes`).
- Kura reads Decypharr's repair report (one read-only request per health pass). An acquisition Decypharr reports as broken is shown as `temporarily_unavailable` with cause `backend_reports_broken`, and returns to `available` when Decypharr clears it and the file is there. Not validated against a running Decypharr.
- API, for the web interface: `GET /api/v1/anime/by-aid/{aid}`; `acquisitions` and `pending_upgrades` on the dashboard; an `outcome` per candidate of an acquisition; `release_folder`, `root_id` and `cursor` on `GET /api/v1/identifications`; `POST /api/v1/identifications/{id}/reopen` to undo a decision; `PATCH /api/v1/mapping/overrides/{id}`; `DELETE /api/v1/presentations/{id}` (with `unpublish` to remove Kura's links first); `clear_api_key` on the media-server settings; on the event stream, every event also as a plain `message`, and `job.state` messages.

### Changed

- `api/openapi.yaml` is checked for strict YAML by a test and, with a real YAML parser, by `scripts/check-openapi.py` in CI and `scripts/check.sh`.
- `api/openapi.yaml` parses with a strict YAML parser, and the schemas `Anime`, `EpisodeAvailability`, `Identification`, `Acquisition`, `Candidate` and `Plan` list their required fields.
- The event stream sends each event twice with the same ID (under its kind, and as `message`). A client that listens both ways sees each event twice.
- Scheduled backups are on by default (`backup.schedule_hours` 24): a `backups` directory appears in the data directory.
- Migration `0011`: storage roots of kind `reference`, tables `reference_entries` and `ownership_conflicts`.

### Fixed

- **A file that vanished after its library link was replaced is now noticed, and Kura's link moves to the replacement.** A scan used to look only at files a library link pointed at. When a file disappeared from the mount and the external manager pointed the episode's link at another release, the old file stayed `available` for ever and Kura's own link kept pointing at it. A scan now also checks, with one metadata call each, every file on a healthy mount that no library link points at any more: gone becomes `missing`, still there stays `available` and is marked `unreferenced`. Nothing of this runs while the mount's probe is not healthy.
- The link of a missing file is kept for `library.missing_grace_hours` only while no available file covers the episode. When one does, the link is retargeted at once (same path).

### Changed

- Which file an episode's link points at, when several cover it: a manual pin first, then an available file before one in any other state, then a file the external library still links before an unreferenced one, then quality score, resolution, version, size as before. A file the external manager replaced therefore no longer wins on its release name.
- Additive fields: `unreferenced` on an asset (`GET /api/v1/assets`, `GET /api/v1/assets/{id}`), `missing_replaced` in the publish preview, `assets_unreferenced` in `kura report --json`, `unreferenced_checked` and `unreferenced_missing` in an import report. Migration `0010` adds `media_assets.unreferenced`.
- **A new presentation is laid out by franchise.** `POST /api/v1/presentations` without `mode`, and `kura publish --root` for a presentation that does not exist yet, now create a presentation in mode `franchise`: one show per franchise named `<title> (<year>)`, one season per AniDB anime in the order of first airing, file names `<that anime's title> - SxxEyy [AniDB Anime=N] [AniDB Episode=L]`, and the specials, credits, trailers and other extras of every member in `Season 00`. It follows the layout of a Shoko-based Silo library. Pass `mode: "anidb"` (or `--mode anidb`) for the earlier layout, one show per AniDB anime. An existing presentation keeps its mode.
- `tvshow.nfo` also carries `<sorttitle>`, and genres, studio and rating when a source has them.
- `POST /api/v1/anime/{id}/refresh-metadata` also queues a refresh from AniList and ani.zip, and is accepted when either is enabled even without an AniDB client. Its answer gained `sources` and, when an AniDB job was queued, `anidb_job_id`.

### Added

- **Metadata without an AniDB account.** Titles in English, descriptions, dates, genres, studios, covers and banners come from AniList's public API; episode titles, air dates, overviews and stills come from ani.zip. Both are **on by default** and each has a switch: `metadata.anilist.enabled` and `metadata.anizip.enabled`. ani.zip is an unofficial, undocumented community service with no published terms; switch it off if that is not acceptable to you. Both are asked slowly and everything is cached. AniDB, when configured, still wins every field it supplies. See `docs/deployment.md`, "Outbound services".
- Every published show now gets a `season.nfo` per season and an `.nfo` per episode, and artwork as regular files: `poster`, `fanart`, `banner`, a poster per season, and a still per episode (`metadata.images`, `metadata.episode_thumbnails`, both on). Images are downloaded once, over `https`, from an allow-list of hosts, into `<data dir>/images`. This is what was missing when a media server showed "Episode N" without plots or pictures.
- Metadata is refreshed in the background: when an anime is first seen, then weekly while it airs and monthly after. A refresh that changes something rewrites sidecar files only and tells the media server; it never moves a link. A publish never waits for it.
- Season numbers, show folders and the titles in file names are assigned once and kept. An anime that joins a show later is appended instead of renumbering what is published; the publish preview lists such shows under "seasons out of airing order" with a one-step **renumber** action, and lists names the metadata has since changed with a one-step **rename** action. `kura presentation renumber|rename|place|shows` and the matching API routes do the same; `place` moves an anime to another show, makes it its own show, or sets its season or title.
- `kura presentation convert --presentation NAME --mode franchise [--dry-run]` and `POST /api/v1/presentations/{id}/convert` re-plan an existing presentation in the other mode. Links are moved with one rename each, never removed and recreated; old sidecars and empty folders of Kura's own are removed; nothing else is touched. Convert back with `--mode anidb`.
- Setting `metadata.franchise_relations`: the AniList relation types that put two anime into one show (default: prequel, sequel, parent, side story, alternative, summary, compilation).
- `kura metadata refresh [--aid N] [--force] [--thumbs N]` and `kura metadata status`; `GET /api/v1/metadata/status`; `GET /api/v1/anime/{id}/poster`.
- The library grid and the anime page show the preferred (usually English) title, the description and the poster when Kura has them.

- AniDB integration, **off until you register a client at AniDB** and enter it under `PUT /api/v1/settings/anidb` (see `docs/anidb.md`). Nothing in it has been run against AniDB.
  - Anime and episode metadata from AniDB's HTTP API: titles in every language, description, dates, relations, episode titles and air dates. Fetched for library anime in the background within strict limits: four seconds between requests, 100 a day, the same anime never twice within a day.
  - Sidecar files for the media server from that metadata: a fuller `tvshow.nfo`, `season.nfo`, and one `.nfo` per published episode. A metadata refresh rewrites these files only and never moves a link. The title language is chosen with `metadata.title_language_order` (default English, then romanised, then Japanese).
  - Posters as `poster.<ext>`, behind `metadata.anidb_images`, off by default.
  - The `verified` identification tier: when an index supplied an ED2K hash for a file of exactly this size and AniDB has a file record for it, the file is identified by that record and labelled "hash from index". Kura still reads no file. If the record contradicts what the names said, the file goes to review with reason `anidb_disagrees`. A manual decision is never replaced.
  - Releases named by an English or alternative title now resolve once the anime's metadata was fetched, and searches use those titles too.
  - `GET /api/v1/anime/{id}/related` and a derived franchise ID per anime, with a manual override.
  - `GET /api/v1/anidb/status`, `POST /api/v1/settings/anidb/test`, `POST /api/v1/anime/{id}/refresh-metadata`, and `kura anidb status|test|fetch`.
  - If AniDB answers with a ban, Kura stops that channel for 24 hours and says so in the status, the health check and the metrics.

- Research reports on Silo, AniDB identification, mappings and parsing, acquisition and storage, and prior art (`docs/research/`).
- `internal/domain`: AniDB episode coordinates, mapping segments and identification tiers.
- `internal/parse`: a deterministic release-name and path parser with a golden corpus of 346 cases and a fuzz test.
- `internal/mapping`: parsers for Anime-Lists and Animap, a merge with per-edge authority ranks and conflict reporting, and a resolver between AniDB and provider coordinates.
- `internal/fsmeta`: a metadata-only filesystem interface, call counters, a path-namespace map, a mount probe, an in-memory test filesystem, and a source lint that rejects content reads.
- `internal/publish`: a planner and applier for the symlink library with atomic retargeting, a journal, crash recovery and a mass-removal gate.
- Project documentation: README, AGENTS, ROADMAP, CONTRIBUTING, design documents under `docs/`, and ADRs 0001 to 0010.
- Development tooling: `flake.nix` dev shell and a `Makefile` that works without Go on `PATH`.
- `internal/store`, `datasets`, `identify`, `importer`, `library` and the `kura` command line: datasets, import, review, publish and report.
- `kura serve`: an HTTP server on `127.0.0.1:8484` by default, with a job worker and a scheduler in the same process. Flags and environment: `--listen` (`KURA_LISTEN`), `--data-dir` (`KURA_DATA_DIR`), `--trusted-proxy` (`KURA_TRUSTED_PROXY`), `--base-url` (`KURA_BASE_URL`). It stops cleanly on `SIGINT` and `SIGTERM`.
- REST API v1 under `/api/v1`, described by a hand-written OpenAPI 3.1 document at `/api/v1/openapi.yaml`: dashboard, anime, assets, the review queue (confirm, reject, ignore, bulk confirm by release folder, candidate search), mapping lookup, overrides and conflicts, storage roots with a connection test, presentations with a dry-run plan, datasets, jobs, events and settings.
- Accounts: first-run setup, password login with argon2id hashes, server-side sessions with idle and absolute expiry, API keys shown once and stored hashed, a same-origin check on cookie-authenticated changes, and a limit on failed logins.
- A live event stream (`/api/v1/events/stream`, Server-Sent Events) that resumes after `Last-Event-ID`.
- Prometheus metrics at `/api/v1/metrics`, including `kura_media_content_opens_total` and `kura_media_content_bytes_read_total`, which are 0 by construction.
- Background jobs: scheduled dataset updates (daily) and library scans (every 15 minutes by default; setting `scan.interval_minutes`, 0 disables), retried with backoff, cancellable and retryable through the API. Publishing after a scan is off by default (`publish.auto`).
- Silo notification: after a publish that changed directories, Kura calls Silo's `POST /api/v2/scan` for those directories. Configured under `/api/v1/settings/media-server`; the API key is write-only. Not validated against a live Silo.
- `kura healthcheck`, a `Dockerfile` (distroless, non-root, 26.5 MB for `linux/amd64`), a `compose.yaml` example and a `.dockerignore`.
- Source findings: when a file's release name and one library link agree on what it is and another library link to the same file claims a different episode, the file is identified automatically (confidence 0.90) and the wrong link is recorded and listed (`GET /api/v1/source-findings`, the asset detail, the dashboard, `kura report`). A wrong link on its own still goes to review.
- Review reasons `unknown_anime` (the name has a title that no dataset anime carries) and `implausible_range` (a file that claims more than three episodes and is too small to hold them; setting `identify.min_bytes_per_episode`, default 15 MB per episode, 0 turns it off).
- A tie between two anime can be broken by a dataset title of one of them that matches the release title or its subtitle.
- Match rules through the API: `GET /api/v1/match-rules`, `DELETE /api/v1/match-rules/{id}`. Remembering a rule, or deleting one, re-identifies its release folder at once.
- `POST /api/v1/identifications/rerun`: identify some assets, one release folder, or everything again. Manual decisions are never replaced.
- Provisional anime: a file of a show the datasets do not know can be confirmed with a title and a type instead of an AniDB ID, is published under that title, and is bound to its AniDB anime later with `POST /api/v1/anime/{id}/promote` without its published paths changing.
- `POST /api/v1/auth/password`: change the password; every other session is signed out.
- A one-time setup token for first-run setup from another machine. `kura serve` logs it at start-up and writes it to `<data dir>/setup-token`; setup from the machine itself needs none.
- `kura serve --allowed-host` (`KURA_ALLOWED_HOSTS`).
- Retention: finished jobs are deleted after 30 days and events after 90 (`retention.jobs_days`, `retention.events_days`; 0 keeps everything).
- Web interface (`web/`, embedded in the binary): first-run setup with a wizard, sign-in, dashboard with live updates over the event stream, library grid and table, anime detail with a per-file "why" panel, a keyboard-driven review queue with parser-token highlighting, manual and bulk assignment previewed by a dry run, link findings and match rules, mapping lookup, conflicts and overrides, jobs and events, and settings including a publish plan preview. Dark and light themes. Unit tests with Vitest and end-to-end tests with Playwright against a real server.
- `Dockerfile`: a Node stage that builds the interface before the Go build embeds it. Not yet built in a container.
- **Acquisition engine.** Tested against fakes written from the research documents; not validated against any live service. See [docs/acquisition.md](docs/acquisition.md).
  - Indexers: Prowlarr (JSON search), and direct Torznab and Newznab, with a rate limit, a response cache, retries that honour `Retry-After` and a response size cap (`/api/v1/indexers`).
  - Download backends: Decypharr for torrents and for usenet, qBittorrent, SABnzbd and a manual directory, several instances each, with a capability report (`/api/v1/backends`). One category per instance, `kura` by default.
  - Quality profiles: an anime-native model with typed rejections and a score in which every point is attributed to a rule ([docs/quality.md](docs/quality.md)); `POST /api/v1/quality-profiles/{id}/explain` shows what a release title would get and why.
  - Monitors per AniDB anime with modes `all`, `future`, `missing`, `existing_upgrades`, `selected`, `specials` and `none`; the wanted list; a scheduled search per monitor and an RSS sync.
  - Interactive search (`POST /api/v1/search`) that returns every candidate with its decision, coverage and flags, and a grab of one candidate.
  - Acquisitions with a full history of state changes, cancel, retry and blocklist; a blocklist with expiry.
  - A release the debrid cache does not hold is a state of its own (`not_cached`): Kura moves to the next candidate, or to a backend instance marked `uncached` when the profile allows it. No second category is needed.
  - Acquired files are imported, identified and, with `publish.auto` on, published. A better release takes over the same link path; what it replaced is retired when nothing references it.
  - SeaDex as a preference source (`/api/v1/settings/seadex`), off by default.
  - An optional lookup of a torrent's file list in the AnimeTosho-successor index (`index.animetosho.enabled`, off by default). It adds evidence and never verifies anything.
  - Settings: `acquire.*`, `search.*`, `rss.interval_minutes`, `index.animetosho.*`.
  - Events `acquisition.transition` and others on the event stream.
- Web interface for the acquisition engine. Driven in a browser against a stand-in Torznab indexer and a manual backend only; no download client and no live service.
  - Settings: indexers and download backends (a form per kind, write-only keys shown as set or not set, connection test, capabilities, the backend audit log), quality profiles (a structured editor with keyboard reordering, validated by the server as you type, and "Explain a release"), SeaDex, and a control for settings of type `url`.
  - A monitor on each anime page, a Wanted page across monitored anime with "search now", and an interactive search page with a sortable table of candidates, their flags, coverage, verdict and score breakdown. Grabbing a rejected or off-target release asks first.
  - Activity: acquisitions with every lifecycle state, an acquisition page with its history as a timeline, the blocklist, and RSS status with "sync now".
  - Dashboard counts of acquisitions in flight, failed, not cached in the last 24 hours and being replaced, derived from the acquisition list and the event log.
  - Three optional wizard steps: a first indexer, backend and monitor.

### Changed

- The evidence kind of an AniDB file record is `anidb_file` (it was named `external_file` in code, and nothing ever stored one).
- `/api/v1/health` reports the state of the AniDB integration under `anidb`. A back-off there does not make the server unhealthy.

- The command line now builds on `internal/app`, which the server shares. Its commands and output are unchanged.
- `--data-dir` takes its default from `KURA_DATA_DIR` when that is set.
- Files whose only doubt was one wrong library link are no longer in the review queue; they are identified and the link is listed as a source finding.
- A file whose title matches nothing is now queued as `unknown_anime`; `no_anime_candidate` is left for names with no title at all.
- A new password must have at least 10 characters and must not be, or contain, the username.
- `kura import` and the server's scans are the same job (`scan_root`, one per library root at a time). `kura import` refuses to start while a scan of that root is queued or running, and no longer runs other queued imports.
- Changed directories are queued for the media server when a publish finishes, as a job that starts 5 seconds later, instead of being held in memory: a crash in between no longer loses them. There is one such job per presentation, not one per burst.
- A provisional anime is published; before, it was skipped.
- When two files cover one episode and both have a quality score, the higher score is published. Files that were never scored are compared as before (resolution, version, size).
- A search result or an acquired file whose title matches several anime is placed in the one the search was for; a file that SeaDex or the index lists by exact name and size is identified with higher confidence (0.90, or 0.80 from the search alone, against 0.70 from one name).

### Security

- The database files (`kura.db`, `-wal`, `-shm`) are set to mode 0600 at every start. They hold credentials in clear, now including the AniDB password.
- The AniDB password is write-only in the API and never logged. It is sent to AniDB unencrypted, as the UDP API does by default: use a password you use nowhere else.

- New dependency `golang.org/x/crypto` (BSD-3-Clause) for argon2id (ADR 0011).
- No TLS listener: use a reverse proxy for anything beyond loopback.
- **Requests are refused with `421` unless their `Host` header names the server** (protection against DNS rebinding). Loopback names, IP addresses when listening on a wildcard address, and the host of `--base-url` work without configuration. **If you reach Kura by any other name, add `--allowed-host NAME` or `KURA_ALLOWED_HOSTS`**, or the interface and the API answer 421.
- First-run setup from anywhere but the machine itself needs the setup token. In a container this is always the case: read the token from the container log or from `setup-token` in the data volume.
- A manual identification can no longer be overwritten by a scan or a re-identification that was already running when the decision was made.
- Events can now be deleted, by the retention job only: the database refuses a deletion at or above the retention mark.
- Indexer API keys and backend secrets are write-only through the API and were stored in clear in the database, as the media-server key was (all are encrypted since the entry above: "Stored secrets are encrypted"). A release's download link, which can carry an indexer key, is stored with its acquisition and is never returned, logged or put into an event.
- **Kura asks a backend to delete content only when `acquire.remove_replaced` is turned on.** It is off by default. When on, it applies to acquisitions Kura itself submitted and that nothing references, it is a call to the backend's API, and every call is recorded in an append-only audit (`GET /api/v1/backend-audit`). Kura never removes anything under a mount.
- Every outbound client (indexers, backends, SeaDex, the index, the media server) follows `network.allow_private`, follows no redirect, and reports errors without the request URL.
- Kura never calls a backend's `get_config`.
