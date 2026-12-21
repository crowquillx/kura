# Contributing

Kura is pre-alpha. Interfaces and the command line change without notice.

## Before you start

1. Read [docs/invariants.md](docs/invariants.md). The invariants and the "Never" list apply to every contribution.
2. Read [docs/development-status.md](docs/development-status.md) to see what is in progress.
3. For anything larger than a fix, open an issue first and describe the change.

## Setup

```sh
nix develop      # Go, sqlc, golangci-lint, govulncheck, Node, pnpm, sqlite, actionlint, shellcheck
make build       # bin/kura
make test
make vet
make dev         # build the interface and the binary, serve from a temporary data directory
```

Without the dev shell, `make` and the scripts wrap each tool in `nix shell`.

## Before you push

```sh
make check                           # everything CI runs: scripts/check.sh
make check ARGS="--skip e2e,docker"  # the quick part
make check ARGS="web"                # one group: meta, go, web, e2e, docker
```

| Command | What it does |
|---|---|
| `make lint` | `golangci-lint run` with `.golangci.yml` |
| `make race` | `go test -race ./...` |
| `make image` | Builds the container image as `kura:local` |
| `make smoke` | Builds the image, starts it, checks health, `/` and its headers, stops it |
| `make image-multiarch` | Builds for `linux/amd64` and `linux/arm64`; nothing is pushed |

CI (`.github/workflows/ci.yml`) runs the same steps; [docs/testing.md](docs/testing.md#continuous-integration) lists them. Three of its checks are about generated or derived files and fail when one was forgotten:

- `sqlc diff`: after changing a migration or a query, run `make generate` and commit `internal/store/db`.
- `gen:api` drift: after changing `api/openapi.yaml`, run `pnpm gen:api` in `web/` and commit `web/src/api/schema.d.ts`.
- `go mod tidy -diff`: after changing imports, run `go mod tidy`.

A linter exclusion goes into `.golangci.yml` with its reason beside it, not into the code as a bare `//nolint`.

## Releases

A release is a tag `vX.Y.Z` on `main` whose version has a section in `CHANGELOG.md`; the workflow does the rest. The steps are in [docs/deployment.md](docs/deployment.md#releases-and-published-images). Dependabot opens grouped update pull requests on Mondays for Go modules, the web packages, the base images (except a new Node major, which is moved to by hand) and the workflow actions; a Go dependency that is new, as opposed to updated, still needs an ADR.

## Rules

- **Licence.** Contributions are accepted under `AGPL-3.0-only`. Do not copy or port code from GPL projects (Sonarr, Seanime, habari, Riven, Scryer, seadexarr). Code under MIT, Apache-2.0 or MPL-2.0 may be reused with its notice, and needs an ADR if it adds a dependency.
- **No content reads.** Media is reached only through `fsmeta.FS`. A package that touches the filesystem needs a test that calls `fsmeta.AssertNoContentReads`.
- **No private data.** No secrets, hostnames, IP addresses or personal names anywhere in the repository.
- **Fixtures.** Data shaped like AniDB records is synthetic, with made-up IDs. Release names are fine. Do not commit a mapping dataset. See [docs/testing.md](docs/testing.md).
- **Tests.** New behaviour comes with tests. Parser changes come with corpus cases. Tests do not use the network.
- **Dependencies.** Standard library first. A new dependency needs an ADR.
- **Documents.** Update `docs/development-status.md` and `CHANGELOG.md` in the same commit as a behaviour change. A significant decision needs an ADR.

## Commits and pull requests

- One logical change per commit, with a scoped imperative subject: `mapping: keep stepped rows whole in Merge`.
- The tree builds and `make test` passes at every commit; `make check` passes before a push.
- Say in the description what you tested and how. If you could not test against a live service, say so.

## Reporting problems

For a wrong identification, include the file's library-relative path, the symlink target's path if there is one, and the evidence Kura showed. Remove hostnames, tokens and account names first.

For a security problem, see [docs/security.md](docs/security.md).
