# internal/library

Plans the published tree of a presentation. `Plan(Inputs)` is pure and returns a `publish.Desired` plus a `Report`; `Load` reads the inputs from the database, `StoreFolderNames` records the folder names of mode `anidb`, and `LoadLayout` and `StoreLayout` read and record the shows and seasons of mode `franchise`.

A presentation has one of two modes. `franchise` is the default for a new presentation since 2026-11-30 ([ADR 0015](../../docs/adr/0015-franchise-presentation-and-frozen-names.md)); `anidb` is what every presentation was before.

## Mode `franchise`

One show per franchise, one season per AniDB anime in it:

```
<show title> (<year>)/
    tvshow.nfo  poster.<ext>  fanart.<ext>  banner.<ext>  clearlogo.<ext>
    Season 01/season.nfo  Season 01/poster.<ext>
    Season 01/<member title> - S01E<NN> [AniDB Anime=<aid>] [AniDB Episode=<label>].<ext>      symlink
    Season 01/<member title> - S01E<NN> [AniDB Anime=<aid>] [AniDB Episode=<label>].nfo
    Season 01/<member title> - S01E<NN> [AniDB Anime=<aid>] [AniDB Episode=<label>]-thumb.<ext>
    Season 02/…                                                                                the next member
    Season 00/<member title> - S00E<N> [AniDB Anime=<aid>] [AniDB Episode=S1].<ext>            specials of every member
```

It mirrors the layout of the owner's main anime library, which a Silo plugin builds from Shoko data: `silo-shoko-plugin`, MIT License, Copyright (c) 2026 crowquillx. The rules below were read in that repository at commit `5d7d46d` and re-implemented against AniDB identifiers in `naming.go` and `franchise.go`; no file of it is copied.

### The plugin's rules, and what Kura does with each

