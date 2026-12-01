# Silo integration

Silo is Kura's primary media server. This page records what was verified about Silo, the integration design, and what has not been tested.

> **Not yet validated live.** Everything under "Verified Silo behaviour" was read from Silo's source and in-repository documents at the commits listed in `research/silo.md`. Nothing was tested against a running server. No part of the integration below has been run against Silo. Items marked **[not validated live]** are design, not fact.

**State.** The publisher that writes the library tree exists (`internal/publish`), and so does the naming layer (`internal/library`). A Silo scan client exists (`internal/mediaserver`) and is tested against a fake server written from Silo's source; it has **not** been run against a real Silo. Sidecar writing beyond `tvshow.nfo`, any plugin and the upstream patch do not exist.

## The integration boundary

Set by the project owner on 2026-11-30 and recorded in [ADR 0008](adr/0008-silo-plugin-boundary-metadata-only.md).

- A Kura plugin for Silo is limited to **metadata-type capabilities**: a metadata provider for AniDB titles, episodes and artwork (`metadata_provider.v1`), `request_router.v1`, and `watch_sync_provider.v1`.
- A plugin **must not create, move or serve media files or symlinks**. All file handling stays in the Kura application.
- Kura itself calls Silo's `POST /api/v2/scan` for targeted scans. Kura does not ship a `scan_source.v1` plugin.
- If a future plugin ever had to handle streaming files, it would live in a private repository and stay out of public plugin catalogs.

`research/silo.md` recommends a `scan_source.v1` plugin fed from Kura's change journal. That recommendation is superseded by this boundary.

## Verified Silo behaviour

Verified in source only. Paths are relative to the Silo server repository unless another is named. Section numbers refer to `research/silo.md`.

### Scanning and probing (section 2)

| Fact | Source path |
|---|---|
| The walk lists directories with `Lstat`, follows symlinks, and collects media under their logical paths. | `internal/scanner/scanner.go`, `walkLogicalTree` |
| An unchanged file (same size and mtime, probe complete) costs one `stat`. | `shouldSkipStableConfirmedScanState` |
| A new or changed file is hashed (first and last 64 KiB) and probed with `ffprobe -show_format -show_streams -show_chapters`. Matroska files also get a native Tracks read. A file with zero duration gets a packet scan of the whole file. | `internal/scanner/oshash.go`; `ProbeFile` |
| The `ffprobe` timeout is 2 minutes per run. A timeout is retryable and not recorded against the file. | `internal/scanner/probe.go`, `defaultProbeLimits` |
| No per-library or global switch skips the hash or the probe for a new file. The probe path falls back to `ffprobe` on `PATH`. | `internal/mediaprobe/video.go`, `FFprobePathFromFFmpeg` |
| Lazy probing exists: a file whose row lacks critical data is probed when a play is prepared and on detail pages, with a 10-second timeout and four concurrent probes. | `internal/scanner/probe_repair.go`, `PlaybackProbeEnsurer`; `internal/catalog/detail.go` |
| Trickplay, chapter thumbnails and intro detection are per-library and off by default. Realtime monitoring is on by default and reads no file content. | `internal/models/media.go`, `models.MediaFolder` |
| Scan workers default to 8. | `internal/config/db_loader.go` |

### Symlinks and missing files (section 3)

| Fact | Source path |
|---|---|
| Silo stores the **link path** in `media_files.file_path`. Size, mtime and hash come from the target. | `fspath.Stat`, `fspath.Open` |
| Leaf links to one target are separate rows. Directory links to the same physical directory are deduplicated. | section 3 |
| A dangling link met in a walk is a failure, not an absence: its rows are protected and the library gets a `partial_walk` warning. | `recordWalkFailure`, `setPartialWalkWarning`; `docs/architecture/missing-files.md` |
| A dangling link met in a single-file scan is marked missing. A file-scope scan of a video normally widens to its directory. | `reconcileVanishedFileIfNeeded`, `markVanishedFile` |
| A missing file is hidden at once; its item, metadata and progress are kept for `scanner.file_removal_grace` (default 24 h). | section 3 |
| The walk has no timeout around `Lstat`, `EvalSymlinks` or `ReadDir`. | `readDirectoryWithRetry` |

### Item identity (section 4)

