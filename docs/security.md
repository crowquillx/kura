# Security

Kura is pre-alpha. Since 2026-11-30 it has a network listener (`kura serve`), an authenticated API and several outbound integrations (listed in [deployment.md](deployment.md#outbound-services)). This page separates the controls that exist in code from those that are planned, so that nobody mistakes a plan for a protection.

Kura is meant for a home network, never the internet. Since 2026-12-03 its defaults favour use from that network over hardening ([ADR 0025](adr/0025-home-network-security-defaults.md)): no Host check unless `--allowed-host` is given, a CSRF check that refuses only what a browser reports as cross-site, any non-empty password, sessions of 90 days idle, and first-run setup without a token from the local network. Do not expose it to a network you do not trust; if you must, set `--allowed-host` and `--base-url`, choose a long password, and put an authenticating reverse proxy in front. `kura serve` listens on `127.0.0.1:8484` unless told otherwise and has no TLS listener.

## What Kura handles

| Asset | Why it matters |
|---|---|
| Credentials for backends, indexers, the media server, AniDB and (later) AniList | They give access to paid accounts and to an admin API. |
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
| Mass-removal gate | `internal/publish` | When a plan removes more than a fifth of the owned links, its removals are refused unless forced; the rest of the plan is applied and the refusal is reported (`publish.removals_refused`). A conversion refuses the whole plan. |
| Fail-closed mount health | `fsmeta.MountProbe` | The zero value is not healthy. Anything other than `healthy` withholds destructive work. |
| Bounded blocking | `fsmeta.OSFS` | Per-call timeout and a cap on calls stuck on a hung mount. |
| Hardened parsers | `internal/parse`, `internal/mapping` | Fuzz-tested. Malformed dataset rows become warnings, not panics. Numbers above 1,000,000 are treated as malformed. |
| Append-only audit log with retention | `events` table, `events_retention` | A trigger refuses `UPDATE`. `DELETE` is refused for every event at or above the retention mark; only the `prune` job raises the mark (events older than `retention.events_days`, default 90; 0 keeps all), and the mark only rises. The mark records how far the log has been cut. |
| No secrets in the repository | `.gitignore`; review | `local/` and database files are ignored. Fixtures are synthetic. |
| Authentication on every route but five | `internal/api`, route table | `/health`, `/openapi.yaml`, `/setup/status`, `/setup` and `/auth/login` are public. Everything else needs a session or an API key; `/metrics` too unless `metrics.public` is set. A test walks the table and pins the number of public routes. |
| Host allow-list (DNS rebinding) | `internal/api/hosts.go`; `kura serve --allowed-host` | **Off unless `--allowed-host` is given** (ADR 0025). With it, every request, API and web interface alike, is refused with `421` unless its `Host` is a loopback name or address, the listen address, the host of `--base-url`, or an `--allowed-host`. See "DNS rebinding" below. |
| Setup token | `kura serve`; `internal/api` | While no user exists, each start makes a 192-bit random one-time token, logs it and writes it to `<data dir>/setup-token` (mode 0600, created with `O_EXCL` after removing any old file). `POST /setup` needs it only when the request comes from outside the local network (ADR 0025). Compared in constant time; 20 wrong tokens per client address in 10 minutes, then `429`. The file is removed when the administrator exists. |
| Password rules and change | `internal/api`, `passwordProblem`, `POST /auth/password` | Not empty, at most 1024 bytes (ADR 0025: the owner decides on a home network). A change needs the current password (5 wrong tries per user in 10 minutes, then `429`) and deletes every other session of the user. |
| Password storage | `internal/api`; ADR 0011 | argon2id (46 MiB, 1 pass), PHC strings, random salt, constant-time comparison. At most four hashes at once. An unknown username costs a hash too. |
| Sessions | `internal/api`; `sessions` table | 256-bit random token; only its SHA-256 is stored. Cookie `HttpOnly`, `SameSite=Lax`, `Secure` when the request came over TLS or through a trusted proxy that says so. Ends after 90 days idle and 365 days absolute (ADR 0025). Logout deletes the row. |
| API keys | `internal/api`; `api_keys` table | 256-bit random, shown once, stored as SHA-256, sent as `X-Api-Key`. Revocation is immediate. Made by `store.CreateAPIKey`, from `POST /auth/api-keys` and from `kura apikey create` alike. |
| System API keys | `kura apikey create\|list\|revoke`; `api_keys.user_id` NULL (migration `0017`) | A key made on the command line belongs to no user, so one can exist before the administrator does. Making one needs write access to the data directory, which already gives everything. The key is printed once on standard output; no log and no event holds it. Scopes hold it like any key. A request with it is the user `system` (ID 0): it cannot change a password (`403 no_user`), and through the API it lists and revokes system keys only. The administrator lists and revokes system keys beside their own. `kura apikey list` and `revoke` reach every key. `TestAPIKeyCLI` (a running `kura serve`, no account), `TestSystemAPIKey`. |
| API key scopes | `internal/api` (`Route.Scopes`, `scopeAllows`); `api_keys.scopes` | A key may be limited to scopes when it is created; the list cannot be changed afterwards. Three scopes exist. `read:mapping`: `GET /episodes/resolve`, `GET /mapping/lookup`, `GET /presentations/resolve-episode`, `GET /presentations/{id}/shows` and `GET /health`. `sonarr_compat`: the Sonarr-compatible API under `/api/v3` ([ADR 0027](adr/0027-sonarr-compatible-request-api.md)), which takes no other key and no session, and is the only place where a key is read from a query parameter (`apikey`, as Seerr sends it). `read:calendar`: `GET /calendar` and `GET /calendar.ics`; `GET /calendar.ics` also reads a key from the address (`?api_key=`), and accepts there only a key whose single scope is `read:calendar`, because an address ends up in a calendar application's settings and history. The access log records the path, never the query. A scoped key is answered `403 insufficient_scope` on every other route, public routes included, before the handler runs. A key without scopes has full access, as every key had before scopes. Stored scopes that cannot be read limit a key to nothing. `TestScopedKeyRouteTable` walks the route table with a scoped key and pins the list of routes in the scope. |
| CSRF | `internal/api`, `checkCSRF` | A cookie-authenticated request that changes state is refused when `Sec-Fetch-Site` is `cross-site`, or, without that header, when `Origin` names a public host other than this server's (`Host`, `X-Forwarded-Host`, `--base-url`, an `--allowed-host`); a local name or address always passes, and scheme and port are ignored. One with neither header, or with `Origin: null` and no `Sec-Fetch-Site`, passes. The cookie is `SameSite=Lax`. API-key requests are exempt. ADR 0025. |
| Login rate limit | `internal/api` | 5 failed attempts per username and 20 per client address in 10 minutes, then `429`. |
| Manual decisions are final | `internal/importer`, `persist` | An automatic result is written only after the asset's current identification was read again inside the same write transaction; a manual one is never replaced, also by a run that started before the person decided. |
| Trusted proxies | `kura serve --trusted-proxy` | `X-Forwarded-For` and `X-Forwarded-Proto` are believed only from the listed networks. Default: none. |
| Request limits and strict decoding | `internal/api` | 1 MiB bodies, 64 KiB headers, one JSON value, unknown fields refused, `Content-Type` checked. Header read timeout 10 s. |
| Input validation | `internal/api` handlers | Checked by hand in each handler: ranges, enumerations, clean absolute paths that are not `/` and exist. Sort keys and filters come from fixed lists; values reach SQL only as parameters. |
| Response headers | `internal/api` | `Cache-Control: no-store` on the API. `X-Content-Type-Options: nosniff`, `Referrer-Policy: same-origin` (not `no-referrer`: under it a browser sends `Origin: null` with the interface's own requests, [ADR 0025](adr/0025-home-network-security-defaults.md)), `X-Frame-Options: DENY`, and a Content-Security-Policy with `script-src 'self'` and `frame-ancestors 'none'` on everything. |
| Secrets write-only | `internal/app`, `internal/api` | The media-server API key is stored in `settings`, accepted by `PUT /settings/media-server`, and never returned: responses carry `api_key_set`. It is not a key of `GET /settings`. |
| Redacted logging | `internal/api`; `cmd/kura` | The request log holds the request ID, method, route pattern, path, status, duration, client address and user ID. It holds no header, cookie, query string or body. The logger also blanks any attribute whose key names a credential. Events name changed settings, never their values. A test searches the log and the event log for the session token, the password and the media-server key. |
| Errors without internals | `internal/api` | An unexpected error is logged with the request ID and answered as `internal` without its cause. |
| Outbound address guard | `internal/mediaserver` | Only `http` and `https`. Link-local addresses (`169.254.0.0/16`, `fe80::/10`) are always refused, on the address actually dialled. Redirects are not followed. No proxy from the environment. With `network.allow_private=false`, loopback and private ranges are refused too. |
| Non-root container | `Dockerfile` | Distroless image, UID 65532, no shell. The Compose example drops all capabilities and uses a read-only root filesystem. |

Known gaps in these controls, from the package READMEs:

- The source lint is syntactic and per package. It does not follow calls into other packages or see `cgo`, `mmap`, raw `syscall.Syscall` or third-party file APIs.
- The publisher assumes a single writer per root. Between its pre-check and the `rename` of a move or a sidecar, another process could create the destination, and `rename` would replace it.
- Sidecar content on disk is compared by size and stored checksum, not re-read. A file edited to the same size is not noticed.

### First-run setup

Until an administrator exists, `POST /setup` creates one. Who may call it:

- **A request from this machine or the local network**, with nothing else (ADR 0025). The client address must be loopback, private (RFC 1918, RFC 4193), link-local or carrier-grade NAT (`100.64.0.0/10`, Tailscale): the peer address, or the address a configured trusted proxy reports. A request that a proxy which is not trusted passed on is judged by the first address of its `X-Forwarded-For`; with another forwarding header and no `X-Forwarded-For` it counts as remote.
- **Any other request**, only with the setup token: body field `setup_token` or header `X-Setup-Token`.

The token is proof of being able to read the server's log or its data directory. It is made anew at every start while no user exists, so an old log line is useless after a restart. It is logged on purpose, once, at warning level, under the attribute `setup_code`; it is the one credential Kura writes to its log, and it stops working when the administrator is created. In a container, requests through a published port arrive from the bridge address, which is private, so setup needs no token there either.

What this leaves open: anyone on the local network can complete setup first. Kura trusts the network it runs on; finish setup right after the first start.

### DNS rebinding

A page on any site can make a browser send requests to a name the attacker controls and then point that name at Kura's address. The browser treats the result as the attacker's own origin, so the same-origin policy does not protect a server that listens on loopback or on a home network. Such a request carries the attacker's name in `Host`, and Kura refuses it.

| `Host` value | Accepted |
|---|---|
| `localhost`, a name under `.localhost`, `127.0.0.0/8`, `::1` | Always |
| The address in `--listen`, when it is a specific address | Always |
| Any IP address literal | Only when `--listen` is a wildcard address (`0.0.0.0`, `[::]`, or no host): the listen address then stands for every address of the machine. An address literal cannot be rebound, because the page's origin would be that address. |
| The host of `--base-url` | Always |
| Each `--allowed-host` (or `KURA_ALLOWED_HOSTS`), compared without case, port ignored | Always |
| Anything else | `421 Misdirected Request`, code `misdirected_request` |

Since ADR 0025 the check is off unless `--allowed-host` is given, and the table applies only then. `--allowed-host '*'` turns it off explicitly; do that only behind a reverse proxy that enforces its own host names. A reverse proxy that passes the public `Host` through needs that name in `--allowed-host` or `--base-url`. The CSRF rule is a separate, second control: it protects cookie-authenticated writes and does not cover the public routes or reads, which is what the Host check adds.

Known gaps in the server, as built on 2026-11-30:

- **No TLS listener.** The session cookie is sent in clear unless a TLS reverse proxy is in front and is listed in `--trusted-proxy` (otherwise the cookie is not even marked `Secure`).
- **One administrator, one role.** No user management. Three API-key scopes exist (`read:mapping`, for a media-server plugin; `read:calendar`, for a calendar subscription; `sonarr_compat`, for a request manager, which can create, switch off and delete only the monitors it made); every key without a scope has full access. A password change ends the other sessions and does not revoke API keys.
- **Any non-empty password is accepted** (ADR 0025), and there is no list of common passwords.
- **No rehash at login** when the argon2 cost changes; a hash is renewed only by a password change.
- **The Host check and the setup token have been exercised only by tests**, like the CSRF rule: no browser and no real reverse proxy has gone through them.
- **Rate-limit state is in memory.** It resets at restart, and behind a proxy that is not listed as trusted every client shares the proxy's address.
- **Request bodies are not validated against the OpenAPI schema.** Each handler validates by hand; the document and the handlers can disagree.
- **`network.allow_private` defaults to true.** An administrator who can change the media-server URL can make Kura send a `POST` with the stored key to any non-link-local address it can reach. The administrator is trusted; this matters if an account is taken over.
- **The CSRF rule has been exercised only by tests** that imitate a browser's headers. No browser has used it, because there is no web interface.
- **Stored secrets are encrypted since 2026-12-01, with a key that by default sits beside the database.** See "Secrets at rest". Someone who can read the whole data directory reads the secrets; someone who has only the database, or a backup made without `--with-key`, does not.

### Compressed answers

Kura compresses the web interface's text files and its larger JSON answers (`internal/api/compress.go`). An answer that is both encrypted and compressed can leak through its length (the BREACH attack): text that repeats a part of a secret in the same answer makes it shorter. The attack needs all four of these:

1. The attacker sees the length of the answers on their way. Kura has no TLS listener, so whoever sees plain HTTP reads the content anyway; the question arises behind a TLS proxy.
2. The attacker makes a signed-in browser repeat a request. The `SameSite=Lax` cookie goes with a top-level navigation, so this is possible for a GET.
3. The attacker puts text of their choice into the answer, through the request or through stored data such as a release title in an indexer's feed.
4. The same answer holds a secret.

Kura removes the fourth. Every GET route was read for it on 2026-12-24:

| Routes | What they hold | Compressed |
|---|---|---|
| Those that repeat or match text from the request: `/catalog/search`, `/identifications/{id}/candidates` (`query`), lists with `q`, the lookups of the Sonarr- and Radarr-compatible APIs | Titles, IDs, paths inside the library. No credential; the key a client sends in the address is not repeated | Yes |
| `/acquisitions/{id}` (`info_url`), `/blocklist` (`key`) | An indexer's own link or identifier, in which a badly behaved indexer puts its API key, beside titles the indexer's feed supplies | Never |
| `/settings` and below, `/auth/me`, `/auth/api-keys`, `/setup/status`, `/indexers`, `/backends`, `/arr-sources`, `/webhooks` and below | Facts about credentials: `api_key_set`, a key's prefix, a user name, base URLs. No secret today; left out so that a mistake there does not become a leak through the length | Never |
| `/events/stream`, `/backups/{name}` | A stream; an archive | Never |
| Everything else | No credential | Yes |

Kura has no CSRF token that could leak: the check reads `Sec-Fetch-Site` and `Origin`. The session token travels only in headers, which are not compressed. A new API key and a generated webhook secret are answers to a POST, and only a GET's `200` is compressed, so errors, which can repeat input, are not either. `TestUncompressedRoutes` pins the list and refuses a compressed route under these prefixes; `TestCompressedAnswersAreTheSame` looks for the stored secrets in every compressed answer.

A reverse proxy that compresses leaves Kura's compressed answers alone and may compress the routes above on its own. They hold no secret of Kura's; to be strict about an indexer that leaks its key, turn compression off for `/api/` at the proxy.

## Controls that are planned

Nothing in this section exists. Each item is a requirement from specification section 19 with the intended approach.

### Authentication and sessions

Built: see "Controls that exist". Still planned:

- More than one user, rehash at login when the cost changes, a check against a list of common passwords.
- More API-key scopes. The key a Silo plugin uses can be limited to `read:mapping` (built, see "Controls that exist"); a key for a script that only publishes or only reads the library cannot be limited yet.

### Request handling

Built: size limits, strict decoding, per-handler validation. Still planned:

- Validate every request body against the OpenAPI schema before it reaches a handler.
- Path parameters that name files are resolved through the stored roots, never joined from user input. (No route takes a file path as a path parameter today; storage-root and presentation paths arrive in bodies and are validated.)

### Secrets

- Credentials live in the database or a configuration file outside the repository, readable only by the Kura user. (Exists for the media-server key, in the `settings` table.)
- Secrets are redacted in logs, API responses, error messages and diagnostic bundles. A setting's value is write-only in the interface once saved. (Exists for the media-server key; there are no diagnostic bundles yet.)
- Signed playback URLs and provider tokens are never logged.

Since 2026-11-30 the acquisition engine holds more secrets. What exists:

| Secret | Stored | Leaves the server |
|---|---|---|
| An indexer's API key (`indexers.api_key`) | Encrypted, in the database (see "Secrets at rest") | Never. The API returns `api_key_set`. A change without the key keeps it. |
| A backend's token, key or password (`backends.secret`) | Encrypted, in the database | Never. The API returns `secret_set`. |
| A release's download URL (`acquisitions.candidates`) | Encrypted, per candidate. A Prowlarr download link carries the Prowlarr API key | Never by Kura's API, log or events. It is sent to the backend that fetches it, which is what the link is for. The Go field is tagged `json:"-"`; the acquisition detail lists candidates without it. |
| A magnet link | Encrypted, with the candidate | Not returned either; the info hash is. |
| A webhook's URL, signing secret or service token, and recipient (`webhooks.url`, `webhooks.secret`, `webhooks.recipient`) | Encrypted, in the database | The URL is where messages go; it is returned by nothing (the API shows its host). The secret is returned once, when Kura generated it. A push service's token (ntfy, Gotify, Pushover, Telegram) and its recipient (a Pushover user key, a Telegram chat) are never returned. |
| A Sonarr instance's API key (`arr_sources.api_key`), since 2026-12-01 | Encrypted, in the database (use `arr.api_key`) | To that instance only, in the `X-Api-Key` header, never in the URL. The API returns `api_key_set`. The command line reads it from a file or standard input. A profile's `arr.source` holds the instance's name and URL, not the key. |
| The AniList client secret and account token (setting `anilist`) | Encrypted, in the `settings` table | To AniList only: the secret in the token exchange, the token as a bearer header. The API returns `client_secret_set` and `connected`. |

| The AniDB account password (setting `anidb`, field `password`) | Encrypted, in the `settings` table | Never by Kura's API, log or events: the API returns `password_set`. **It is sent to AniDB over UDP in clear** (see "AniDB credentials"). |

- The HTTP client every outbound integration uses (`internal/netguard`) removes the URL from transport errors. Go's client puts the full URL, query included, into its error text, and an indexer's key is in the query.
- Events carry names and IDs, never a key or a URL. The end-to-end tests search the log and the event log for every secret they configured.
- The database file is the secret. Its permissions and its backup are the operator's.

Backend-specific points found in research (`research/acquisition-and-storage.md`, sections 1 to 3):

| Finding | Kura's rule |
|---|---|
| Decypharr's `SID` cookie contains the password in recoverable form. | Send `Authorization: Bearer <token>` on every request. Do not call `/auth/login`. |
| Decypharr's SABnzbd `get_config` returns usenet provider usernames and passwords in clear text. | Kura never calls `get_config` or `config`. The adapter refuses to send them, and the tests count the calls. |
| Decypharr's Hearsay feature publishes cache hits and misses to a peer network by default. | Tell operators about `hearsay.publish` and `hearsay.participate` in the setup guide. |
| With Decypharr's `use_auth` off, every request passes. | The setup guide requires `use_auth` on. |
| Decypharr's `/api/browse/download` and `/webdav` routes stream content. | Kura never calls them. |
| `torrents/setCategory` appears to move every queued entry regardless of the hashes given. | Kura never calls it. |

### Secrets at rest

Added on 2026-12-01 (`internal/secretbox`, `internal/app` `secrets.go`).

- **What is encrypted.** Indexer keys, backend secrets, the keys of registered Sonarr instances, the media-server key, the AniDB password, and the magnet and download URL of every candidate stored with an acquisition. Each value is sealed with AES-256-GCM from Go's standard library under a random 256-bit data key, with a random nonce and the value's use as authenticated data. The data key is stored in the database wrapped with the key of the key file.
- **The key file.** `<data>/secret.key`, 64 hexadecimal digits, mode 0600, created at the first start. `KURA_SECRET_KEY_FILE` puts it somewhere else, which is what makes the split real: on another volume, in a secret mount, or anywhere a copy of the data directory does not carry it.
- **Existing installations.** At every start Kura encrypts whatever it still finds in clear. It is idempotent. The first start after the upgrade is the migration; it writes the event `secrets.sealed`.
- **What it protects.** A copy of the database alone: a backup made without the key, a database file attached to a bug report, a snapshot of the volume the database is on when the key is elsewhere. **What it does not protect:** a host where an attacker reads the whole data directory, the process memory, or a backup made with `--with-key`. With the default layout the key and the database are in the same directory.
- **A backup contains ciphertext, and the key is not in it** unless `kura backup --with-key` is used. A scheduled backup, and one made or downloaded through the API, never holds the key. A restore without the key leaves the secrets *locked*: Kura starts, reads them as not set, logs it once per use, shows `secrets: locked` on the dashboard and in `kura secrets status`, and refuses to store a new secret (`409 secrets_locked`) rather than store it in clear. Putting the original `secret.key` back unlocks everything. `kura secrets reset --yes` is for when the key is gone: it removes every sealed value so that the secrets can be entered again.
- **Not encrypted.** Password hashes (argon2id), session and API-key hashes (SHA-256): they are not reversible to begin with. A candidate's `guid` and `info_url`, which the interface shows: an indexer that puts a key into those leaks it as before. Titles, paths, events and jobs.
- **Redaction is unchanged.** No secret is returned, logged or put into an event; the tests that search responses, the log and the event log for every secret still run, and `TestSecretsAtRest` searches the database rows as well.
- **Not done.** No key rotation command (the envelope allows it: re-wrap one value). The key is not derived from a passphrase and is not held in a keyring or a hardware module. Whether the key file's permissions survive a volume mount in a container is the operator's to check.

### AniDB credentials

Added on 2026-11-30 with `internal/anidb`. Not validated against AniDB.

- **What is stored.** The AniDB user name and password, and the two registered client names and versions, under the settings key `anidb`. Since 2026-12-01 the password is encrypted like every stored secret (see "Secrets at rest"); the user name is not. Since 2026-11-30 Kura sets `kura.db` and its `-wal` and `-shm` files to mode 0600 at every start (`internal/app`, `Open`), so other users of the machine cannot read them; the poster cache is created with 0750. That is the whole protection: root, anyone who can become the Kura user, and every backup of the file can read the password. The data directory itself is created with 0755 and is the operator's to restrict.
- **Write-only.** `PUT /api/v1/settings/anidb` accepts the password; `GET` returns `password_set`. An update without it keeps it; `clear_password` removes it. The key is not part of `GET /api/v1/settings`.
- **Never logged.** No log line, event or error holds the password or the session key. The UDP client's errors name the command and never its parameters. `TestAniDBThroughTheAPI` and `TestAniDBSettings` search the log and the event log for the password, also in its escaped forms.
- **Sent in clear.** The UDP API's `AUTH` carries the user name and the password unencrypted, and every later packet carries the session key. The API has an optional encryption (`ENCRYPT`) that Kura does not implement. Anyone on the network path between Kura and AniDB can read them. Use a password that is used nowhere else.
- **The HTTP API is plain HTTP** (port 9001). It carries the client name and the anime ID, no account detail.
- **Outbound guard.** The HTTP client and the image client are built on `internal/netguard`; the UDP client checks the resolved address with the same rule before it opens its socket. Redirects are not followed.
- **Untrusted replies.** A UDP reply is accepted only from the server's address and port and only with the tag of the packet it answers. Replies are size-capped (4 KiB per packet, 16 MiB per HTTP document, 4 MiB per image) and parsed by fuzz-tested code. A picture name from AniDB becomes part of a URL and of a cache path, so only a plain file name with an image extension is accepted; an image is accepted by its content, not by its name or its `Content-Type` alone.
- **A wrong password is sent once.** A refused login puts the channel into a back-off that a configuration change lifts, so Kura does not hammer AniDB with a bad credential.

### Metadata from AniList and ani.zip, and their images

Added on 2026-11-30. On by default; see [deployment.md](deployment.md#outbound-services) for what is sent and how to switch each off.

- **No credential is involved.** Both services are asked without an account, a key or a cookie.
- **Their replies are untrusted.** The AniList and ani.zip clients cap a reply (4 MiB and 8 MiB), parse it with `encoding/json` into fixed shapes, and treat every string in it as data: a description has its HTML removed (`library.StripHTML`) and is then escaped into XML by the NFO writer; a title becomes a path component only after `CleanSegment` (no `/`, `\`, control character or leading dot survives) and a length cut, and the publisher checks every path again. ani.zip's parser is fuzz-tested.
- **An image URL from a reply is the SSRF surface.** It is requested only when it uses `https`, has no credentials and names a host on a fixed allow-list (`s4.anilist.co`, `artworks.thetvdb.com`, `image.tmdb.org`); a URL that fails is recorded as `refused` and never requested. The address rule of `internal/netguard` applies to the address dialled, and a redirect is not followed. The reply must declare an image type, be at most 10 MiB, and begin with the bytes of a JPEG, PNG, WebP or GIF; the cached file's extension comes from those bytes. SVG is refused.
- **The cache** is `<data dir>/images`, files named by the SHA-256 of the URL: nothing from a reply reaches a file name. `GET /api/v1/anime/{id}/poster` serves a cached file to an authenticated session only, with its sniffed type and `X-Content-Type-Options: nosniff`.
- **A copy, not a link.** Images are written into the published tree as regular files by the publisher, inside the library root, like every other sidecar.
- Not done: the image hosts' certificates are checked by Go's default verification only; there is no pinning. A compromised allow-listed host could serve a large number of valid images; the queue is bounded by the library's episodes.

### Season posters from TMDB

Added on 2026-12-05 ([ADR 0029](adr/0029-tmdb-season-posters.md)). Off until an operator enters a key.

- **A credential: the operator's TMDB key.** Stored sealed under the key file (`tmdb.api_key`, use `tmdb.api_key`), never returned by the API (`api_key_set` only), never in a log, an event or an error, and removed by `ResetSecrets` like the others. A v3 key travels in the query string (`api_key`), a read access token in `Authorization`; `netguard` strips the URL from transport errors, so the key does not reach an error message either way. A read access token is preferred for that reason.
- **What leaves Kura:** TMDB series IDs from the mapping datasets, and the key. Nothing about files.
- **The reply is untrusted.** Capped at 2 MiB, parsed into a fixed shape by fuzz-tested code; an image path is used only if it is one segment ending in `.jpg`, `.jpeg` or `.png`, and the URL built from it then passes the image allow-list like any other.
- **Retention.** Stored replies are deleted after 180 days by the prune job (TMDB's terms allow six months).

### File records from ani.zip

Added on 2026-12-01 ([ADR 0023](adr/0023-anizip-first-anidb-gap-filler.md)). On by default while ani.zip is on; `metadata.anizip.file_lookups` switches it off.

- **A new outbound host: `files.ani.zip`** (`metadata.anizip.files_url`). It is an unofficial service without published terms.
- **What leaves Kura:** the ED2K hash of a release file, in the path of a `GET`, and a `User-Agent` of `Kura/<version>`. No account, key, cookie, file name, path or size is sent. The hash came from the external index, so the index's operator knows it already; ani.zip's operator learns which releases this installation holds, tied to its address.
- **The reply is untrusted.** It is capped at 256 KiB and parsed into a fixed shape by fuzz-tested code. It is believed only as far as its `fileSize` equals the file's size and its `ed2k` the hash asked for; then its file ID, anime ID and episode IDs become an identification of tier `verified`. A service that answered with a wrong record of the right size and hash would be believed. The claim is labelled as coming from ani.zip, a person's decision is never replaced, and a claim that contradicts the names goes to review.
- **Nothing from the reply reaches a path, a URL or a shell.** Episode IDs are numbers that are looked up; the group tag is stored as evidence text.
- The address guard of `internal/netguard` applies, a redirect is not followed, nothing is retried inside a call, and a back-off reason stored for the status holds a status code and no address.

### Outbound webhooks

Added on 2026-12-01; tested against an `httptest` receiver only ([notifications.md](notifications.md)).

- **The URL is a secret, and so is the signing secret.** A Discord webhook URL is a bearer credential, and a generic receiver's URL may carry a token. Both are sealed with the key file (uses `webhook.url` and `webhook.secret`), are write-only in the API, and appear in no event, log line or error: errors come from `netguard.Sanitize`, and the list shows the host alone. The push services' tokens and recipients are the same (use `webhook.recipient` for a Pushover user key or a Telegram chat); a Telegram request URL holds the bot token in its path and is treated as the secret it is. `kura secrets reset` removes all three and switches the webhook off.
- **Every `generic` message is signed**: `X-Kura-Signature: sha256=` and the HMAC-SHA256 of the raw body under a secret of at least 16 characters. A secret is generated (32 random bytes) when none is given and shown once. Kura refuses to send an unsigned generic message. The signature covers the body, not the headers; replay protection is the receiver's, with the event ID (`Idempotency-Key`) as the key.
- **A message is built from named fields.** Nothing of an event's payload is passed through. A value that looks like an absolute path, a URL or a magnet link is dropped even from a named field, and paths must be relative to the library root. Tests put a key, a magnet, a download URL and a mount path into an event and check that none reaches either format.
- **The address rule is the one of every outbound client** (`internal/netguard`): `http` and `https`, no credentials in the URL, the rule applied to the address dialled, no proxy, no redirect followed, 15 s timeout, 64 KiB response cap. An administrator may point a webhook at a private address while `network.allow_private` is on; this is a request-forgery primitive only for someone who is already the administrator. The response body is read and discarded: nothing of it is stored or shown beyond the status code.
- **Discord**: mentions are switched off in every message (`allowed_mentions.parse` empty), so a title cannot ping anyone.
- Not done: no per-webhook rate limit beyond the coalescing window; no mutual TLS; the signature has no timestamp.

### AniList account

Added on 2026-12-01; **never run against AniList** ([anilist.md](anilist.md)).

- **OAuth authorization-code grant.** `POST /settings/anilist/connect` issues a random 256-bit `state`, stores its SHA-256 with an expiry of ten minutes, and returns the address at AniList. `GET /anilist/oauth/callback` accepts a callback only when the state hashes to the stored one (constant-time comparison), has not expired, and has not been used; the stored state is cleared before anything is sent. A callback with a wrong state reaches no AniList endpoint.
- **The callback also needs the session.** It is a `GET` that changes state, which the CSRF rule for state-changing methods does not cover; the state is what covers it. A top-level navigation from AniList carries the `SameSite=Lax` session cookie, so the route is an authenticated one like any other.
- **The code never reaches the page.** The callback answers `303` to `/settings/anilist?anilist=<outcome>` with `Referrer-Policy: no-referrer` and `Cache-Control: no-store`; the request log holds the route, not the query.
- **The client secret and the token are sealed** (uses `anilist.client_secret`, `anilist.token`) and never returned. The token endpoint's error text is not shown, only its error word, because the text may echo what was sent. `kura secrets reset` removes both and with them the connection.
- **The redirect URI is built from `--base-url`**, never from the request's `Host` header.
- **What the token is used for**: reading the account's name and its anime lists. Kura sends no mutation: the outbound switch cannot be switched on.
- **A list cannot delete.** The worst a hostile or mistaken list can do is create monitors under the rules an administrator set (bounded by the list), and switch off monitors those rules created. See [ADR 0020](adr/0020-anilist-lists-never-delete.md).
- Not done: no PKCE (AniList's grant takes a client secret); the token is valid for a year and Kura cannot revoke it at AniList, only forget it.

### Outbound requests and SSRF (Phases 2 and 3)

The media-server client exists and is guarded as described under "Controls that exist" and in `internal/mediaserver/README.md`. The dataset downloader fetches fixed HTTPS URLs and refuses a redirect to `http`.

Since 2026-11-30 the indexer, backend, SeaDex and external-index clients exist and share one rule, in `internal/netguard`: `http` and `https` only, no credentials in the URL, the address rule applied to the address actually dialled, no proxy, **no redirect followed**, a timeout and a response size cap on every request, bounded retries, and a User-Agent that names Kura and no user. `network.allow_private` governs them as it governs the media server.

Since 2026-12-01 a registered Sonarr instance is one more target of the same client and the same rule (`internal/arr`): three read-only `GET` routes, a reply cap of 32 MiB, the key in a header. What it returns is run, not only stored: the custom formats' patterns are regular expressions that Kura evaluates over indexer titles with a backtracking engine (`regexp2`, [ADR 0024](adr/0024-sonarr-profile-as-scoring-source.md)). Every match has a timeout of 250 ms and a timeout rejects the release; a pattern is compiled once; the number of formats is whatever the instance holds. The patterns are as trusted as the instance: whoever can edit its custom formats decides what Kura grabs.

What does not exist: Kura fetches no URL taken from a third-party response. A release's download link is handed to the backend, which fetches it; Kura does not download a `.torrent` or an NZB itself. So the rule below about such URLs has nothing to apply to yet. Whether a backend should be given a link that resolves to a private address is the backend's concern and is not checked by Kura.

The original plan, for reference:

Backend, indexer, media-server and webhook URLs are configured by an administrator, and some URLs arrive inside indexer responses.

- Only `http` and `https`. Redirects are limited and re-checked.
- URLs taken from third-party responses (download links, artwork) are fetched only when they resolve to public addresses, unless an administrator has allow-listed the destination.
- Administrator-configured service URLs may be private, because self-hosted services usually are. They are still limited to the configured host and port.
- Timeouts and response size limits on every client. A descriptive User-Agent that names Kura and no user.

### Archives and manifests (Phase 3)

Kura does not unpack archives. File names in a torrent or NZB manifest are treated as data: they are never used to build a write path, and a name with a path separator or `..` is rejected where a basename is expected.

As built: a backend's manifest, SeaDex's file lists and the index's file lists are compared by base name and byte length and are never used to build a path. The only paths Kura builds from a backend's answer are the job folder (the last component of the backend's `content_path` or `storage`, under the configured `download_dir`) and what `ReadDir` returns inside it. A manual directory given through the API may not contain `..`. An acquired file whose content lies under no storage root is refused.

### Destructive calls to a backend

- Off by default (`acquire.remove_replaced`).
- Only for acquisitions Kura itself submitted (`managed`), and only when nothing references them.
- Always the backend's API. Kura has no code path that removes anything under a mount: the filesystem interface it uses for mounts and backend folders has no mutating method.
- Each call is in `backend_audit` before it is made and after, with the outcome. The table refuses updates and deletions.

### Media-server integration (Phase 2)

- Kura holds a Silo admin API key in order to request scans. It is the most privileged secret Kura stores. Use a key with the narrowest scope Silo offers. (The client exists. It sends the key only to the configured base URL, as `Authorization: Bearer`, and does not follow redirects. Not validated against a live Silo.)
- A Silo plugin is a native binary that runs as the Silo OS user with no filesystem or network sandbox (`research/silo.md`, section 1). Kura's plugin is therefore limited to metadata capabilities and performs no file operations (ADR 0008).
- The plugin authenticates to Kura with its own API key over a versioned API. Create that key with the scope `read:mapping`: the key sits in Silo's plugin settings, and with the scope it can read mappings and the stored shows and can change nothing. What it can read is not secret in the usual sense, but it does name what the library holds: `GET /presentations/{id}/shows` lists show titles and AniDB IDs.
- A show ID mode other than `none` puts a provider ID into `tvshow.nfo` (ADR 0022). The synthetic IMDb ID is not a secret and identifies nothing outside the installation; it is sent by Silo to every ID-keyed integration it has, as any show's ID is.
- Webhooks out of Kura are signed, and carry an event ID for idempotency.

### Supply chain (Phase 5)

- Standard library first; every dependency needs an ADR with its licence.
- Dependency vulnerability scanning and `go vet` in CI.
- Release artefacts with checksums. Container images that run as a non-root user.

### Backup and restore

Exists since 2026-12-01: `kura backup`, `kura restore`, a scheduled job, `GET/POST /api/v1/backups` and a download route (`internal/backup`, `internal/app` `backup.go`).

- **What an archive holds.** The whole database (titles, paths, overrides, match rules, the event log; the administrator's password hash; session and API-key hashes; the stored secrets as ciphertext), the raw dataset files, optionally the image cache, and the key file only with `--with-key` on the command line. Protect an archive like the database; protect one made with `--with-key` like the data directory.
- **The download route** (`GET /api/v1/backups/{name}`) needs the same credential as every other route. It serves only a file whose name Kura itself wrote into `<data>/backups` (`kura-<time>[-images].tar`); the name is matched against a fixed pattern before any path is built, so it cannot name another file.
- **A restore trusts nothing it has not checked.** The archive is extracted into a staging directory inside the data directory. An entry with an absolute path, a `..`, a name outside what a backup holds, or a type other than a regular file is refused; so is an archive whose manifest is missing, lists a file that is not there, misses a file that is, or disagrees on a size or SHA-256. Only then is anything put in place. The checksums catch damage; they do not authenticate the archive: someone who can rewrite the archive can rewrite its manifest.
- **A restore does not delete.** It refuses a data directory that is not empty unless `--force`; with it, the database that is there is moved aside (`kura.db.replaced-<time>`, with its WAL files), and so is a key file the archive replaces.
- **The published library is not backed up.** It is rebuilt from the database (`kura library rebuild`), which refuses a root that holds anything.

## Deployment hardening

See [deployment.md](deployment.md). In short: run as a non-root user, mount the remote filesystem read-only into Kura where possible, give Kura write access only to its data directory and library root, do not run the container privileged, keep the port on loopback or behind a TLS reverse proxy, name the host the server is reached by (`--allowed-host` or `--base-url`), and do first-run setup, with the setup token when not on the machine itself, before anything else can reach the port.

## Reference libraries

A storage root of kind `reference` (added 2026-12-01) is somebody else's library. The scanner is handed an interface with `ReadDir` and nothing else, lists three levels, and descends only into real directories. It never reads a link, never stats what one points at and never writes. What it stores is the AniDB IDs it read out of names, with the two folder names. Those names are untrusted input like any file name.

Since 2026-12-03 a signed-in person can list a folder of any storage root for a manual import (`GET /storage/roots/{id}/browse`). The folder is a clean relative path inside the root, and every folder on the way must be a real directory, so a listing never follows a link and never leaves the root: in a reference root each parent is checked with `ReadDir` (nothing else is called there), elsewhere with `Lstat`. A reference root is never previewed or imported from (`reference_root`). An import takes only files the server resolved again from the folder, never a path the client names.

## Privacy

Kura sends data to third parties only for features the user enables: dataset downloads (plain file fetches, scheduled daily by `kura serve` unless `datasets.update_interval_hours` is 0), scan requests to the configured media server (directory paths of the published library), and later indexer searches, the external index lookup (which reveals an info hash), AniDB lookups (which are tied to the user's AniDB account), SeaDex and AniList. Each is listed with what it reveals when it is implemented. There is no telemetry.

## Reporting a vulnerability

Report privately through the repository host's private vulnerability reporting feature, not in a public issue. Include the version or commit, the configuration that matters, and steps to reproduce. Remove hostnames, tokens and account names from anything you attach.
