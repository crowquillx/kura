# Silo Media Server and its plugin system

Source-level research for Kura, read on 2026-11-30. Nothing here was tested against a running server; every claim comes from reading source and in-repo docs at the commits below, or from the GitHub API for issue state. Claims marked **unverified** were inferred and not traced to the end.

## Sources read

| Repository | Commit | Licence |
|---|---|---|
| `Silo-Server/silo-server` | `a78b690f137e` (2026-11-30) | AGPL-3.0-or-later with a platform-library exception (`PLATFORM-EXCEPTION.md`) |
| `Silo-Server/silo-plugin-sdk` | `2d33be04bb68` (tag `v0.38.0`) | Apache-2.0 |
| `Silo-Server/silo-plugins` (official catalog) | `db3e8096fe61` | Apache-2.0 |
| `Silo-Server/silo-plugin-autoscan-arr` | `52c6a7fbdc32` | no LICENSE file; manifest says `NOASSERTION` |
| `Silo-Server/silo-plugin-metadata-tvdb` | `ef3fdb9d94b3` | AGPL-3.0 |
| `silo-shoko-plugin` (local) | `5d7d46dea238` (v0.8.3) | MIT |
| `crowquillx-silo-plugins` (local, third-party catalog) | `9fd6008009da` | MIT |
| `silo-anilist-sync` (local) | `5e2153dbc0b7` | — |
| `silo-theme-songs` (local) | `a542d133ea4a` | — |
| `rivenmedia/riven-ts` (`packages/plugin-silo`) | `f283dd0ecef8` | — |
| `olivertgwalton/silo-plugins-request-riven` | `894e92cc9e35` | — |

Paths below are relative to `silo-server` unless another repository is named.

## Decisive facts

- A scan opens only **new or changed** files. An unchanged file (same size and mtime, probe data complete) costs one `stat`. There is no switch to skip the probe of a new file, and no plugin hook to supply stream info.
- Silo already probes lazily at playback and on detail pages when probe data is missing. A per-library "defer probe" switch is therefore a small upstream change.
- Silo stores the **symlink path**, not the target. Replacing the target behind a stable link path keeps the file row, the episode and all watch state.
- Deterministic item IDs exist only for TVDB, TMDB and IMDb anchors. AniDB is not an identity namespace anywhere in the server.
- Episode numbering comes from the **file name**. A provider cannot renumber files; it can only describe the numbers the files already carry.
- Local `.nfo` files and sidecar images are a built-in first-tier metadata source. Sidecar images are copied from disk, so they avoid the public-URL rule that blocks artwork from private hosts.
- Requests are TMDB-only. A `request_router.v1` plugin can receive them, with `tmdb`, `tvdb` and `imdb` IDs and an `is_anime` flag.
- `.strm` and remote-URL media are a permanent non-goal, in core and in plugins (`docs/non-goals.md`).

## 1. Plugin SDK

**Language and process model.** Go only (`silo-plugin-sdk/docs/compatibility.md`, "Go Support"). A plugin is a native binary that Silo starts as a child process with hashicorp/go-plugin over gRPC (`internal/pluginhost`, `Host.Start`). The host calls `Runtime.GetManifest`, `Runtime.Configure` and `Runtime.BindHostBroker` (`silo-plugin-sdk/proto/silo/plugin/v1/common.proto`), then the capability services.

- The process gets an allowlisted environment and `GOMAXPROCS` capped at 4. There is no filesystem or network sandbox: the plugin runs as the Silo OS user.
- Silo stops an idle plugin after 30 minutes and restarts it on the next call. `"stay_running": true` in the manifest (SDK v0.33.0) turns idle stops off.
- A plugin must also answer a `manifest` subcommand so Silo can read the manifest at install time.

**Capability types** (`silo-plugin-sdk/pkg/pluginsdk/capability/capability.go`, `KnownTypes`):