| Rule | In the plugin | In Kura |
|---|---|---|
| A group is a show | `internal/topology/group.go:9-12`: "the group is the show, and each of its series is one season, whatever the series' type". A series belongs to its immediate parent group (`internal/shoko/client.go:434-438`, `recursive=false`); a group of one series is still a show with `Season 01`. | A franchise (below) is a show. An anime no relation ties to another is a show of its own, with `Season 01`. |
| Films, OVAs, specials-only entries | No series type is special: `group_test.go:22-63`, `movie_vfs_test.go:11-45` and `season_movie_test.go:18-83` show a film as its own season, `S02E01`, never as a film item. A member with only specials still takes a season number; its episodes all sit in `Season 00`. | The same: there is no film code path (invariant 2), and a member whose only files are specials has a season number and no season folder. |
| Members without files | Every member of the Shoko group takes a season number by its position, with or without files, so a missing member leaves a gap (`group.go:18-27`). | Only an anime that has a link to publish becomes a season. Kura does not know the franchise's absent members well enough to reserve numbers for them, and a reserved number would be a guess. A member that arrives later is placed by the stability rule below. |
| Season order | The order Shoko returns the group's series in; no sort of its own (`group.go:18-27`, comments in `client.go:722`, `reconcile/engine.go:491`). In the owner's library the seasons appear in the order of first airing. | By release: the best known start date (`ReleaseDate`: the merged start date, refined or replaced by the earliest regular episode's air date, then the dataset year), then AniDB ID (`Before`). A show is kept in that order by the plan (below, ADR 0026). |
| Regular episode numbers | The AniDB episode number, `S%02dE%02d` (`plan.go:326`). | The AniDB episode number, padded to the width of the anime's highest regular episode, as mode `anidb` pads. |
| `Season 00` numbers | `group.go:34-80`: `min(season-1, 99) * 1000 + offset + AniDB number`, offset 0 for specials, 400 credits, 600 trailers, 800 parodies, 900 other or unknown. Derived from the episode, not counted, "so a number does not move when other files appear"; Silo reads at most five digits. So `S00E01` is special 1 of the first member and `S00E9902` is "other" 2 of the tenth. Every episode type is published. Nothing guards a range: special 401 and credit 1 of one member are both 401. | `SeasonZeroNumber`: the same formula on the stored season number and the AniDB kind (S, C, T, P, O). Every kind is published, as there. An episode whose number does not fit its range (special 400 and up, credit or trailer 200 and up, parody or other 100 and up, a member past season 100) is **not** published and is counted in `Report.UnpublishedKinds` with a note: Kura does not publish a link under a number that could mean two episodes. |
| Show folder | `plan.go:344-391`: `<cleaned group name> (<year>)`; the year is the main series' air year, else the earliest member's; it is left out when unknown or when the name already contains `(<year>)`. | `RootSegment`: `<show title> (<year>)`, title and year of the member that aired first; the same two exceptions. |
| Title language | None of its own: the names are Shoko's, which the owner has set to English (`README`, "Shoko's language settings decide the name"). | `metadata.title_language_order`, default `en, x-jat, ja`, applied to the show, season and file-name titles (`MemberTitle`). |
| File name | `plan.go:318-330`: `<series name> - SxxEyy [Shoko Group=G] [Shoko Series=S] [AniDB Anime=A] [Shoko Episode=E] [Shoko File=F]<ext>`; the title is the member's own, not the group's. `[AniDB Anime=N]` is a documented marker other plugins read (`plan.go:23-26`). | `<member title> - SxxEyy [AniDB Anime=<aid>] [AniDB Episode=<label>]<ext>`. The label is AniDB's own (`7`, `S2`, `C1`, `8-9` for a file of two episodes). **No release details and no file ID**, so an upgrade retargets the same path. The AniDB episode ID is not used: it may arrive after the first publish, and a name that changed then would move the link. A provisional anime has no AniDB identity and carries no tag. |
| Split-part tokens | `fileTitle`, `plan.go:412-428`: `Part 2`, `CD1`, `pt.3` are removed from the title in a file name (Silo would read them as halves of one episode); the folder and the season keep them. | `FileTitle`, the same pattern, applied after cleaning as there. `season.nfo` keeps the full title. |
| Path characters | `cleanSegment`, `plan.go:455-474`: each of `/ \ : * ? " < > \|` and each control character becomes one `_`; spaces and dots are trimmed from both ends (Silo skips a dot folder); everything else, all non-ASCII included, is kept; empty becomes `Unknown`. 255 bytes per component, the title cut and never the tags (`plan.go:398-410`). | `CleanSegment`, `truncateBytes`: the same. Mode `anidb` keeps its own, older `SanitizeTitle` (`": "` becomes `" - "`). |
| Identity when a group gains a member | The tags are the identity: `internal/identity/token.go` parses `[Shoko Group|Series|Episode|File=N]` from the path, and the metadata side answers by those IDs (`main.go:1478-1500`). **Season numbers are not sticky**: a series that joins ahead of others renumbers the seasons after it and the plugin asks Silo to refresh the show (README, "a series joining a group ahead of others renumbers the seasons after it"); only the metadata follows the last built order until the tree catches up (`main.go:1548-1588`). | Like the plugin, season numbers follow the order of release by default (ADR 0026), but only while every mount the show's links point at is healthy, and never for a show a person ordered by hand. The show folder and the file-name titles are assigned once and stored (below). The tag carries the identity a future metadata plugin can read. |
| Extras | Theme songs are hard-linked into `theme-music/` and `theme.mp3` (`internal/vfs/themes.go`). | Not done: Kura reads no content and holds no theme files. |

### Stability and season order

A show and the season of each anime are assigned at the first publish and stored in `presentation_shows` and `presentation_seasons`. A later plan never changes a stored show's folder, title or year, nor a season's file-name title. It changes stored season numbers in one case only: to put a show into the order of release ([ADR 0026](../../docs/adr/0026-season-order-follows-release-date.md)).

- **The order of release** is `Before`: `ReleaseDate` (the merged start date, which follows `metadata.source_order`; when it is only a year or a year and month, or missing, the earliest regular episode's air date refines or replaces it, which for a film is its release date; then the dataset year), then AniDB ID, then row ID. `ReleaseDate` also says where the date came from (`anidb`, `anilist`, `ani.zip`, `first_episode`, `dataset`).
- **A new member** joins the show of the earliest placed member of its franchise. It gets the season number of its place in the order of release when that number is free and lies between its neighbours' numbers; otherwise it is appended (highest number plus one), and the rule below applies.
- **Release order** (`Inputs.SeasonOrder` `release`, the default; a show's `StoredShow.SeasonOrder` `release`): a stored show whose season numbers do not follow the order of release (a new earlier member, or start dates that arrived or changed) is renumbered 1 to n in that order by the plan, members placed by this plan included; a season whose anime no longer exists gets a number after the others. The links move with one rename each and the `Season 00` numbers follow their member. The plan lists the moves under `Report.Reordered` (`reordered_shows`), and `StoreLayout` stores them before the plan is applied. **Held**: when any link of the show points at a target `Inputs.TargetHealthy` calls unhealthy, or at an asset in state `mount_unavailable`, the show is not renumbered and is listed under `OrderHeld` (`order_held`) and `out_of_order_seasons`.
- **Frozen** (`Inputs.SeasonOrder` `frozen`, a presentation setting): ADR 0015's rule. Nothing renumbers a show by itself; an out-of-order show is listed under `out_of_order_seasons` until a person renumbers it.
- **Manual** (a show's `SeasonOrder` `manual`): an order a person set. No plan changes it and it is not listed as out of order.
- **The explicit actions**: `PUT /presentations/{id}/shows/{show_id}/season-order` with `anime_ids` sets a manual order; `DELETE …/season-order` or `POST …/renumber` returns the show to release order and renumbers it; `kura presentation season-order` and `kura presentation renumber` do the same. A placement that gives a season number (`PUT /presentations/{id}/seasons/{anime_id}` with `season`) sets the show to manual too.
- **Names are frozen**: the show's title, year and folder, and the title each member's file names carry. The plan lists stored names that the metadata no longer gives under `title_changes`; `POST …/shows/{show_id}/rename` (or `kura presentation rename`) derives them again or sets what it is given. `season.nfo` and `tvshow.nfo` are sidecars and follow the metadata without a rename, except the show's `<title>`, which is the stored one.
- **Manual placement**: `PUT /presentations/{id}/seasons/{anime_id}` (or `kura presentation place`) moves an anime to another show, makes it its own show, sets its season number or its file-name title. `PUT /anime/{id}/franchise` changes the franchise an anime is *derived* into, which matters only until it is placed.
- **Two shows with one name and year**: the later one's folder carries ` [anidb-<aid of its first member>]`.
- **Pending anime** ([ADR 0032](../../docs/adr/0032-new-shows-wait-for-relations.md)): an anime with `Anime.Pending` set (the application sets it while no source has read its relations, within `publish.new_show_wait_minutes` of its arrival) does not start a new show when every anime of its group is pending; it is left out of the tree and listed under `Report.Deferred` (`deferred_new_shows`). It joins a stored show of its franchise as usual. `TestPendingAnimeWaitsForAShow`.

`TestSeasonNumbersAreStable` and `TestLateMemberTakesItsPlaceWhenThatRenumbersNothing` cover the frozen order; `TestReleaseDate`, `TestReleaseOrderPlacesALateEarlierMember`, `TestReleaseOrderFollowsDatesThatArriveLater`, `TestReleaseOrderLeavesManualFrozenAndUnhealthyShowsAlone` and `TestReleaseOrderKeepsAGoneAnimeLast` the release order; `TestFrozenNamesAndTitleChanges` the names. `internal/app` `TestLayoutActions` and `TestReleaseOrderEndToEnd` run the actions and the automatic renumber against the real publisher and SQLite.

### Franchise

`Anime.Group` says which anime form a show; the application computes it (`internal/app/franchise.go`). A franchise is a connected component over relations:

- AniDB's relations, when its HTTP API is configured and the anime's records were fetched, of the types `sequel`, `prequel`, `parent_story`, `side_story`, `summary`, `full_story`, `alternative_version`, `alternative_setting`. Between two anime that both have AniDB metadata only these count.
- Otherwise AniList's relations, of the types in setting `metadata.franchise_relations`, default `PREQUEL, SEQUEL, PARENT, SIDE_STORY, ALTERNATIVE, SUMMARY, COMPILATION`. `SPIN_OFF`, `CHARACTER` and `OTHER` are left out.

Why that default: the plugin never sees a relation type; it reads Shoko's groups. Shoko's automatic grouping joins series over AniDB relations except the types listed in its `AutoGroupSeriesRelationExclusions` setting. The plugin's research copy of Shoko's API schema names the setting and the relation types but gives no default; from recollection of Shoko's settings the default exclusions are "same setting", "character" and "other" (**unverified**). The owner's library agrees with a broad set: `Monogatari Series (2009)` holds television series, an ONA and films as twelve seasons. The AniList set above is the closest counterpart of "everything but same setting, character and other".

The AniList graph is walked through anime the library does not hold: a refresh fetches every record reachable from the anime over the included types (bounded at 300 records), and the components are computed over all stored records. `internal/app` `TestFranchiseGroups` joins two library anime through a film that neither the library nor the datasets know, and shows that a `CHARACTER` relation joins nothing until the setting includes it.

### Show IDs (added 2026-12-01, ADR 0022)

`Inputs.ShowIDMode` is the presentation's show ID mode and `StoredShow.IDMode` a show's own (`showid.go`). The planner writes at most one provider `<uniqueid>` into a franchise show's `tvshow.nfo`:

| Mode | Written | Not written when |
|---|---|---|
| `none` (also the empty value) | Nothing | |
| `synthetic_imdb` | `<uniqueid type="imdb" default="true">` with `StoredShow.SyntheticIMDb` | The show has no stored ID yet. The planner never derives one: `SyntheticIMDb(salt, showID)` builds `tt9` + three digits + six digits, and the application stores the result once |
| `tmdb` | `<uniqueid type="tmdb" default="true">` with `Anime.TMDBSeries` of the show's first published member | A member's `Anime.OwnedBy` names a reference library (refused), or the first member has no TMDB series |

A show that gets no ID under a mode other than `none` is reported in `Report.ShowIDErrors` with the reason. The mode touches the content of `tvshow.nfo` and nothing else, so a mode change is `write_file` only. `DecodeSeasonZero` is the inverse of `SeasonZeroNumber`. Tests: `TestShowIDModes`, `TestSyntheticIMDb`, `TestDecodeSeasonZero`.

## Mode `anidb`

One show folder per AniDB anime.

```
<sanitised main title> [anidb-<aid>]/
    tvshow.nfo  poster.<ext>  fanart.<ext>  banner.<ext>  clearlogo.<ext>   images once they are in Kura's cache
    Season 01/season.nfo                                      once metadata was fetched
    Season 01/<title> - S01E<NN>.<ext>                        regular episodes (symlink)
    Season 01/<title> - S01E<NN>.nfo  …-thumb.<ext>           once metadata was fetched
    Season 00/<title> - S00E<NN>.<ext>                        specials
```

- **Folder name** is assigned at first publish, stored in `anime.folder_name` (`UPDATE … WHERE folder_name IS NULL`) and reused from then on, whatever happens to the title.
- **Credits, trailers, parodies and others** are not published in this mode; they are counted in `Report.UnpublishedKinds`.

## Both modes

- **Numbers** are AniDB numbers, padded to two digits or to the width of the anime's highest episode number of that kind (dataset counts, or the episodes table when larger).
- **One asset covering consecutive episodes** is named `S01E01-E02`. A set with gaps is published under its first episode and noted in the report.
- **No release details in names**, so a better asset retargets the same path with the same key (`ep:<aid>:<label>`). The key is the same in both modes, which is why converting a presentation moves links instead of removing and creating them.
- **Target** is the content path in the media server's namespace (`storage_roots.media_path` + `rel_path`), not the Sonarr link.
- **One asset per episode**: manual pin, then `available` before any other state, then an asset whose backend does not report it broken past a recheck before one it does (`Item.Broken`, from `acquisitions.broken_step = 'replace'`, since 2026-12-03: such an asset keeps its link only until another available asset of the episode exists), then an asset a library link still points at before an unreferenced one (`Item.Unreferenced`: the external manager replaced the file; only for a storage root with `managed = 0`), then the higher quality score when both assets have one (`media_assets.quality_score`, written by the acquisition engine; it is the profile's own judgement of the release and so outranks what follows), then higher resolution, higher release version, larger size, lower asset ID. An asset that was never scored is compared by the heuristics alone. The others are listed in `Report.Alternates`. A multi-episode file that is the only source of some episode is published even when another file is preferred for the rest; the report notes the overlap.
- **Outages**: an asset in `mount_unavailable` keeps its link. A `missing` asset keeps it until the grace period (setting `library.missing_grace_hours`, default 72) has passed, but only while no `available` asset covers every episode of that file: when one does, the missing asset is not published, the link is retargeted at once, and the report counts it in `MissingReplaced` (`TestReferenceAndReplacement`).
- **Provisional anime** (no AniDB ID, created by a person for a show the datasets do not know) are published like any other. In mode `anidb`: under `<sanitised title>/` without a tag; when that name is taken, under `<sanitised title> [provisional-<row id>]/`. Their link keys are `ep:p<row id>:<label>` and their `tvshow.nfo` has no `<uniqueid>`. Padding uses the episode count the person gave. When the anime is bound to an AniDB anime (`importer.Engine.PromoteAnime`), the stored `folder_name` is reused and the link keys were renamed in the same transaction, so the next plan rewrites the NFO (which then states the AniDB ID) and nothing else. One exception: if the dataset's episode count needs wider zero padding than the provisional one, the link names change and the publisher moves each link in place. In mode `franchise` a provisional anime is a show of its own and its file names carry no tag; binding it adds the tag, which moves its links once.

## Metadata and its sources

`Anime.Meta` is merged by `MergeOrdered` from up to four sources, field by field, the first source that has a value supplying it and a source without one leaving the field to the next. The application passes the sources in the order of the setting `metadata.source_order` (ADR 0023): `before` are the ones read ahead of AniDB, `base` is AniDB's stored metadata, `after` the ones read behind it. `Merge(base, order, layers...)` is the same with nothing ahead of AniDB. The default order:

1. **ani.zip**: the show's titles, poster, backdrop and banner; per episode the titles by language, air date, overview, runtime, still and AniDB episode ID.
2. **AniList** for the facts of the show: titles (English, romanised, native), description (HTML stripped by `StripHTML`), dates, status, genres, studios, score, cover and banner.
3. **AniDB** (`LoadMeta`), only when its HTTP API is configured: whatever the two above leave empty. Its tags are kept in any order, because no other source has tags, and an episode's AniDB episode ID is AniDB's when it has one. A poster read from the AniDB image cache is kept as a stand-in while `Sources["poster"]` names another source; the application replaces it once that source's poster is downloaded.
4. The **dataset** title, last, whatever the order.

`Meta.Sources` and `EpisodeMeta.Sources` record where each field came from (`anidb`, `anilist`, `ani.zip`, `dataset`); the API returns them as `metadata_sources`. `TestMergePrecedence` covers AniDB first; `TestMergeOrderedDefault` and `TestMergeOrderedCustom` the default and other orders. The application does the fetching and fills the images from its cache (`internal/app/metadata.go`); this package reads no file and no network.

**Metadata changes sidecar files only.** In mode `anidb` no link name, target or folder name is derived from it. In mode `franchise` the title and the start date are read when a show or a season is assigned for the first time; what was assigned is stored, and later metadata changes sidecars only (`TestMetadataChangesSidecarsOnly`, `TestFranchiseSidecars`, `internal/app` `TestMetadataEndToEnd`).

| File | Content | When |
|---|---|---|
| `tvshow.nfo` | `<title>`, `<originaltitle>`, `<sorttitle>`, `<plot>`, `<year>`, `<premiered>`, `<status>`, `<genre>` (AniList's genres), `<studio>`, `<ratings><rating name="anilist" max="10">`, up to 12 `<tag>` (AniDB's tags, when AniDB supplied them). Mode `anidb` adds `<uniqueid type="anidb">`; a franchise show has a `<uniqueid>` only when its show ID mode asks for one (`imdb` with the stored synthetic ID, or `tmdb`; `showid.go`, ADR 0022) | Always; the metadata fields once fetched |
| `Season NN/season.nfo` | Mode `franchise`: `<title>` (the member's title), `<seasonnumber>`, `<plot>` (the member's description), `<premiered>`; `Specials` for season 0. Mode `anidb`: `<seasonnumber>`, `Specials` for season 0, `<premiered>` for season 1 | Mode `franchise`: for every season that has a folder. Mode `anidb`: with metadata |

**Dates in the NFOs** (since 2026-12-03). `<year>` and `<premiered>` of a `tvshow.nfo` and `<premiered>` of a `season.nfo` come from `ReleaseDate`, not from the merged start date alone: a start date that is only a year or a month is refined by the earliest regular episode's air date, a film's one episode gives its release date, and the dataset year stands in last. `<premiered>` is written only as a full date, because Silo's `firstDate` keeps nothing else. A franchise show stored without a year (published before any date was known; its folder has none) gets `<year>` from its earliest member, so that Silo's year sort does not see 0; a stored year is kept. Silo sorts shows by `<year>` (`media_items.year`) and by the first air date from `<premiered>`, and orders seasons by number only (see `docs/silo-integration.md`, "Season order and dates"). `TestNFODatesForSilosSorts`.
| `<link base name>.nfo` | `<title>`, `<season>`, `<episode>` (as the file name states them), `<aired>`, `<plot>`, `<runtime>` (minutes), `<uniqueid type="anidb">` with the AniDB episode ID when known | When a source says anything about the episode. A file of several episodes gets the first one's |
| `poster.<ext>`, `fanart.<ext>`, `banner.<ext>` | The first member's cover, backdrop and banner | When the image is in Kura's cache |
| `clearlogo.<ext>` | The first member's title logo (ani.zip's `Clearlogo`, a TVDB image); Silo reads `clearlogo` or `logo` beside `tvshow.nfo` as the series logo | When the image is in Kura's cache |
| `Season NN/poster.<ext>` | Mode `franchise`: each member's TMDB season poster (`Meta.SeasonPoster`), else its own cover; for `Season 00` the first member's TMDB specials poster (`Meta.SpecialsPoster`), else the show's cover. Mode `anidb`: `Season 01` and `Season 00` from TMDB only (ADR 0029) | When the image is in Kura's cache |
| `<link base name>-thumb.<ext>` | The episode's still | When the image is in Kura's cache and `metadata.episode_thumbnails` is on |

Every sidecar is a regular file written through the publisher and tracked in its manifest; an image is a copy of the cached file, never a symlink. No `tvdb`, `tmdb` or `imdb` ID is written anywhere. AniDB's tags are written as `<tag>`, not `<genre>`: they are not genres. AniDB's inline links in a description (`http://anidb.net/ch123 [Name]`) become the name.

## Checked against Silo's source

Read at `silo-server` commit `a78b690f137e`. On 2026-11-30 a tree written by this package through the real publisher (`TestWriteTreeForSilo`) was fed to Silo's own path parser and NFO provider in a throwaway test inside a clone of that repository; [docs/silo-integration.md](../../docs/silo-integration.md), "Checked against Silo's own code", lists what that proved. **Nothing here was validated against a running Silo.**

- `internal/naming/episode.go`: `labeledEpisodeRe` reads `S01E<digits>`; `parseEpisodeNumber` accepts up to five digits (`maxEpisodeNumberDigits`), so three- and four-digit episode numbers parse. `nextEpisodeInRange` reads `-E<n>` directly after the first number as the end of a range, so `S01E01-E02` is episodes 1 to 2. `TestPlanShape` applies the same pattern to every generated name.
- `internal/metadata/nfo`: `tvshow.nfo` is decoded into `<title>`, `<originaltitle>`, `<year>` and `<uniqueid>`. `uniqueIDKey` keeps only tmdb, tvdb and imdb types, so `<uniqueid type="anidb">` is ignored by Silo. The sidecar carries no tvdb, tmdb or imdb ID unless the show's ID mode asks for one, because Silo merges shows across libraries on those; the default mode is `none` (ADR 0022).
- `internal/naming/filename.go`: `folderTagRe` strips only tmdb, tvdb and imdb folder tags. In mode `anidb`, `[anidb-N]` stays part of the folder name Silo sees; the title in `tvshow.nfo` is what it shows. In mode `franchise` the folder is `<title> (<year>)`, which Silo parses into title and year; with a season folder present it takes both from the folder and ignores the title in the file name (`applyFilenameSeriesIdentity`), so a member's own title and the bracket tags do no harm.

### Element and file names, read in Silo's source

Read at `silo-server` commit `a78b690f137e`.

- `internal/metadata/nfo/lookup.go`: `tvshowNFOName = "tvshow.nfo"`; an NFO must be a regular file (a symlinked leaf is skipped) of at most 4 MiB (`maxNFOBytes`).
- `internal/metadata/nfo/series_depth.go`: `parseSeasonSidecar` reads `season.nfo` in the season directory; `findEpisodeSidecars` reads `mediaBasename(mediaPath)+".nfo"` beside the episode file, and `checkEpisodeSidecar` prefers the file name's numbers over the NFO's, so Kura writes the same numbers as the link name. Only the first `<episodedetails>` block of a file is used.
- `internal/metadata/nfo/nfo.go`: `nfoCommon` and `nfoTVShow` give `<title>`, `<originaltitle>`, `<year>`, `<plot>`, `<premiered>`, `<status>`, `<genre>`, `<tag>`, `<uniqueid>`; `nfoSeason` gives `<title>`, `<seasonname>`, `<plot>`, `<seasonnumber>`, `<premiered>`; `nfoEpisode` gives `<title>`, `<season>`, `<episode>`, `<plot>`, `<aired>`, `<runtime>`, `<uniqueid>`. `firstDate` keeps a date only in the form `YYYY-MM-DD`, so Kura leaves a partial date out. A `tvshow.nfo` without `<year>` gets one from `<premiered>` or `<aired>` (`deriveYear`); a `season.nfo`'s `<year>` is not read (checked again at commit `cf67b46d5`, 2026-12-01). `parseRuntimeMinutes` reads a plain number as minutes.
- `internal/metadata/showstatus/showstatus.go`: `Normalize` knows `continuing`, `ended` and `upcoming`, which are the three words Kura writes.
- `internal/metadata/nfo/images.go`: `itemArtworkNames` lists `poster` first for a series poster, `fanart` first for a backdrop and `banner` for a banner, with extensions `.jpg`, `.jpeg`, `.png`, `.webp`, `.tbn`, `.gif`; `usableSource` rejects a symlink, an empty file and one over `metadata.MaxArtworkSourceBytes` (25 MiB). Kura's cap is 10 MiB (4 MiB for AniDB's own image host).
- `internal/metadata/nfo/series_depth.go`: `findSeasonPoster` reads `poster`, `folder` or `cover` inside the season folder first, then `seasonNN-poster` in the series root; an episode's still is `<basename>-thumb.<ext>`, then `<basename>.<ext>`, beside the episode file.
- `internal/metadata/nfo/ratings.go`: a named rating is kept only for the sources Silo knows (IMDb, TMDB, Metacritic, Trakt, TVDB, Letterboxd and the like). `name="anilist"` is not one of them: the rating Kura writes is ignored by Silo and remains for other tools.

`TestSidecarsUseTheNamesSiloReads` decodes every sidecar with structs that repeat those element names.
