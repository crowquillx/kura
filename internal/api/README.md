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

- `TestOpenAPIMatchesRoutes` fails when a route is missing from the document or the document names a route that is not registered. It compares methods and paths. It does **not** check schemas against responses. Since 2026-12-01 a narrower check exists for the schemas the interface reads most (`Anime`, `EpisodeAvailability`, `Identification`, `Acquisition`, `Candidate`, `Plan`): their `required` lists are read out of the document and asserted against real answers (`assertRequired` in `TestUIGaps` and `TestAcquisitionThroughTheAPI`). Types and optional fields are still unchecked.
- `TestEveryRouteNeedsAuth` calls every route that is not public without a credential, with a bad API key and with a forged cookie, and expects `401` each time. The public set is five routes and the test pins that number. The six routes added on 2026-11-30 (`POST /auth/password`, `GET /source-findings`, `GET /match-rules`, `DELETE /match-rules/{id}`, `POST /identifications/rerun`, `POST /anime/{id}/promote`) are all authenticated.
- `TestEndToEnd` drives the whole flow through HTTP against a real SQLite file and a `fsmeta.MemFS`.

## Conventions

- JSON in and out. A body must be `application/json`, at most 1 MiB, one value, no unknown fields. A route may set a larger limit in the table (`Route.MaxBody`); only `POST /acquisitions/handoff` does, for a file of 16 MiB in base64.
- Errors: `{"error": {"code", "message", "details"}}`. An unexpected error is logged with the request ID and answered as `internal` without its cause.
- Lists: `limit` (1 to 500, default 50), `offset`; the answer has `items`, `total`, `limit`, `offset`.
- Every API response has `Cache-Control: no-store`. Every response has `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, `X-Frame-Options: DENY` and a Content-Security-Policy with `script-src 'self'` and `frame-ancestors 'none'`.
- A JSON `200` of 1 kB or more on a GET route is gzipped (fastest level) when the client's `Accept-Encoding` takes it; `writeJSON` does it, so nothing but JSON is ever touched. The body is compressed whole before it is sent, so a slow client never holds a compressor. `Route.NoCompress` switches it off: every route about a credential, and those that show an indexer's own links, carry it ([docs/security.md](../../docs/security.md#compressed-answers)). A new route of that kind needs it too.
- Sort keys and filters are matched against fixed lists; values reach SQL as parameters only.

## Authentication

- **Passwords**: argon2id, PHC strings (ADR 0011).
- **Sessions**: a 256-bit random token in the `kura_session` cookie (`HttpOnly`, `SameSite=Lax`, `Path=/`; `Secure` when the request arrived over TLS or through a trusted proxy that sent `X-Forwarded-Proto: https`). The database holds its SHA-256. A session ends after 24 h without a request and 30 days after login.
- **API keys**: `kura_` plus a 256-bit random value, shown once, stored as SHA-256, sent as `X-Api-Key`. Revocation is immediate. A key may carry scopes (`POST /auth/api-keys` with `scopes`); a route names the scopes that may call it in the route table (`Route.Scopes`), and a scoped key is refused with `403 insufficient_scope` everywhere else, public routes included. Three scopes exist, `read:mapping`, `sonarr_compat` (the Sonarr- and Radarr-compatible routes) and `read:calendar`. `TestScopedKeyRouteTable` walks the table. A key is read from the `X-Api-Key` header only, except on the Sonarr- and Radarr-compatible routes (`Route.SonarrCompat`, which also take `?apikey=` as Seerr sends it) and on a route marked `Route.QueryKey` (`GET /calendar.ics`), which also takes `?api_key=` and accepts there only a key whose single scope is `read:calendar` (any other is `403 key_not_for_address`); the access log never holds a query string. A key is made, listed and revoked by `internal/store` (`apikeys.go`), which `kura apikey` calls too. A key that command made has no user (`system: true`): its requests are the user `system` with ID 0, `POST /auth/password` answers them `403 no_user`, and `GET` and `DELETE /auth/api-keys` reach system keys only. A session, or a user's key, lists and revokes the user's keys and the system keys. `TestSystemAPIKey`.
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

`GET /identifications/{id}/candidates` without `q` also answers with `refs`, `anime` and `suggestions` (`reviewhelp.go`, 2026-12-10): what each candidate episode is, from stored metadata, and up to six other episodes of the franchise the file's name could mean. A suggestion is not evidence; nothing applies it but a person's confirm.

Fields added to existing answers, all optional for a client: `token_required` on `GET /setup/status`; `source_findings` (a list) on `GET /assets/{id}`; `source_findings` (`{open, by_kind}`) on `GET /dashboard`; `episode_count` on every anime object; `rerun_job_id` on `POST /identifications/{id}/confirm` and `POST /identifications/bulk` when a rule was remembered; `provisional_anime_id` on a confirm with `provisional`; `asset.acquisition_id` and `asset.acquisition_review_files` on the items of `GET /identifications` (2026-12-03). Fields added to existing requests: `setup_token` on `POST /setup`; `provisional` on confirm, where `episodes[].aid` is then left out.

`POST /identifications/{id}/confirm` with `remember` stores the rule and then queues a re-identification of the release folder, so the rule applies to the folder's other files without another step (`TestRememberedRuleTakesEffectAtOnce`). Since 2026-12-03 a confirm, like a reopen, queues a publish of every presentation when `publish.auto` is on, so a file reassigned from an anime's page ("Re-identify") moves its link without a manual publish (`TestReidentifyFromTheAnimePage`). The web interface reuses this route for re-identification and shows the evidence it will record before calling it.

## Acquisition routes (added 2026-11-30)

45 routes, all authenticated, all in `api/openapi.yaml`. The handlers are in `acquire.go`. Nothing in `web/` uses them yet.

Secrets are write-only: an indexer answers `api_key_set`, a backend `secret_set`; sending an empty or absent secret on a change keeps the stored one. A magnet or a download URL is never in any answer.

| Route | Request | Answer |
|---|---|---|
| `GET /indexers` | | `{items: [Indexer], total}` |
| `POST /indexers` | `{name, kind: prowlarr\|torznab\|newznab, base_url, api_key, enabled?, rss?, priority?, categories?: [int], rate_per_minute?}` | `201` Indexer |
| `GET`, `PATCH`, `DELETE /indexers/{id}` | PATCH: any of the above | Indexer; `204` |
| `POST /indexers/{id}/test` | | `{ok, code?, detail?, capabilities?}`; `ok: false` is a completed test that failed |
| `GET /indexers/{id}/capabilities` | | `{search_available, tv_search_params, limit_max, limit_default, categories, indexers?: [{id, name, protocol, enabled}], rss}`; `502` with code `indexer_<code>` when it cannot be read |
| `GET /backends` | | `{items: [Backend], total, kinds}` |
| `POST /backends` | `{name, kind: decypharr-torrent\|decypharr-usenet\|sabnzbd\|qbittorrent\|manual, base_url, username?, secret, category? (default kura), download_dir, enabled?, uncached?, priority?}` | `201` Backend, with `capabilities` |
| `GET`, `PATCH`, `DELETE /backends/{id}` | | Backend; `204`; `409 backend_in_use` when an acquisition refers to it |
| `POST /backends/{id}/test` | | `{ok, version?, code?: auth\|busy\|unsupported\|unavailable, detail?, capabilities?}` |
| `GET /backends/{id}/capabilities` | | `{protocols, submit, manifest_api, manifest_full_paths, manifest_may_be_filtered, file_selection, cache_probe: none\|by_submit, idempotent_submit, remove_content, symlink_tree}` |
| `GET /backend-audit?limit=` | | `{items: [{id, ts, backend, acquisition_id, action: cancel\|forget\|remove, job_id, info_hash, reason, outcome: requested\|ok\|error\|refused, error}], total}` |
| `GET /quality-profiles` | | `{items: [{id, name, schema_version, document, created_at, updated_at}], total}` |
| `GET /quality-profiles/default` | | `{schema_version, document, source_tiers}`: the document a new profile starts from |
| `POST /quality-profiles/validate` | `{document}` | `{valid, fields: {path: problem}, document?}` (the normalised document when valid) |
| `POST /quality-profiles`, `PUT /quality-profiles/{id}` | `{name, document}` | Profile; `422` with `fields` keyed `document.<path>` |
| `GET`, `DELETE /quality-profiles/{id}` | | Profile; `204`; `409 profile_in_use` |
| `POST /quality-profiles/{id}/explain` | `{title, size?, indexer?, episodes?, seadex?: best\|alt, seadex_listed?}` | `{title, attrs: {name: {value, provenance, source}}, source_tier, source_class, parsed, decision, profile}`. A dry run: nothing is searched. |
| `GET /monitors` | | `{items: [Monitor], total, modes}` |
| `POST /monitors` | `{aid, mode, profile_id, episodes?: [{aid, kind, number}], enabled?}` | `201` `{id, aid, title, mode, profile_id, episodes, baseline, enabled, last_search_at, last_search, …}`; `409 already_monitored` |
| `GET`, `PATCH`, `DELETE /monitors/{id}` | PATCH: `mode`, `profile_id`, `episodes`, `enabled` | Monitor; `204` |
| `GET /monitors/{id}/wanted` | | `{monitor_id, aid, mode, items: [{aid, kind, number, label, reason: missing\|upgrade, in_flight}], total, missing, upgrades, in_flight, episodes_in_library}` |
| `POST /monitors/{id}/search` | | `202` `{job_id, created}`; the job result is the search report (`wanted`, `candidates`, `accepted`, `grabbed: [id]`, `duplicates_prevented`, `uncovered`, `failures`, `explanation`) |
| `POST /search` | `{aid, episodes?: [EpisodeRef], profile_id?, only?: "batch" \| "episodes"}` (`only` limits the query plan to batch or per-episode queries) | `{search_id, aid, wanted, queries, candidates: [Candidate], plan: {chosen, uncovered, explanation}, failures, seadex: {used, listed}, expires_in_seconds}` |
| `POST /search/grab` | `{search_id, key}` | `201` `{acquisition_id}`; `410 search_expired`; `409 not_grabbable` or `already_in_flight` |
| `GET /acquisitions?state=&aid=&limit=&offset=` | | Page of Acquisition, plus `by_state` and `states` |
| `POST /acquisitions` | `{backend_id, directory, aid}` (a manual backend's directory) | `201` `{acquisition_id}` |
| `GET /acquisitions/{id}` | | Acquisition with `history: [{ts, from, to, cause, detail}]`, `candidates` (no payload) and `assets` |
| `POST /acquisitions/{id}/cancel`, `/blocklist` | `{reason?}` | Acquisition; `409 state_conflict` |
| `POST /acquisitions/{id}/remove` (added 2026-12-01) | `{blocklist?, reason?}` | `{acquisition, removal: {id, from, blocklisted, cancelled, assets_retired, republished, publish_error?, content: none\|kept\|removed\|error\|requested, content_detail?, monitor_id?, search_queued}}`; `409 state_conflict` on an acquisition that is retired and has nothing left to ask the backend |
| `POST /acquisitions/{id}/retry` | | `202` Acquisition; `409` |
| `GET /acquisitions/{id}/assignment?include_identified=` (added 2026-12-03) | | `{acquisition_id, aid, anime_title, protocol, nzb_obfuscated, nzb_listed, include_identified, files: [{asset_id, name, rel_path, size, state, nzb_index, nzb_position, nzb_match: exact\|encoded\|null, identification, episodes, in_review, decided_by_person, auto_identified, in_suggestion}], episodes: [{aid, kind, number, label, title, held_by}], other_episodes, suggestion: {is_suggestion, available, reason: no_open_files\|no_open_episodes\|counts_differ\|null, message, order_basis: nzb\|nzb_partial\|name\|null, pairs: [{asset_id, episodes}], files, episodes}}`. The suggestion is never applied by the server |
| `POST /acquisitions/{id}/assignment` (added 2026-12-03) | `{assignments: [{asset_id, episodes: [EpisodeRef]}], note?, dry_run?}` | `{dry_run, acquisition_id, would_confirm, unchanged, confirmed, items: [{asset_id, name, episodes, label, change: confirm\|replace_decision\|unchanged, previous, warnings}]}`; each file confirmed as a person's decision, as `/identifications/{id}/confirm` does, in one transaction, then one auto-publish; `422` names `assignments[n].asset_id` (not a video file of this acquisition, or listed twice) or `assignments[n].episodes[m]…` (as a confirm, or one episode given to two files) |
| `GET /blocklist`, `DELETE /blocklist/{id}` | | Page of `{id, key, title, reason, detail, acquisition_id, created_at, expires_at, active}`; `204` |
| `GET`, `PUT /settings/seadex` | `{enabled, base_url, cache_hours}` | The same object |
| `POST /settings/seadex/test` | `{anilist_id?}` | `{ok, base_url, found?, torrents?, detail?}` |
| `GET /rss` | | `{interval_minutes, indexers: [{indexer_id, name, enabled, rss, last_at, last_error, last_items, last_matched, last_grabbed}], last_job}` |
| `POST /rss/sync` | | `202` `{job_id, created}` |

A Candidate of `POST /search`: `key`, `title`, `protocol`, `indexer`, `info_hash`, `info_url`, `size`, `files`, `seeders`, `published_at`, `source_ids`, `attrs`, `coverage`, `confidence`, `resolution` (`aid`, `off_target`, `coverage_assumed`, `reason`, `summary`), `queries`, `flags` (`seadex_best`, `seadex_alt`, `off_target`, `blocklisted`, `in_library`, `in_flight` (with `in_library`, while the acquisition of the release has not reached the library), `coverage_assumed`, `low_confidence`, `likely_other_work`, `no_payload`, `owned_elsewhere`, `chosen`), `decision` (`accepted`, `rejections: [{code, detail, attr, provenance}]`, `score`, `contributions: [{rule, points, attr, provenance, band, note}]`, `meets_cutoff`), `verdict` (`action`, `reason`, `grab`, `upgrade`, `needless`), `chosen`.

An Acquisition: `id`, `aid`, `title`, `anime_title`, `monitor_id`, `profile_id`, `backend_id`, `ownership`, `state`, `resume_state`, `import_step`, `protocol`, `info_hash`, `job_id`, `score`, `action`, `content_path`, `candidate_index`, `candidates_total`, `missing_checks`, `last_error`, `in_flight`, `episodes: [{aid, kind, number, in_flight}]`, `created_at`, `updated_at`.

New event kinds on the stream: `acquisition.transition` (`acquisition_id`, `aid`, `from`, `to`, `cause`, `title`), `acquisition.imported`, `acquisition.candidate_skipped`, `monitor.searched`, `monitor.changed`, `rss.synced`, `blocklist.added`, `blocklist.removed`, `backend.destructive_call`, `indexer.changed`, `backend.changed`, `quality_profile.changed`. New typed settings appear in `GET /settings` with their definitions; one has the new type `url`.

Tests: `TestAcquisitionThroughTheAPI` drives all of it over HTTP with the worker running; `TestEveryRouteNeedsAuth` and `TestOpenAPIMatchesRoutes` cover the new routes because they read the route table.

## AniDB routes (added 2026-11-30)

Eight routes, all authenticated, all in `api/openapi.yaml`. The handlers are in `anidb.go`. Nothing in `web/` uses them yet; this section is the list the interface needs. **Nothing behind them has been run against AniDB.**

| Route | What it does |
|---|---|
| `GET /settings/anidb` | The AniDB configuration: `enabled`, `http_enabled`, `udp_enabled`, `http_client`, `http_client_version`, `udp_client`, `udp_client_version`, `username`, `password_set`, `http_daily_budget`, `udp_daily_budget`, `udp_local_port`, `udp_keepalive`, `metadata_backfill`, `file_lookups`, and the derived `http_configured`, `udp_configured`, `limits`. Never the password. |
| `PUT /settings/anidb` | Changes it. A field that is absent keeps its value. `password` is write-only (absent or empty keeps the stored one); `clear_password: true` removes it. Invalid fields answer `422` with one message per field. |
| `POST /settings/anidb/test` | A UDP `PING`, a UDP `AUTH` and one HTTP request for anime 1, each through its limiter. Answers `{ok, udp_ping, udp_auth, http, http_aid, status}`; each step has `outcome` (`ok`, `skipped`, `failed`) and `detail`. It takes several seconds, counts against the budgets, and is refused by a back-off. `ok: false` is a completed test, not an API error. |
| `GET /anidb/status` | `state` (`disabled`, `not_configured`, `ok`, `backoff`), `banned`, and per channel (`http`, `udp`, `images`): `min_interval_seconds`, `daily_budget`, `used_today`, `last_request_at`, `next_allowed_at`, `backoff_until`, `backoff_kind`, `backoff_reason`, `banned`. Also `udp_session`, `cache` (`entries`, `bytes`), `metadata` (`anime`, `due`), `file_lookups` (by state, and `due`), `queue_length`, and the counters `requests`, `cache_hits`, `backoffs`. Sends nothing. |
| `POST /anime/{id}/refresh-metadata` | Queues `anidb_metadata` for the anime; body `{force?: bool}`; `202 {job_id, created, aid}`. `409 provisional_anime` or `409 anidb_not_configured`. The job result holds `refreshed`, `not_found`, `failed`, `stopped` (why it ended early) and `republished_dirs`. |
| `GET /anime/{id}/related` | `{aid, franchise_id, franchise_members, franchise_override, franchise_relations, related: [{aid, type, title, direction, in_franchise, anime_id}]}`. Empty `related` until the metadata was fetched. |
| `PUT /anime/{id}/franchise`, `DELETE /anime/{id}/franchise` | Sets (`{franchise_id, note?}`) or removes a manual franchise override. |

Fields added to existing answers, all optional for a client:

- Every anime object (`GET /anime`, `GET /anime/{id}`): `preferred_title`, `description`, `start_date`, `end_date`, `picture`, `metadata` (`{source, fetched_at, type, episode_count}`), all null until metadata was fetched; and `franchise_id`. `title` and `folder_name` are unchanged.
- Every episode object (`GET /anime/{id}`, `GET /anime/{id}/episodes`): `preferred_title`, `titles` (by language), `air_date`, `length_minutes`, `summary`. `title` and `anidb_eid` are filled from the metadata where they were null.
- Every identification (`GET /identifications`, `GET /identifications/{id}`, the asset detail, the assets of an episode): `tier_label`, the fixed wording of the tier. For `verified` it is "Verified by AniDB file record (hash from index)". The list also carries `content_verified`, always false.
- New review reason `anidb_disagrees`: the identification's `candidates` are the names' reading and the AniDB record's.
- New evidence kind `anidb_file`, with `detail.label` "hash from index", `detail.content_verified` false, `detail.fid`, and `detail.deprecated`, `detail.version`, `detail.group`, `detail.coverage` where they apply.
- `GET /health`: `anidb` (`{state, banned, backoff_until}`).
- `GET /settings` and `PATCH /settings`: the keys `metadata.title_language_order` (type `lang_list`) and `metadata.anidb_images`.
- `GET /metrics`: `kura_anidb_requests_total{channel,outcome}`, `kura_anidb_cache_hits_total{channel}`, `kura_anidb_backoffs_total{channel,kind}`, `kura_anidb_backoff_active{channel}`, `kura_anidb_banned{channel}`, `kura_anidb_budget_used{channel}`, `kura_anidb_queue_length`.
- Job kinds `anidb_metadata`, `anidb_file_lookups`, `anidb_keepalive`; events `anidb.metadata_stored`, `anidb.file_found`.
- Since 2026-12-01 (ADR 0023): `GET /anidb/status` has `anizip_files` (ani.zip's file-record channel: `enabled`, `state`, the budget, the back-off, `lookups` by what ani.zip said), `file_lookups_found_by` and `metadata.due_covered`; `file_lookups.due` counts what the UDP API would be asked. `GET /metadata/status` has `source_order`. Settings `metadata.source_order` (type `source_list`), `metadata.anizip.file_lookups`, `metadata.anizip.files_url`, `metadata.anizip.files_daily_budget`. An `anidb_file` evidence row from ani.zip has provenance `anizip-files` and `detail.label` "hash from index, file record from ani.zip"; the event `anidb.file_found` carries `source`. `tier_label` is unchanged. `GET /health` does not report the ani.zip channel.

Tests: `TestAniDBThroughTheAPI`, `TestAniDBRoutesNeedAnAnimeWithAnID`, and the route, auth and OpenAPI tests, which read the route table.

## Franchise presentation and metadata routes (added 2026-11-30)

| Route | What it does |
|---|---|
| `POST /presentations` | `mode` is `franchise` (the default when omitted) or `anidb` |
| `POST /presentations/{id}/plan` | The answer gained `new_shows`, `new_seasons`, `out_of_order_seasons` and `title_changes`, and on 2026-12-03 `reordered_shows` and `order_held` (ADR 0026); always arrays. `show_id` is 0 for a show that is not stored yet. `PATCH /presentations/{id}` takes `season_order` (`release` or `frozen`) since 2026-12-03 |
| `POST /presentations/{id}/convert` | `{mode, dry_run, force, confirm}`. Changes the mode and publishes in the request, under the presentation's publish lock; `dry_run` changes nothing. Reports the changed directories to the media server like a publish job |
| `GET /presentations/{id}/shows` | The stored shows with their seasons; `409 not_franchise` for mode `anidb` |
| `POST /presentations/{id}/shows/{show_id}/renumber` | Seasons 1 to n in the order of release, in the stored layout; sets the show's season order to `release` (since 2026-12-03) |
| `PUT /presentations/{id}/shows/{show_id}/season-order` | Added 2026-12-03 (ADR 0026). `{anime_ids, dry_run}`: every season of the show in the order wanted, numbered 1 to n, and the show's season order becomes `manual`; or `{mode: "release"}`: back to the order of release. `422` for a list that is not each season once |
| `DELETE /presentations/{id}/shows/{show_id}/season-order` | Added 2026-12-03. Back to the order of release; `?dry_run=true` previews |
| `POST /presentations/{id}/shows/{show_id}/rename` | No body: derive the names again from the metadata. Or `{title, year, season_titles}` |
| `PUT /presentations/{id}/seasons/{anime_id}` | `{show_id | own_show, season, title}`: the manual placement of one anime |
| `GET /anime/{id}/poster` | The cached poster, `image/…`, `nosniff`, private cache for a day; `404` until it was downloaded. Authenticated like every other route |
| `GET /metadata/status` | Sources enabled, library anime with metadata, due, images per state |
| `POST /anime/{id}/refresh-metadata` | Also queues `metadata_refresh` when AniList or ani.zip is enabled; `sources` says what will be asked |

Anime objects gained `poster_url` and `metadata_sources`, and `preferred_title`, `description`, `start_date` and `end_date` are now filled from the merged metadata (in the order of `metadata.source_order`: ani.zip, AniList, AniDB by default; AniDB first before 2026-12-01); `metadata` stays the provenance of AniDB's own record and is null without one.

The three layout actions change the stored layout and nothing on disk; the interface re-runs the plan after each. `layoutError` in `franchise.go` maps the application's errors: `not_franchise`, `not_placed`, `season_taken`, `folder_taken` (409), an unknown show or anime (404), an invalid value (422).

## Ownership routes and fields (added 2026-12-01)

| Route | What it does |
|---|---|
| `GET /ownership?aid=N` | `{aid, owned, owned_elsewhere, policy, franchise_id, franchise_members, entries, reference_entries}`. `owned_elsewhere` is null or `{root, root_id, show_folder, season_folder, via_aid, relation}` with `relation` `same` or `franchise`. |
| `GET /ownership/conflicts` | Page of `{anime_id, aid, title, owned_elsewhere, detected_at, assets}`, filter `relation`; the envelope adds `by_relation` and `policy`. |

Added to existing answers: `owned_elsewhere` (object or null) on every anime object; `ownership_conflicts` (a count) on `GET /dashboard`; `owned_elsewhere` (boolean) and the flag `owned_elsewhere` on a search candidate; `owned_elsewhere` (object or null) and `owned_elsewhere_policy` on `POST /search`; `reference_entries` on the health of a reference root; `options` on a setting of type `enum`. Added to requests: `kind: reference` on a storage root; `override_owned_elsewhere` on `POST /search/grab`, without which a grab of an owned anime answers `409 owned_elsewhere` while the policy is `refuse`. `POST /storage/roots/{id}/scan` on a reference root queues `scan_reference`.

Events: `reference.scanned`, `ownership.conflict`, `ownership.resolved`, `acquisition.owned_elsewhere`, `monitor.skipped`.

## Backups (added 2026-12-01)

| Route | What it does |
|---|---|
| `GET /backups` | `{items: [{name, size, modified_at, download_url}], total, schedule_hours, keep, secrets, with_key: false}`. |
| `POST /backups` | Queues the `backup` job; body `{with_images}` optional. `202 {job_id, created}`. |
| `GET /backups/{name}` | Streams one archive (`application/x-tar`). Only a name Kura wrote (`kura-<time>[-images].tar`) in its backups directory is served; anything else is `404`. The route is a stream: its write deadline moves with the data. |

An archive made through the API never holds the key file. It does hold the whole database: password, session and API-key hashes, and the stored secrets as ciphertext. The route needs the same credential as every other. `GET /dashboard` gains `secrets` (`ok` or `locked`); creating or changing an indexer or a backend while the secrets are locked answers `409 secrets_locked`.

## Repair awareness (added 2026-12-01)

No new route. `GET /backends/{id}/capabilities` gains `repair_health`. An acquisition a backend reports broken shows `state: temporarily_unavailable` and, in its history, cause `backend_reports_broken`; the way back has cause `backend_cleared_and_targets_present`. The result of the `acquisition_health` job gains `backend_reports_broken` and `backend_health_reports`. Events: `asset.backend_broken`.

## Gaps the web interface reported, closed on 2026-12-01

All additive.

| Route or field | What it does |
|---|---|
| `GET /anime/by-aid/{aid}` | The answer of `GET /anime/{id}`, by AniDB ID. `404` with `details {aid, in_library: false, known_to_datasets, title, type, owned_elsewhere}` when the library holds no such anime. |
| `GET /dashboard` | Gains `acquisitions {in_flight, failed, not_cached_24h}` (the last from `acquisition_history`) and `pending_upgrades` (acquisitions in `replacement_pending`). |
| `GET /acquisitions/{id}` | Each candidate gains `outcome`: null, or `{state, reason, at}` with state `not_cached`, `rejected`, `submitted` or `skipped`, stored with the acquisition. Also `indexer_id`. |
| `GET /identifications` | Filters `release_folder` (the value of `asset.release_folder`) and `root_id`. `cursor`: pass the `next_cursor` of the page before; the page then starts after that page's last item in the list's own order (reason, path, ID), has no upper bound, and skips nothing when earlier items leave the queue. `next_cursor` is null on the last page. `offset` still works. |
| `POST /identifications/{id}/reopen` | Undo of a person's decision. See below. |
| `PATCH /mapping/overrides/{id}` | Any field of an override, and `enabled`. Validated as a whole; the index is rebuilt and a re-identification queued. |
| `DELETE /presentations/{id}` | `204` when it owns nothing. Otherwise `409 presentation_in_use` with counts, unless `unpublish` is true (body or query): then Kura's links, sidecars and directories under its root are removed through the publisher first. `409 unpublish_incomplete` when the publisher holds something back. |
| `PUT /settings/media-server` | `clear_api_key: true` removes the stored key; only with `enabled: false` and no new key. |
| `GET /events/stream` | Every event is sent twice with the same `id`: under its kind and as `event: message` with the kind in the data. `?format=named` sends only the first form, `?format=message` only the second; without it, or with `format=both`, both are sent. Anything else is `400`. Job-state changes arrive as `event: job.state` (and as a plain message with `kind: job.state`), without an `id`: they are not rows of the event log. |

**Reopen.** `POST /identifications/{id}/reopen` is for the current identification of an asset when a person made it. The asset's episode links are removed and the decision stays in the history, superseded. What the review then shows is what the names say now. If the names give a review anyway, that review is the identifier's own (`manual: false`) and a later run may settle it. If the names would give an automatic claim, the asset is held for a person (`manual: true`, reason `reopened`, the claim among the candidates), so that the next run does not apply at once what was just taken back. A remembered match rule is not removed. `409 not_a_decision` for anything else.

**The route `/anime/by-aid/{aid}`** cannot be registered in `net/http`'s router beside `/anime/{id}/episodes`: both match `/anime/by-aid/episodes` and neither is more specific. It is declared in the route table with `Literal: true` and matched by hand before the router (`literalRoute`): the fixed word wins and the wildcard takes exactly one segment. The parity and access tests read the table and see it like any other.

**`api/openapi.yaml`** parses with a strict YAML parser since 2026-12-01 (the `Error.details` description is quoted; checked by hand with PyYAML, not by a test, because Kura has no YAML parser).

## Routes added on 2026-12-01, second session

**Gaps the web interface reported.** `GET /episodes/{id}/still` and `GET /presentations/{id}/shows/{show_id}/seasons/{season}/poster` serve images from the image cache: authenticated, never fetching, `404` until the file is there, content type from the stored file, `ETag` with `304`, `Cache-Control: private, max-age=86400`. An episode of `GET /anime/{id}/episodes` carries `still_url` (null unless the still is cached). `POST /metadata/refresh` queues the library in `metadata_refresh` jobs of 40 anime, each within the refresh budget, each handing what it did not reach to a follow-up job. `POST …/shows/{show_id}/renumber` and `…/rename`, the new `POST …/shows/{show_id}/place` and `PUT …/seasons/{anime_id}` take `dry_run: true` and then answer with a `LayoutPreview`: the show before and after, the shows left empty, and the counts and first moves of the publish that would follow, computed by the planner against the layout as it would be stored. A preview stores nothing and writes no event. `GET /events/kinds` lists every kind this build writes (a test compares the list with the source) with its count in the log. `POST /settings/anidb/test` takes an optional body and then tests that draft without storing it.

**Webhooks.** `GET`/`POST /webhooks`, `GET /webhooks/kinds`, `GET`/`PATCH`/`DELETE /webhooks/{id}`, `POST /webhooks/{id}/test`, `GET /webhooks/{id}/deliveries`. The URL and the secret are write-only; a generated secret is returned once. See `docs/notifications.md`.

**AniList account.** `GET`/`PUT /settings/anilist`, `POST /settings/anilist/connect`, `POST /settings/anilist/disconnect`, `GET /anilist/oauth/callback` (authenticated; answers with a redirect to the settings page and never with JSON on success or refusal of the state), `POST /anilist/sync` (`dry_run` answers with the report, otherwise the job is queued), `GET /anilist/entries`, `GET /anilist/suggestions`. The redirect URI comes from `Config.BaseURL`; without it `connect` answers `409 base_url_required`. See `docs/anilist.md`.

**Unchanged in meaning:** nothing was renamed or removed. `provenance` in an identification's evidence is expanded from the compact stored form, so it reads as before.

## Show IDs, episode resolution and key scopes (added 2026-12-01)

| Route | What |
|---|---|
| `GET /episodes/resolve?aid=&label=&provider=` | `mapping.Index.ResolveEpisode` as JSON: one result per provider (default `tmdb`, `tvdb`), each with `state`, `confidence`, `shape`, `series` (only for `one_to_one`), `movie`, `sources`, and for the other shapes `episodes`, `part_index`, `part_count`. `404` for an anime the datasets do not know |
| `GET /presentations/resolve-episode?show_imdb=&season=&episode=` | The AniDB episode behind a synthetic show ID and a media server's numbers. `404` when nothing stored fits, `422` for an ID that is not of the synthetic form |
| `PUT /presentations/{id}/shows/{show_id}/show-id` | `{"mode": "none" \| "synthetic_imdb" \| "tmdb" \| "inherit"}`. `409 show_id_refused` with the reason for `tmdb` on a show it cannot have |
| `PATCH /presentations/{id}` | Also takes `show_id_mode`; `409 not_franchise` for a mode other than `none` on a presentation in mode `anidb` |

`GET /presentations/{id}/shows` gained `show_id_mode`, `effective_show_id_mode`, `synthetic_imdb_id`, `tmdb_id`, `tmdb_problem`, `nfo_id` and `show_id_error`; a presentation gained `show_id_mode`; a plan gained `show_id_errors`; an API key gained `scopes`, and `GET /auth/me` returns the caller's.

The first two routes, `GET /mapping/lookup`, `GET /presentations/{id}/shows` and `GET /health` carry the scope `read:mapping` in the route table. Tests: `showid_test.go`.

## Arr sources and synced profiles (added 2026-12-01, ADR 0024)

| Route | Body | Answer |
|---|---|---|
| `GET /arr-sources` | | `{items, total}`; a source has `api_key_set`, never the key, and `linked_profiles` |
| `POST /arr-sources` | `{name, kind?: sonarr, base_url, api_key, profile?}` | `201` ArrSource. Another kind is `422` |
| `GET`, `PATCH`, `DELETE /arr-sources/{id}` | A patch without `api_key` keeps the key | `DELETE` is `409` while profiles are linked |
| `POST /arr-sources/{id}/test` | | `200` `{ok, app_name, version, profiles, code, detail}`; a failure is `ok: false` with `code` (`auth`, `unavailable`, `bad_response`, `blocked_address`, `not_found`), not an HTTP error |
| `POST /arr-sources/{id}/import/preview` | `{filter?: anime\|all, tag?, profile_id?, mode?: all\|missing}`, all optional | `{source, series, considered, rows}`: one row per AniDB anime of a Sonarr series (`key` `<series id>:<aid>`, `status`, `mode`, `profile_id`, `suggested`, `problems`). Writes nothing. An unknown tag or a bad option is `422`; an instance that cannot be read is `502 arr_<code>` |
| `POST /arr-sources/{id}/import` | The same, with `keys` (required) and `search?` | `{source, created, rows, outcomes, skipped}`: monitors of origin `sonarr_import` for the selected rows still `new`; the other keys in `skipped`. Never changes an existing monitor, never writes to Sonarr |
| `POST /quality-profiles/from-arr` | `{source, arr_profile?, name?, dry_run?}` | `201` `{result, profile}`; `200` with `profile: null` for a dry run |
| `POST /quality-profiles/{id}/sync-arr` | `{source?, arr_profile?, dry_run?}`; all optional once the profile is linked | `{result, profile}`; `result` has `stored`, `diff`, `summary`. An instance that cannot be read is `502 arr_<code>` |
| `DELETE /quality-profiles/{id}/arr-link` | `?remove=true` also drops the section | The profile |

A quality profile carries `arr_sync` (`source`, `arr_profile`, the three times, `last_error`, `state`: `ok`, `failing`, `never`) when it is linked. `PUT /quality-profiles/{id}` with a document that has no `arr` keeps the stored section, so the editor cannot lose it; a document that has one replaces it (this is how `arr.seadex` is changed), and `"arr": null` removes it. A decision under such a profile has `arr`: `quality`, `quality_item`, `quality_rank`, `quality_allowed`, `format_score`, `min_format_score`, `cutoff_format_score` and `formats` (`name`, `score`, `via`). `GET /health` has `arr` (`synced_profiles`, `failing`); a failing sync does not change the status. `TestArrSyncFlow`.

## Catalogue and hand-off (added 2026-12-02)

| Route | Body | Answer |
|---|---|---|
| `GET /catalog/search?q=&online=&limit=` | `q` at most 200 characters; `limit` 1 to 100 (40 by the interface) | `{query, items, anilist}`. An item has `aid`, `title`, `matched_title`, `via` (`id`, `title`, `anilist`), `rank`, `type`, `year`, `episodes`, `anilist_id`, `anime_id`, `monitor_id`, `poster_url`, `owned_elsewhere`. `anilist` has `state` (`disabled`, `not_asked`, `fetched`, `remembered`, `failed`), `error` and `unmapped`. No dataset is `409 no_datasets` |
| `GET /catalog/{aid}/poster` | | The cached poster of any AniDB anime with stored metadata, in or out of the library; `404` otherwise |
| `POST /acquisitions/handoff` | `{aid, magnet \| torrent_base64 \| nzb_url \| nzb_base64, file_name?, title?, episodes?, dry_run?, override_owned_elsewhere?}` | `200` Handoff for a dry run, `201` with `acquisition_id` otherwise. `422 validation_failed` for a bad body or file, `422 need_episodes` with `details.handoff`, `409 owned_elsewhere`, `409 already_in_flight`, `409 handoff_refused` (with `details.handoff`) |

`POST /monitors` also queues a metadata refresh when AniList or ani.zip is on. `TestCatalogSearch`, `TestHandoffThroughTheAPI`.

## Calendar, queue, history and bulk actions (added 2026-12-03)

| Route | Body | Answer |
|---|---|---|
| `POST /acquisitions/bulk` | `{ids: [1..200], action: retry\|cancel\|blocklist\|remove, reason?, blocklist? (remove only)}` | `{action, results: [{id, ok, code, message}], succeeded, failed}`. Each ID is handled on its own, in the order given; a refusal (`state_conflict`, `not_found`, `already_in_flight`) is a result, not an error. One request instead of one per row, so the interface asks once, confirms once and reports every outcome together |
| `GET /wanted` | query `kind=all\|missing\|upgrades\|in_flight`, `page` (from 1), `page_size` (1–500, default 100) | `{items, total, page, page_size, kind, counts, monitors}`. One flat list across every monitor, in monitor order and then episode order; each item is `{monitor_id, aid, anime_id, title, poster_url, kind, number, label, reason, in_flight, air_date}`. `monitors` summarises each monitor (counted before the filter, `shown` after it) with `anime_id` null for an anime the library does not hold. Title, poster and air date are the stored metadata (`metaView`); nothing is asked of a service. Replaces one `GET /monitors/{id}/wanted` per monitor on the Wanted page and the Library's "Waiting for files" strip. `TestWantedThroughTheAPI` |
| `POST /monitors/bulk` | `{aids: [1..500], action: monitor\|unmonitor\|set_profile\|set_mode\|search, profile_id?, mode?}` | `{action, results: [{aid, ok, code, message, monitor_id}], succeeded, failed}`. `monitor` creates (profile required, mode default `all`) or switches a monitor back on; `unmonitor` switches it off and keeps its settings; `set_profile`, `set_mode` change it; `search` queues a search. Each anime is handled on its own; a refusal (`not_monitored`, `monitor_disabled`, `validation_failed`, `no_datasets`) is a result. `POST /monitors` and this route share `createMonitor`. `TestLibraryFiltersAndBulkMonitors` |
| `GET /anime/{id}/history` | query `limit`, `offset` | Page of `{source: acquisition\|event, id, ts, kind, acquisition_id, acquisition_title, from, to, cause, detail, payload}`, newest first. The acquisition history of the anime's acquisitions merged with the events whose payload names the anime (`aid`, `anime_id`) or one of its acquisitions; `acquisition.transition` events repeat history rows and are left out. At most the 2000 newest of each source. `TestAnimeHistoryAndQuality` |
| `GET /calendar` | query `start`, `end` (YYYY-MM-DD, both included, at most 366 days), `monitored_only` | `{start, end, today, items, total}`. The episodes of the library's and the monitored anime whose stored air date (merged metadata, so `metadata.source_order`) is in the range, oldest first. Each is `{anime_id, aid, title, poster_url, monitored, monitor_id, kind, number, label, episode_title, air_date, air_time, status}`; `status` is the first of `in_flight`, `upgrade_wanted` (the monitor wants a better file), `have`, `not_aired` (after the server's local date) and `missing`. `air_time` is always null: neither ani.zip's nor AniList's time of day is stored. Scope `read:calendar`. `TestCalendarThroughTheAPI` |
| `GET /calendar.ics` | query as above, all optional (default 30 days back and 120 ahead), and `api_key` | The same episodes as all-day iCalendar events (RFC 5545: CRLF, folded at 75 octets, TEXT escaped), `UID` `kura-anidb-{aid}-{kind}-{number}`, no address or host in any field. Scope `read:calendar`; the only route that reads a key from the address, because a calendar application cannot send a header. `TestCalendarThroughTheAPI`, `TestFoldICS` |
| `GET /storage/roots/{id}/browse` | query `path` (relative, clean; empty for the root) | `{root, path, parent, items: [{name, path, type, video}], total, videos, truncated, importable}`. One `ReadDir` of the folder through the root's counting filesystem and nothing else: no entry is stated, followed or opened, so a reference root is listed the same way (`importable` false). Folders first, at most 2000 entries. `TestManualImportThroughTheAPI` (a listing of a reference root makes exactly one call) |
| `POST /storage/roots/{id}/import/preview` | `{path}` | `{root, path, files, total, titles}`. `acquire.ResolveFolder` (ReadDir, Readlink on a link, Stat; four levels, at most 1000 files) on a root whose probe is healthy, then `importer.Engine.Preview`: each file identified from its names as a scan would, with the release-folder consensus among the previewed files, nothing written. Each file: `{name, link_path, content_path, root, rel_path, size, asset_id, current, manual, status, tier, tier_label, confidence, reason, summary, proposed, candidates, parsed}`; `proposed` only when the identifier would decide alone (`auto`). Refusals: `reference_root`, `root_unhealthy`, `no_media_files`, `dangling_link`, `unmapped_target`, `too_many_files`. `TestManualImportThroughTheAPI` |
| `POST /storage/roots/{id}/import` | `{path, files: [{content_path, episodes}], note?, publish? (default true)}` | `{root, path, imported: [{asset_id, content_path, new, episodes}], created, left_out, publish_job_ids}`. The folder is resolved again and each `content_path` must be one of its video files; episodes are checked as a confirm's are (no percent range here). `importer.Engine.ImportManual` records every listed file in one transaction with a manual identification (the confirm's decision: `manual`/`user`, confirmed, tier inferred). A file not listed is left out; nothing is guessed. Then a publish of every presentation is queued unless `publish` is false. `TestManualImportThroughTheAPI`, `internal/importer` `TestManualImport` |

`GET /anime` takes `monitored` (an enabled monitor or not), `profile_id` (the monitor's profile), `type` (ignoring case) and `airing` (`airing`, `finished`, `upcoming`, `unknown`: a metadata source's own status, else the stored start and end dates against the server's local date), and answers `types` (every type the library holds). Each item gains `monitor` (`{id, enabled, mode, profile_id}` or null), `airing` and `next_air_date` (the earliest stored episode air date from today on). `TestLibraryFiltersAndBulkMonitors`.

`GET /anime/{id}` gains `quality` (`{profile_id, profile_name, monitored, cutoff: {source, resolution}, arr_scored, upgrades_allowed}`, null for a provisional anime): the monitor's profile, or the default one when nothing monitors the anime. In it and in `GET /anime/{id}/episodes` each episode gains `upgrade_wanted` (the monitor wants a better file) and each asset `release_group`, `source`, `quality_score` and `meets_cutoff`, from `acquire.Engine.WantedOf` or, unmonitored, `LibraryOf` without SeaDex; null for a file no profile judged. `TestAnimeHistoryAndQuality`.

`GET /acquisitions` takes `queue=true` (in-flight states plus `failed`, `auth_failure`, `mount_unavailable`, `temporarily_unavailable`), and each list item gains `candidate_title` (the current candidate's display title), `size`, `progress` (`{backend_state, fraction, size, downloaded, at, eta_seconds}` from the engine's last status poll; null when not in flight or not polled since start-up), `state_since` (the newest transition's time) and `stuck` (`{code, since, detail}` or null; codes `not_cached`, `backend_auth`, `mount_unavailable`, `file_missing`, `failed`, `slow_search`, `no_progress`, `waiting_for_files`). Nothing here asks a backend: progress is what `acquire.Engine.Observed` was told by the poll the engine makes anyway. `TestQueueThroughTheAPI`, `TestStuckOf`, `internal/app` `TestAcquisitionProgress`.

## System tasks and setup counts (added 2026-12-03)

| Route | Body | Answer |
|---|---|---|
| `GET /system/tasks` | none | `{items, total}`. Each item is `{key, kind, name, description, scheduled, every_seconds, off_reason, runnable, last_job, next_run_at}`, built by `App.SystemTasks` from the scheduler's plan (`App.Schedules`) and the newest job of each dedupe key; nothing is stored for it. A catalogued task the plan does not hold now is listed with `off_reason`, the sentence that says what would schedule it; a planned kind the catalogue does not know is listed under its kind. One row per library root and per reference root; `monitor_search` (one per monitor, off by default) is left out. `next_run_at` follows the scheduler's rule (the newest job's creation plus the interval, or now when that has passed or no job exists) and is null while a run is queued or running or the task is not scheduled. `TestSystemTasksThroughTheAPI` |
| `POST /system/tasks/{key}/run` | none | `202 {job_id, created}`. Queues the task under the scheduler's key and payload, so a run already queued or running is answered instead (`created` false) and the next scheduled run counts from this one. A task that is not scheduled runs only when it does something anyway (`runnable`: dataset update, backup, a library scan, a reference listing); others answer `409 task_off`, an unknown key `404`. `TestSystemTasksThroughTheAPI` |

`GET /dashboard` gains `setup` (`{indexers, backends, monitors, quality_profiles}`; the first three count enabled rows), so the interface can prompt for what automatic downloads need. `TestDashboardSetupCounts`.

## Events

`GET /events/stream` is Server-Sent Events over the `events` table. Each stream has its own cursor and reads the table itself; the in-process broadcaster (`hub`) only tells the streams that the table has grown, on a 500 ms poll and at once after a request that changed state. So an event written by any code path, in any transaction, also by the command line in another process, reaches the stream in ID order.

- The SSE `id` is the row ID. `Last-Event-ID` (or `?last_event_id=`) resumes exactly after it. Without it the stream starts at the present.
- Each event is written twice, under its kind and as `event: message`; a client uses one form. `onmessage` then sees every event, whatever its kind. `?format=named` or `?format=message` asks for that form alone, also for `job.state`; the default, `both`, is the stream as it was before the parameter existed (2026-12-01). `TestEventStreamFormat` counts the forms per event ID.
- `job.state` messages come from the hub watching the `jobs` table (the same 500 ms poll): a change of state or of the attempt count, never a heartbeat. They are not stored, carry no `id`, and at most 256 wait for one stream. After a reconnect a client reads `GET /jobs`.
- A client that resumes with a `Last-Event-ID` below the retained log (retention deleted events after it) first receives one `stream.gap` message, then what is left. Its payload is `{last_event_id, first_retained_id, missed}`. Like `job.state` it is not a row of the log, carries no `id` and follows `?format=`. A client that gets it should read its state again. The web interface invalidates every query. `TestRetention` covers both sides of the cut.
- A comment line is sent every 20 s.
- A write that the client does not take within 15 s ends the stream: a slow client is dropped, reconnects, and resumes.
- Retention (`internal/app`, the `prune` job) asks the hub for the lowest resume point among the connected streams and deletes nothing at or above it, and nothing younger than an hour. A client that reconnects with a `Last-Event-ID` older than the retained log gets what is left.

## Metrics

`GET /metrics`, Prometheus text format; needs authentication unless `metrics.public` is true. `kura_media_content_opens_total` and `kura_media_content_bytes_read_total` are 0 by construction and say so in their `HELP` lines. Per-root filesystem counters are the sum of what imports stored in `io_counters` and what probes counted since start-up. HTTP counters use the route pattern as the label, never the raw path.

## Web interface

`web/dist` is embedded. When it holds an `index.html`, files are served from it and every other path outside `/api/` gets `index.html`. When it does not (the state of this tree), a small built-in page says the interface is not built.

Text files of 1 kB or more are gzipped once, at the first request for each, and kept (`compress.go`). Every file has an `ETag` over its content, a different one for its compressed form, so a revalidation is a `304`.

## Not done, or weak

- A web interface exists under `web/` (see `docs/development-status.md`, "Web interface") and uses the routes of both sessions of 2026-12-01.
- `GET /webhooks` says nothing about a webhook's last delivery; the interface would need one more request per row. The `convert` answer has counts and no sample of moves. `GET /anime/{id}/related` rows carry no `poster_url`.
- `GET /identifications?status=auto&limit=100` takes about 90 ms on 50,000 files and offset paging far into it about 180 ms (`docs/testing.md`, "Store size and route timings").
- One role (`admin`), one user created by setup. No user management. Two API-key scopes (`read:mapping`, `read:calendar`); no scope for anything that writes. A password change does not revoke API keys.
- The login rate limiter trusts `X-Forwarded-For` only from the configured proxies; behind a proxy that is not configured, every client shares the proxy's address and its limit.
- The Host allow-list accepts every IP address literal when the server listens on a wildcard address. That is safe against rebinding and means a name must be configured before a browser can use it.
- The setup token is compared in constant time and wrong tokens are limited per client address, but the limit is in memory and per address.
- A match rule can be listed and deleted, not edited or disabled through the API. (A mapping override can, since 2026-12-01.)
- Reopening a decision does not remove the match rule that the same confirm may have remembered.
- Deleting a presentation with `unpublish` does not tell the media server.
- `pending_upgrades` counts upgrades under way, not episodes a monitor wants upgraded and has not found.
- A `job.state` message can be missed (a reconnect, more than 256 waiting); nothing replays it.
- `remember` cannot be combined with `provisional`, and bulk confirm has no provisional form: the files of a new show are confirmed one by one.
- The anime list and the dashboard's episode totals are computed in memory from every anime row on each request.
- `GET /dashboard` probes every storage root on each request. A hung mount delays the answer by the filesystem timeout.
- Confirm stores the decision, the percent ranges and the remembered rule in one transaction since 2026-12-14 (`importer.Engine.ConfirmWith`). The re-identification of the folder is a job queued after it, and a provisional confirm still writes its percent ranges in a second transaction.

## Sonarr-compatible API (added 2026-12-03)

`sonarr.go` serves 18 operations under `/api/v3` for request managers such as Seerr ([ADR 0027](../../docs/adr/0027-sonarr-compatible-request-api.md), [sonarr-compat.md](../../docs/sonarr-compat.md)). They are in the route table like every other route, marked `SonarrCompat`: the path is absolute (`Route.fullPath`), the key is also read from the `apikey` query parameter, a session is not accepted, and a key without the scope `sonarr_compat` is refused with `403`. `Handler` lower-cases a path under `/api/v3` before routing, because Sonarr matches without regard to case and Seerr writes `qualityProfile`; an unknown path there is a JSON `404`. Bodies are read with `decodeLenient`, which ignores unknown fields. OpenAPI documents the paths with a path-level `servers: [{url: /}]` and a security scheme `apiKeyQuery`. Tests: `sonarr_test.go` (`TestSonarrCompatAuth`, `TestSonarrCompatRequestFlow`, `TestEpisodeIDRoundTrip`); the route-table tests cover the new routes.

## Radarr-compatible API (added 2026-12-14)

`radarr.go` serves 18 operations under `/radarr/api/v3` for requests of films ([ADR 0034](../../docs/adr/0034-radarr-compatible-request-api.md), [sonarr-compat.md](../../docs/sonarr-compat.md#films-the-radarr-compatible-api)). Radarr's API has Sonarr's version path, so it sits under the URL base `RadarrBase` (`/radarr`), which `system/status` names in `urlBase`. Its routes are marked `SonarrCompat` like the Sonarr ones (absolute path, `?apikey=`, scope `sonarr_compat` only); `Handler` lower-cases paths under both prefixes, and an unknown path under `/radarr/api/v3` is a JSON `404`. A movie is a TMDB movie (`app.MovieOfTMDB`), in the library when one of its anime has a monitor; requests make monitors of origin `sonarr_compat` with reference `tmdb_movie:<id>`. `qualityprofile`, `rootfolder`, `tag` and `config/downloadclient` share the Sonarr handlers. Tests: `radarr_test.go` (`TestRadarrCompatAuth`, `TestRadarrCompatRequestFlow`, on the synthetic datasets with two invented films added in the test).
