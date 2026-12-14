# Acquisition and storage backends

Research date: 2026-11-30. Scope: Decypharr, NZBDav, Altmount, native debrid APIs, and the qBittorrent, SABnzbd, Torznab, Newznab and Prowlarr contracts that Kura must speak as a client. No live private service was contacted. Statements are from source unless marked otherwise.

## Sources read

| Project | Repository | Commit | Commit date | Licence | Notes |
|---|---|---|---|---|---|
| Decypharr | `github.com/sirrobot01/decypharr` | `d6f8df094dfe58eff16932f64c5e13bc24ae1d3a` (tag `v2.7.2`) | 2026-10-29 | MIT | Go 1.26. Docs for decypharr.com live in `docs/src/content/docs/` of the same repo and were read there. |
| NZBDav | `github.com/nzbdav-dev/nzbdav` | `0c7d8e215e0602fa4bfb3fa358ee46cecc6ba76d` (version 0.6.4) | 2026-09-03 | MIT | C#. README states the project is no longer maintained. |
| Altmount | `github.com/javi11/altmount` (module path now `github.com/kipsilabs/altmount`) | `a5d00bde9fb01e02223408425b0bf144d486849b` (latest tag `v0.4.0`) | 2026-11-29 | MIT | Go. Actively maintained. |
| Prowlarr | `github.com/Prowlarr/Prowlarr` `develop` | `f09eaa820b68a95e950258909d684f74f20aa19a` | read 2026-11-30 | GPL-3.0 | Only five files fetched (see section 8). |
| Prowlarr indexer definitions | `github.com/Prowlarr/Indexers` `master` | `4997a257e202e84d9f35a26a3ca37c08c1ca1f9e` | read 2026-11-30 | | `definitions/v11/nyaasi.yml` only. |
| Nakama | local `shoko-companion` checkout | not recorded | | | README, `docs/configuration.md`, `db/queries/jobs.sql`, `internal/filesystem`, `internal/jobs` comments. |

The deployed Decypharr image is `cy01/blackhole:latest`. Its exact version was not checked. Everything below describes `v2.7.2`; compare `GET /version` on the instance before relying on a detail.

Official API pages fetched: `api.real-debrid.com`, `docs.alldebrid.com`, `api.torbox.app/openapi.json` (first 100 KB only), `animetosho.org/about/api`. Premiumize and part of TorBox are from memory and are marked "unverified".

---

## 1. Decypharr qBittorrent-compatible API

Mounted at `<url_base>/api/v2` (`pkg/server/server.go:121`). Routes are in `pkg/server/qbit/routes.go`, handlers in `pkg/server/qbit/http.go`, types in `pkg/server/qbit/types.go`.

### Routes

| Route | Methods | Auth | Behaviour |
|---|---|---|---|
| `/auth/login` | POST | form `username`, `password` | Sets cookie `SID`, body `Ok.` |
| `/app/version` | GET | none | Fixed string `v4.3.2` |
| `/app/webapiVersion` | GET | none | Fixed string `2.7` |
| `/app/preferences` | GET | yes | `save_path` = `download_folder`, `temp_path` = `<download_folder>/temp` |
| `/app/buildInfo` | GET | none | Fixed values |
| `/app/shutdown` | GET | none | 200, does nothing |
| `/torrents/info` | GET, POST | yes | Lists queue entries with `protocol == torrent` |
| `/torrents/add` | POST | yes | Submit magnet, URL or `.torrent` |
| `/torrents/delete` | POST | yes | Removes the queue entry only (section 5) |
| `/torrents/files` | GET, POST | yes | Per-file name and size |
| `/torrents/properties` | GET, POST | yes | Mostly synthetic values |
| `/torrents/categories` | GET, POST | yes | Map of name to `{name, savePath}` from config `categories` |
| `/torrents/createCategory` | POST | yes | Appends to an in-memory list; not persisted |
| `/torrents/setCategory` | POST | yes | See warning below |
| `/torrents/addTags`, `/removeTags`, `/createTags` | POST | yes | Tags stored on the entry |
| `/torrents/tags` | GET, POST | yes | In-memory tag list |
| `/torrents/pause`, `/resume`, `/recheck` | GET, POST | yes | Return 200 and do nothing |

Not implemented: `sync/maindata`, `torrents/filePrio`, `torrents/setLocation`, `torrents/trackers`, `torrents/rename*`, `transfer/*`. File selection is therefore not possible through this API.

### Authentication

Source: `pkg/server/qbit/context.go`. Credentials are read in this order: `Authorization: Bearer <token>`; `Authorization: Basic <base64 user:pass>`; cookie `sid` or `SID`.

With `use_auth` on, any one of these passes: the Decypharr username and password; the Decypharr API token sent as the password or as the bearer token; or credentials that match a registered Arr for that category. With `use_auth` off, every request passes. In that mode the username is treated as an Arr host URL and the password as its API key; Decypharr probes the Arr and, if the probe succeeds, registers it under the category name.

The `SID` cookie is `base64url(username|password|first 16 hex of sha256(username|password + secret))`. It contains the password in recoverable form. Kura should send `Authorization: Bearer <api token>` on every request and skip `/auth/login`.

The category selects the Arr entry: `manager.Arr().Get(category)`. An unknown category becomes a throwaway `arr.Arr{Name: category}` that only routes the download. A category is mandatory for adds: `AddNewTorrent` returns `arr is required` when it is empty (`pkg/manager/processor.go`).

### `torrents/add`

`Content-Type` must be `multipart/form-data` or `application/x-www-form-urlencoded`; anything else is 400.

| Form field | Meaning in Decypharr |
|---|---|
| `urls` | Newline-separated. `magnet:` links, or `http(s)` URLs that Decypharr fetches itself (`utils.GetMagnetFromUrl`). |
| `torrents` | Multipart file field, repeatable. |
| `category` | Required. Becomes `Entry.Category` and the symlink subfolder. |
| `debrid` | Custom. Name of the debrid to use. An Arr's configured `selected_debrid` wins over it. |
| `sequentialDownload=true` | Overloaded: forces action `download` (copy to local disk). |
| `firstLastPiecePrio=true` | Overloaded: strip tracker URLs from the magnet. |
| `savepath`, `paused`, `tags`, `rename` | Ignored. |

There is no per-request action or `download_uncached` field on the qBit route. The action is the global `default_download_action` (`symlink` by default; `download` and `none` are the others). `download_uncached` comes from the Arr entry for that category, else from the debrid's own `download_uncached` setting.

The call is synchronous. Decypharr submits to the provider and polls it (2 s sleeps in `RealDebrid.CheckStatus`) before answering, so the HTTP response is the verdict:

| Outcome | Response |
|---|---|
| Accepted (cached, or uncached with `download_uncached` true) | 200, empty body (real qBittorrent returns `Ok.`) |
| Same hash already in the queue | 200, nothing done |
| Same `provider:hash` accepted in the last 5 minutes | 200, nothing done (`pkg/manager/submission_gate.go`; the window slides on every repeat) |
| Provider slot limit | 200; entry is created with provider status `queued` and retried |
| Not cached and `download_uncached` false | 404, JSON `{"error","code":"torrent_not_cached","retryable":true,"permanent":false}` |
| Blocked by provider | 451, `code: torrent_blocked`, `permanent: true` |
| Bad magnet or torrent file | 400, `code: invalid_magnet` or `invalid_torrent` |
| Other provider failure | 502, `code: provider_error`, `retryable: true` |

