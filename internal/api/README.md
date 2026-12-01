# internal/api

Kura's HTTP server: the REST API under `/api/v1`, the event stream, the metrics endpoint and the embedded web interface.

```go
srv := api.New(api.Config{App: rt, Log: log, TrustedProxies: nets, BaseURL: "https://kura.example"})
http.Serve(ln, srv.Handler())
srv.Close()   // ends the event streams
```

The API is described in [`api/openapi.yaml`](../../api/openapi.yaml), served at `/api/v1/openapi.yaml`.

## One route table

`Server.Routes()` is the only place a route is declared: method, path, access (`Public`, `Authenticated`, `MetricsAccess`) and handler. The router is built from it, and so are three tests:

- `TestOpenAPIMatchesRoutes` fails when a route is missing from the document or the document names a route that is not registered. It compares methods and paths. It does **not** check schemas against responses.
- `TestEveryRouteNeedsAuth` calls every route that is not public without a credential, with a bad API key and with a forged cookie, and expects `401` each time. The public set is five routes and the test pins that number. The six routes added on 2026-11-30 (`POST /auth/password`, `GET /source-findings`, `GET /match-rules`, `DELETE /match-rules/{id}`, `POST /identifications/rerun`, `POST /anime/{id}/promote`) are all authenticated.
- `TestEndToEnd` drives the whole flow through HTTP against a real SQLite file and a `fsmeta.MemFS`.

## Conventions