| Type | Purpose |
|---|---|
| `metadata_provider.v1` | Search, item, season, episode, image and person metadata. Optional `EpisodeOrders` service. |
| `image_resolver.v1` | Turns plugin-scheme image paths into URLs. |
| `marker_provider.v1` | Fetches and submits intro, credits, recap and preview markers. |
| `media_analyzer.v1` | `Analyze` returns intro and credits ranges only. I found no host caller beyond the client wrapper (`internal/pluginhost/client.go`). It does not carry stream info. |
| `scan_source.v1` | Autoscan source: the host polls `PollChanges` for changed paths. |
| `scheduled_task.v1` | Host-scheduled task with an optional default trigger. |
| `event_consumer.v1` | Receives catalog, scan, job and session events. |
| `http_routes.v1` | Plugin-served HTTP routes and admin pages behind Silo's auth. |
| `request_router.v1` | Fulfils media requests and reports their status. |
| `watch_sync_provider.v1` | Per-profile watch-state export, import and scrobble. |
| `auth_provider.v1` | Password, OAuth2 or overlay-network sign-in. |
| `network_access_provider.v1` | Resident overlay-network provider. |
| `notification_channel.v1` | A notification destination kind. |
| `issue_tracker.v1` | Mirrors problem reports to an outside tracker. |
| `audiobook_backend.v1`, `ebook_backend.v1` | Listed in the SDK README; not relevant here. |

A host refuses a whole plugin if it declares a capability type the host's SDK does not know. Ship new types in separate plugins if older hosts matter.

**Manifest** (`PluginManifest` in `common.proto`): `plugin_id`, `version`, `checksum`, `silo_api_version`, `supported_platforms`, `capabilities[]`, `global_config_schema[]`, `user_config_schema[]`, `http_routes[]`, `assets[]`, `metadata`, `category`, `presentation` (display name, summary, links, `license_spdx`), `stay_running`. Each capability has `type`, `id`, `display_name`, `description`, `subscriptions`, `config_schema`, free-form `metadata`, and typed descriptors for watch sync, request routing, scheduled tasks and others.

**Config.** Each `ConfigSchema` carries a JSON schema and an `admin_form` (fields, sections, conditions, validation, secret flag). Global config reaches the plugin through `Runtime.Configure`. Request-router and scan-source connections (base URL, API key, per-connection config) are stored by the host and sent on every RPC. Watch-sync credentials are per profile and also sent per RPC. A plugin can write its own config with `RuntimeHost.SetGlobalConfigEntry`.

**Calling back into Silo.** `RuntimeHost` (`runtime_host.proto`) offers events, host info, `ListLibraries`, `CheckMediaPresence` (TMDB only), `ListLibraryMedia`, catalog stats, image URL resolution, scoped streams, plugin-to-plugin HTTP and instance state. It has **no** scan trigger, metadata refresh, catalog write or watch-state RPC. Plugins that need the admin API ask the operator for a Silo URL and an admin API key and call `/api/v2/...` over HTTP. `silo-shoko-plugin/internal/silocatalog/admin.go` does this for `refresh-metadata`.

**Versioning.** `silo_api_version` must equal the host's `"v1"` exactly (`internal/plugins/catalog_service.go`). The SDK is semver; additions arrive as new fields or separate services, and unknown fields are dropped.

**Distribution.** A catalog is a JSON file `{"plugins":[{manifest, repo_url, binaries{"linux/amd64":{url, checksum}}, ...}]}`, as in `crowquillx-silo-plugins/repository.json`. Official entries add `tag`, `source_commit`, `checksums_url` and a Sigstore `bundle_url`. An admin adds a third-party catalog URL under Administration → Plugins → Catalog (`POST /api/v2/admin/plugins/repositories`). SHA-256 is always checked; signatures are mandatory only for official plugin IDs (`docs/architecture/plugin-trust.md`). A binary or zip can also be uploaded directly.

**Licensing.** The SDK is Apache-2.0, so a plugin may carry any licence. Official plugins vary (TVDB is AGPL-3.0). Naming guidance: do not use "Silo<Word>" product names or the Silo logo.

## 2. Scanning and media analysis

**Walk.** `walkLogicalTree` (`internal/scanner/scanner.go`) lists directories with `Lstat`, follows symlinks, and collects media files under their logical paths. `scanPaths` then runs `processFile` on a worker pool (`scanner.workers`, default 8; `scanner.max_concurrent_libraries` 1; `scanner.max_concurrent_scoped` 2; `internal/config/db_loader.go`).

**What `processFile` reads:**

