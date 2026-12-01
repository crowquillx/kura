# Changelog

All notable changes to Kura are recorded here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Kura has no releases yet; once it has, it will follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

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

### Changed

- The command line now builds on `internal/app`, which the server shares. Its commands and output are unchanged.
- `--data-dir` takes its default from `KURA_DATA_DIR` when that is set.
- Files whose only doubt was one wrong library link are no longer in the review queue; they are identified and the link is listed as a source finding.
- A file whose title matches nothing is now queued as `unknown_anime`; `no_anime_candidate` is left for names with no title at all.
- A new password must have at least 10 characters and must not be, or contain, the username.
- `kura import` and the server's scans are the same job (`scan_root`, one per library root at a time). `kura import` refuses to start while a scan of that root is queued or running, and no longer runs other queued imports.
- Changed directories are queued for the media server when a publish finishes, as a job that starts 5 seconds later, instead of being held in memory: a crash in between no longer loses them. There is one such job per presentation, not one per burst.
- A provisional anime is published; before, it was skipped.

### Security

- New dependency `golang.org/x/crypto` (BSD-3-Clause) for argon2id (ADR 0011).
- No TLS listener: use a reverse proxy for anything beyond loopback.
- **Requests are refused with `421` unless their `Host` header names the server** (protection against DNS rebinding). Loopback names, IP addresses when listening on a wildcard address, and the host of `--base-url` work without configuration. **If you reach Kura by any other name, add `--allowed-host NAME` or `KURA_ALLOWED_HOSTS`**, or the interface and the API answer 421.
- First-run setup from anywhere but the machine itself needs the setup token. In a container this is always the case: read the token from the container log or from `setup-token` in the data volume.
- A manual identification can no longer be overwritten by a scan or a re-identification that was already running when the decision was made.
- Events can now be deleted, by the retention job only: the database refuses a deletion at or above the retention mark.