The duplicate check looks at the queue only, not at the library store. Re-adding a hash whose queue entry was deleted submits it to the provider again and can leave a duplicate torrent on the account.

### `torrents/info`

Query: `category`, `filter` (compared literally against the state string), `hashes`. Sorted by `added_on`.

`hashes` is read with `r.Form["hashes"]` and is **not split on `|`**. `hashes=a|b` matches nothing. Send one `hashes` parameter per hash, or filter by category and match client-side. The same applies to `torrents/delete`, where an unmatched value is silently ignored and still returns 200.

Fields returned (`Torrent` in `types.go`): `hash`, `name`, `size`, `progress` (0 to 1), `dlspeed`, `eta`, `num_seeds`, `state`, `category`, `save_path`, `content_path`, `added_on`, `completion_on` (always 0), `amount_left`, `downloaded`, `magnet_uri`, plus non-standard `debrid` (active provider name), `debrid_id` (always empty) and `files` (same array as `torrents/files`).

| `state` | Meaning |
|---|---|
| `downloading` | Submitted; provider still downloading, or post-download action running |
| `queuedDL` | Provider status `queued` (slot limit) |
| `pausedUP` | Complete; action finished |
| `error` | Failed; text is only in `/api/torrents` (`last_error`) |
| `pausedDL` | Defined, never set |

`save_path` is `<download_folder>/<category>`. `content_path` is `<download_folder>/<category>/<name without extension>` and is set at add time, before the folder exists.

### `torrents/files` and `torrents/properties`

`torrents/files?hash=<hash>` returns `[{"index","name","size"}]`. `size` is the exact byte count reported by the provider. Limits that matter:

- `name` is the basename only. Every provider adapter applies `filepath.Base` (`realdebrid.go:215,338`, `alldebrid.go:268`, `torbox.go:337`, `premiumize.go:477`). Two files with the same basename in different directories collapse into one entry.
- Files are filtered by `allowed_file_types`, `min_file_size`, `max_file_size` and the sample filter before they are stored. The list is not the torrent's full file list.
- The source is a Go map, so order and `index` change between calls.
- It reads the queue entry. After the queue entry is deleted it returns 404.

For Real-Debrid the file list exists as soon as the add returns, cached or not. A source comment says some providers list files for uncached torrents only after the download finishes.

`torrents/properties?hash=` returns `addition_date`, `total_size`, `dl_speed` and fixed filler. It has no `save_path`.

### Completion

Polling: `state == "pausedUP"` and `progress == 1`. `completion_on` is not usable.

Push: if `notifications.callback_url` is set, Decypharr POSTs JSON `{hash, name, status, event, category, debrid, content_path, error, message}` with `event` `download_complete` or `download_failed` (`pkg/notifications/callback.go`). Treat it as a hint and confirm by polling.

On completion with action `symlink`, Decypharr also reads the first and last 2 MB of up to five media files through the mount to warm its cache (`WarmFileCache`, `pkg/manager/mount.go`) unless `skip_pre_cache` is true. That is a content read done by Decypharr, not by Kura.

### Symlink layout

`pkg/manager/downloader.go`, `processSymlink`:

```
<download_folder>/<category>/<entry name without extension>/<file basename>
    -> <mount_path>/__all__/<folder name>/<file basename>
```

The tree is flat: one directory per entry, no subdirectories. Decypharr finds each target by walking the entry's mount directory and matching basenames, waits up to 30 minutes for the files to appear, then checks each link with `lstat`, `stat` and an `open`/`close`.