| File state | Work |
|---|---|
| Unchanged (size and mtime match, probe complete) | `stat` only (`shouldSkipStableConfirmedScanState`). |
| Only grouping or root assignment changed | Identity columns rewritten; no file I/O (`identityOnlyFastPathEligible`). |
| New, or size or mtime changed, or probe data incomplete | `ComputeOSHash` reads the first and last 64 KiB (`internal/scanner/oshash.go`). `ProbeFile` runs `ffprobe -show_format -show_streams -show_chapters`. Matroska files also get a native Tracks read (`applyMatroskaSubtitleTracks`). PQ video gets a first-frame read. A file with zero duration gets a packet scan of the whole file. |

**Timeouts** (`defaultProbeLimits`, `internal/scanner/probe.go`): 2 minutes per ffprobe run; packet scans get at least 30 minutes. A timeout is retryable and is not recorded against the file. An ffprobe rejection sets `probe_failed_at`, and the file is not probed again until its bytes change.

**Playback-time probing exists.** `PlaybackProbeEnsurer` (`internal/scanner/probe_repair.go`) probes a file whose row lacks critical data (`NeedsCriticalProbeRepair`: probe source, duration, container, codecs, chapters). It runs when a play is prepared and on item and episode detail pages (`internal/catalog/detail.go`, `EnsureProbeOnly`). It is built with a 10-second timeout (`cmd/silo/main.go:1958`), limits itself to four concurrent probes, and coalesces duplicate requests. If data is still missing, playback answers `source_metadata_incomplete` (retryable).

**Per-library switches** (`models.MediaFolder`, `internal/models/media.go`):

| Setting | Default | Reads |
|---|---|---|
| `TrickplayEnabled` | off | Keyframe seeks through the whole file. |
| `ChapterThumbnailsEnabled` | off | One frame per chapter. |
| `IntroDetectionEnabled` | off | Opening audio (up to 10 min) and the last 450 s. |
| `RealtimeMonitoring` | on | inotify only; no file reads. |

Not switchable: OSHash, the scan probe, the playback probe repair, the H.264 copy-safety scan on first play (first 5 seconds), and startup backfills that only touch legacy rows.

**Can a scan avoid probing every remote file?** Partly, today:

- Rescans do not re-open unchanged files.
- There is no per-library or global switch that skips OSHash or ffprobe for a new file. The scanner's ffprobe path is derived from `playback.ffmpeg_path` and falls back to `ffprobe` on `PATH` (`internal/mediaprobe/video.go`, `FFprobePathFromFFmpeg`), so it is never empty in practice. Removing ffprobe would also break playback.
- No plugin capability supplies stream info.

**Smallest upstream change.** Add a per-library flag (say `media_folders.defer_probe`) and honour it in three places in `internal/scanner/scanner.go`:

1. `processFile`: skip `s.probeFile` and `s.confirmNoVideo` when the flag is set, so the row is written with `probe_updated_at` NULL.
2. The two `s.ffprobePath != ""` arguments passed to `scanStateUpdateReasons` and `shouldSkipStableConfirmedScanState` (lines 3179–3180): pass `false` for a deferring library, so rescans do not add a `probe_repair` reason.
3. Optionally `gatherHints`: skip OSHash. This disables `relinkMovedFile`, which matches on hash, size and mtime.

`PlaybackProbeEnsurer.ensureCriticalProbe` already fills the row on first detail view or play, so no playback change is needed. The 10-second budget may be short for a cold debrid file; a per-library timeout would be the natural follow-up. No upstream issue requests this yet (searched 2026-11-30).

## 3. Symlinks, missing files and dead mounts

