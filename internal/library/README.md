# internal/library

Plans the published tree for a presentation of mode `anidb`. `Plan(Inputs)` is pure and returns a `publish.Desired` plus a `Report`; `Load` reads the inputs from the database and `StoreFolderNames` records new folder names.

```
<sanitised main title> [anidb-<aid>]/
    tvshow.nfo
    poster.<ext>                                only with metadata.anidb_images on
    Season 01/season.nfo                        once AniDB metadata was fetched
    Season 01/<title> - S01E<NN>.<ext>          regular episodes (symlink)
    Season 01/<title> - S01E<NN>.nfo            once AniDB metadata was fetched
    Season 00/<title> - S00E<NN>.<ext>          specials
```

- **Folder name** is assigned at first publish, stored in `anime.folder_name` (`UPDATE … WHERE folder_name IS NULL`) and reused from then on, whatever happens to the title.
- **Numbers** are AniDB numbers, padded to two digits or to the width of the anime's highest episode number of that kind (dataset counts, or the episodes table when larger).
- **One asset covering consecutive episodes** is named `S01E01-E02`. A set with gaps is published under its first episode and noted in the report.
- **No release details in names**, so a better asset retargets the same path with the same key (`ep:<aid>:<label>`).
- **Target** is the content path in the media server's namespace (`storage_roots.media_path` + `rel_path`), not the Sonarr link.
- **One asset per episode**: present before missing, then manual pin, then the higher quality score when both assets have one (`media_assets.quality_score`, written by the acquisition engine; it is the profile's own judgement of the release and so outranks what follows), then higher resolution, higher release version, larger size, lower asset ID. An asset that was never scored is compared by the heuristics alone. The others are listed in `Report.Alternates`. A multi-episode file that is the only source of some episode is published even when another file is preferred for the rest; the report notes the overlap.
- **Credits, trailers, parodies and others** are not published; they are counted in `Report.UnpublishedKinds`.
- **Outages**: an asset in `mount_unavailable` keeps its link. A `missing` asset keeps it until the grace period (setting `library.missing_grace_hours`, default 72) has passed.
- **Provisional anime** (no AniDB ID, created by a person for a show the datasets do not know) are published like any other, under `<sanitised title>/` without a tag; when that name is taken, under `<sanitised title> [provisional-<row id>]/`. Their link keys are `ep:p<row id>:<label>` and their `tvshow.nfo` has no `<uniqueid>`. Padding uses the episode count the person gave. When the anime is bound to an AniDB anime (`importer.Engine.PromoteAnime`), the stored `folder_name` is reused and the link keys were renamed in the same transaction, so the next plan rewrites the NFO (which then states the AniDB ID) and nothing else. One exception: if the dataset's episode count needs wider zero padding than the provisional one, the link names change and the publisher moves each link in place.

## Checked against Silo's source

Read at `silo-server` commit `a78b690f137e`.

- `internal/naming/episode.go`: `labeledEpisodeRe` reads `S01E<digits>`; `parseEpisodeNumber` accepts up to five digits (`maxEpisodeNumberDigits`), so three- and four-digit episode numbers parse. `nextEpisodeInRange` reads `-E<n>` directly after the first number as the end of a range, so `S01E01-E02` is episodes 1 to 2. `TestPlanShape` applies the same pattern to every generated name.
- `internal/metadata/nfo`: `tvshow.nfo` is decoded into `<title>`, `<originaltitle>`, `<year>` and `<uniqueid>`. `uniqueIDKey` keeps only tmdb, tvdb and imdb types, so `<uniqueid type="anidb">` is ignored by Silo. The sidecar carries no tvdb, tmdb or imdb ID, because Silo merges shows across libraries on those.
- `internal/naming/filename.go`: `folderTagRe` strips only tmdb, tvdb and imdb folder tags. `[anidb-N]` stays part of the folder name Silo sees; the title in `tvshow.nfo` is what it shows.

## Sidecars from AniDB metadata

Added on 2026-11-30. `Anime.Meta` holds what AniDB's HTTP API said about the anime (`LoadMeta` reads it from `anidb_anime`, `anidb_titles`, `anidb_episodes` and `anidb_episode_titles`); it is nil until the metadata was fetched, and the tree is then exactly what it was before this feature. **Metadata changes sidecar files only**: no link name, link target or folder name is derived from it (`TestMetadataChangesSidecarsOnly`; `internal/app` `TestMetadataReplanIsWriteOnly` shows the same on the real publisher). Every sidecar is a regular file written through the publisher.

| File | Content | When |
|---|---|---|
| `tvshow.nfo` | `<title>` by `metadata.title_language_order` (default `en, x-jat, ja`; the official title in the first language that has one, else the main title), `<originaltitle>` (Japanese official title), `<plot>`, `<year>`, `<premiered>`, `<status>`, up to 12 `<tag>`, `<uniqueid type="anidb">` | Always; the metadata fields once fetched |
| `Season NN/season.nfo` | `<seasonnumber>`; `<title>Specials</title>` for season 0; `<premiered>` for season 1 | With metadata, for each season that has a link |
| `<link base name>.nfo` | `<title>`, `<season>`, `<episode>`, `<aired>`, `<plot>`, `<runtime>` (minutes), `<uniqueid type="anidb">` with the AniDB episode ID | With metadata for that episode. A file of several episodes gets the first one's |
| `poster.<ext>` | The anime's picture from Kura's image cache | Only with `metadata.anidb_images` on and the image cached |

No `tvdb`, `tmdb` or `imdb` ID is written anywhere. Tags are written as `<tag>`, not `<genre>`: AniDB's tags are not genres, and mapping them needs a curated list Kura does not have. AniDB's inline links in a description (`http://anidb.net/ch123 [Name]`) become the name.

### Element and file names, checked against Silo's source

Read at `silo-server` commit `a78b690f137e`. **Not validated against a running Silo.**

- `internal/metadata/nfo/lookup.go`: `tvshowNFOName = "tvshow.nfo"`; an NFO must be a regular file (a symlinked leaf is skipped) of at most 4 MiB (`maxNFOBytes`).
- `internal/metadata/nfo/series_depth.go`: `parseSeasonSidecar` reads `season.nfo` in the season directory; `findEpisodeSidecars` reads `mediaBasename(mediaPath)+".nfo"` beside the episode file, and `checkEpisodeSidecar` prefers the file name's numbers over the NFO's, so Kura writes the same numbers as the link name. Only the first `<episodedetails>` block of a file is used.
- `internal/metadata/nfo/nfo.go`: `nfoCommon` and `nfoTVShow` give `<title>`, `<originaltitle>`, `<year>`, `<plot>`, `<premiered>`, `<status>`, `<genre>`, `<tag>`, `<uniqueid>`; `nfoSeason` gives `<title>`, `<seasonname>`, `<plot>`, `<seasonnumber>`, `<premiered>`; `nfoEpisode` gives `<title>`, `<season>`, `<episode>`, `<plot>`, `<aired>`, `<runtime>`, `<uniqueid>`. `firstDate` keeps a date only in the form `YYYY-MM-DD`, so Kura leaves a partial date out. `parseRuntimeMinutes` reads a plain number as minutes.
- `internal/metadata/showstatus/showstatus.go`: `Normalize` knows `continuing`, `ended` and `upcoming`, which are the three words Kura writes.
- `internal/metadata/nfo/images.go`: `itemArtworkNames` lists `poster` first for a series poster, with extensions `.jpg`, `.jpeg`, `.png`, `.webp`, `.tbn`, `.gif`; `usableSource` rejects a symlink, an empty file and one over `metadata.MaxArtworkSourceBytes` (25 MiB). Kura's cap is 4 MiB.

`TestSidecarsUseTheNamesSiloReads` decodes every sidecar with structs that repeat those element names.