`<folder name>` depends on the global `folder_naming` setting (`storage.GetTorrentFolder`): `filename` (default, the provider's name), `original`, `filename_no_ext`, `original_no_ext`, or `infohash`.

Multi-season packs: unless `skip_multi_season` is true, a torrent whose files span several seasons is split into synthetic per-season queue entries with their own names and identifiers, and the parent is marked complete (`pkg/manager/multiseason.go`). Kura should run Decypharr with `skip_multi_season: true`.

With action `none`, the queue entry is deleted the moment the entry completes, so `torrents/info` never shows it as complete.

---

## 2. Decypharr REST API

Routes are in `pkg/server/routes.go` and `pkg/server/server.go`. Auth: `Authorization: Bearer <token>` or `Token <token>`, or a session cookie. The published `reference/api.md` is out of date in places (it shows `DELETE /api/torrents?category=&hash=` and a JSON body for `/api/add`); the source below is authoritative.

| Route | Purpose |
|---|---|
| `GET /version` | Public. `{"version","channel"}` |
| `GET /api/torrents` | Queue entries of both protocols. Query: `page`, `limit` (max 100, default 20), `search`, `category`, `state`, `sort_by`, `sort_order`. Response `{torrents, total, page, limit, total_pages, has_prev, has_next, categories}`. Each item is the full `storage.Entry`. |
| `POST /api/add` | Multipart. Fields: `arr` (category), `action` (`symlink`, `download`, `none`), `debrid`, `callbackUrl`, `downloadFolder`, `skipMultiSeason`, `downloadUncached` (only `true` is honoured), `rmTrackerUrls`, `urls` (newline list), `files` (torrent files), `nzbURLs`, `nzbFiles`. Returns an array of `ImportRequest` with `id`, `status`, `error`. Errors are reported per item with HTTP 200. |
| `DELETE /api/torrents/{category}/{hash}?removeFromDebrid=true` | Deletes the queue entry and symlink folder; with the flag also the library entry and the provider torrent. `{category}` is ignored. |
| `DELETE /api/torrents?hashes=a,b&removeFromDebrid=true` | Bulk form, comma-separated. |
| `GET /api/browse/` | Mount root groups |
| `GET /api/browse/{group}` | Entries in a group, paginated |
| `GET /api/browse/{group}/{torrent}` | Files of one entry: `entries[]` with `name`, `path`, `size`, `mod_time`, `is_dir`, `info_hash`, `active_debrid`, `kind`. `limit` max 100. |
| `DELETE /api/browse/torrents/{id}`, `/batch` | Delete library entries (and provider torrents) |
| `GET /api/browse/download/{torrent}/{file}` | Streams content. Kura must not call it. |
| `GET /api/repair/health?status=broken`, `/health/{name}`, `POST /health/{name}/check` | Per-entry health (section 4) |
| `POST /api/repair/run`, `/stop`, `/fix`, `/clear`, `/recheck/media`; `GET /api/repair/status`, `/runs`, `/runs/{id}` | Repair sweeps |
| `GET /api/arrs`, `/api/arr/*` | Arr registry and reacquire jobs |
| `GET/POST /api/config`, `POST /api/refresh-token`, `POST /api/strm/regenerate`, `POST /api/mount/cache/cleanup`, `/purge` | Admin |
| `GET /debug/stats`, `/debug/ingests`, `/debug/ingests/{debrid}`, `/debug/logs` | Diagnostics |
| `POST /webhooks/tautulli` | Triggers a targeted or full repair |
| `/webdav/*`, `/stream/*` | Content access. Not for Kura. |

Useful `storage.Entry` JSON fields from `/api/torrents`: `protocol`, `info_hash`, `name`, `original_filename`, `size`, `active_provider`, `providers{<name>: {id, status, files}}`, `files{<name>: {id, name, size, deleted, infohash}}`, `state`, `status`, `progress`, `is_complete`, `bad`, `category`, `save_path`, `content_path`, `last_error`, `action`, `download_uncached`. `files[].id` is a random 8-byte identifier that survives repairs and renames (`storage.assignFileIDs`).

There is no health or readiness route. The container health check calls `/api/v2/app/version` and `/version` (`cmd/healthcheck/main.go`). The mount root also has a `version.txt` file, which is a cheap liveness probe for the mount.

### Cache check before adding

There is none over HTTP. `Client.IsAvailable(infohashes)` exists in `pkg/debrid/common/interface.go` and is implemented for Real-Debrid, TorBox, Premiumize and Debrid-Link (AllDebrid returns `ErrAvailabilityUnsupported`), but no handler calls it. The Real-Debrid implementation calls `/torrents/instantAvailability`, which Real-Debrid no longer documents.

The working probe is the add itself: add with `download_uncached` false and read the status code. On a miss Decypharr has already added the magnet, selected files, seen a non-`downloaded` status, and deleted the torrent again (`SendToDebrid`, `processor.go`). This costs three or four provider calls per probe and briefly starts a download on the account.

### `download_uncached`

Resolution order: per-Arr `download_uncached` if set, else the debrid's `download_uncached`. When false, an uncached add is rejected with the 404 above and nothing is left in the queue. When true, the entry stays `downloading` and a 30 s loop (`refresh_interval`) polls the provider until it is `downloaded`, then runs the action. `remove_stalled_after` deletes entries that made no progress. A provider-side error marks the entry `error` and deletes the provider torrent.

### Hearsay

`pkg/hearsay` records cache hits and misses and, by default, joins a public peer network and publishes them (`docs/.../guides/hearsay.md`: participation and sharing are on by default; advice mode is `shadow`). Subjects are content hashes. A published miss reveals that the hash was attempted. Kura's documentation should tell operators about `hearsay.publish` and `hearsay.participate`.

---

## 3. Decypharr usenet

Mounted at `<url_base>/sabnzbd/api`, GET and POST (`pkg/server/sabnzbd/`). All responses are JSON whatever `output` says. Version string `4.5.0`.

Auth: `apikey=<Decypharr API token>` when `use_auth` is on; otherwise `ma_username`/`ma_password` are treated as an Arr host and key. Category: `cat` or `category`, required for adds.

| `mode` | Behaviour |
|---|---|
| `version` | `{"version":"4.5.0"}` |
| `get_config`, `config` | `config.misc.complete_dir` = `download_folder`; `config.categories[]`. Also returns `config.servers[]` with each usenet provider's `username` and `password` in clear text. |
| `get_cats`, `get_scripts` | Lists |
| `status`, `fullstatus` | `{"status":{"completed_dir"}}` |
| `addfile` | POST multipart, field `name` (repeatable). Optional `action`. Returns `{"status":true,"nzo_ids":[...]}` |
| `addurl` | POST. `name` = newline-separated URLs, fetched by Decypharr. Optional `action`. |
| `queue` | Slots for entries in state `downloading`. `nzo_ids` filter is comma-separated. `name=delete&value=<ids or "failed">`; `name=pause|resume` are no-ops. |
| `history` | Entries in state `pausedUP` then `error`. `nzo_ids` filter. `limit` is parsed but ignored; there is no `start`. `name=delete&value=`. |
| `get_files` | `value=<nzo_id>`. `files[]` with `filename`, `bytes` (string, exact), `mb`, `mbleft`, `status`, `nzf_id`. Reads the library entry, so it works only after processing finishes. |
| anything else | 404 |

History slot fields: `status` (`Completed` or `Failed`), `name`, `nzb_name`, `nzo_id`, `category`, `fail_message`, `bytes` (total), `storage` (the symlink folder, `<download_folder>/<category>/<name without extension>`).

`nzo_id` is a UUID generated at add time and is the entry's primary key (stored in the `info_hash` field). Nothing deduplicates NZBs: adding the same NZB twice creates two entries.

Processing (`pkg/manager/usenet.go`, `pkg/usenet/usenet.go`): the NZB is staged on disk and queued; a worker parses it, which sends NNTP `STAT` for segments and reads archive headers; `checkNZBAvailability` samples `import_availability_sample_percent` of segments (default 1); `verifyNZBContent` reads the first 512 bytes of each media file (one article) and checks for a container signature (`pkg/usenet/verify.go`). Stored (uncompressed) RAR, 7z and ZIP members are exposed as the inner files. Failures mark the entry `error`, which appears in history as `Failed` with `fail_message`.

Mount: the entry appears under `nzbs/<name>/` and `__all__/<name>/`, one flat directory, sizes from the NZB segment map. Symlinks are created exactly as for torrents. Decypharr skips the cache warm-up for NZB entries.

Manifest without content reads: yes. After completion, `mode=get_files`, `GET /api/torrents` (`files`), `GET /api/browse/nzbs/<name>` and `readdir`+`stat` on the mount all give names and exact sizes. Before completion only the queue slot's total size is available.

Health: the repair sweep samples `availability_sample_percent` of segments (default 10) with `STAT`; with `verify_content` it also re-reads each file head. NZB entries cannot be re-inserted (`Entry.CanBeFixed` is torrent-only); a broken one is reported and, for a real Arr, re-searched.

---

## 4. The Decypharr mount

### Layout

Three fixed levels (`pkg/mount/dfs/backend/hanwen/dir.go`, `pkg/manager/entry.go`):

```
<mount_path>/
  version.txt
  __all__/      every entry
  __bad__/      entries flagged bad
  torrents/     protocol == torrent
  nzbs/         protocol == nzb
  <debrid name>/  entries whose active provider is that debrid (one per configured debrid)
  <virtual folder>/ user-defined filters
    <folder name>/
      <file basename>
```

Group folders are views over the same entries. All symlinks point into `__all__`.

Entries are indexed by folder name, not by hash (`storage.EntryItem`, `pkg/storage/items.go`). Two different torrents that produce the same folder name share one directory, and a file name present in both resolves to the newer one. Setting `folder_naming: infohash` removes this collision for torrents and makes the path computable: `<mount>/__all__/<40-hex hash>/<basename>`.

### Name stability

- Files are keyed by basename inside the entry. A repair re-inserts the same hash and keeps the names, so the path survives (`pkg/manager/fixer.go`).
- The folder name comes from the provider's reported name when the entry is first created and is not changed by a later repair or provider switch.
- If Decypharr's database is rebuilt from the provider, the name is whatever that provider reports. Real-Debrid's `filename` and AllDebrid's `filename` for the same hash can differ. Only `infohash` naming is stable across that.

### Multi-provider

One entry per info hash, with `providers{name: placement}` and one `active_provider`. Adding a hash that exists on a second debrid merges placements (`storage.HandleExistingEntryMerge`). The mount shows one folder; only the per-debrid group view changes. If the active placement disappears, `SwitchToNextProvider` activates another completed one.

### `__bad__`

`Entry.Bad` is set when a file's link keeps failing with "hoster unavailable" after the allowed re-insertion attempts (`pkg/manager/link/service.go:210`) or when re-insertion fails on every configured debrid (`fixer.go:190`). The entry stays in `__all__` with the same path and also appears in `__bad__`. `stat` still succeeds; reads fail. A successful later re-insert clears the flag.

### Deletion or expiry at the provider

A periodic refresh lists each provider's torrents (`pkg/manager/torrent.go`, `doRefreshTorrents`). An entry whose placement is missing from the list loses that placement; if none remain, the entry is deleted from the store and its folder disappears from the mount. The queue entry and Decypharr's symlinks are not touched, so they dangle. An empty provider list is ignored as a safety guard.

### Repair

`pkg/repair`. A sweep visits entries that are due, dirty or unhealthy. For each torrent file it calls the provider's link check (`Client.CheckFile`) or, with `unrestrict_link`, requests a fresh download link. A failure of kind "hoster unavailable" or an empty link marks the file broken. With auto-repair, the torrent is re-inserted on the active debrid, then on the others in config order; the old provider torrent is deleted when the ID changes. Results are stored per entry as `EntryHealth`: `entry_name`, `status` (`unknown`, `healthy`, `broken`, `repairing`, `unsupported`, `stale`), `file_count`, `broken_count`, `broken_files[]` (`file_name`, `info_hash`, `reason`, `size`), `last_checked_at`, `last_ok_at`.

What it does to an Arr: for broken files that map to an Arr library file, `pkg/arr/reacquire` asks that Arr to delete the file and search again. It also finds Arr library symlinks whose entry is gone and does the same. None of this applies to Kura, which is not registered as an Arr. Kura must poll `GET /api/repair/health?status=broken` and act itself.

### Stat cost

`lookup`, `getattr` and `readdir` are served from the local store: group listings from an in-memory metadata index (`Storage.ForEachMeta`), entry listings from one local record (`GetEntryItem`). No provider call and no content read. Kernel attribute cache is 30 s, entry cache 1 s.

`open` builds a local reader object. Provider link fetches and byte transfer happen on `read`. Kura should use `Lstat`, `Stat` and `ReadDir` only and never open a file under the mount.

### Destructive operations on the mount

`rmdir` on an entry folder and `unlink` on a file are implemented (`dir.go:374-409`). `rmdir` calls `DeleteEntry(infohash, true)`, which deletes the torrent from the debrid account. Unlinking the last file does the same. WebDAV `DELETE` behaves alike. Kura must never remove anything under the mount, and its symlink cleanup must refuse to follow links.

---

## 5. Deletion semantics

| Call | Queue entry | Decypharr symlink folder | Library entry and mount folder | Provider torrent |
|---|---|---|---|---|
| qBit `torrents/delete` | removed | removed only with `deleteFiles=true` | kept | kept |
| SAB `queue`/`history` `name=delete` | removed | removed (always) | kept | n/a |
| `DELETE /api/torrents/...` | removed | removed | kept | kept |
| same with `removeFromDebrid=true` | removed | removed | removed | removed on every placement |
| `DELETE /api/browse/torrents/{id}`, mount `rmdir`, WebDAV `DELETE` | kept | kept (dangling) | removed | removed |
| Action `none` on completion | removed automatically | never created | kept | kept |

There is no reference counting. The queue and the library are both keyed by info hash alone, so two categories cannot each hold the same hash: the second add is a no-op and the entry keeps the first category. Deleting it removes it for everyone. Kura must own reference counting: delete from the backend only when no Kura library item still points at the hash.

---

## 6. NZBDav and Altmount

### NZBDav

Status: unmaintained since 2026-09-03 (README). The README points to forks (`infinidysk`, `nzbdavex`) and to Altmount and Decypharr. An auth-bypass affected 0.2.46 to 0.6.1 and was patched in March 2026. Treat as legacy: support it only through the generic SABnzbd adapter.

- SABnzbd API: `GET|POST /api?mode=` (`backend/Api/SabControllers/SabApiController.cs`). Modes: `version`, `status`, `fullstatus`, `get_cats`, `get_config`, `addfile`, `addurl`, `queue` (and `name=delete`), `history` (and `name=delete`). No `get_files`. Auth by API key parameter.
- History slot: `nzo_id` (GUID), `nzb_name`, `name`, `category`, `status`, `bytes`, `storage`, `download_time`, `fail_message`, `nzb_blob_id`.
- WebDAV root folders: `nzbs`, `content`, `completed-symlinks`, `.ids` (`backend/Database/Models/DavItem.cs`). Real files are under `content/<category>/<job>/`.
- Import strategy `symlinks`: `storage` = `<rclone mount dir>/completed-symlinks/<category>/<job>`. Each file there is served as `<name>.rclonelink` whose content is the target path `<mount dir>/.ids/<five one-character prefix dirs>/<item GUID>` (`DatabaseStoreSymlinkFile.cs`). rclone must be mounted with `--links` to turn these into symlinks. The target is ID-addressed, so it survives renames.
- Import strategy `strm`: `storage` = `<strm completed dir>/<category>/<job>` (default `/data/completed-downloads`), containing `.strm` files that hold HTTP URLs.
- Manifest REST: `POST /api/list-webdav-directory` with form field `directory` returns `items[]` of `{name, isDirectory, size, nzbBlobId}` (casing depends on the serializer; verify). It authenticates with the frontend-to-backend key from the `FRONTEND_BACKEND_API_KEY` environment variable, not the SAB key. WebDAV `PROPFIND` with basic auth is the supported external route.
- Health: `/api/get-health-check-queue`, `/api/get-health-check-history`, same internal key.

### Altmount

Status: active (commit one day before this research), MIT, Go. The repository has moved organisations: `go.mod` says `github.com/kipsilabs/altmount`, the image is `ghcr.io/kipsilabs/altmount`.

- SABnzbd API: `/sabnzbd` and everything under it (`internal/api/server.go`, `handleSABnzbd`). Modes: `addfile`, `addurl`, `queue` (`name=delete|pause|resume`), `pause`, `resume`, `switch`, `history`, `status`, `fullstatus`, `get_config`, `get_cats`, `version`. No `get_files`. Auth: `apikey=` or `ma_username`+`ma_password`. Category: `cat` or `category`, validated against configured categories.
- `nzo_id` is the numeric queue row ID as a string (`sabnzbd_types.go:372`).
- History: `start`, `limit` (default 100, max 1000), `category`, `nzo_ids`. Slot has full SAB shape including `storage`, `path`, `bytes`, `status`, `fail_message`, `completetime`. The first page appends up to 1000 older failed jobs, so it can exceed `limit`; deduplicate by `nzo_id` (documented in `docs/docs/4. API/endpoints.md`).
- REST under `/api`, envelope `{"success", "data", "meta"}`. Almost all routes need a JWT from `POST /api/auth/login` (cookie `JWT`, or `Authorization: Bearer`, or `X-JWT`). The API key works only on `/sabnzbd`, `POST /api/arrs/webhook`, `POST /api/import/file`, and (as `X-API-Key`) `POST /api/files/duplicate-lookup`.
- Queue: `GET /api/queue`, `GET /api/queue/{id}` return `id`, `nzb_path`, `target_path`, `category`, `status`, `error_message`, `file_size`, `percentage`, `stage`, `storage_path`. `POST /api/queue/{id}/cancel`, `/retry`, `DELETE /api/queue/{id}`.
- Per-file metadata: `GET /api/files/info?path=<virtual path>` returns `file_size`, `status`, `segment_count`, `encryption`, `password_protected`, `segments[]`. One call per file; there is no directory-manifest route, so list the directory through the mount or WebDAV first.
- `POST /api/files/duplicate-lookup`: find an existing import by original filename, exact size and sampled content hash.
- Health: `GET /api/health` (list), `/api/health/{id}`, `POST /api/health/check`, `POST /api/health/{id}/check-now`, `/repair`, `GET /api/health/stats`, `GET /api/system/health`. Sampling: `segment_sample_percentage` 1 at import, 5 in health sweeps (`config.sample.yaml`).
- Mount: built-in FUSE (`/api/fuse/start|stop|status`) or WebDAV with rclone. `mount_path` is where the virtual tree appears. Completed jobs are expected under `<mount_path>/<complete_dir>/<category>/<job>/` (inferred from `config.sample.yaml`; take the real path from history `storage`).
- Import strategy (`import_strategy`): `NONE` (history points into the mount), `SYMLINK` (real symlinks created in `import_dir`, pointing into `mount_path`), `STRM` (`.strm` files with HTTP URLs to `webdav.host`). It also has a migration path from NZBDav symlinks (`/api/import/nzbdav/migrate-symlinks`).
- Delete guard: `delete_guard_max_folders` release folders per category per `delete_guard_window_minutes`; exceeding it blocks deletes for the category. A bulk Kura cleanup can trip it.

---

## 7. Native debrid APIs

Kura does not need these while Decypharr is the backend. They matter for a future direct adapter and for understanding Decypharr's behaviour.

| Provider | Add | Status and manifest | Cache check today | Rate limit |
|---|---|---|---|---|
| Real-Debrid (`api.real-debrid.com/rest/1.0`) | `POST /torrents/addMagnet` (`magnet`, optional `host`) returns `id`, `uri`. `PUT /torrents/addTorrent` with the file as body. Then `POST /torrents/selectFiles/{id}` (`files` = comma IDs or `all`). | `GET /torrents/info/{id}`: `id`, `filename`, `original_filename`, `hash`, `bytes`, `original_bytes`, `progress`, `status`, `added`, `ended`, `speed`, `seeders`, `links[]`, `files[]` of `{id, path, bytes, selected}`. `path` starts with `/` and keeps directories. Status values: `magnet_error`, `magnet_conversion`, `waiting_files_selection`, `queued`, `downloading`, `downloaded`, `error`, `virus`, `compressing`, `uploading`, `dead`. The manifest is available at `waiting_files_selection`, before any download. | `/torrents/instantAvailability/{hash}` is absent from the official page as fetched on 2026-11-30. Treat as unavailable. The only reliable check is add, select, read status, delete. | 250 requests per minute; 429 responses count. `GET /torrents/activeCount` gives `nb` and `limit`. |
| AllDebrid (`api.alldebrid.com`) | `POST /v4/magnet/upload` (`magnets[]`, URI or bare hash) returns per-magnet `id`, `hash`, `name`, `size`, `ready`. `POST /v4/magnet/upload/file`. | `POST /v4.1/magnet/status` (`id`, or `status` filter `active|ready|expired|error`): `id`, `filename`, `size`, `status`, `statusCode` (0 to 3 processing, 4 ready, 5 to 15 errors), `downloaded`, `seeders`, `downloadSpeed`, `completionDate`. Files moved to `POST /v4/magnet/files` (`id[]`): a tree of nodes with `n` (name), `s` (size), `l` (link), `e` (children). Files are listed only once ready. `POST /v4/magnet/delete`. | No instant endpoint in the current docs. The `ready` boolean in the upload response is the cache verdict, so check means upload then delete on false. Decypharr reports `ErrAvailabilityUnsupported`. | 12 requests per second and 600 per minute. |
| TorBox (`api.torbox.app/v1/api`) | `POST /torrents/createtorrent` (multipart magnet or file; options `add_only_if_cached`, `as_queued`). Usenet: `POST /usenet/createusenetdownload` (unverified path). | `GET /torrents/mylist?id=`, `GET /torrents/torrentinfo` (unverified fields; files carry name, size and id). `POST /torrents/controltorrent` (`torrent_id`, `operation` = `delete` and others). `GET /torrents/requestdl` (`token`, `torrent_id`, `file_id`). | `GET /torrents/checkcached` (and a usenet twin) exists and is the only first-party cache check among these four that is still documented. Parameters `hash`, `format`, `list_files` are unverified. `add_only_if_cached` gives an atomic probe-and-add. | 300 per minute per token; 60 uncached torrent creations per hour; 60 usenet creations per hour. |
| Premiumize (`www.premiumize.me/api`) — unverified, from memory | `POST /transfer/create` (`src`). | `POST /transfer/directdl` (`src`) returns `content[]` with `path`, `size`, `link`, `stream_link` when cached. `GET /transfer/list`. | `GET /cache/check?items[]=` returns parallel arrays `response[]`, `filename[]`, `filesize[]`. Believed still available. `directdl` both checks and returns the manifest with paths and sizes without adding a transfer. | Not published. |

Reliability summary: assume no trustworthy pre-add cache check for Real-Debrid and AllDebrid. TorBox and Premiumize have one. Every provider gives exact per-file byte sizes; Real-Debrid and Premiumize give them before download, AllDebrid only when ready.

---

## 8. Torznab, Newznab and Prowlarr

### Query contract

Endpoint: `<base>/api`. Auth: `apikey=` query parameter.

| Call | Parameters | Notes |
|---|---|---|
| `t=caps` | none | Returns `<caps>` with `<limits max default>`, `<searching>` (`<search available supportedParams>`, `<tv-search ...>`, `<movie-search ...>`) and `<categories>`. Read it once per indexer and cache it. It tells Kura whether `season`, `ep`, `tvdbid` are accepted and the page size. |
| `t=search` | `q`, `cat`, `limit`, `offset`, `extended=1` | Free text. The safe default for anime, where absolute numbering is normal. |
| `t=tvsearch` | `q`, `season`, `ep`, `cat`, `tvdbid`, `tvmazeid`, `rid`, `imdbid`, `limit`, `offset` | Use only parameters listed in `supportedParams`. `ep` is a string and may be a date part (`MM/DD`). |
| `t=movie` | `q`, `imdbid`, `tmdbid`, `cat` | For anime films. |

Categories: `5000` TV, `5070` TV/Anime, `2000` Movies; some indexers also use custom IDs of `100000` and above. Send `cat=5070` and, for indexers that file anime elsewhere, add `5000` or the indexer's custom IDs from caps.

Paging: `offset` and `limit`. `<newznab:response offset total>` is present on many but not all indexers. Stop when a page returns fewer than `limit` items or no new GUIDs.

Item fields: `title`, `guid`, `link`, `comments`, `pubDate`, `size`, `category`, `enclosure url length type`, and `<torznab:attr name value>` or `<newznab:attr ...>`.

| Attribute | Meaning |
|---|---|
| `size` | Bytes |
| `seeders`, `peers` | Torznab |
| `infohash` | Torznab; hex, case varies |
| `magneturl` | Torznab; optional |
| `files`, `grabs` | Counts |
| `category` | Repeated |
| `tvdbid`, `imdb`, `tmdbid`, `season`, `episode` | Optional |
| `downloadvolumefactor`, `uploadvolumefactor`, `minimumratio`, `minimumseedtime` | Torznab |
| `usenetdate`, `password`, `group` | Newznab |

Usenet: `guid` identifies the release; `enclosure url` (type `application/x-nzb`) is the NZB download. Errors arrive as `<error code description/>` with HTTP 200 on many servers.

### Prowlarr

Source: `src/Prowlarr.Api.V1/Indexers/NewznabController.cs`, `src/NzbDrone.Core/IndexerSearch/NewznabResults.cs`, `src/Prowlarr.Api.V1/Search/`.

- Per-indexer feed: `GET /{id}/api` (alias `/api/v1/indexer/{id}/newznab`), parameters as above, `apikey=`.
- Per-indexer download proxy: `GET /{id}/download?apikey=&link=<protected>&file=<name>`. For a torrent indexer it returns the `.torrent` bytes, or redirects to a `magnet:` URI when the upstream link is a magnet.
- REST auth: header `X-Api-Key`, or `apikey=`.
- `GET /api/v1/indexer`: list with `id`, `name`, `protocol` (`torrent` or `usenet`), `enable`, `privacy`, `capabilities.categories`, `capabilities.supportsRawSearch`.
- `GET /api/v1/search`: query fields `query`, `type` (`search`, `tvsearch`, `movie`, ...), `indexerIds` (repeatable; negative values are believed to select groups such as all torrent or all usenet, unverified), `categories` (repeatable), `limit`, `offset`. Returns a JSON array of `ReleaseResource`: `guid`, `title`, `size`, `files`, `grabs`, `indexerId`, `indexer`, `publishDate`, `downloadUrl`, `infoUrl`, `magnetUrl`, `infoHash`, `seeders`, `leechers`, `protocol`, `categories[]`, `indexerFlags[]`, `tvdbId`.

What Prowlarr's Torznab XML carries, per `NewznabResults.ToXml`: `guid`, `comments` (the info URL), `size`, `link` and `enclosure` (the proxied download URL, or the magnet when there is no download URL), and attributes `seeders`, `peers`, `files`, `grabs`, `infohash`, `category`, plus IDs when known. **It does not emit a `magneturl` attribute.** The JSON search API does return `magnetUrl`. Kura should therefore prefer `/api/v1/search` when the indexer source is Prowlarr, and build a magnet from `infohash` when only XML is available.

Nyaa through Prowlarr: `nyaasi.yml` is a Cardigann definition that scrapes the listing page. It reads `magnet` from the magnet link, `details` from the title link, and `download` from the `.torrent` link unless `prefer_magnet_links` is set. `CardigannParser.cs:425` derives `InfoHash` from the magnet when the definition supplies none. Result: the info hash is present in both the XML attribute and the JSON. The Nyaa ID is not a separate field; it is the number in the details URL (`.../view/<id>`), carried in `infoUrl`/`comments` and normally in `guid`.

AnimeTosho: its own endpoint is `https://feed.animetosho.org/api` (Newznab and Torznab; no key needed, `0` accepted). It also has JSON at `https://feed.animetosho.org/json`, including `?show=torrent&id=<id>` for per-torrent file info. Field names for that JSON, and exactly which attributes Prowlarr passes through for AnimeTosho, were not verified.

---

## 9. Capability matrix

"Manifest" means per-file names and exact sizes obtained without reading content.

| Capability | Decypharr torrent | Decypharr usenet | Altmount | NZBDav | Plain qBittorrent | Plain SABnzbd | Manual mounted directory |
|---|---|---|---|---|---|---|---|
| Submit | qBit `torrents/add`, or `/api/add` | SAB `addfile`/`addurl`, or `/api/add` | SAB `addfile`/`addurl` | SAB `addfile`/`addurl` | `torrents/add` | `addfile`/`addurl` | none (operator places files) |
| Stable job ID | info hash | UUID `nzo_id` | numeric `nzo_id` | GUID `nzo_id` | info hash | `nzo_id` | path |
| Status | `torrents/info` state; `/api/torrents` for error text | `queue` + `history` | `queue` + `history`; `/api/queue/{id}` (JWT) | `queue` + `history` | `torrents/info` | `queue` + `history` | directory exists |
| Manifest before completion | yes for cached and for Real-Debrid; basenames only, filtered | no (total size only) | no | no | yes, full paths, once metadata is fetched | partial (`get_files`, article-level) | n/a |
| Manifest after completion | `torrents/files`, `/api/browse`, mount `readdir`+`stat` | `get_files`, `/api/browse`, mount | mount or WebDAV listing; `/api/files/info` per file (JWT) | WebDAV listing | `torrents/files` | filesystem under `storage` | `readdir`+`lstat` |
| File selection | no | no | no | no | `torrents/filePrio` | no | n/a |
| Cache or availability check before add | no; the add response is the check | no; failure shows as `Failed` in history | no | no | n/a | n/a | n/a |
| Cancel in flight | `torrents/delete` | `queue` `name=delete` | `queue` `name=delete`, `/api/queue/{id}/cancel` | `queue` `name=delete` | `torrents/delete` | `queue` `name=delete` | n/a |
| Remove content | only `DELETE /api/torrents...?removeFromDebrid=true` | same route | `history` `name=delete` (check `del_files` handling), REST delete | `history` `name=delete` | `torrents/delete` with `deleteFiles=true` | `history` `name=delete&del_files=1` | never (Kura does not own it) |
| Health check | `/api/repair/health` | `/api/repair/health` | `/api/health` (JWT) | internal key only | tracker and state | none | `stat` only |
| Playback path | `<mount>/__all__/<folder>/<basename>`; `readlink` of Decypharr's symlink is authoritative | same | `storage` + filename (mount path or `import_dir` symlink) | `readlink` under `completed-symlinks` to `.ids/...` | `content_path` + relative name (real files) | `storage` + name (real files) | configured root + relative path |

---

## 10. Lessons from Nakama worth carrying over

From the Nakama README, `docs/configuration.md`, `db/queries/jobs.sql` and `internal/filesystem`:

1. **The durable store is the queue.** Jobs are rows claimed with `FOR UPDATE SKIP LOCKED`. No in-memory queue is treated as authoritative (`internal/jobs/worker.go`).
2. **Leases are fenced.** Each claim has a `lease_token` and a `claim_generation`; heartbeats extend `lease_expires_at`; completion writes must match the token and generation, so a worker that lost its lease cannot record a result. Expired leases are reclaimed by a separate pass.
3. **Idempotent enqueue.** A `dedupe_key` is unique among active statuses (`pending`, `running`, `waiting`, `retrying`). Kura's key for an acquisition is `(backend, info hash or NZB content hash)`.
4. **Record intent before the side effect, and identity after it.** Nakama stores every link it creates with the file identity it had, and removes only links it created, after re-checking identity. Kura should store, per published symlink: link path, target path, expected size, backend job ID, and the link's own `lstat` identity.
5. **Identity is not the path.** Nakama prefers content hash plus size, then device and inode plus size, and refuses to act on path plus size alone. Inode numbers from FUSE filesystems are not stable (it has a dedicated workaround for Unraid's `shfs`). For Kura the target is always on a FUSE mount, so target inodes are worthless. Kura's identity for a remote file is `(backend, info hash or job ID, basename, size)`.
6. **Confirm before destroying.** Before removing a link because its source vanished, Nakama asks the source of truth once more. Kura should require two consecutive failed observations, and a healthy mount probe (`version.txt` present, `__all__` non-empty), before declaring a target gone. An unmounted FUSE path looks exactly like a mass deletion.
7. **Debounce pushes, keep a periodic sweep.** Webhooks are debounced per connection and followed by one authoritative read; a periodic pass catches missed events. Decypharr's callback should be handled the same way.
8. **Allowed roots, no following symlinks.** All mutations are confined to configured roots, and paths that traverse symlinks are rejected. For Kura this is what prevents a cleanup from recursing into the mount and deleting provider content.
9. **Typed failures, no fallback.** Nakama never copies when a hardlink fails. Kura should never fall back to downloading when a symlink target is missing.
10. **Retry with backoff and a cap; keep completed records for audit.**

---

## Recommended adapter design

### Principles

1. Two narrow interfaces, not one wide one: a job-level `Backend` and a filesystem-level `Mount`. Decypharr, Altmount and NZBDav each pair a protocol adapter (qBit-like or SAB-like) with a mount. Plain qBittorrent and SABnzbd pair with a local directory. The manual directory has a mount and no backend.
2. Capabilities are data. The core asks what an adapter can do instead of type-switching.
3. Kura publishes its own symlinks. It reads Decypharr's symlinks (with `readlink`) only to learn the target path, then removes the Decypharr queue entry with `deleteFiles=true`.
4. The manifest is verified twice: once from the API, once by `Lstat` on each resolved target. A mismatch in size is a hard failure.
5. Kura never opens, unlinks or removes anything under a mount root.

### Interfaces

```go
package backend

type Kind string

const (
	KindTorrent Kind = "torrent"
	KindUsenet  Kind = "usenet"
)

// Capabilities are static per adapter instance (after an initial probe).
type Capabilities struct {
	Kinds                []Kind
	ManifestBeforeDone   bool // names+sizes available while still downloading
	ManifestFullPaths    bool // false: basenames only (Decypharr)
	ManifestMayBeFiltered bool // true: backend drops files by extension/size
	FileSelection        bool
	CacheProbe           CacheProbeMode
	RemoveContent        bool // can delete the stored content, not just the job
	Health               bool
	PushCompletion       bool
}

type CacheProbeMode int

const (
	CacheProbeNone      CacheProbeMode = iota
	CacheProbeBySubmit                 // Submit with RequireCached is the probe
	CacheProbeDedicated                // side-effect-free lookup exists
)

// Release is what Kura wants acquired. Exactly one payload is set.
type Release struct {
	Kind        Kind
	InfoHash    string // lower-case hex v1 hash; empty for usenet
	MagnetURI   string
	TorrentFile []byte
	NZB         []byte
	NZBName     string
	Title       string
}

type SubmitOptions struct {
	Category      string // one fixed Kura category per backend instance
	RequireCached bool   // reject instead of starting a provider download
	Provider      string // optional debrid name
}

// JobID is opaque and adapter-scoped: info hash, nzo_id, or queue row ID.
type JobID string

type State string

const (
	StateQueued      State = "queued"
	StateDownloading State = "downloading"
	StateProcessing  State = "processing" // backend post-processing
	StateComplete    State = "complete"
	StateFailed      State = "failed"
	StateGone        State = "gone" // backend no longer knows the job
)

type Status struct {
	ID        JobID
	State     State
	Progress  float64 // 0..1
	TotalSize int64   // 0 if unknown
	Name      string  // backend's name for the job
	Provider  string
	Error     string
	// ContentHint is the backend's own completed location (qBit content_path,
	// SAB storage). It is a hint for Mount.Resolve, never a playback path.
	ContentHint string
}

type File struct {
	// Name is slash-separated and relative to the job. Basename only when
	// Capabilities.ManifestFullPaths is false.
	Name string
	Size int64
	// BackendFileID is stable across repairs when the backend has one
	// (Decypharr files[].id). Optional.
	BackendFileID string
}

type Manifest struct {
	ID       JobID
	InfoHash string
	Files    []File // sorted by Name; adapters must sort
	Complete bool   // false: more files may still appear
}

// Typed errors. Adapters map wire responses to these.
var (
	ErrNotCached      = errors.New("backend: not cached")       // Decypharr 404 torrent_not_cached
	ErrBlocked        = errors.New("backend: blocked")          // 451, permanent
	ErrInvalidRelease = errors.New("backend: invalid release")  // 400, permanent
	ErrBusy           = errors.New("backend: provider busy")    // slot limit, retry later
	ErrNotFound       = errors.New("backend: job not found")
	ErrUnsupported    = errors.New("backend: unsupported")
)

type Backend interface {
	Name() string
	Capabilities() Capabilities

	// Ping checks reachability and credentials and returns the version string.
	Ping(ctx context.Context) (version string, err error)

	// Submit must be idempotent for the same Release. It returns the JobID
	// even when the backend already had the job.
	Submit(ctx context.Context, r Release, o SubmitOptions) (JobID, error)

	Status(ctx context.Context, id JobID) (Status, error)

	// List returns every job in Kura's category. Used by reconciliation to
	// find jobs Kura submitted but did not record (crash between the two).
	List(ctx context.Context, category string) ([]Status, error)

	Manifest(ctx context.Context, id JobID) (Manifest, error)

	// Cancel stops an unfinished job and discards partial data.
	Cancel(ctx context.Context, id JobID) error

	// Forget drops the backend's job record and any link tree the backend
	// built, keeping the stored content. No-op where the two are the same.
	Forget(ctx context.Context, id JobID) error

	// Remove deletes the stored content (debrid torrent, NZB metadata, local
	// files). Callers must have checked Kura's own reference count.
	Remove(ctx context.Context, id JobID) error
}

// Optional extensions, discovered by type assertion.

type CacheProber interface {
	// ProbeCached reports per-hash availability without side effects.
	ProbeCached(ctx context.Context, provider string, infoHashes []string) (map[string]bool, error)
}

type FileSelector interface {
	SelectFiles(ctx context.Context, id JobID, names []string) error
}

type HealthChecker interface {
	// Health returns the last known health of a job without triggering reads.
	Health(ctx context.Context, id JobID) (Health, error)
	// Recheck asks the backend to probe now.
	Recheck(ctx context.Context, id JobID) error
}

type Health struct {
	State       HealthState // healthy, broken, unknown, repairing
	BrokenFiles []string
	Reason      string
	CheckedAt   time.Time
}

type Mount interface {
	// Root is the absolute path Kura's symlinks may point into.
	Root() string

	// Ready is a cheap liveness check that never reads media content
	// (Decypharr: lstat <root>/version.txt and a non-empty <root>/__all__).
	Ready(ctx context.Context) error

	// Resolve maps a completed job's manifest to absolute target paths.
	// It uses Lstat/Stat/ReadDir/Readlink only and returns an error if any
	// file is missing or its size differs from the manifest.
	Resolve(ctx context.Context, st Status, m Manifest) ([]Target, error)

	// Verify re-stats one previously resolved target.
	Verify(ctx context.Context, t Target) (TargetState, error)
}

type Target struct {
	File File
	Path string // absolute, under Root()
}

type TargetState int

const (
	TargetOK TargetState = iota
	TargetMissing
	TargetSizeChanged
	TargetMountDown // Ready failed: say nothing about the file
)
```

### Adapter notes

**Decypharr torrent adapter** (`Backend` + `HealthChecker`):

- Auth: `Authorization: Bearer <token>` everywhere. One fixed category, for example `kura`, added to Decypharr's `categories`.
- `Submit`: `POST /api/v2/torrents/add` with `urls` (magnet) or `torrents` (file), and `category`. `RequireCached` cannot be sent per request on this route; require the operator to leave `download_uncached` off for the debrid, or use `POST /api/add` with `downloadUncached=true` for the opposite case. Map 404 `torrent_not_cached` to `ErrNotCached`, 451 to `ErrBlocked`, 400 to `ErrInvalidRelease`, 502 to a retryable error. `JobID` is the lower-case info hash.
- Before `Submit`, check Kura's own record and `GET /api/browse/__all__/<folder>` so an already-stored hash is not sent to the provider again.
- `Status`: `GET /api/v2/torrents/info?hashes=<one hash>`. An empty array means `StateGone`. For `error`, fetch `last_error` from `GET /api/torrents?search=<hash>`.
- `Manifest`: `torrents/files?hash=`; sort by name; set `ManifestFullPaths=false`, `ManifestMayBeFiltered=true`.
- `Forget`: `POST /api/v2/torrents/delete` with `hashes=<hash>&deleteFiles=true`. `Remove`: `DELETE /api/torrents/kura/<hash>?removeFromDebrid=true`; if the queue entry is already gone, `DELETE /api/browse/torrents/<hash>` (verify the `{id}` semantics first).
- `Health`: `GET /api/repair/health/<folder name>`.
- Report `CacheProbe: CacheProbeBySubmit`.

**Decypharr mount** (`Mount`): `Resolve` reads `st.ContentHint` with `ReadDir`, `Readlink`s each entry, checks the target is under `Root()/__all__/`, and `Stat`s it for size. If Decypharr's link folder is absent (action `none`, or already forgotten), fall back to `Root()/__all__/<Status.Name>/<basename>`, and to `Root()/__all__/<info hash>/<basename>` when `folder_naming` is `infohash`. Recommend `folder_naming: infohash` and `skip_multi_season: true` in Kura's Decypharr setup guide.

**SABnzbd-family adapter** (Decypharr usenet, Altmount, NZBDav, plain SABnzbd): one implementation with a dialect switch for the base path (`/sabnzbd/api`, `/sabnzbd`, `/api`), auth parameter, `get_files` support, and history paging. `JobID` is `nzo_id`. `Status` checks `queue` then `history`, both filtered by `nzo_ids`. `Manifest` uses `get_files` where it exists, otherwise returns `ErrUnsupported` and the core takes the manifest from `Mount.Resolve` (directory listing plus `Lstat`). Kura must deduplicate NZBs itself by hashing the NZB before submit; none of these backends do.

**Altmount/NZBDav mounts**: `Resolve` starts from history `storage`. If entries there are symlinks, `Readlink` and verify the target is under the mount root; if they are regular entries on a FUSE or rclone mount, use them directly. Reject `.strm` and unresolved `.rclonelink` files with a clear configuration error.

**Plain qBittorrent**: full API, real files; `Mount` is a local directory rooted at the client's save path. Kura still publishes symlinks, to real files.

**Manual directory**: `Mount` only. The "manifest" is a directory walk with `Lstat`.

### Acquisition state machine

Each transition is one durable job with a fenced lease.

1. `planned`: row written with dedupe key `(backend, hash)`.
2. `submitted`: `Submit` returned a `JobID`. Crash recovery: on restart, `List(category)` and adopt any backend job whose hash matches a `planned` row.
3. `backend_complete`: `Status` is `StateComplete`.
4. `resolved`: manifest stored; every target `Lstat`ed and size-checked; rows written for each intended symlink.
5. `published`: symlinks created with create-temp-then-rename; each row updated with the link's identity.
6. `forgotten`: backend job record dropped (`Forget`).

Reconciliation sweep: for every published link, `Lstat` the link (still Kura's?), `Mount.Ready`, then `Mount.Verify`. Two consecutive `TargetMissing` results with a ready mount mark the file lost and trigger re-acquisition. `TargetMountDown` never changes file state.

---

## Unresolved questions

1. **Deployed version.** The `cy01/blackhole:latest` build was not identified. `v2.7.2` behaviour is assumed. Check `GET /version` and the mount's `version.txt`.
2. **`DELETE /api/browse/torrents/{id}`.** Whether `{id}` is the info hash or the folder name was not read (`handleDeleteBrowseTorrent`).
3. **Orphaned library entries.** After a queue-only delete, the library entry and provider torrent stay. No Decypharr sweep that removes unreferenced entries was found, but the search was not exhaustive.
4. **`open` without `read`.** `vfs.GetFile` appears to build only a local cache item at open. Whether any provider call can happen before the first read was not traced to the end.
5. **Uncached manifests on AllDebrid, TorBox, Premiumize, Debrid-Link via Decypharr.** Only Real-Debrid's path was read in full.
6. **AllDebrid and Real-Debrid names for the same hash.** The claim that folder names can differ between providers is inferred from the code using each provider's own `filename`; it was not tested.
7. **Real-Debrid `instantAvailability`.** It is missing from the official page. Whether the route still answers (and with what) was not tested, by design.
8. **TorBox and Premiumize details.** `checkcached` parameters and response shape, usenet paths, `cache/check` and `directdl` fields are unverified. Read the full TorBox OpenAPI document and the Premiumize API page before writing those adapters.
9. **AnimeTosho through Prowlarr.** Which attributes survive (`infohash`, a magnet, the NZB link) and whether AnimeTosho's JSON exposes per-file sizes and AniDB IDs needs recorded fixtures.
10. **Nyaa `guid` through Prowlarr.** Expected to be the details URL, from Cardigann defaults; not confirmed for the current definition.
11. **Altmount SAB `history` delete and file removal.** Whether `del_files` is honoured and how it interacts with the delete guard was not read.
12. **NZBDav JSON casing** for `/api/list-webdav-directory`, and whether any maintained fork changed the SAB or symlink contract.
13. **Decypharr per-request callback.** `/api/add` accepts `callbackUrl` and stores it on the entry, but the notifier that was read uses the global `notifications.callback_url`. Whether the per-entry URL is ever called was not traced.
14. **`setCategory`.** The handler passes a nil filter, which appears to move every queued entry to the given category regardless of `hashes`. Kura should not call it; confirm before reporting upstream.