| Fact | Source path |
|---|---|
| Deterministic IDs exist only with a TVDB, TMDB or IMDb anchor. Without one a series is `local-<hash of first file path>` and its episodes get random IDs. | `internal/contentid/contentid.go` |
| Episode numbers are parsed from the path. Episodes are unique on `(series_id, season_number, episode_number)`. | `internal/naming/episode.go` |
| Same path, new bytes: the file row, series and episode are kept; the file is hashed and probed again; watch state is untouched. | `Upsert ON CONFLICT (file_path)` |
| Watch progress is keyed on the episode's content ID. | `user_watch_progress` |
| Path tags and NFO `<uniqueid>` recognise only `tmdb`, `tvdb` and `imdb`. There is no `{anidb-N}` tag. | `internal/naming/folderid.go`; `internal/metadata/nfo/ids.go` |
| Items are global. Two shows that claim the same TVDB, TMDB or IMDb ID merge or conflict, across libraries. | `findExistingByProviderIDs`, `findDurableProviderIDOwner` |

### Metadata (section 6)

| Fact | Source path |
|---|---|
| Local `.nfo` files and sidecar images are a built-in provider, on by default and first in every chain. | `internal/metadata/nfo`; `docs/architecture/local-nfo-metadata.md` |
| It reads `tvshow.nfo`, `season.nfo`, `<basename>.nfo`; series `poster` and `fanart`; `seasonNN-poster`; `<basename>-thumb`. | same |
| NFO and image files must be regular files under 4 MiB. Symlinked leaves are skipped. | same |
| Sidecar images are copied from disk, so the rule that refuses artwork from private addresses does not apply to them. | `internal/imagecache/imagecache.go`; `internal/netguard` |
| A provider cannot renumber files. `absolute_number` from a provider is ignored. Alternative episode orders are restricted to `tvdb` and `tmdb`. | `internal/models/episode_order.go`, `ValidEpisodeOrderProvider` |
| Without an explicit episode order, every provider in the episode chain contributes episodes by `(season, episode)`. | `mergeSeriesByNumber` |
| Issue #4605 (refreshes ignored the library chain) was fixed by PR #4606, merged 2026-11-24. Issue #4613 (kept episode IDs block the show that now holds the files) is open. | section 6 |

### Targeted updates, requests, watch state, playback (sections 5, 7, 8)

| Fact | Source path |
|---|---|
| `POST /api/v2/scan` takes `{library_id?, path?}` and an admin API key. The path may be a root, a directory or a file. A request coalesces with a running scan of the same scope. It is not retry-safe. | `docs/scan-api.md` |
| A scan of a directory that no longer exists leaves its rows; the parent must be reported too. | section 5 |
| Requests are created by TMDB ID only. A `request_router.v1` plugin receives `tmdb`, and `tvdb` and `imdb` when known, plus `is_anime`. There is no AniDB ID. | `internal/requests/provider.go` |
| `watch_sync_provider.v1` identifies items by `imdb`, `tmdb` and `tvdb` only, plus title, season, episode and `media_item_id`. No file path. | `internal/watchsync/plugin_provider.go` |
| Direct play opens `media_files.file_path` and serves ranges from it. `.strm` files and URL sources are a permanent non-goal. | `internal/playback/directplay.go`; `docs/non-goals.md` |
| Plugins are Go binaries started as child processes over gRPC, with no filesystem or network sandbox. `RuntimeHost` has no scan trigger. | `internal/pluginhost`; SDK `runtime_host.proto` |

## Library layout and naming contract

**[not validated live]**

Kura writes one tree on local disk and Silo has one series library rooted at it.

```
<library root>/
  <Title> [AniDB Anime=<aid>]/
    tvshow.nfo                       regular file
    poster.jpg, fanart.jpg           regular files
    Season 01/
      <Title> - S01E<nn> [AniDB Anime=<aid>].<ext>      symlink -> <mount, in Silo's namespace>/…
      <Title> - S01E<nn> [AniDB Anime=<aid>].nfo        regular file
      <Title> - S01E<nn> [AniDB Anime=<aid>]-thumb.jpg  regular file
    Season 00/
      <Title> - S00E<nnn> [AniDB Anime=<aid>].<ext>     specials and other AniDB episode kinds
```

The contract:

| Rule | Reason |
|---|---|
| One show folder per AniDB anime. | AniDB entries are the unit of identity. Bakemonogatari and Nisemonogatari are two shows. |
| The folder name is assigned once (`anime.folder_name`) and never changed automatically. | Silo's fallback series ID is derived from a file path. A title change must not create a new item. (`research/prior-art.md`, Shokofin "Stable identity") |
| Leaf symlinks, never directory symlinks. | Silo deduplicates directory links and keys file rows on the leaf path. |
| The link name carries AniDB numbering and **no release details**: no group, resolution, codec or version. | An upgrade must not change the path. |
| Regular episodes are `Season 01`, numbered by the AniDB regular episode number. | Silo takes numbers from the file name. Every AniDB entry is its own show, so it has one season. |
| Other AniDB kinds (`S`, `C`, `T`, `P`, `O`) go in `Season 00` with a fixed number range per kind. | Silo treats season 0 as Specials. The ranges are a Kura convention; see the note below. |
| The link target is written in the media server's path namespace. | Silo, not Kura, resolves the link. See [deployment.md](deployment.md#path-namespaces). |
| `.nfo` and image sidecars are regular files. | Silo skips symlinked sidecars. |
| No `{tvdb-N}`-style tag in any path. No TVDB, TMDB or IMDb ID in a show NFO. | Several AniDB entries map to one TVDB series, and Silo merges shows across libraries on those IDs. |
| An upgrade retargets the same path: a temporary symlink is created beside it and renamed over it. | A reader sees the old target or the new one. Silo keeps the file row, the episode and the watch state, and probes the file once. |

The `[AniDB Anime=<aid>]` token is the form an existing third-party Silo plugin already reads (`research/silo.md`, "Library tree"). It is not a tag Silo itself understands.

**Season 0 number ranges.** The research says "fixed number ranges per type" without fixing them. The proposal is the encoding Anime-Lists uses: special `n` → `n`, credit `n` → `100 + n`, trailer `n` → `200 + n`, parody `n` → `300 + n`, other `n` → `400 + n`. This is a proposal: check `internal/library` for what is implemented, and note that whether Silo's clients handle large season 0 numbers is an open question.

**Known edge: container changes.** The link name ends with the target's extension. If an upgrade changes the container (`.mkv` to `.mp4`), the path changes. Silo then marks the old row missing and links the new file to the existing episode by its number, so watch state survives as long as the show keeps a present file within the grace period (`research/silo.md`, section 4, "Release upgrades").

**Films** are AniDB entries and are published as a show with one or more episodes in `Season 01`. How Silo presents this in a series library has not been tested.

### Library settings on the Silo side

**[not validated live]**