- **Stored path.** `media_files.file_path` is the link path. Size, mtime and OSHash come from the target, because `fspath.Stat` and `fspath.Open` follow links. Several leaf links to one target are separate rows. Directory links to the same physical directory are deduplicated, so use leaf links.
- **Dangling link in a walk.** `EvalSymlinks` or `Stat` fails, the walk calls `recordWalkFailure`, and the path is **protected**: its rows are not marked missing, and the library gets a `partial_walk` warning (`setPartialWalkWarning`). `docs/architecture/missing-files.md` calls this "a failure, not an absence".
- **Dangling link in a single-file scan.** `ScanFile` → `reconcileVanishedFileIfNeeded` → `mediaFileGone` uses `Stat`, which returns `ENOENT` for a dangling link, so `markVanishedFile` marks the row missing. A file-scope scan of a video normally widens to its directory, where the walk protection applies. The exact-file path runs for a file directly under a library root, a file whose directory is gone, and (**unverified**) the realtime monitor's vanished-file event.
- **Missing rows.** `missing_since` hides the file at once. `scanner.file_removal_grace` (default 24 h, restart needed) keeps the item, its metadata, progress and root claim; a file returning within the grace restores everything. `scanner.empty_trash_after_scan` (default true) deletes rows older than the grace.
- **Root protection** (`scanFolderByRoots`): unreachable roots (`rootcheck`, 5 s timeout), roots that are reachable but empty while rows exist (`suspectEmptyRoots`), and a walk that finds zero files (`empty_root` warning; cleanup needs `POST /libraries/{id}/confirm-empty-root-cleanup`).
- **Kura's layout.** The library root is Kura's local link tree, so it stays reachable and non-empty when the remote mount dies. Only the per-link walk protection applies. That works when dead links fail fast with `ENOENT`.
- **Hung mounts.** The walk has no timeout around `Lstat`, `EvalSymlinks` or `ReadDir` (`readDirectoryWithRetry` notes it cannot interrupt `os.ReadDir`). A FUSE mount that hangs could stall a scan. **Unverified** in practice.

## 4. Item identity

**IDs** (`internal/contentid/contentid.go`, `docs/architecture/deterministic-content-id.md`):

| Item | With a TVDB, TMDB or IMDb anchor | Without |
|---|---|---|
| Series | `series-<provider>-<id>` | `local-<sha256(first file path)[:14]>` |
| Season | `season-<provider>-<id>-<n>` | random Sonyflake |
| Episode | `episode-<provider>-<id>-<s>-<e>` | random Sonyflake |

Anchor preference is TVDB, then TMDB, then IMDb. A `local-` series is renamed to the deterministic ID at its first confirmed match.

**File to episode.** `media_files.content_id` is the series. `season_number` and `episode_number` are parsed from the path (`internal/naming/episode.go`). `episode_id` links to the `episodes` row, unique on `(series_id, season_number, episode_number)`. Several files on one episode are versions.

**Release upgrades:**

| Scenario | Result |
|---|---|
| Same path, new bytes | `Upsert ON CONFLICT (file_path)` keeps the row, `content_id` and `episode_id`. The file is re-hashed and re-probed. Watch state untouched. |
| Old path gone, new path, same SxxEyy in the same show folder | Old row marked missing; new row links to the **existing** episode row. Watch state survives. Risk only if the show has no present file for longer than the grace. |
| Same bytes moved | `relinkMovedFile` moves the row when size, OSHash and mtime match and the old path is gone. |

**Watch state.** `user_watch_progress` is keyed `(user_id, profile_id, media_item_id)`, where `media_item_id` is the episode `content_id`. `user_watch_history` also stores `watch_identity` (JSONB: `stable_type`, `provider_ids`, `series_provider_ids`, `season`, `episode`; migration `101_watch_history_identity.sql`), filled by `StableIdentityResolver.ResolveHistoryIdentity` (`internal/watchstate/identity.go`) from TVDB, TMDB and IMDb IDs. `HistoryReconciler` re-points orphaned history rows by those IDs. Per-user rows have no foreign key to items and outlive a deleted item, so an anchored item that is deleted and re-created gets its state back; an unanchored one does not.

**Provider IDs.**

- Series level: `media_item_provider_ids(content_id, provider, provider_id, item_type)` with `UNIQUE (provider, provider_id, item_type)`. `normalizeDurableProviderIDs` uses a deny-list (`metadb`, `_filepath`, `oshash`, `manga_series`), so a custom key such as `anidb` returned by a metadata plugin should persist. **Unverified** end to end.
- Episode level: only `tmdb_id`, `tvdb_id` and `imdb_id` columns, each with a partial unique index (`006_episode_external_ids.sql`).
- Path tags and NFO `<uniqueid>` recognise only tmdb, tvdb and imdb (`internal/naming/folderid.go`, `internal/metadata/nfo/ids.go`). There is no `{anidb-N}` tag.
- Custom keys never become a `content_id` anchor.

**Cross-library merging.** Items are global. `findExistingByProviderIDs` and `findDurableProviderIDOwner` are not scoped to a library, so two shows that claim the same TVDB, TMDB or IMDb ID merge or conflict. Per-library presence lives in `media_item_libraries` and `episode_libraries`.

This matters for anime: several AniDB entries usually map to one TVDB series. Giving each AniDB-entry show the same TVDB ID would collide.

