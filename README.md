# Kura

Kura is an open-source, self-hosted, anime-only acquisition and library manager. It is designed for media that lives on remote mounts (debrid and usenet virtual filesystems), identifies files against AniDB without reading them, and publishes a library that Silo Media Server can scan.

The long-term goal is to replace Sonarr, Shoko and the glue between them for anime.

## Status

**Pre-alpha.** See [releases and published images](docs/deployment.md#releases-and-published-images) for installation artifacts and [the changelog](CHANGELOG.md) for version details.

| Exists today | Does not exist yet |
|---|---|
| Research reports and design documents, webhooks and notifications | |
| Release-name parser (`internal/parse`) | A check of any of this against a running Silo beyond one scan |
| Mapping dataset parsers and resolver (`internal/mapping`) | |
| Acquisition with indexers, Decypharr and quality profiles | |
| Embedded web interface with dashboard, library, review and settings | |
| Metadata-only filesystem layer (`internal/fsmeta`) | Any Silo plugin |
| Symlink library publisher (`internal/publish`) | A built-in TLS listener |
| Import, identification, review and publishing from the command line (`cmd/kura`) | |
| `kura serve`: REST API with OpenAPI, SSE, metrics, sessions and API keys, a job worker and scheduler | |
| Scan notifications to Silo after a publish (`internal/mediaserver`), tested against a fake only | |
| A `Dockerfile`, a reference Compose file and an Unraid template ([`deploy/`](deploy/README.md)) | |
| CI (`.github/workflows/ci.yml`, the same steps locally with `scripts/check.sh`), and release and nightly workflows that build a multi-architecture image and binaries | |
| A library laid out by franchise (one show per franchise, one season per AniDB anime), with names assigned once | |
| Metadata and artwork without an account: AniList and ani.zip, both on by default and each with a switch ([outbound services](docs/deployment.md#outbound-services)) | |

Nothing has been validated against a running Silo server. See [docs/development-status.md](docs/development-status.md) for the exact state, and [ROADMAP.md](ROADMAP.md) for what each phase must deliver.

## What Kura is

- An anime library manager whose identity model is AniDB: one library entry per AniDB anime, one episode per AniDB episode.
- An importer for an existing remote-mounted library, including one managed by Sonarr.
- A publisher of a symlink library that it owns and can rebuild from its database.
- Later: an acquisition engine for debrid and usenet backends.

## What Kura is not

- Not a general TV or movie manager. Anime films are AniDB entries and use the same code path as series.
- Not a media server, a FUSE filesystem or a download client.
- Not a Sonarr fork. No Sonarr, Seanime or other GPL code is imported.
- Not dependent on a language model at run time. Parsing and identification are deterministic.

## The idea in five points

1. **AniDB coordinates are identity.** An episode is `(aid, kind, number)`. Seasons exist only in presentations. See [docs/data-model.md](docs/data-model.md).
2. **Zero content reads.** Kura's media access goes through an interface with no open or read method. On a remote mount, reading a file downloads it. See [docs/remote-storage.md](docs/remote-storage.md).
3. **Identification is a claim with provenance.** Each match records its evidence and one of four tiers. Ambiguous files go to a review queue. Kura never picks silently between two real episodes. See [docs/identification.md](docs/identification.md).
4. **Kura owns the published library.** One stable symlink per episode, named with AniDB numbering and no release details. An upgrade retargets the same path atomically, so the media server keeps its file row and watch state. See [docs/silo-integration.md](docs/silo-integration.md).
5. **Mapping data is fetched, versioned and never hidden.** Community datasets are downloaded at run time and indexed in memory. Where two datasets disagree, the conflict is shown.

## Quick start (current CLI slice)

> Subject to change. The command line is being built. `kura --help` is authoritative; the commands below may not all exist yet.

```sh
# Go 1.26 is provided by the nix dev shell.
nix develop            # or: nix shell nixpkgs#go
make build             # writes bin/kura

bin/kura datasets update        # download Animap and Anime-Lists, record their hashes
bin/kura import …               # read an existing library with metadata calls only
bin/kura publish --dry-run      # show the symlink plan without changing anything
```

`make` also works from a plain shell without Go on `PATH`: the Makefile wraps each command in `nix shell`.

```sh
make test    # go test ./...
make vet
```

## Repository layout

| Path | Contents |
|---|---|
| `cmd/kura/` | The command-line entry point, including `serve` and `healthcheck`. |
| `internal/app/`, `internal/worker/`, `internal/api/`, `internal/mediaserver/` | Runtime wiring, the job worker, the HTTP server, the Silo scan client. Each has a README. |
| `api/openapi.yaml` | The API description, served at `/api/v1/openapi.yaml`. |
| `Dockerfile`, `compose.yaml` | Container image and an example deployment. See [docs/deployment.md](docs/deployment.md). |
| `internal/domain/` | Shared types: `EpisodeRef`, `Segment`, `Tier`. No dependencies. |
| `internal/parse/` | Deterministic release-name parser and its golden corpus. |
| `internal/mapping/` | Animap and Anime-Lists parsers, merge with authority ranks (Animap first), resolver. |
| `internal/fsmeta/` | Metadata-only filesystem interface, path mapping, mount probe, source lint. |
| `internal/publish/` | Plans and applies the symlink library with a crash-safe journal. |
| `internal/store/`, `datasets/`, `identify/`, `importer/`, `library/` | In progress. See the status document. |
| `docs/` | Design documents and ADRs. |
| `docs/research/` | The five source-level research reports. |
| `local/` | Ignored by Git. Private data for optional local tests. |

## Documentation

| Document | Subject |
|---|---|
| [AGENTS.md](AGENTS.md) | Invariants, conventions and commands for anyone changing the code. |
| [ROADMAP.md](ROADMAP.md) | Phases 0 to 6 with acceptance criteria. |
| [docs/development-status.md](docs/development-status.md) | What is done, what is in progress, what to do next. |
| [docs/research.md](docs/research.md) | Research synthesis, licensing table, open questions. |
| [docs/architecture.md](docs/architecture.md) | Components, data flow, jobs, failure model. |
| [docs/data-model.md](docs/data-model.md) | Entities, the segment model, overrides. |
| [docs/identification.md](docs/identification.md) | Evidence, tiers, the decision rule, review. |
| [docs/remote-storage.md](docs/remote-storage.md) | Analysis modes, enforcement, mount health, deletion rules. |
| [docs/silo-integration.md](docs/silo-integration.md) | Verified Silo behaviour and the integration design. |
| [docs/anidb.md](docs/anidb.md) | What an operator must do at AniDB before the AniDB features can be turned on, and the limits Kura keeps. |
| [docs/notifications.md](docs/notifications.md) | Outbound webhooks: the kinds of message, the `v1` payload and its signature, the Discord format, coalescing, retries and the delivery log. |
| [docs/anilist.md](docs/anilist.md) | Connecting an AniList account, the rule per list, who owns which field, what a sync can and cannot do, and the sequel and prequel suggestions. |
| [docs/security.md](docs/security.md) | Threats, controls that exist, controls that are planned. |
| [docs/deployment.md](docs/deployment.md) | Target deployment, mount propagation, path namespaces. |
| [docs/testing.md](docs/testing.md) | Test taxonomy, the content-read lint, fixture policy. |
| [docs/adr/](docs/adr/) | Architectural decision records. |
| [CHANGELOG.md](CHANGELOG.md), [CONTRIBUTING.md](CONTRIBUTING.md) | Changes and contribution rules. |

## Licence

Kura is licensed under the GNU Affero General Public License, version 3 only (`AGPL-3.0-only`). See [LICENSE](LICENSE) and [ADR 0009](docs/adr/0009-agpl-3.0-licence.md).

## Data sources and their licences

Kura does not ship third-party datasets. It downloads them into the user's own instance at run time.

| Source | Licence or terms | How Kura uses it |
|---|---|---|
| Anime-Lists `anime-list-master.xml` | None published | Downloaded at run time. Never vendored or redistributed. |
| Animap `animap.json` | Data ODbL-1.0, code Apache-2.0 | Downloaded at run time. |
| anime-offline-database (continuation) | ODbL-1.0 | Planned. Downloaded at run time. |
| AniDB | Registered client required; rate limits; data reported as CC BY-NC-SA (unverified) | Planned. Test fixtures shaped like AniDB data are synthetic. |
| TRaSH Guides anime group tiers | MIT | Planned default tier data, with the notice kept. |
| TRaSH Guides and Dumpstarr custom formats, as held by a Sonarr instance | TRaSH Guides: MIT. Dumpstarr: not checked | Read at run time from the user's own Sonarr when a quality profile is linked to it ([docs/quality.md](docs/quality.md#scoring-from-a-sonarr-profile)). Not shipped in the binary. A test fixture holds 32 such formats as one Sonarr instance returned them (`internal/testfakes/testdata/sonarr/`). |
| SeaDex | No published terms | Planned, optional. |

The full table, with evidence, is in [docs/research.md](docs/research.md#licensing).

## Web interface

The interface is in `web/`: React 19, TypeScript, Vite, TanStack Query and Router, Tailwind CSS v4, built with `pnpm` into `web/dist` and embedded in the binary. A binary built without it answers `/` with a placeholder page.

```sh
make web          # pnpm install and pnpm build in web/
make build        # the Go binary, with web/dist embedded

cd web
pnpm dev          # Vite on :5173, /api proxied to KURA_API (default http://127.0.0.1:8484)
pnpm typecheck && pnpm lint && pnpm test
pnpm e2e          # Playwright against a real, seeded server; see docs/testing.md
pnpm gen:api      # regenerate src/api/schema.d.ts from api/openapi.yaml
```

Screens: first-run setup and a wizard, sign-in, dashboard, library, anime detail, the review queue (keyboard driven, with link findings and match rules), mapping, activity and settings. It was tested in headless Chromium only, against the synthetic seed and a private real-library manifest. See [docs/development-status.md](docs/development-status.md) for what the API does not yet give it.
