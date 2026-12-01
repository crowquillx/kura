# internal/mediaserver

Tells a media server which directories of Kura's published library changed. It sends paths and nothing else: no media file is created, moved, opened or served here.

> **Not validated against a live Silo.** The request shape was read from Silo's source and documents (`silo-server` commit `a78b690f137e`: `docs/scan-api.md`, `internal/apiv2/scan_controls.go`). Every test in this package runs against an `httptest` server written from that reading. Nothing here has been run against a real Silo.

- `Notifier` is the interface: `ScanDir(ctx, dir)` and `Check(ctx)`.
- `silo.Client` is the Silo implementation.
- `Coalescer` gathers bursts.
- `NewHTTPClient` is the guarded HTTP client.

## The Silo request

```
POST <base URL>/api/v2/scan
Authorization: Bearer <admin API key>
Content-Type: application/json

{"library_id": "7", "path": "/media/anime/Show [anidb-123]"}
```

- `path` is one changed directory, in Silo's namespace. Silo scans that subtree. The directory must exist on the Silo side: Silo answers `400` for a missing path, which is why the caller reports the parent of a removed folder instead.
- `library_id` is optional and is a decimal **string** on the wire. When both are sent, Silo checks that the path belongs to that library. Without it Silo resolves the library from the path.
- Success is `202 Accepted` with `{"status":"accepted","mode":"subtree","library_id":"7"}`. It means the scan was queued, not that it ran.
- `Check` calls `GET /api/v2/scan/capabilities`, which needs the same credential and changes nothing.

## Configuration

Stored as one JSON value under the settings key `media_server`:

| Field | Meaning |
|---|---|
| `enabled` | Nothing is sent while false. |
| `kind` | `silo`. |
| `base_url` | `http` or `https`; no credentials, query or fragment. |
| `api_key` | Silo admin API key. Write-only through the API: never returned, never logged, never put in an event. |
| `library_id` | Optional. Silo's ID of the library that holds Kura's tree. |
| `path_map` | `[{from, to}]`: a presentation root as Kura sees it, and the same directory as Silo sees it. Longest prefix wins. A path under no entry is sent unchanged. |

## Coalescing and retries

- `Coalescer`: a batch is handed on after 5 s without a new report, at 100 directories, or 30 s after the first report, whichever comes first. A directory whose ancestor is in the batch is dropped. It holds its batch in memory. **`internal/app` no longer uses it**: since 2026-11-30 the pending batch is a `notify_media_server` job row created at publish time (see `internal/app/README.md`), which uses only `Minimal` from here. The type stays for callers that want an in-memory burst filter.
- `silo.Client` tries a request up to three times, waiting 0.5 s, then 1 s (capped at 10 s), on a transport error, a `5xx` or a `429`. Any other `4xx`, a redirect and a refused address are `PermanentError`: not retried.
- Every HTTP request is reported through `OnAttempt`; the application records each as an `events` row of kind `media_server.request` and counts it for the metrics endpoint.

Silo's documentation calls the scan operation non-retryable: it has no idempotency key, so a retry after an uncertain answer can queue a second scan. Kura retries anyway. A second scan of an unchanged directory costs one `stat` per file on the Silo side, and a lost notification costs a stale library until the next full scan. This trade-off is a judgement from reading, not a measured result.

## Outbound safety

The rule lives in `internal/netguard` since 2026-11-30, because the indexer, backend, SeaDex and index clients share it. `CheckURL`, `AddressAllowed`, `NewHTTPClient` and `ErrBlockedAddress` here call it.

- Only `http` and `https` URLs.
- The address check runs in the dialer, on the address actually connected to, after name resolution. A name that resolves to a refused address is refused too.
- **Always refused:** link-local addresses, `169.254.0.0/16` (which holds the cloud metadata endpoints) and `fe80::/10`, also in IPv4-mapped form.
- **`network.allow_private`** (setting, default `true`): while true, nothing else is refused, because a media server is normally on a private network or on the same host. When set to `false`, loopback, RFC 1918, unique-local (`fc00::/7`), carrier-grade NAT (`100.64.0.0/10`), unspecified and multicast addresses are refused as well.
- Redirects are not followed, because the request carries the API key.
- No proxy from the environment is used, because a proxy would hide the destination from the check.
- Timeouts: 10 s to connect, 30 s per request. At most 64 KiB of an answer is read.

Not done: TLS options (a private CA or a self-signed certificate needs the system trust store), a second media-server kind, scan-state polling after a `202`.