## 5. Targeted updates

| Mechanism | Auth | Notes |
|---|---|---|
| `POST /api/v2/scan` `{library_id?, path?}` | Admin API key | Path may be a root, directory or file. A video file widens to its directory. Coalesces with a running scan of the same scope. Not retry-safe. (`docs/scan-api.md`) |
| `POST /api/v2/autoscan/webhooks/{token}` | Token in URL only | Accepts a Sonarr or Radarr JSON envelope (`internal/autoscan/arrwebhook/parse.go`, `Parse`). `Download` imports, `Rename`, `EpisodeFileDelete`, and `SeriesDelete` with `deletedFiles: true` are handled; a `Download` payload's `deletedFiles` reconcile replaced files. Durable ingest before `202`. |
| `scan_source.v1` plugin | Host-owned | The host polls `PollChanges` with an opaque marker. Changes carry a scope: `FILE` (scan; a deleted media file is marked missing), `SUBTREE` (scan a directory without checking it exists), `AUTO` (scan the parent). The global poll interval defaults to 600 s; a per-source interval can only lengthen it. More than 1,000 targets in one poll become full library scans. (`silo-plugin-sdk/docs/scan-source.md`) |
| Realtime monitoring | None | inotify on local library folders, on by default. A created symlink and a file renamed into place are both reported as file changes after 5 quiet seconds. Network filesystems are not watched. Changes made while Silo was down are not replayed. (`docs/architecture/realtime-monitoring.md`) |
| `POST /api/v2/admin/autoscan/trigger` | Admin | Polls every enabled source now. |

Autoscan debounce (default 60 s) drops a repeat report only when the file's size, mtime and inode are unchanged.

A scan of a directory that no longer exists leaves its rows in place; report the parent too. A subtree scan of a deleted folder whose parent still exists does remove its titles (`scopeRootVanished`).

**Metadata refresh.** `POST /api/v2/admin/items/{id}/refresh-metadata` (`mode`: `quick`, `complete`, `reset`) and `POST /api/v2/libraries/{id}/refresh-metadata`. A plugin cannot trigger either through `RuntimeHost`.

**Riven.** `riven-ts/packages/plugin-silo` hooks `riven.media-item.download.success` and calls `POST /api/v2/scan` with each new file's directory, after checking `GET /api/v2/scan/capabilities`. It needs an admin API key and does nothing else. A separate community plugin, `silo-plugins-request-riven`, implements `request_router.v1` against riven-rs's GraphQL API and a `scan_source.v1` fed by Riven's outbound webhook through an `http_routes.v1` route.

## 6. Metadata provider contract

**Match flow** (`internal/metadata/service.go`, `processInternal`). The host sends `Search` with the parsed title and year, and `provider_ids` holding any tmdb, tvdb or imdb hints plus `_filepath`, the absolute path of a representative file. `silo-shoko-plugin` relies on `_filepath`: it reads its own `[Shoko Group=<id>]` token from the path in `Search` and returns one exact result. `GetMetadataRequest.file_path` is also set. The plugin's own ID is stored under its capability ID.

**What a provider returns.** `MetadataItem`: titles, `title_language`, `title_is_fallback`, `title_aliases`, overview, genres, studios, people, ratings, dates, status, artwork paths, free-form `provider_ids`. `SeasonRecord`: number, title, overview, air date, poster, backdrop. `EpisodeRecord`: season and episode numbers, title, overview, air date, runtime, still, `provider_ids`, and optional `absolute_number`.

**Numbering.**

- A provider may use any season and episode numbers; season 0 is Specials. The host matches by the numbers parsed from file names.
- `absolute_number` is **ignored** by the host: no code reads it.
- A file whose numbers have no provider record gets a placeholder titled `Episode N` (`synthesizeFallbackSeriesStructure`).
- A provider episode with no file is stored but hidden.
- `EpisodeOrders` and the library's `EpisodeOrderProvider` are restricted to `tvdb` and `tmdb` (`ValidEpisodeOrderProvider` in `internal/models/episode_order.go`, plus a database CHECK). A third-party plugin is never asked for an alternative ordering.
- Bare absolute file numbers (`Show - 045`) link only within season 1, unless an admin sets a TVDB or TMDB episode order on the series.

