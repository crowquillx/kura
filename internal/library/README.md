# internal/library

Plans the published tree for a presentation of mode `anidb`. `Plan(Inputs)` is pure and returns a `publish.Desired` plus a `Report`; `Load` reads the inputs from the database and `StoreFolderNames` records new folder names.

```
<sanitised main title> [anidb-<aid>]/
    tvshow.nfo
    Season 01/<title> - S01E<NN>.<ext>          regular episodes
    Season 00/<title> - S00E<NN>.<ext>          specials
```

- **Folder name** is assigned at first publish, stored in `anime.folder_name` (`UPDATE … WHERE folder_name IS NULL`) and reused from then on, whatever happens to the title.
- **Numbers** are AniDB numbers, padded to two digits or to the width of the anime's highest episode number of that kind (dataset counts, or the episodes table when larger).
- **One asset covering consecutive episodes** is named `S01E01-E02`. A set with gaps is published under its first episode and noted in the report.
- **No release details in names**, so a better asset retargets the same path with the same key (`ep:<aid>:<label>`).
- **Target** is the content path in the media server's namespace (`storage_roots.media_path` + `rel_path`), not the Sonarr link.
- **One asset per episode**: present before missing, then manual pin, higher resolution, higher release version, larger size, lower asset ID. The others are listed in `Report.Alternates`. A multi-episode file that is the only source of some episode is published even when another file is preferred for the rest; the report notes the overlap.
- **Credits, trailers, parodies and others** are not published; they are counted in `Report.UnpublishedKinds`.
- **Outages**: an asset in `mount_unavailable` keeps its link. A `missing` asset keeps it until the grace period (setting `library.missing_grace_hours`, default 72) has passed.
- **Provisional anime** (no AniDB ID) are not published.

## Checked against Silo's source

Read at `silo-server` commit `a78b690f137e`.

- `internal/naming/episode.go`: `labeledEpisodeRe` reads `S01E<digits>`; `parseEpisodeNumber` accepts up to five digits (`maxEpisodeNumberDigits`), so three- and four-digit episode numbers parse. `nextEpisodeInRange` reads `-E<n>` directly after the first number as the end of a range, so `S01E01-E02` is episodes 1 to 2. `TestPlanShape` applies the same pattern to every generated name.
- `internal/metadata/nfo`: `tvshow.nfo` is decoded into `<title>`, `<originaltitle>`, `<year>` and `<uniqueid>`. `uniqueIDKey` keeps only tmdb, tvdb and imdb types, so `<uniqueid type="anidb">` is ignored by Silo. The sidecar carries no tvdb, tmdb or imdb ID, because Silo merges shows across libraries on those.
- `internal/naming/filename.go`: `folderTagRe` strips only tmdb, tvdb and imdb folder tags. `[anidb-N]` stays part of the folder name Silo sees; the title in `tvshow.nfo` is what it shows.
