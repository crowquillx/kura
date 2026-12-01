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

### Changed

- The command line now builds on `internal/app`, which the server shares. Its commands and output are unchanged.
- `--data-dir` takes its default from `KURA_DATA_DIR` when that is set.

### Security

- New dependency `golang.org/x/crypto` (BSD-3-Clause) for argon2id (ADR 0011).
- No TLS listener: use a reverse proxy for anything beyond loopback. Until first-run setup is done, anyone who can reach the port can create the administrator.