**Chain and fallback.** Each library has one chain per level (movie, series, season, episode) in `library_provider_chains`, with the local NFO tier pinned first. Without an explicit episode order, `mergeSeriesByNumber` unions every episode-chain provider's episodes by `(season, episode)`; the earlier provider wins and later ones fill empty fields. So TVDB or TMDB in the same chain adds episodes at numbers the plugin does not use, and attaches its episode IDs to whatever sits at the same number.

**Upstream issues** (GitHub API, 2026-11-30):

| Item | State | Meaning |
|---|---|---|
| #4605 | Closed 2026-11-24 | Scheduled and on-demand refreshes ignored the library chain and pulled TMDB and TVDB episodes into plugin-only libraries. |
| PR #4606 | **Merged 2026-11-24** | Refreshes that name no library now use the chains of the libraries holding the item (`withItemChainScope`, `internal/metadata/chain_scope.go`). It does not remove rows created earlier. |
| #4613 | **Open** | Items with no library keep their episodes' TMDB, TVDB and IMDb IDs, which are unique, so the show that now holds the files cannot store them and keeps `Episode N` placeholders. |
| PR #5631 | Open | Partial fix for #4613 (releases a kept rebind source's episode IDs). |

`silo-shoko-plugin` works around #4613 by clearing those IDs on the old show's episodes through `PATCH /api/v2/admin/items/{id}/metadata`.

**Other limits.** Auto-match prefers candidates with a tmdb, tvdb or imdb ID once any candidate has one (`selectInitialMatch`, `internal/metadata/match_candidates.go`). `episodeHasProviderMatch` checks only those three IDs, so plugin-only episodes may be refreshed repeatedly (**unverified**).

**Artwork.** `imagecache.New` sets `enforcePublicURLs: true` (`internal/imagecache/imagecache.go`) and downloads through `internal/netguard`, which refuses private, CGNAT, loopback and link-local addresses. No setting allows private addresses for plugin artwork. When caching is refused, the provider URL stays on the item and clients must reach it themselves.

**Local NFO and sidecars** (`docs/architecture/local-nfo-metadata.md`, `internal/metadata/nfo`). A built-in provider, on by default and first in every chain:

- Reads `tvshow.nfo`, `season.nfo` and `<basename>.nfo` beside episodes: titles, plot, dates, genres, studios, cast, ratings, status, `<namedseason>` season titles.
- Reads sidecar images: series `poster`, `fanart`; season `seasonNN-poster` or a `poster` in the season folder; episode `<basename>-thumb`. They are copied from disk into Silo's image cache, so the public-URL rule does not apply.
- NFO and image files must be regular files under 4 MiB. Symlinked leaves are skipped.
- Precedence is admin locks, then local, then remote, then file names.
- Only tmdb, tvdb and imdb `<uniqueid>` types are kept.
- Episode `<uniqueid>`s are dropped when the NFO declares numbers other than the file name's.

**Admin overrides.** `POST /api/v2/admin/items/{id}/match/apply` accepts a free-form `provider_ids` map and pins the item. `PATCH /admin/items/{id}/metadata` edits fields and `locked_fields`.

## 7. Requests and watch state

**Requests** (`internal/requests`, `docs/architecture/media-requests.md`). Silo has a full request system: discovery, approval policy, quotas, routing rules and a status track.

- Discovery and creation are TMDB-only (`tmdb_id is required`). A title missing from TMDB cannot be requested.
- A `request_router.v1` plugin receives `Fulfill` and `CheckStatus` with `media_type`, title, year, `external_ids` (`tmdb`, plus `tvdb` and `imdb` when known), `is_anime`, requester identity, requested `seasons`, qualities and the admin-configured connection (`routerDescriptor`, `internal/requests/provider.go`). There is no AniDB ID.
- Routing rules can send anime to a specific connection.
- The host polls `CheckStatus` every 5 minutes (`reconcile_requests`), or every minute for a plugin that declares `reports_download_progress`.
- Completion: the plugin reports `completed`, or the host finds the title in the catalog by tmdb, tvdb or imdb ID (`CatalogPresence.Lookup`).
- A plugin may declare `supports_seasons`, `api_key_optional`, `base_url_optional` and custom status wording.
- The official arr and Seerr routers live in a separate "approved community" catalog.

**Watch-state hooks.**

