# Security

Kura is pre-alpha. It has no network listener, no authentication and no API yet. This page separates the controls that exist in code from those that are planned, so that nobody mistakes a plan for a protection.

Do not expose a pre-alpha build to a network you do not trust.

## What Kura handles

| Asset | Why it matters |
|---|---|
| Credentials for backends, indexers, the media server and (later) AniDB and AniList | They give access to paid accounts and to an admin API. |
| The remote mount | A stray `rmdir` or `unlink` there deletes content at the provider. |
| The published library | The media server trusts it. A wrong link exposes the wrong file. |
| The database | The source of truth for identity, ownership and overrides. |

## Untrusted input

Everything Kura did not write is untrusted: file and folder names on a mount, symlink targets, dataset rows, indexer responses, torrent and NZB manifests, and replies from third-party APIs.

## Controls that exist

| Control | Where | What it does |
|---|---|---|
| No content access | `internal/fsmeta` | `FS` has no open or read method. A source lint rejects content I/O and process execution (`exec.Command`) in non-test code. |
| Root confinement for reads | `fsmeta.OSFS` with `OSOptions.Root` | Refuses paths outside the configured root. |
| Root confinement for writes | `internal/publish` | Every mutation goes through one guarded type. A path must be clean and relative, lie strictly inside the library root and outside every allowed target prefix. Changes are made through an `os.Root` handle, so the kernel also refuses a path that resolves outside the root. |
| Symlink safety | `internal/publish` | Every parent of a changed path must be a real directory. A symlinked parent is refused even when it points inside the root. Kura never follows a link to delete something. |
| Target allow-list | `internal/publish` | A link target must be clean, absolute and under an allowed prefix. |
| Path traversal | `fsmeta.PathMap`; `internal/publish` | Relative paths and any `..` component are rejected. Reserved name prefixes are rejected. |
| Owned-only mutation | `internal/publish` | Only entries in Kura's manifest are changed. Foreign entries are reported and left alone. Identity is re-checked before each removal. |
| Mass-removal gate | `internal/publish` | A plan that removes more than a fifth of the owned links is refused unless forced. |
| Fail-closed mount health | `fsmeta.MountProbe` | The zero value is not healthy. Anything other than `healthy` withholds destructive work. |
| Bounded blocking | `fsmeta.OSFS` | Per-call timeout and a cap on calls stuck on a hung mount. |
| Hardened parsers | `internal/parse`, `internal/mapping` | Fuzz-tested. Malformed dataset rows become warnings, not panics. Numbers above 1,000,000 are treated as malformed. |
| Append-only audit log | `events` table | Triggers refuse `UPDATE` and `DELETE`. |
| No secrets in the repository | `.gitignore`; review | `local/` and database files are ignored. Fixtures are synthetic. |

Known gaps in these controls, from the package READMEs:

- The source lint is syntactic and per package. It does not follow calls into other packages or see `cgo`, `mmap`, raw `syscall.Syscall` or third-party file APIs.
- The publisher assumes a single writer per root. Between its pre-check and the `rename` of a move or a sidecar, another process could create the destination, and `rename` would replace it.
- Sidecar content on disk is compared by size and stored checksum, not re-read. A file edited to the same size is not noticed.

## Controls that are planned

Nothing in this section exists. Each item is a requirement from specification section 19 with the intended approach.

### Authentication and sessions (Phase 1)

- Authentication is required by default. There is no unauthenticated mode on a non-loopback address.
- Passwords are stored with a memory-hard password hash. The algorithm and parameters need an ADR, because the choice may add a dependency.
- Sessions use random, server-side tokens in `HttpOnly`, `SameSite` cookies, with expiry and revocation.
- API keys are stored hashed, shown once, and scoped. The key a Silo plugin uses is separate from an administrator's.
- State-changing requests from a browser carry CSRF protection.
- Login and API endpoints are rate limited.

### Request handling (Phase 1)

- Every request body is validated against the OpenAPI schema before it reaches a handler.
- Path parameters that name files are resolved through the stored roots, never joined from user input.

### Secrets

- Credentials live in the database or a configuration file outside the repository, readable only by the Kura user.
- Secrets are redacted in logs, API responses, error messages and diagnostic bundles. A setting's value is write-only in the interface once saved.
- Signed playback URLs and provider tokens are never logged.

Backend-specific points found in research (`research/acquisition-and-storage.md`, sections 1 to 3):

| Finding | Kura's rule |
|---|---|
| Decypharr's `SID` cookie contains the password in recoverable form. | Send `Authorization: Bearer <token>` on every request. Do not call `/auth/login`. |
| Decypharr's SABnzbd `get_config` returns usenet provider usernames and passwords in clear text. | Do not call it unless needed. Never log or store its response. |
| Decypharr's Hearsay feature publishes cache hits and misses to a peer network by default. | Tell operators about `hearsay.publish` and `hearsay.participate` in the setup guide. |
| With Decypharr's `use_auth` off, every request passes. | The setup guide requires `use_auth` on. |
| Decypharr's `/api/browse/download` and `/webdav` routes stream content. | Kura never calls them. |
| `torrents/setCategory` appears to move every queued entry regardless of the hashes given. | Kura never calls it. |

### Outbound requests and SSRF (Phases 2 and 3)

Backend, indexer, media-server and webhook URLs are configured by an administrator, and some URLs arrive inside indexer responses.

- Only `http` and `https`. Redirects are limited and re-checked.
- URLs taken from third-party responses (download links, artwork) are fetched only when they resolve to public addresses, unless an administrator has allow-listed the destination.
- Administrator-configured service URLs may be private, because self-hosted services usually are. They are still limited to the configured host and port.
- Timeouts and response size limits on every client. A descriptive User-Agent that names Kura and no user.

### Archives and manifests (Phase 3)

Kura does not unpack archives. File names in a torrent or NZB manifest are treated as data: they are never used to build a write path, and a name with a path separator or `..` is rejected where a basename is expected.

### Media-server integration (Phase 2)

- Kura holds a Silo admin API key in order to request scans. It is the most privileged secret Kura stores. Use a key with the narrowest scope Silo offers.
- A Silo plugin is a native binary that runs as the Silo OS user with no filesystem or network sandbox (`research/silo.md`, section 1). Kura's plugin is therefore limited to metadata capabilities and performs no file operations (ADR 0008).
- The plugin authenticates to Kura with its own API key over a versioned API.
- Webhooks out of Kura are signed, and carry an event ID for idempotency.

### Supply chain (Phase 5)

- Standard library first; every dependency needs an ADR with its licence.
- Dependency vulnerability scanning and `go vet` in CI.
- Release artefacts with checksums. Container images that run as a non-root user.

### Backup and restore (Phase 5)

A backup must contain the database (which holds overrides, match rules, ownership and presentation settings) and the configuration. The published library is not backed up: it is rebuilt from the database. Raw dataset files can be downloaded again. Backups contain credentials and must be protected accordingly.

## Deployment hardening

See [deployment.md](deployment.md). In short: run as a non-root user, mount the remote filesystem read-only into Kura where possible, give Kura write access only to its data directory and library root, and do not run the container privileged.

## Privacy

Kura sends data to third parties only for features the user enables: dataset downloads (plain file fetches), and later indexer searches, the external index lookup (which reveals an info hash), AniDB lookups (which are tied to the user's AniDB account), SeaDex and AniList. Each is listed with what it reveals when it is implemented. There is no telemetry.

## Reporting a vulnerability

Report privately through the repository host's private vulnerability reporting feature, not in a public issue. Include the version or commit, the configuration that matters, and steps to reproduce. Remove hostnames, tokens and account names from anything you attach.