| Setting | Value | Reason |
|---|---|---|
| Trickplay, chapter thumbnails, intro detection | Off (the defaults) | Each reads large parts of every file. |
| Realtime monitoring | On | The tree is on local disk, so link creation and rename are seen within seconds. |
| Provider chain at series, season and episode level | Local metadata only | Keeps TVDB and TMDB from adding episodes at their own numbers and from attaching unique episode IDs (issues #4605, #4613). |
| `scanner.file_removal_grace` | Well above the 24 h default | Protects items and watch state through a long outage. |
| `scanner.workers` | Lower than 8 if the mount throttles | Each worker probes a new file through the mount. |

## Metadata

**[not validated live]**

**First choice: sidecars.** This is Silo's built-in first tier. It needs no plugin and no Silo credentials, and artwork is copied from disk.

What Kura writes since 2026-11-30, all as regular files through the publisher (`internal/library`, whose README cites the Silo source for every element and file name):

| File | Content | Source |
|---|---|---|
| `tvshow.nfo` | Title by `metadata.title_language_order`, original title, plot, year, premiere date, status, tags, `<uniqueid type="anidb">` and no other ID | AniDB HTTP API, once fetched; before that the title, year and ID only |
| `Season NN/season.nfo` | Season number; "Specials" for season 0; the premiere date for season 1 | Same |
| `<link base name>.nfo` | Episode title, season and episode as in the link name, air date, plot, runtime, `<uniqueid type="anidb">` with the AniDB episode ID | Same, per episode that has metadata |
| `poster.<ext>` | The anime's picture | AniDB's image host; **off by default** (`metadata.anidb_images`), because the terms for automated downloads are unknown |

Not written: `fanart`, `seasonNN-poster`, `<basename>-thumb`, genres, studios, cast. AniDB's HTTP reply has no artwork beyond one picture, its tags are not genres, and Kura does not read creators or characters.

Three rules hold for metadata:

- **Metadata never moves a link.** Folder and link names are fixed without it; a re-plan after a metadata change holds `write_file` operations only (`internal/app` `TestMetadataReplanIsWriteOnly`).
- **A refresh rewrites and reports.** When stored metadata changed, Kura rewrites the sidecars of that show, in show folders that are already published, and queues a scan of the show directory at the media server. Whether Silo re-reads a changed `.nfo` on a scan is open question S2.
- **Without AniDB configured nothing changes**: the tree holds the one `tvshow.nfo` per show it always held.

Operator steps for AniDB are in [anidb.md](anidb.md).

**Fallback: a metadata plugin.** If NFO proves too limited (title aliases, rating sources, person photos), a `metadata_provider.v1` plugin can serve AniDB titles, episodes and artwork from Kura's API. It would read the `[AniDB Anime=<aid>]` token from the `_filepath` hint that Silo passes in `Search`, as an existing plugin does. Its artwork URLs would have to be publicly reachable, because Silo's image cache refuses private addresses. This stays inside the boundary: it returns metadata and touches no file.

Where the metadata comes from: AniDB is the authority for titles and episode lists, and Kura reads it through AniDB's HTTP API with a client the operator registers ([anidb.md](anidb.md)). That client has never been run against AniDB.

## Targeted scans

**[not validated live]**

After each publish, Kura has `Result.ChangedDirs`: the smallest set of directories that covers every change. For each one Kura calls `POST /api/v2/scan` with the path in Silo's namespace.

What is implemented (`internal/mediaserver`, `internal/app`), all of it tested only against a fake:

- The request is `POST <base URL>/api/v2/scan` with `Authorization: Bearer <admin API key>` and the JSON body `{"path": "<directory>", "library_id": "<id>"}`. `library_id` is optional and is a decimal string. This shape was checked against `docs/scan-api.md` and `internal/apiv2/scan_controls.go` at commit `a78b690f137e`.
- Directories from a burst of publishes are coalesced per presentation: the changed directories are stored as a `notify_media_server` job row at publish time; the job starts after 5 quiet seconds, and at the latest 30 seconds after the row was created. Later publishes inside that window add to the same row. Because the pending batch is a row and not memory, a crash inside the window loses nothing.
- A directory that no longer exists is not sent, because Silo answers `400` for a missing path. Its nearest existing ancestor is sent instead. For a removed show folder that ancestor is the library root, which Silo turns into a full library scan.
- A failed request is tried three times, and the job five times, with backoff. Silo documents the operation as non-retryable; a repeated scan of an unchanged directory costs one `stat` per file, so Kura accepts a possible duplicate.
- Every request is recorded as an event (`media_server.request`) with the directory, the status and the attempt number.
- Nothing is sent for an operation that was withheld because its mount was not `healthy`: a withheld operation changes no directory.
- The connection test calls `GET /api/v2/scan/capabilities`.

Not implemented:

- Reading the capability document at setup and refusing to enable the integration when scan controls are `not_configured`. The test endpoint reports the state; nothing enforces it.
- Watching the scan's outcome. `202` means queued, and Kura stops there.

Still true from the design:

- Realtime monitoring will often see the change first. The explicit request makes the update independent of it.
- A periodic full library scan on the Silo side remains the repair path.

This needs an admin API key for Silo. It is stored in Kura's database, is write-only through Kura's API, and is sent only to the configured base URL.

## The probing gap

Kura reads zero bytes of media. Silo does not, and Kura cannot prevent that from outside.

**Today.** For each new or changed file in a scan, Silo reads the first and last 64 KiB and runs `ffprobe` with a 2-minute timeout; Matroska files get an extra Tracks read. Unchanged files are not opened again. So the cost is paid once per arrival and once per upgrade, not per scan. The exact number of bytes `ffprobe` pulls through a given mount has not been measured.

**Proposed upstream change.** A per-library "defer probe to first playback" flag that uses the existing `PlaybackProbeEnsurer`. From `research/silo.md`, section 2, the change touches three places in `internal/scanner/scanner.go`:

1. `processFile`: skip the probe when the flag is set, so the row is written with no probe timestamp.
2. The two arguments that tell the rescan logic whether a probe is available: pass `false` for a deferring library, so rescans do not queue a probe repair.
3. Optionally skip OSHash. This disables moved-file relinking, which matches on hash, size and mtime.

No playback change is needed, because the row is filled on first detail view or play.

**Plan.**

- (a) Propose the flag upstream. Keep it as a small, documented patch until it is merged. Do not fork Silo into an incompatible server.
- (b) Until then, document plainly that Silo reads a bounded amount per new file while Kura itself reads zero.

**Open risks of the change** (unanswered, all need a live test): whether the 10-second playback probe budget is enough for a cold remote file; how clients behave on `source_metadata_incomplete`; whether rows with no duration or codecs display correctly in listings. No upstream issue requests the flag yet (searched 2026-11-30).

Mitigations available today, none of which reach zero: keep the per-library analysis switches off, lower `scanner.workers`, and publish a link only when its target is ready to be read.

Kura does not provide fabricated stream metadata to bypass probing.

## Watch state

**[not validated live]**

Problem: untagged shows get a `local-` series ID and random episode IDs that live only as long as the item does. If an item is lost, its watch state is orphaned.

Plan:

- **Prevent loss.** Stable link paths, retargeting on upgrade, never removing a show's last link before a replacement is in place, leaving dead links dangling during an outage, and a long removal grace.
- **Keep a second copy.** A `watch_sync_provider.v1` capability receives watched, unwatched and scrobble events. The events carry `media_item_id` but no path, so the plugin resolves the item to its file path through Silo's catalog API, and Kura maps the path to an AniDB episode. Kura created every path, so that mapping is exact.
- **Restore.** If an item is re-created, Kura replays watch state through Silo's HTTP API (`POST /watched/{id}`).

The plugin only reports and receives watch state. It handles no file.

## Request routing

**[not validated live]**

- A `request_router.v1` capability with `supports_seasons` and `reports_download_progress`. The connection's base URL and API key point at Kura. An admin routing rule sends `is_anime` requests to it.
- Kura maps the TMDB or TVDB ID and the requested seasons to AniDB entries through the mapping index (`FromProvider`), and creates monitoring for them.
- Limits: requests are TMDB-only, so an anime missing from TMDB cannot be requested through Silo. Because Kura's shows carry no TMDB, TVDB or IMDb ID, Silo's own "in library" lookup will not find them; whether a plugin-reported `completed` is enough is an open question.

This depends on the acquisition engine and is Phase 3 or later.

## Test plan against a real Silo

To be run against a disposable Silo instance with a throwaway library, never against a production server. Playback tests use a dedicated test account, not an administrator account.

| # | Test | Passes when |
|---|---|---|
| 1 | Publish one show with regular episodes and scan it. | One series, one season, correct episode numbers. |
| 2 | Sidecars only, provider chain set to local. | Titles, plots and artwork come from the NFO and images; no `Episode N` placeholders; no repeated refresh. |
| 3 | Two AniDB entries that share one TVDB series. | Two separate shows; no merge. |
| 4 | Specials, credits and trailers in `Season 00`. | All appear under Specials with the intended numbers; clients handle the larger numbers. |
| 5 | A film as a one-episode show; a multi-episode file. | Record how Silo presents each. |
| 6 | Retarget a link to a different file of the same container. | Same file row and episode ID; watch state kept; exactly one new probe. |
| 7 | Retarget with a container change. | New row links to the same episode; watch state kept. |
| 8 | Take the remote mount down, then scan. | Rows protected with a `partial_walk` warning; nothing marked missing by the walk. |
| 9 | Hang the mount, then scan. | Record whether the scan stalls. |
| 10 | Create and rename links with realtime monitoring on. | Changes are picked up; record what the vanished-file event does to a dangling link. |
| 11 | `POST /api/v2/scan` on a changed directory, a removed directory and its parent. Use Kura's own client for this, so the request shape in `internal/mediaserver` is validated at the same time. | Only the scope is scanned; removed titles are cleaned up through the parent. Record what a removed show folder costs when its parent is the library root. |
| 12 | Change an `.nfo` and an image, then scan. | Record whether the change is picked up or needs `refresh-metadata`. |
| 13 | Measure bytes read through the mount for one new file. | A number, recorded here. |
| 14 | With the "defer probe" patch: scan, list, open the detail page, play. | No read at scan; the row is filled on first view; playback starts within the budget. |
| 15 | Watch an episode, lose the item, re-create it, restore. | Watch state returns. |

Each result is recorded in this document with the Silo version and date, and the **[not validated live]** marker is removed from the section it settles.

## Open questions

The Silo questions are consolidated in [research.md](research.md#silo), S1 to S12. The ones that can change this design: S1 (NFO-only shows reaching a stable state), S4 (tagging one entry per TVDB series), S6 (hung mounts), S8 (unprobed rows), S9 (large season 0 numbers) and S11 (films and multi-episode files).
