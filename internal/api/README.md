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
- `TestEveryRouteNeedsAuth` calls every route that is not public without a credential, with a bad API key and with a forged cookie, and expects `401` each time. The public set is five routes and the test pins that number.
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
- **Login rate limit**: 5 failures per username and 20 per client address in 10 minutes, then `429` with `Retry-After`. Counters are in memory and reset at restart.
- **First-run setup**: `POST /setup` creates the administrator while no user exists. Until then, whoever reaches the port can do it.

## Events

`GET /events/stream` is Server-Sent Events over the `events` table. Each stream has its own cursor and reads the table itself; the in-process broadcaster (`hub`) only tells the streams that the table has grown, on a 500 ms poll and at once after a request that changed state. So an event written by any code path, in any transaction, also by the command line in another process, reaches the stream in ID order.

- The SSE `id` is the row ID. `Last-Event-ID` (or `?last_event_id=`) resumes exactly after it. Without it the stream starts at the present.
- A comment line is sent every 20 s.
- A write that the client does not take within 15 s ends the stream: a slow client is dropped, reconnects, and resumes.

## Metrics

`GET /metrics`, Prometheus text format; needs authentication unless `metrics.public` is true. `kura_media_content_opens_total` and `kura_media_content_bytes_read_total` are 0 by construction and say so in their `HELP` lines. Per-root filesystem counters are the sum of what imports stored in `io_counters` and what probes counted since start-up. HTTP counters use the route pattern as the label, never the raw path.

## Web interface

`web/dist` is embedded. When it holds an `index.html`, files are served from it and every other path outside `/api/` gets `index.html`. When it does not (the state of this tree), a small built-in page says the interface is not built.

## Not done, or weak

- No web interface exists. The cookie session and the CSRF rule are built for one and are tested only with an HTTP client that imitates a browser's headers.
- One role (`admin`), one user created by setup. No user management, no password change, no API-key scopes.
- The login rate limiter trusts `X-Forwarded-For` only from the configured proxies; behind a proxy that is not configured, every client shares the proxy's address and its limit.
- No defence against DNS rebinding: the `Host` header is not checked against an allow-list. Without a cookie, a rebinding page can reach only the public routes, which include first-run setup.
- The anime list and the dashboard's episode totals are computed in memory from every anime row on each request.
- `GET /dashboard` probes every storage root on each request. A hung mount delays the answer by the filesystem timeout.
- Confirm stores the decision and then, in a second transaction, the percent ranges and the remembered rule. A failure between the two leaves the decision without the rule.
