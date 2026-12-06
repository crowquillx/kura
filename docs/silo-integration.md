# Silo integration

Silo is Kura's primary media server. This page records what was verified about Silo, the integration design, and what has not been tested.

> **Not yet validated live.** Everything under "Verified Silo behaviour" was read from Silo's source and in-repository documents at the commits listed in `research/silo.md`. Nothing was tested against a running server. No part of the integration below has been run against Silo. Items marked **[not validated live]** are design, not fact.

**State.** The publisher that writes the library tree exists (`internal/publish`), and so does the naming layer (`internal/library`). A Silo scan client exists (`internal/mediaserver`) and is tested against a fake server written from Silo's source; it has **not** been run against a real Silo. A marker plugin exists in a private repository of the owner's and is described under "Markers and the show ID"; no other plugin and no upstream patch exist.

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

**[not validated live: nothing below was tested against a running Silo. What was checked against Silo's own code is listed under "Checked against Silo's own code".]**

Kura writes one tree on local disk and Silo has one series library rooted at it. A presentation has a mode; `franchise` is the default for a new one since 2026-11-30 ([ADR 0015](adr/0015-franchise-presentation-and-frozen-names.md)), and `anidb` is what the first deployment used.

Mode `franchise`, which mirrors the main anime library that the owner's Silo plugin builds from Shoko data (the rules and their sources are in [`internal/library/README.md`](../internal/library/README.md)):

```
<library root>/
  <Show title> (<year>)/                       one show per franchise
    tvshow.nfo  poster.<ext>  fanart.<ext>  banner.<ext>  clearlogo.<ext>   regular files
    Season 01/                                 one season per AniDB anime, in the order of release
      season.nfo  poster.<ext>
      <Member title> - S01E<nn> [AniDB Anime=<aid>] [AniDB Episode=<label>].<ext>       symlink -> <mount, in Silo's namespace>/…
      <Member title> - S01E<nn> [AniDB Anime=<aid>] [AniDB Episode=<label>].nfo         regular file
      <Member title> - S01E<nn> [AniDB Anime=<aid>] [AniDB Episode=<label>]-thumb.<ext> regular file
    Season 02/ …
    Season 00/                                 specials, credits, trailers, parodies and others of every member
      season.nfo  poster.<ext>
      <Member title> - S00E<n> [AniDB Anime=<aid>] [AniDB Episode=S1].<ext>
```

Mode `anidb`: `<Title> [anidb-<aid>]/Season 01/<Title> - S01E<nn>.<ext>`, one show per AniDB anime, specials in `Season 00`, the same sidecars beside them.

The contract:

| Rule | Reason |
|---|---|
| Mode `franchise`: one show per franchise, one season per AniDB anime in it. Mode `anidb`: one show per AniDB anime. | The first is how the owner's main library is laid out; the second is the unit of identity shown directly. |
| The show folder and the title in its file names are assigned once, stored (`presentation_shows`, `presentation_seasons`; `anime.folder_name` in mode `anidb`) and never changed automatically. The season number of each anime is stored and, by default, follows the order of release: a plan renumbers a show whose seasons are out of order while every mount its links point at is healthy, unless the presentation's season order is `frozen` or the show's is `manual` ([ADR 0026](adr/0026-season-order-follows-release-date.md)). | Silo's fallback series ID is derived from a file path, and a file row is keyed on its path, so a title change must not move what is published. Silo orders seasons by season number only ("Season order and dates" below), so the order of release has to be in the numbers: the owner chose that over stable season paths. |
| Leaf symlinks, never directory symlinks. | Silo deduplicates directory links and keys file rows on the leaf path. |
| The link name carries AniDB numbering and **no release details**: no group, resolution, codec or version. | An upgrade must not change the path. |
| Mode `franchise`: after the `SxxEyy` token the name carries `[AniDB Anime=<aid>] [AniDB Episode=<label>]`, the label being AniDB's own (`7`, `S2`, `C1`). | The identity a metadata plugin can read from the path, in the form the owner's plugin already uses for `[AniDB Anime=N]`. The label is used, not the AniDB episode ID, which may arrive after the first publish. Silo itself does not understand the tags; its parser ignores them (checked, below). |
| Regular episodes are numbered by the AniDB regular episode number. | Silo takes numbers from the file name. |
| `Season 00` numbers in mode `franchise` are `(season - 1) * 1000 + offset + AniDB number`: offset 0 for specials, 400 credits, 600 trailers, 800 parodies, 900 others. An episode that does not fit its range is not published. | The plugin's scheme: a number is derived from the episode and so never moves when other files appear. `S00E1401` is credit 1 of the second member. Silo reads up to five digits. |
| The link target is written in the media server's path namespace. | Silo, not Kura, resolves the link. See [deployment.md](deployment.md#path-namespaces). |
| `.nfo` and image sidecars are regular files; an image is a copy from Kura's image cache. | Silo skips a symlinked NFO (`nfo/lookup.go`, `load`) and a symlinked image (`nfo/images.go`, `usableSource`). |
| No `{tvdb-N}`-style tag in any path. No TVDB, TMDB or IMDb ID in any NFO, unless the show's ID mode asks for one ("Markers and the show ID"; the default is none). | Several AniDB entries map to one TVDB series, and Silo merges shows across libraries on those IDs. |
| An upgrade retargets the same path: a temporary symlink is created beside it and renamed over it. | A reader sees the old target or the new one. Silo keeps the file row, the episode and the watch state, and probes the file once. |

**Known edge: container changes.** The link name ends with the target's extension. If an upgrade changes the container (`.mkv` to `.mp4`), the path changes. Silo then marks the old row missing and links the new file to the existing episode by its number, so watch state survives as long as the show keeps a present file within the grace period (`research/silo.md`, section 4, "Release upgrades").

**Films** are AniDB entries and are published as a season with one or more episodes (mode `franchise`), or as a show with `Season 01` (mode `anidb`). How Silo presents this in a series library has not been tested.

**Changing the layout moves paths.** A conversion between modes, a renumbered show (by a person, or by a plan keeping the show in release order) and a renamed show move links with one rename each. Silo keys a file on its path: what it does with the item, its random episode IDs and its watch state when a path moves **has not been tested**. Expect a rescan to see new files; plan the conversion of a library that already has watch state accordingly.

### Season order and dates

Read in Silo's source at commit `cf67b46d5` (the checkout `silo-server.fresh-937`, 2026-12-01); **not checked against a running Silo**:

| What | Where Silo decides it |
|---|---|
| The seasons of a series are listed by season number, and by nothing else | `internal/catalog/season_repo.go`, `ListBySeries` and `ListBySeriesAndNumbers`: `ORDER BY season_number ASC`. Episodes by `season_number, episode_number` (`episode_repo.go`). A season's premiere date is stored and never used for order |
| A library view sorts series by `sort_title`/`title`, `year` (`media_items.year`), `release_date` (the first air date for a series; no date sorts last), `last_air_date`, date added and others; the default is `created_at` descending | `internal/catalog/browse.go`, `buildOrderByPlan`; `query_definition.go`, `querySortDefs` |
| A series without a year has year 0, which sorts last when descending and first when ascending | `media_items.year` is `NOT NULL DEFAULT 0`; the sort has no `NULLS` handling |

What the NFO reader takes for those values (`internal/metadata/nfo/nfo.go`):

| File | Element | Becomes |
|---|---|---|
| `tvshow.nfo` | `<year>`; without it the year of `<premiered>`, then of `<aired>` (`deriveYear`) | The series year, the `year` sort. The folder's `(2002)` seeds it when the item is first created (`metadata/service.go`, `createOrFindSkeleton`) |
| `tvshow.nfo` | `<premiered>`, else `<aired>`, only as `YYYY-MM-DD` (`firstDate`) | The first air date, the `release_date` sort |
| `season.nfo` | `<premiered>`, else `<aired>`, only as `YYYY-MM-DD`; no `<year>` | The season's air date, shown and never used for order |
| episode `.nfo` | `<aired>`, else `<premiered>`, else `<releasedate>` | The episode's air date |

So Kura puts a franchise's seasons in the order of release by numbering them in that order (ADR 0026), and gives every show a year and a full premiere date for Silo's year and release-date sorts. Since 2026-12-03 Kura writes those dates from `library.ReleaseDate` (the best known start date, refined by the first regular episode's air date), and a franchise show stored without a year gets `<year>` from its earliest member. **Read from source only; not validated against a running Silo**: whether the year a folder seeded is replaced by the NFO's when the folder has none was not traced.

### Library settings on the Silo side

**[not validated live]**

| Setting | Value | Reason |
|---|---|---|
| Trickplay, chapter thumbnails, intro detection | Off (the defaults) | Each reads large parts of every file. |
| Realtime monitoring | On | The tree is on local disk, so link creation and rename are seen within seconds. |
| Provider chain at series, season and episode level | Local metadata only (`nfo`) | Keeps TVDB and TMDB from adding episodes at their own numbers and from attaching unique episode IDs (issues #4605, #4613). The `nfo` row covers both the text and the artwork: there is no separate local-artwork provider. |
| `metadata.cache_images` | On (the default) | Local artwork is copied into Silo's artwork storage; it is not used with the setting off (`metadata/service.go`, `localArtworkUsable`). |
| `scanner.file_removal_grace` | At least Kura's `library.missing_grace_hours` (72 h), and longer than the longest mount outage to ride out; the research suggests 30 days | Protects items and watch state through a long outage. During an outage Kura keeps its links, but Silo's own scans still see missing files and drop them after this grace. See [remote-storage.md](remote-storage.md), "Kura's grace and the media server's". |
| `scanner.workers` | Lower than 8 if the mount throttles | Each worker probes a new file through the mount. |

## Metadata

**First choice: sidecars.** This is Silo's built-in first tier. It needs no plugin and no Silo credentials, and artwork is copied from disk.

### Why the first deployment showed nothing

Observed on the live library on 2026-12-01: every episode was `Episode N` with `metadata_source = scanner_fallback`, with no plots and no artwork. Traced in Silo's source at commit `a78b690f137e`:

- **Episode titles and plots come only from `<episode basename>.nfo`** beside each episode file (`internal/metadata/nfo/series_depth.go`, `findEpisodeSidecars`). `GetEpisodes` returns an entry only for an episode that has such a file or a still (`if parsed == nil && thumb == "" { continue }`). Kura wrote these files only for anime whose AniDB metadata had been fetched, and AniDB was not configured: there were none.
- With no provider entry, `synthesizeFallbackSeriesStructure` (`internal/metadata/service.go`) creates the episode rows: title `Episode N`, `metadata_source = "scanner_fallback"`. That happens whether or not the series itself matched.
- **Artwork is found only as files** (`internal/metadata/nfo/images.go`, `series_depth.go`). The tree held none.
- `<uniqueid type="anidb">` is ignored: `uniqueIDKey` (`nfo/ids.go`) keeps only tmdb, imdb and tvdb.
- The `tvshow.nfo` itself was most likely read: a title-only NFO is enough for a `local-` match (`Search` returns a candidate from it; the item stays unmatched only when there is neither metadata nor a title). **Whether the six shows carried the NFO's title was not checked on the live server.**
- Symlinked episode files are not the cause. The scanner catalogs the symlink's own path (`scanner/scanner.go`, `walkLogicalTree`), and sidecars are looked up beside that path.

So the fix is on Kura's side: write an `.nfo` per episode, a `season.nfo` per season and the artwork, from sources that need no AniDB client.

### What Kura writes

All as regular files through the publisher, tracked in its manifest (`internal/library`, whose README cites the Silo source for every element and file name):

| File | Content |
|---|---|
| `tvshow.nfo` | `<title>` (the stored show title), `<originaltitle>`, `<sorttitle>`, `<plot>`, `<year>`, `<premiered>`, `<status>`, `<genre>`, `<studio>`, `<ratings><rating name="anilist" max="10">`, `<tag>` (AniDB's, when AniDB supplied them). In a franchise show an ID only when the show ID mode asks for one (`<uniqueid type="imdb" default="true">` or `<uniqueid type="tmdb" default="true">`); `<uniqueid type="anidb">` in mode `anidb` |
| `Season NN/season.nfo` | Mode `franchise`: `<title>` (the member's own title), `<seasonnumber>`, `<plot>`, `<premiered>` (the member's release date, a full date only); "Specials" for season 0 |
| `<link base name>.nfo` | `<title>`, `<season>` and `<episode>` as in the link name, `<aired>`, `<plot>`, `<runtime>`, `<uniqueid type="anidb">` with the AniDB episode ID when known |
| `poster.<ext>`, `fanart.<ext>`, `banner.<ext>` | The first member's cover, backdrop and banner |
| `clearlogo.<ext>` | The first member's title logo, from ani.zip. Silo reads `logo` or `clearlogo` in the series folder as the series logo (`internal/metadata/nfo/images.go`, read at `silo-server` commit `cf67b46d5`; not tested against a running Silo) |
| `Season NN/poster.<ext>` | Each member's TMDB season poster when TMDB has one and the season is that member's alone, else its own cover; for `Season 00` TMDB's specials poster of the first member's series, else the show's cover. Mode `anidb`: `Season 01` and `Season 00` only from TMDB ([ADR 0029](adr/0029-tmdb-season-posters.md)) |
| `<link base name>-thumb.<ext>` | The episode's still, with `metadata.episode_thumbnails` on |

### Where it comes from

| Source | What | Needs |
|---|---|---|
| AniDB HTTP API | Everything it has; it wins every field it supplies | A client the operator registers ([anidb.md](anidb.md)). Optional, and never run against AniDB |
| AniList (`graphql.anilist.co`) | Titles (English, romanised, native), description, dates, status, genres, studios, score, cover, banner, relations | Nothing: public, no account. Setting `metadata.anilist.enabled`, default on |
| ani.zip (`api.ani.zip`) | Per episode: titles, air date, overview, runtime, still, AniDB episode ID. Per show: a backdrop and a logo |
| TMDB (`api.themoviedb.org`) | Season and specials posters only | The operator's own key (Settings → Metadata). Off without one. **Never run against TMDB** | Nothing. **Unofficial, undocumented, no published terms.** Setting `metadata.anizip.enabled`, default on |
| Mapping datasets | The title, when nothing else has one | Nothing |

The merge is per field, in that order, and each field's source is recorded (`metadata_sources` in the API). Images are downloaded once into `<data dir>/images` over `https` from an allow-list of hosts (`s4.anilist.co`, `artworks.thetvdb.com`, `image.tmdb.org`), checked for content type, size (10 MiB) and format, and copied into the tree. A failed image never blocks a publish.

Rules that hold for metadata:

- **Metadata moves a link only to keep seasons in release order.** Names are assigned once and stored. A start date that arrives or changes can put a show out of the order of release, and the next plan then renumbers it (ADR 0026; `frozen` or `manual` turns that off); any other re-plan after a metadata change holds `write_file` operations only (`internal/app` `TestMetadataEndToEnd`, `TestMetadataReplanIsWriteOnly`).
- **A publish does not wait for metadata.** A new anime is refreshed before its first publish when the sources answer within three minutes; otherwise it is published with what is stored (at worst a `tvshow.nfo` and a `season.nfo` with names only) and filled in later.
- **A refresh rewrites and reports.** When stored metadata changed, Kura rewrites the sidecars of that show, in show folders that are already published, and queues a scan of the show directory at the media server.

### Checked against Silo's own code

On 2026-11-30 a tree written by Kura's planner through the real publisher (`internal/library` `TestWriteTreeForSilo`: two shows, three members, regular episodes, specials, a credit, a two-episode file, every kind of sidecar, link targets that exist) was fed to Silo's own functions in a throwaway test placed inside a clone of `silo-server` at commit `a78b690f137e` (`internal/metadata/nfo`, not committed anywhere). It called `naming.ParseFilename` and `naming.DetectSeriesRoot` on every symlink path, built the season and episode maps from their answers as the metadata service does, and called `nfo.NewProvider().GetMetadata`, `Search`, `GetImages`, `GetSeasons` and `GetEpisodes`. The test passed. What it showed:

| Checked | Result |
|---|---|
| Path parsing | Every link parses to the folder's title and year (`Naruto`, 2002) and the file name's season and episode: `S00E1`, `S00E401`, `S00E1001`, `S03E1`. The member title in the file name and both bracket tags are ignored. The series root is the show folder |
| `tvshow.nfo` | Title, original title, sort title, year, premiere date (`FirstAirDate`), plot with a line break and `&`, `<`, three genres, the studio. `Continuing` is stored as `returning`. No provider ID |
| `Search` | One candidate from the title-only NFO, so the series matches without any external ID |
| Show artwork | `poster.jpg` as poster, `fanart.jpg` as backdrop, `banner.png` as banner, each as `file://<symlink-side path>?v=<size>-<mtime>` |
| `season.nfo` | Four seasons: `Specials`, and the three members' own titles, plots and premiere dates |
| Season posters | `Season NN/poster.<ext>` for each season, `Season 00` included |
| Episode `.nfo` | Title, air date, runtime and plot for every episode, in every season; the two-episode file gives its first episode's |
| Episode stills | `<basename>-thumb.<ext>` for each episode that has one |
| A show without metadata | Title and year from the minimal `tvshow.nfo`; the season's title from `season.nfo`; no episode entries, so Silo's `Episode N` fallback applies |
| Not honoured | The rating: Silo keeps a named rating only for sources it knows (`nfo/ratings.go`), and `anilist` is not one. `<uniqueid type="anidb">` on an episode |

What that test cannot show, and **still needs a live Silo**:

- That the scanner and the match worker call these functions with these arguments on the real library (the roots, the season directories and the per-episode file lists come from the catalog, which needs Postgres).
- That local images are copied into Silo's artwork storage and shown (`image_cache_processor.go` confines the copy to the library roots and needs `metadata.cache_images`).
- **When Silo re-reads.** From the source: a rescan of an already matched item runs `CheckLocalSidecars` (`metadata/local_sidecar.go`), which compares the path, size and modification time of the sidecars against what it applied and re-applies local data on a difference; the first check of an item records a baseline without re-applying. The six shows of the first deployment were matched with a `tvshow.nfo` only, so new episode files should count as a difference on the next scan of the show folder; if they do not, `POST /api/v2/admin/items/{id}/refresh-metadata` with `{"mode": "complete"}` per show, or `POST /api/v2/libraries/{id}/refresh-metadata`, is the fallback. Not tested.
- What Silo does with an item, its episode rows and its watch state when the layout changes and every path moves.
- How a show with thirteen seasons and a `Season 00` numbered up to `S00E99xxx` looks in Silo's clients.

Operator steps for AniDB are in [anidb.md](anidb.md); the outbound services are listed in [deployment.md](deployment.md#outbound-services).

**Fallback: a metadata plugin.** If NFO proves too limited (title aliases, rating sources, person photos), a `metadata_provider.v1` plugin can serve titles, episodes and artwork from Kura's API. It would read the `[AniDB Anime=<aid>]` and `[AniDB Episode=<label>]` tokens from the `_filepath` hint that Silo passes in `Search`, as the owner's plugin reads its own. Its artwork URLs would have to be publicly reachable, because Silo's image cache refuses private addresses. This stays inside the boundary: it returns metadata and touches no file.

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

## Markers and the show ID

**[not validated live: everything in this section was read from Silo's source at commit `a78b690` or tested against fakes. No show ID mode has been published to a running Silo.]**

### The gate

Silo asks its marker providers (intros, credits, recaps, previews) about a file only when the file's show has a TMDB, TVDB or IMDb ID. `internal/markers/population.go` (`populate`, line 258) returns before any provider is called when `ExternalIDs.HasAnyID()` is false, and `HasAnyID` (`internal/markers/resolver.go`, line 56) is `TmdbID != "" || ImdbID != "" || TvdbID != ""`. For an episode those are the series item's IDs: `DBExternalIDResolver.ResolveForFile` (`resolver.go`, lines 123 to 188) joins the episode to `media_items` on `series_id` and reads `tmdb_id`, `imdb_id` and `tvdb_id`. A show published without an ID is never the subject of a marker request, whatever plugin is installed.

### What Silo's source says about an ID in `tvshow.nfo`

| Question | Finding | Source path |
|---|---|---|
| Which forms name an IMDb ID on a series | `<uniqueid type="imdb">` (type compared without case or punctuation; `imdbid` too), the entry with `default="true"` first; then `<imdbid>` and `<imdb_id>`; then the legacy `<id>`: its `IMDB` attribute, or its text when the text is an IMDb ID; an untyped `<uniqueid>` whose value is an IMDb ID; an IMDb link in `<episodeguide>`. `<uniqueid>` wins a slot the other forms share | `internal/metadata/nfo/ids.go` (`uniqueIDKey`, `applyUniqueIDs`, `applyIDElements`, `applyEpisodeGuide`) |
| What is a valid IMDb ID | `tt` in any case and 7 to 10 digits that are not all zero; the value is stored lower-case. Kura's 12-character ID (`tt` and ten digits) is at the upper bound: one more digit would be dropped without a message | `internal/providerid/validate.go` (`IsIMDbID`); `nfo/ids.go` (`idSlots.set`); a second check in `internal/metadata/match_candidates.go` |
| Other patterns | `tt\d{7,10}` in `internal/naming` reads folder and file names only, never an NFO value. The content-ID check is `^tt[0-9]+$`, without an upper bound. `media_items.imdb_id` is `text` | `internal/naming/folderid.go`, `filename.go`; `internal/contentid/contentid.go`; `migrations/sql/001_schema.sql` |
| Is the NFO read when the series is created | No. The scanner creates the series from folder and file names (`createOrFindSkeleton`); without an ID tag the series is `local-<hash of a path>`. The NFO's IDs arrive at matching, as identity hints | `internal/metadata/service.go`; `internal/metadata/nfo/provider.go` (`IdentityHints`) |
| Does an NFO ID change the series' identity | Yes. Once a match supplies provider IDs, a `local-` series is moved to the ID derived from them: `series-imdb-tt9…` for an IMDb-only show, by the precedence TVDB, TMDB, IMDb | `internal/metadata/canonicalize.go` (`canonicalizeLocalContentID`, `reanchorContentID`); `internal/contentid/contentid.go` (`ForSeries`, `seriesProviderPrecedence`) |
| An already-scanned show whose `tvshow.nfo` gains an ID | The sidecar check after a scan compares path, size and modification time; a newly declared ID on a `local-` item triggers a refresh that re-anchors it. When no item has the target ID, the series row is **renamed in place** and its seasons and episodes stay its children with their own IDs | `internal/metadata/local_reapply.go` (`localItemIdentityOutcome`); `canonicalize.go` (`renameContentID`); `internal/libraryingest/executor.go` (`CheckLocalSidecars`) |
| Watch state | Keyed on the episode's content ID, which does not change in a rename. Rows keyed on the series ID follow the rename. Read for the default (Postgres) user store; for the optional SQLite user store no rename handling was found | `migrations/sql/001_schema.sql` (`user_watch_progress`); `migrations/sql/20260614120000_content_id_online_reid.sql` |
| Two shows with one ID | One item, in any libraries: the second is merged onto the row that holds the ID, and its own seasons and episodes are left behind for the target's. Provider IDs are unique per item type across the server | `canonicalize.go` (`reanchorContentID`); `service.go` (`rebindItemOnto`, `rebindItemByProviderIDsLocked`) |
| What an ID does to matching | With any trusted ID the title and year are taken out of the search query: providers are asked by ID alone. The NFO's own fields still win over what a provider returns | `service.go` (`suppressTitleYearFallbackForTrustedIDs`); `internal/metadata/local_precedence.go` |
| A later ID of another provider | A manual refresh re-anchors a provider-anchored item to the NFO's IDs (`shouldReanchorProviderContentID`), so a show that goes from `synthetic_imdb` to `tmdb` changes its series ID again | `service.go` |

Not determined from the source: what a TMDB or TVDB metadata **plugin** does when it is asked for an IMDb ID it does not know. Those providers are plugins outside the server repository. Kura's NFO fields take precedence either way.

### The three modes

A franchise presentation has a show ID mode, and a show may have its own ([ADR 0022](adr/0022-show-id-modes.md)). It is set with `kura presentation show-id`, `PATCH /presentations/{id}` (`show_id_mode`), `PUT /presentations/{id}/shows/{show_id}/show-id`, or in the interface under Storage, Presentations, Shows.

| Mode | `tvshow.nfo` carries | What you get | What it costs |
|---|---|---|---|
| `none` (default) | No provider ID | The show stays apart from every other library, with a `local-` identity | Silo asks no marker provider and no other ID-keyed integration about it |
| `synthetic_imdb` | `<uniqueid type="imdb" default="true">tt9SSSNNNNNN</uniqueid>`: a 9, the installation's three-digit salt, the show's row ID in six digits | Silo asks marker providers. The Kura marker plugin recognises the show by the form of the ID and answers with markers timed for the right episode | The ID is shown in Silo and sent to every ID-keyed integration, which will find nothing for it. An already-scanned show changes its series ID once. Two Kura installations on one Silo collide if they drew the same salt |
| `tmdb` | `<uniqueid type="tmdb" default="true">` with the TMDB series of the show's first member | Stock integrations work | Silo merges the show with the same TMDB show in any other library. Stock integrations read a franchise show's seasons as TMDB's, which they are not, so their markers, watch sync and metadata can be for another episode. Refused for a show whose franchise a reference library holds |

Rules that hold in every mode:

- **A mode change is `write_file` only.** No folder, season number or file name depends on the mode (`internal/api` `TestShowIDModeThroughTheAPI`).
- **The synthetic ID is assigned once.** It is stored when the show first needs it (when the mode is set, or at the publish that creates the show, whose first `tvshow.nfo` already carries it) and is never built again. `GET /presentations/{id}/shows` returns it as `synthetic_imdb_id`.
- **Kura stops at the file.** It does not tell Silo to re-read anything beyond the scan it already requests for a changed show folder. If Silo keeps the old identity, `POST /api/v2/admin/items/{id}/refresh-metadata` for the show is the fallback, as for any sidecar.

### The plugin

`silo-kura-plugin` is the owner's private Silo plugin. It adds one marker provider, "TheIntroDB (Kura numbering)", and stays inside the boundary above: it answers marker lookups and nothing else.

1. Silo's request names the show by its IDs, the season and the episode number. When the IMDb ID matches `^tt9\d{9}$` the plugin asks Kura `GET /presentations/resolve-episode?show_imdb=…&season=…&episode=…`, which answers with the AniDB episode from the stored shows and seasons. `Season 00` numbers are decoded with the scheme the planner numbers them with.
2. It asks `GET /episodes/resolve?aid=…&label=…` where that episode sits at TMDB and TVDB. Kura answers with a `shape`: only `one_to_one` means the provider's episode is the same piece of video. The check covers other anime that share the provider episode.
3. It looks the provider episode up in TheIntroDB.

For shows in mode `tmdb` or with an ID Silo got some other way, the plugin falls back to an index of Silo's catalog (file names carry `[AniDB Anime=N] [AniDB Episode=L]`), which needs a Silo API key. In mode `none` it is never asked.

The plugin's key should have the scope `read:mapping` ([security.md](security.md)): it can then read the two routes above, `GET /mapping/lookup`, `GET /presentations/{id}/shows` and `GET /health`, and nothing else.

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

Until then, Silo's own Sonarr request plugin (`silo.requests.arr`) routes requests to Kura's Sonarr-compatible API, and a routing rule sends `is_anime` series requests there (since 2026-12-05; [sonarr-compat.md](sonarr-compat.md#setting-it-up-in-silo), ADR 0030). It has the same limits as the plugin above would: TMDB-led requests, which Silo turns into a TVDB ID, and completion judged by Kura's episode counts. **Not validated against a running Silo.**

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
