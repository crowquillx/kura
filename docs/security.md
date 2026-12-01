# Security

Kura is pre-alpha. Since 2026-11-30 it has a network listener (`kura serve`), an authenticated API and one outbound integration. This page separates the controls that exist in code from those that are planned, so that nobody mistakes a plan for a protection.

Do not expose a pre-alpha build to a network you do not trust. `kura serve` listens on `127.0.0.1:8484` unless told otherwise, has no TLS listener, and until first-run setup is done lets the first caller create the administrator.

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
| Authentication on every route but five | `internal/api`, route table | `/health`, `/openapi.yaml`, `/setup/status`, `/setup` and `/auth/login` are public. Everything else needs a session or an API key; `/metrics` too unless `metrics.public` is set. A test walks the table and pins the number of public routes. |
| Password storage | `internal/api`; ADR 0011 | argon2id (46 MiB, 1 pass), PHC strings, random salt, constant-time comparison. At most four hashes at once. An unknown username costs a hash too. |
| Sessions | `internal/api`; `sessions` table | 256-bit random token; only its SHA-256 is stored. Cookie `HttpOnly`, `SameSite=Lax`, `Secure` when the request came over TLS or through a trusted proxy that says so. Ends after 24 h idle and 30 days absolute. Logout deletes the row. |
| API keys | `internal/api`; `api_keys` table | 256-bit random, shown once, stored as SHA-256, sent as `X-Api-Key`. Revocation is immediate. |
| CSRF | `internal/api`, `checkCSRF` | A cookie-authenticated request that changes state needs `Sec-Fetch-Site: same-origin` (or `none`), or an `Origin` whose host is this server's. One with neither header is refused. API-key requests are exempt. |
| Login rate limit | `internal/api` | 5 failed attempts per username and 20 per client address in 10 minutes, then `429`. |
| Trusted proxies | `kura serve --trusted-proxy` | `X-Forwarded-For` and `X-Forwarded-Proto` are believed only from the listed networks. Default: none. |
| Request limits and strict decoding | `internal/api` | 1 MiB bodies, 64 KiB headers, one JSON value, unknown fields refused, `Content-Type` checked. Header read timeout 10 s. |
| Input validation | `internal/api` handlers | Checked by hand in each handler: ranges, enumerations, clean absolute paths that are not `/` and exist. Sort keys and filters come from fixed lists; values reach SQL only as parameters. |
| Response headers | `internal/api` | `Cache-Control: no-store` on the API. `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, `X-Frame-Options: DENY`, and a Content-Security-Policy with `script-src 'self'` and `frame-ancestors 'none'` on everything. |
| Secrets write-only | `internal/app`, `internal/api` | The media-server API key is stored in `settings`, accepted by `PUT /settings/media-server`, and never returned: responses carry `api_key_set`. It is not a key of `GET /settings`. |
| Redacted logging | `internal/api`; `cmd/kura` | The request log holds the request ID, method, route pattern, path, status, duration, client address and user ID. It holds no header, cookie, query string or body. The logger also blanks any attribute whose key names a credential. Events name changed settings, never their values. A test searches the log and the event log for the session token, the password and the media-server key. |
| Errors without internals | `internal/api` | An unexpected error is logged with the request ID and answered as `internal` without its cause. |
| Outbound address guard | `internal/mediaserver` | Only `http` and `https`. Link-local addresses (`169.254.0.0/16`, `fe80::/10`) are always refused, on the address actually dialled. Redirects are not followed. No proxy from the environment. With `network.allow_private=false`, loopback and private ranges are refused too. |
| Non-root container | `Dockerfile` | Distroless image, UID 65532, no shell. The Compose example drops all capabilities and uses a read-only root filesystem. |

Known gaps in these controls, from the package READMEs:

- The source lint is syntactic and per package. It does not follow calls into other packages or see `cgo`, `mmap`, raw `syscall.Syscall` or third-party file APIs.
- The publisher assumes a single writer per root. Between its pre-check and the `rename` of a move or a sidecar, another process could create the destination, and `rename` would replace it.
- Sidecar content on disk is compared by size and stored checksum, not re-read. A file edited to the same size is not noticed.

Known gaps in the server, as built on 2026-11-30:

- **First-run setup is open.** Until an administrator exists, anyone who can reach the port can create one. `kura serve` warns when it listens on a non-loopback address in that state. There is no setup token.
- **No TLS listener.** The session cookie is sent in clear unless a TLS reverse proxy is in front and is listed in `--trusted-proxy` (otherwise the cookie is not even marked `Secure`).
- **No DNS-rebinding defence.** The `Host` header is not checked against an allow-list. A rebinding page gets no cookie, so it reaches only the public routes; that includes first-run setup on a loopback-only instance.
- **One administrator, one role.** No user management, no password change, no API-key scopes. Every API key has full access, so the "separate key for a Silo plugin" below is not yet possible in a meaningful way.
- **Rate-limit state is in memory.** It resets at restart, and behind a proxy that is not listed as trusted every client shares the proxy's address.
- **Request bodies are not validated against the OpenAPI schema.** Each handler validates by hand; the document and the handlers can disagree.
- **`network.allow_private` defaults to true.** An administrator who can change the media-server URL can make Kura send a `POST` with the stored key to any non-link-local address it can reach. The administrator is trusted; this matters if an account is taken over.
- **The CSRF rule has been exercised only by tests** that imitate a browser's headers. No browser has used it, because there is no web interface.
- **The media-server key is stored in clear** in the `settings` table, as every credential Kura will hold must be usable. The database file is the secret.

## Controls that are planned

Nothing in this section exists. Each item is a requirement from specification section 19 with the intended approach.

### Authentication and sessions

Built: see "Controls that exist". Still planned:

- A setup token, or another check, for first-run setup on a non-loopback address.
- More than one user, password change, rehash at login when the cost changes.
- Scoped API keys. The key a Silo plugin uses must be separate from an administrator's and limited to what the plugin needs.
- A `Host` allow-list.

### Request handling

Built: size limits, strict decoding, per-handler validation. Still planned:

- Validate every request body against the OpenAPI schema before it reaches a handler.
- Path parameters that name files are resolved through the stored roots, never joined from user input. (No route takes a file path as a path parameter today; storage-root and presentation paths arrive in bodies and are validated.)

### Secrets

- Credentials live in the database or a configuration file outside the repository, readable only by the Kura user. (Exists for the media-server key, in the `settings` table.)
- Secrets are redacted in logs, API responses, error messages and diagnostic bundles. A setting's value is write-only in the interface once saved. (Exists for the media-server key; there are no diagnostic bundles yet.)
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

The media-server client exists and is guarded as described under "Controls that exist" and in `internal/mediaserver/README.md`. The dataset downloader fetches fixed HTTPS URLs and refuses a redirect to `http`. The rest of this section is the plan for the clients that do not exist yet.

Backend, indexer, media-server and webhook URLs are configured by an administrator, and some URLs arrive inside indexer responses.

- Only `http` and `https`. Redirects are limited and re-checked.
- URLs taken from third-party responses (download links, artwork) are fetched only when they resolve to public addresses, unless an administrator has allow-listed the destination.
- Administrator-configured service URLs may be private, because self-hosted services usually are. They are still limited to the configured host and port.
- Timeouts and response size limits on every client. A descriptive User-Agent that names Kura and no user.

### Archives and manifests (Phase 3)

Kura does not unpack archives. File names in a torrent or NZB manifest are treated as data: they are never used to build a write path, and a name with a path separator or `..` is rejected where a basename is expected.

### Media-server integration (Phase 2)

- Kura holds a Silo admin API key in order to request scans. It is the most privileged secret Kura stores. Use a key with the narrowest scope Silo offers. (The client exists. It sends the key only to the configured base URL, as `Authorization: Bearer`, and does not follow redirects. Not validated against a live Silo.)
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

See [deployment.md](deployment.md). In short: run as a non-root user, mount the remote filesystem read-only into Kura where possible, give Kura write access only to its data directory and library root, do not run the container privileged, keep the port on loopback or behind a TLS reverse proxy, and do first-run setup before anything else can reach the port.

## Privacy

Kura sends data to third parties only for features the user enables: dataset downloads (plain file fetches, scheduled daily by `kura serve` unless `datasets.update_interval_hours` is 0), scan requests to the configured media server (directory paths of the published library), and later indexer searches, the external index lookup (which reveals an info hash), AniDB lookups (which are tied to the user's AniDB account), SeaDex and AniList. Each is listed with what it reveals when it is implemented. There is no telemetry.

## Reporting a vulnerability

Report privately through the repository host's private vulnerability reporting feature, not in a public issue. Include the version or commit, the configuration that matters, and steps to reproduce. Remove hostnames, tokens and account names from anything you attach.