- JSON in and out. A body must be `application/json`, at most 1 MiB, one value, no unknown fields.
- Errors: `{"error": {"code", "message", "details"}}`. An unexpected error is logged with the request ID and answered as `internal` without its cause.
- Lists: `limit` (1 to 500, default 50), `offset`; the answer has `items`, `total`, `limit`, `offset`.
- Every API response has `Cache-Control: no-store`. Every response has `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, `X-Frame-Options: DENY` and a Content-Security-Policy with `script-src 'self'` and `frame-ancestors 'none'`.
- Sort keys and filters are matched against fixed lists; values reach SQL as parameters only.

## Authentication

- **Passwords**: argon2id, PHC strings (ADR 0011).
- **Sessions**: a 256-bit random token in the `kura_session` cookie (`HttpOnly`, `SameSite=Lax`, `Path=/`; `Secure` when the request arrived over TLS or through a trusted proxy that sent `X-Forwarded-Proto: https`). The database holds its SHA-256. A session ends after 24 h without a request and 30 days after login.
- **API keys**: `kura_` plus a 256-bit random value, shown once, stored as SHA-256, sent as `X-Api-Key`. Revocation is immediate.
- **CSRF**: a cookie-authenticated request that changes state must carry `Sec-Fetch-Site: same-origin` (or `none`), or, when that header is absent, an `Origin` whose host is the request's `Host` or the configured base URL. A session request with neither header is refused. API-key requests are exempt. Login and setup have no session yet and are refused only on a positive cross-site signal.
- **Login rate limit**: 5 failures per username and 20 per client address in 10 minutes, then `429` with `Retry-After`. Counters are in memory and reset at restart. The same counters limit wrong current passwords on `POST /auth/password` (5 per user) and wrong setup tokens (20 per client address).
- **Password rules** (`passwordProblem`), for setup and for a change: at least 10 characters, at most 1024 bytes, and not the username, the username backwards or repeated, or (for a name of three characters or more) anything that contains the username, compared without case. There is no list of common passwords.
- **Password change**: `POST /auth/password` takes `current_password` and `new_password`. The current password is required from a signed-in session too. Every other session of the user is deleted; the one that made the request stays. A request authenticated by an API key ends every session. API keys are not revoked.
- **First-run setup**: `POST /setup` creates the administrator while no user exists. From loopback it needs nothing else. From anywhere else it needs the setup token (`Config.SetupToken`, body field `setup_token` or header `X-Setup-Token`), which `kura serve` makes at every start while no user exists. "From loopback" (`fromLoopback`) means: the peer address is loopback, and either no forwarding header is present, or the peer is a configured trusted proxy and the address it reports is loopback. A reverse proxy on the same host that is not configured as trusted therefore does not count as loopback, because it adds `X-Forwarded-For`. `GET /setup/status` adds `token_required` for the caller. With an empty `Config.SetupToken` no token is asked for; that is the state of a server embedded in a test, never of `kura serve` before setup.
- **Host allow-list** (`hosts.go`): every request, to the API and to the web interface alike, is checked before routing. Accepted without configuration: `localhost`, names under `.localhost`, loopback address literals, and the host of `Config.BaseURL`. Accepted by configuration: each entry of `Config.AllowedHosts`, every IP address literal when `Config.AllowIPHosts` is set, and everything when an entry is `*`. Anything else is answered `421` with code `misdirected_request`. This is the defence against DNS rebinding: a page that rebinds its own name to this server's address always sends that name in `Host`.

## Added on 2026-11-30

| Route | What it does |
|---|---|
| `GET /source-findings` | Findings about library links (`asset_source_findings`): filters `root_id` (the library root of the link), `asset_id`, `kind`, `resolved`. The envelope also carries `open`, the number of open findings. |
| `GET /match-rules`, `DELETE /match-rules/{id}` | List and delete remembered corrections. A delete queues a re-identification of the release folder the rule was scoped to (or of everything, for a `title_group` rule). |
| `POST /identifications/rerun` | Queues `identify_rerun` for `asset_ids`, one `release_folder`, or `all: true`. Manual decisions are never replaced. |
| `POST /auth/password` | See "Authentication". |
| `POST /anime/{id}/promote` | Binds a provisional anime to an AniDB anime (`importer.Engine.PromoteAnime`), then queues a publish when `publish.auto` is on. |

Fields added to existing answers, all optional for a client: `token_required` on `GET /setup/status`; `source_findings` (a list) on `GET /assets/{id}`; `source_findings` (`{open, by_kind}`) on `GET /dashboard`; `episode_count` on every anime object; `rerun_job_id` on `POST /identifications/{id}/confirm` and `POST /identifications/bulk` when a rule was remembered; `provisional_anime_id` on a confirm with `provisional`. Fields added to existing requests: `setup_token` on `POST /setup`; `provisional` on confirm, where `episodes[].aid` is then left out.

`POST /identifications/{id}/confirm` with `remember` stores the rule and then queues a re-identification of the release folder, so the rule applies to the folder's other files without another step (`TestRememberedRuleTakesEffectAtOnce`).

## Events

`GET /events/stream` is Server-Sent Events over the `events` table. Each stream has its own cursor and reads the table itself; the in-process broadcaster (`hub`) only tells the streams that the table has grown, on a 500 ms poll and at once after a request that changed state. So an event written by any code path, in any transaction, also by the command line in another process, reaches the stream in ID order.

- The SSE `id` is the row ID. `Last-Event-ID` (or `?last_event_id=`) resumes exactly after it. Without it the stream starts at the present.
- A comment line is sent every 20 s.
- A write that the client does not take within 15 s ends the stream: a slow client is dropped, reconnects, and resumes.
- Retention (`internal/app`, the `prune` job) asks the hub for the lowest resume point among the connected streams and deletes nothing at or above it, and nothing younger than an hour. A client that reconnects with a `Last-Event-ID` older than the retained log gets what is left.

## Metrics

`GET /metrics`, Prometheus text format; needs authentication unless `metrics.public` is true. `kura_media_content_opens_total` and `kura_media_content_bytes_read_total` are 0 by construction and say so in their `HELP` lines. Per-root filesystem counters are the sum of what imports stored in `io_counters` and what probes counted since start-up. HTTP counters use the route pattern as the label, never the raw path.

## Web interface

`web/dist` is embedded. When it holds an `index.html`, files are served from it and every other path outside `/api/` gets `index.html`. When it does not (the state of this tree), a small built-in page says the interface is not built.

## Not done, or weak

- No web interface exists. The cookie session and the CSRF rule are built for one and are tested only with an HTTP client that imitates a browser's headers.
- One role (`admin`), one user created by setup. No user management, no API-key scopes. A password change does not revoke API keys.
- The login rate limiter trusts `X-Forwarded-For` only from the configured proxies; behind a proxy that is not configured, every client shares the proxy's address and its limit.
- The Host allow-list accepts every IP address literal when the server listens on a wildcard address. That is safe against rebinding and means a name must be configured before a browser can use it.
- The setup token is compared in constant time and wrong tokens are limited per client address, but the limit is in memory and per address.
- A match rule can be listed and deleted, not edited or disabled through the API.
- `remember` cannot be combined with `provisional`, and bulk confirm has no provisional form: the files of a new show are confirmed one by one.
- The anime list and the dashboard's episode totals are computed in memory from every anime row on each request.
- `GET /dashboard` probes every storage root on each request. A hung mount delays the answer by the filesystem timeout.
- Confirm stores the decision and then, in a second transaction, the percent ranges and the remembered rule. A failure between the two leaves the decision without the rule.