| Hook | What it gives |
|---|---|
| `watch_sync_provider.v1` | Per-profile connections. The host sends `MARK_WATCHED`, `MARK_UNWATCHED`, scrobble start, pause and stop, ratings, favourites and watchlist events, and imports through `ListRemoteState`. Identity is `imdb`, `tmdb` and `tvdb` only (`watchIDs`, `internal/watchsync/plugin_provider.go`), plus title, year, season, episode and `media_item_id`. No file path, no AniDB ID; `absolute_episode_number` is never set. |
| `event_consumer.v1` | `session.started`, `paused`, `resumed`, `stopped`, and `catalog.item.changed`, `catalog.library.changed`, `scan.*`. Payloads carry `content_id`, not provider IDs or paths. |
| HTTP API | `watch:read` and `watch:write` scopes: `/history`, `/progress`, `POST`/`DELETE /watched/{id}`, `POST /sync/progress`. An account key acts as a profile with `X-Profile-Id`. |

`silo-shoko-plugin/watchsync.go` shows the workable pattern: take `media_item_id` from the event, read the item from Silo's catalog API, and recover the external identity from the file name. `silo-anilist-sync` instead maps tmdb and tvdb IDs through AniBridge, Anime-Lists and ARM data.

## 8. Playback

- `ServeDirectPlay` (`internal/playback/directplay.go`) opens `media_files.file_path` with `os.Open` and serves it with `http.ServeContent`, so range requests pass straight to the mount. The OS follows the symlink.
- The planner (`PlanPlaybackV3`) prefers the original file, then a copy remux, then an encode.
- Transcode nodes default to `source_access=local` and need the same path on their own mount. `source_access=core` streams the bytes from the API server (`docs/architecture/transcode-nodes.md`).
- `.strm` files and HTTP URL sources are not supported and will not be. Issue #3015 asking for STRM playback is closed. A remote source must appear as a normal POSIX path.

## 9. Native anime awareness

Very little.

- `internal/animeids` loads Kometa's Anime-IDs list into `anime_ids` keyed by TVDB or IMDb ID. It stores no AniDB IDs. Its only use is `detectAnime` (`internal/requests/anime.go`), which also checks TMDB's anime keyword and Japanese animation, and sets `is_anime` for request routing.
- The file-name parser handles `[Group] Title - 01`, trailing episode numbers, `v2` suffixes and three-digit numbers inside a season folder.
- AniList appears only in manga code. There is no AniDB, MAL, Kitsu or Shoko identity, no absolute-number matching from providers, and no anime library type.
- The TVDB plugin at this commit fetches only the aired order and does not implement `EpisodeOrders`.

## Recommended integration design for Kura

Kura stays an external service. Silo sees a local directory tree that Kura owns, plus one thin plugin that forwards host calls to Kura's HTTP API.

### Library tree

- Kura writes a tree on local disk: real directories, one **leaf symlink** per episode pointing into the remote mount, and regular `.nfo` and image files.
- One show per AniDB anime. Path: `<Title> [AniDB Anime=<aid>]/Season 01/<Title> - S01E<epno> [AniDB Anime=<aid>].mkv`. Specials and other AniDB episode types go in `Season 00` with fixed number ranges per type, as `silo-shoko-plugin` does. The `[AniDB Anime=<id>]` token is the convention `silo-theme-songs` already reads.
- The link name never contains release details (group, resolution, codec). Only the target changes on an upgrade.
- One Silo series library rooted at the tree, with trickplay, chapter thumbnails and intro detection off, and realtime monitoring on.

### Stable identity across upgrades

- **Upgrade by retargeting.** Create the new link under a temporary name and `rename(2)` it over the old one. Silo sees the same path with a new size and mtime, keeps the file row and the episode, and re-probes once. If the container extension changes, the path changes; the new file still links to the same episode by SxxEyy.
- **Kura owns the mapping.** Kura created every path, so `link path → AniDB episode` is exact in Kura's database. Do not depend on Silo storing AniDB IDs.
- **Do not tag shows with `{tvdb-N}` by default.** Several AniDB entries share one TVDB series, and a shared ID merges or conflicts items. Untagged shows get a `local-` series ID and random episode IDs that live as long as the item lives.
- **Protect the item.** Raise `scanner.file_removal_grace` well above 24 h (for example 30 days). Never remove a show's last link until a replacement is in place. Leave dead links dangling rather than deleting them during an outage.
- **Keep a second copy of watch state.** Mirror it into Kura through the watch-sync hook below, so an item that is lost can be restored with `POST /watched/{id}`.

### AniDB-ordered presentation

- File names carry AniDB numbering; Silo adopts whatever numbers the files have.
- Write `tvshow.nfo`, `season.nfo` and per-episode `.nfo` files with titles in the user's language, plots, air dates, genres, studios and cast, and sidecar `poster`, `fanart`, `seasonNN-poster` and `<basename>-thumb` images. This is the built-in first tier, needs no plugin, and avoids the public-URL artwork rule.
- Set the library's provider chain to local metadata only at the series, season and episode levels. This keeps TVDB and TMDB from adding episodes at their own numbers (#4605) and from taking unique episode IDs (#4613).
- A `metadata_provider.v1` plugin is the fallback if NFO proves too limited (title aliases, rating sources, person photos). It would read the `[AniDB Anime=<id>]` token from `_filepath`, as the Shoko plugin does, and would need public artwork URLs.

### No scan-time probing of remote files

No configuration achieves zero reads today. Reduce and control them:

- Rescans cost one `stat` per file, so only arrivals and upgrades are opened.
- Kura probes each release itself before linking it. Put a read cache in front of the remote mount so Silo's head and tail reads and its ffprobe hit bytes Kura already fetched.
- Link files only when they are ready to be read, and lower `scanner.workers` if the mount throttles.
- Propose the per-library `defer_probe` switch from section 2 upstream. It is three call sites in `internal/scanner/scanner.go`, and playback already probes lazily.

### Incremental updates

- Ship a Kura plugin with `scan_source.v1`. `PollChanges` reads Kura's change journal from the stored marker and returns `FILE` changes for added, retargeted and removed links and `SUBTREE` changes for new or removed show folders, with `emits_native_paths: true`. The marker makes delivery replay-safe across restarts of either side. Set the global Autoscan poll interval to 30–60 s.
- Realtime monitoring picks up link creation and rename within seconds for free, because the tree is on local disk.
- A nightly full library scan remains the repair path.
- Do not report paths while the remote mount is down. Kura should check mount health before emitting changes and before deleting any link.

### Requests and watch state

- The same plugin declares `request_router.v1` with `supports_seasons` and `reports_download_progress`. The connection's base URL and API key point at Kura. Kura maps the TMDB or TVDB ID and requested seasons to AniDB entries with Anime-Lists data. An admin routing rule sends `is_anime` requests to Kura.
- The same plugin declares `watch_sync_provider.v1`. On each event it resolves `media_item_id` to a file path through Silo's catalog API and looks the path up in Kura.

## Unresolved questions

1. Does an NFO-only show with no tmdb, tvdb or imdb ID reach a stable matched state, and does `episodeHasProviderMatch` cause repeated refreshes for it?
2. Does a scan that sees a changed `.nfo` or sidecar image re-read it, or does Kura have to call `refresh-metadata` with an admin key?
3. With untagged shows, does a request ever show as "in library"? Presence lookup needs a tmdb, tvdb or imdb ID on the catalog item. Is a plugin-reported `completed` enough, and does the request link to the item?
4. Would tagging only the AniDB entry whose numbering equals TVDB season 1 be safe? It would give deterministic IDs, request presence and stock marker lookups for those shows.
5. Does the realtime monitor follow or skip leaf links whose targets sit on a FUSE mount? The docs list NFS, SMB, CephFS and 9p only. Does its vanished-file event mark a row missing without a root check?
6. Does a hung FUSE target stall a scan, given the walk has no timeout on `Lstat`, `EvalSymlinks` and `ReadDir`?
7. Is the 10-second playback probe budget enough for a cold remote file, and how do clients behave on `source_metadata_incomplete`?
8. Do unprobed rows (no duration, codecs or container) display correctly in listings and in Jellyfin-compatible clients? This decides whether `defer_probe` is acceptable upstream.
9. Do the first-party clients handle episode numbers above 999 in season 0, and one show per AniDB entry at library scale?
10. Is a custom `anidb` provider ID returned by a metadata plugin persisted and returned by the catalog API? The deny-list suggests yes; not traced.
11. Would upstream accept a `catalog_source`-style capability (plugin submits hierarchy and file bindings, host validates and writes)? `silo-shoko-plugin/VIABILITY.md` proposes it; no upstream issue exists.
12. How does `user_config_schema` reach a plugin? Not found.
