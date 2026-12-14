# Prior art: acquisition and library managers

Research date: 2026-11-30. Scope: what Kura should learn from Sonarr, Scryer, Seanime, Riven, Shokofin, and a few smaller projects. Kura is a Go modular monolith with SQLite and a React UI. It is anime-only, uses AniDB as primary identity, targets remotely mounted media (debrid and usenet), and integrates with Silo Media Server.

## Method and evidence

Findings come from reading shallow clones of each repository at the commits below. Claims cite repo-relative paths. Anything not confirmed in source is marked **unverified**. Nothing was executed.

| Project | Commit read | Commit date |
|---|---|---|
| Sonarr/Sonarr (`develop`) | `03f822c` | 2026-11-22 |
| scryer-media/scryer | `6f82633` | 2026-11-24 |
| 5rahim/seanime | `d4d58b2` (v3.10.5) | 2026-11-21 |
| seilent/seanime (fork) | `41670fc` (v2.9.10) | 2025-09-11 |
| rivenmedia/riven (Python) | `ae94fea` | 2026-06-26 |
| rivenmedia/riven-ts | default branch head | pushed 2026-11-29 |
| dreulavelle/rank-torrent-name | `bdb9973` (v1.11.1) | 2026-03-05 |
| Shokofin (local fork checkout, `origin/dev` plus one commit) | `67e5f29` | 2026-08-19 |
| TRaSH-Guides/Guides | `1a8f42d` | 2026-11-29 |
| bbtufty/seadexarr | `452b24e` | 2026-10-19 |
| matthewdias/transpondarr | head | 2026-10-26 |

The riven.tv documentation site was not read; Riven findings come from source only. The SeaDex API was not reachable from the research host, so its record shape is taken from client code (seadexarr and the old Seanime provider), not from a live response.

## Summary table

| Project | What it is | Language and storage | Licence | Status | Identity model |
|---|---|---|---|---|---|
| Sonarr | TV series PVR; anime is a series type | C# (.NET 10), SQLite or PostgreSQL | GPL-3.0 | Very active, v5 in development | TVDB series, season, episode |
| Scryer | Movies, series and anime manager in one binary | Rust, SQLite or PostgreSQL, GraphQL | GPL-3.0 | Very active, created 2026-02, v0.23.1 | TVDB order from a required hosted metadata gateway; AniDB, AniList and MAL as mapped attributes |
| Seanime | Anime media server, scanner, torrent and debrid streaming client | Go, SQLite (gorm), React | GPL-3.0 | Very active, v3.10.5 | AniList media ID; AniDB episode keys through a mapping service |
| Riven (Python) | Debrid acquisition manager with a FUSE library | Python, PostgreSQL | GPL-3.0 | Stalled since 2026-06; last release v0.23.6 (2025-08) | TVDB for shows, TMDB for movies |
| riven-ts | TypeScript rewrite of Riven | TypeScript, PostgreSQL, Redis | No LICENSE file; `package.json` says MIT | Active, no releases | TVDB and TMDB |
| rank-torrent-name (RTN) | Release-name parser and ranker used by Riven | Python | MIT | Low activity, v1.11.1 | None |
| Shokofin | Jellyfin plugin that projects a Shoko Server library | C# | MIT | Active, v6.1.0, Jellyfin 10.10 to 12 | Shoko series, episode and file IDs (AniDB underneath) |
| seadexarr | Syncs Sonarr and Radarr with SeaDex picks | Python | GPL-3.0 | Active | TVDB or TMDB to AniList through anibridge-mappings |
| transpondarr | Anime-only PVR | Go, SQLite (modernc), embedded UI | Apache-2.0 | Beta, one author, created 2026-07 | AniList |
| TRaSH Guides | Custom format and profile data for Sonarr and Radarr | JSON and Markdown | MIT | Very active | Not applicable |

## Licence implications

Kura will most likely be AGPL-3.0 or GPL-3.0. Ideas, algorithms and data models are not copyrightable, so every design lesson in this document is usable either way. The table covers copying or porting code and data.

| Source licence | Projects | Into a GPL-3.0 Kura | Into an AGPL-3.0 Kura |
|---|---|---|---|
| GPL-3.0 | Sonarr, Scryer, Seanime, `5rahim/habari` parser, Riven (Python), seadexarr | Allowed. A port from C#, Rust or Python to Go is still a derivative work; keep copyright notices. | Allowed through GPLv3 section 13 and AGPLv3 section 13, but the copied or ported parts stay under GPL-3.0 and cannot be relicensed to AGPL. Kura would be a mixed-licence work. Decide this before porting anything. |
| MIT | Shokofin, Shoko Server, RTN, TRaSH Guides, anibridge-mappings, Kometa Anime-IDs | Allowed with the notice kept. | Allowed with the notice kept. |
| Apache-2.0 | transpondarr | Allowed (one-way compatible with GPLv3). Keep NOTICE content. | Allowed, same conditions. |
| MPL-2.0 | `anitogo`, `anitomy` | Allowed. File-level copyleft stays on those files. | Allowed, same conditions. |
| None stated | riven-ts (no LICENSE file), Anime-Lists/anime-lists, Fribb/anime-lists, SeaDex data | Do not copy code or bundle data until the licence is clarified. Runtime fetching by the user is a separate question. | Same. |

Flags:

- **riven-ts** declares MIT only in `package.json`. Treat it as unlicensed. Its Silo plugin is the one piece Kura would want to read closely; read it for behaviour, not for code.
- **habari** (Seanime's filename parser) is GPL-3.0. Importing it as a Go module makes Kura a GPL-3.0-combined work. That is acceptable for either licence choice, with the AGPL caveat above.
- **anime-offline-database** reports no SPDX licence through the GitHub API. Its terms were not read. **Unverified**; check before bundling.
- **Sonarr contributions** go through a CLA (`CLA.md`), which does not affect downstream GPL use.
- Nothing found is incompatible with GPL-3.0. The only real constraint for AGPL-3.0 is that GPL-3.0 code cannot be relicensed, so an AGPL Kura should prefer clean implementations of ideas and reserve direct reuse for MIT, Apache-2.0 and MPL-2.0 sources.

## Sonarr

### How anime works in Sonarr

Anime is a flag on a TVDB series, not a separate model.

- `src/NzbDrone.Core/Tv/SeriesTypes.cs`: `Standard = 0, Daily = 1, Anime = 2`.
- `Tv/Series.cs`: `TvdbId` is the identity. `MalIds` and `AniListIds` are stored but used only for display, webhooks and import lists. The repository contains no AniDB reference at all.
- `Tv/Episode.cs`: `SeasonNumber`, `EpisodeNumber`, `AbsoluteEpisodeNumber`, `SceneAbsoluteEpisodeNumber`, `SceneSeasonNumber`, `SceneEpisodeNumber`, `UnverifiedSceneNumbering`. Absolute and scene numbers are attributes on a TVDB (season, episode) row.

Parsing and mapping:

- `Parser/Parser.cs` holds about 30 anime regexes. Most expect a leading `[SubGroup]` and capture an optional eight-hex-digit CRC as `ReleaseHash`.
- `ParsedEpisodeInfo` carries `AbsoluteEpisodeNumbers`, `SpecialAbsoluteEpisodeNumbers` (decimals such as `12.5`), `FullSeason`, `IsPartialSeason`, `IsMultiSeason`, `ReleaseGroup`, `ReleaseHash`.
- `Parser/QualityParser.cs` turns `v2`, `[v2]`, `PROPER`, `REPACK` and `REAL` into `Revision(Version, Real, IsRepack)`.
- `ParsingService.GetAnimeEpisodes` resolves each absolute number in this order: special (treated as a season 0 episode number), scene-mapped season, scene absolute number (discarded if ambiguous), TVDB absolute number.

Scene mappings come from two places:

- `services.sonarr.tv/v1/scenemapping` (`SonarrCloudRequestBuilder`, `SceneMappingProxy`). A `SceneMapping` has `Title`, `ParseTerm`, `SearchTerm`, `TvdbId`, `SeasonNumber`, `SceneSeasonNumber`, `SceneOrigin`, `SearchMode`, `FilterRegex`, `Type`. This is how an alias such as "Title S2" or a sequel's own name maps to a TVDB season.
- TheXEM (`DataAugmentation/Xem/XemProxy.cs`, `https://thexem.info/map/`). `XemService.PerformUpdate` clears and rewrites the scene fields on every episode, marks episodes not on XEM as `UnverifiedSceneNumbering`, and sets `Series.UseSceneNumbering`. The proxy contains a hard-coded exception for one series.

Search (`IndexerSearch/ReleaseSearchService.cs`):

- An anime episode search uses `SceneAbsolute ?? Absolute ?? 0`. A season 0 episode with no absolute number falls back to a title-plus-episode-title text search.
- `SearchAnimeSeason` issues one `AnimeSeasonSearchCriteria` per scene season, and searches episodes individually only while the season is still airing.
- `AnimeStandardFormatSearch` is a per-indexer setting (Newznab, Nyaa, Fanzub). In `NewznabRequestGenerator`, an anime season search sends requests only for season-title aliases unless that setting is on. A fully aired season with no alias and the setting off sends no request at all.

`FIX_ANIME_SEASON_SEARCH` does not appear in Sonarr or in any repository read for this document. See Unresolved questions.

### Where Sonarr structurally fails for anime

| Failure | Mechanism in source |
|---|---|
| TVDB seasons do not match how anime is released | A release named for an AniDB or AniList entry ("Title 2nd Season - 03") resolves only if a scene mapping alias exists. Aliases are maintained by hand in two external services. |
| `Show S2 - 01` | The regex "Anime - Title with season number - Absolute Episode Number" keeps `S2` in the title and reads `01` as an absolute number. `AbsoluteEpisodeNumberParserFixture` confirms `"[HorribleSubs] Series Title! S2 - 07 [720p]"` parses as title `Series Title! S2`, absolute 7. Without an alias for "Title S2" it maps to episode 7 of the whole series or to nothing. |
| Renumbering churn | `RefreshEpisodeService.RefreshEpisodeInfo` matches episodes only by `SeasonNumber` and `EpisodeNumber`. When TVDB renumbers, unmatched rows are deleted and new rows inserted. The file link lives on the deleted row (`Episode.EpisodeFileId`), and `MediaFileTableCleanupService` later removes the orphaned file record. Re-association then depends on a rescan. |
| Specials | Season 0 is whatever TVDB says. Specials are found by title match (`ParseSpecialEpisodeTitle`) or by a decimal absolute number. AniDB special types (S, C, T, P, O) have no representation. |
| Movies | Not modelled. Anime films and film-length OVAs belong to Radarr, with a different identity (TMDB) and a second profile set. |
| Mixed numbering | `SceneMappingSpecification` rejects releases whose mapping origin is `mixed` or `unknown` as `AmbiguousNumbering`. Import rejects episodes with `UnverifiedSceneNumbering`. Both are honest, and both leave the item stuck. |
| Multi-season packs | `MultiSeasonSpecification` never auto-grabs them. Complete-series batches are the normal form for finished anime. |
| Release group and dual audio | Not first-class in quality. They exist only as custom-format regexes over the release title. |

### Decision engine

The shape is worth keeping.

- Interface: `IDownloadDecisionEngineSpecification { RejectionType Type; SpecificationPriority Priority; IsSatisfiedBy(RemoteEpisode, ReleaseDecisionInformation) }`.
- `RejectionType`: `Permanent`, `Temporary`. A release whose rejections are all temporary becomes a pending release and is re-evaluated later.
- `SpecificationPriority`: cheap parsing and database checks run first; disk checks run only if those pass.
- `DownloadRejectionReason` is a typed enum of about 75 values (for example `AmbiguousNumbering`, `DiskNotUpgrade`, `NotSeasonPack`, `MultiSeason`, `FullSeasonNotAired`).

Specifications under `DecisionEngine/Specifications`:

| Group | Specifications |
|---|---|
| Size and age | `AcceptableSize`, `MaximumSize`, `MinimumAge`, `Retention`, `AirDate` |
| Profile | `QualityAllowedByProfile`, `CustomFormatAllowedByProfile`, `UpgradeAllowed`, `UpgradeDisk`, `ReleaseRestrictions`, `Protocol` |
| Revision | `Repack`, `AnimeVersionUpgrade` (a v2 must come from the same release group), RSS `Proper` |
| Packs | `FullSeason` (every episode must have aired), `MultiSeason`, `SeasonPackOnly` (not applied to anime), `SameEpisodesGrab`, `SplitEpisode` |
| Hygiene | `NotSample`, `RawDisk`, `Blocklist`, `AlreadyImported`, `TorrentSeeding`, `FreeSpace`, `BlockedIndexer` |
| State | `Queue`, RSS `History`, RSS `Delay`, RSS `Pending`, RSS `DeletedEpisodeFile`, RSS `MonitoredEpisode`, RSS `IndexerTag`, `SceneMapping` |
| Search-only | `EpisodeRequested`, `SeasonMatch`, `Series`, `SingleEpisodeSearchMatch` |

Ranking (`DownloadDecisionComparer`) is lexicographic: quality, then revision, custom format score, protocol, episode count, episode number, indexer priority, seeders or usenet age, size. For anime, more episodes ranks higher; for other series, fewer does.

### Custom formats and quality profiles

- Quality is a fixed ladder of 23 source-and-resolution pairs (`Qualities/Quality.cs`), with `QualitySource` values `Unknown, Television, TelevisionRaw, Web, WebRip, DVD, Bluray, BlurayRaw`.
- Custom format specification types: `ReleaseTitle` (regex), `Source`, `Resolution`, `Language`, `ReleaseGroup`, `ReleaseType`, `Size`, `IndexerFlag`. Each has `Negate` and `Required`. Specs of the same type are ORed, types are ANDed.
- `QualityProfile`: `Items` (allowed qualities and groups), `Cutoff`, `UpgradeAllowed`, `MinFormatScore`, `CutoffFormatScore`, `MinUpgradeFormatScore`, `FormatItems` (format and score).
- `UpgradableSpecification.IsUpgradable` order: better quality below cutoff accepts; worse quality rejects; revision bump accepts unless `ProperDownloadTypes` is `DoNotPrefer`; then custom format score must increase by at least `MinUpgradeFormatScore` while the current score is under `CutoffFormatScore`.

The weakness is that everything anime cares about (group, dual audio, version, subtitle style, bit depth) is expressed as regexes over a title string, and the score is a single integer with no stored breakdown.

### Queue, import, blocklist, RSS

- `TrackedDownloadState`: `Downloading, ImportBlocked, ImportPending, Importing, Imported, FailedPending, Failed, Ignored`. `TrackedDownloadStatus`: `Ok, Warning, Error`.
- `CompletedDownloadService` resolves the series from the download title, then from grab history. A download matched only by ID outside an interactive search is `ImportBlocked` for a human.
- `FailedDownloadService` and `RedownloadFailedDownloadService` blocklist and re-search at the same scope that failed (episode, season, or per episode).
- Import runs aggregators (`Episodes`, `Language`, `Quality`, `ReleaseGroup`, `ReleaseHash`, `ReleaseInfo`, `SubtitleInfo`) that merge evidence from the download client item, folder name, file name and media info, then import specifications (`Upgrade`, `MatchesGrab`, `MatchesFolder`, `HasAudioTrack`, `UnverifiedSceneNumbering`, `AbsoluteEpisodeNumber`, and others).
- `EpisodeFileMovingService` uses `TransferMode` `Move`, `Copy`, `HardLink`, `HardLinkOrCopy`. Replaced files go to a recycle bin.
- Blocklist (`Blocklisting`, `Parser/ReleaseComparer.cs`): torrents match by infohash, falling back to title plus indexer; usenet matches by title, indexer and publish date.
- `RssSyncService` evaluates the feed together with pending releases. Delay profiles hold a release for a per-protocol time, with bypass when the release is already at the highest quality or above a score.

### Keep and drop

| Keep conceptually | Drop |
|---|---|
| Specification pattern with typed rejection reasons, permanent versus temporary, cheap checks before expensive ones | TVDB season and episode as identity |
| Pending releases and delay windows | Matching episodes by (season, episode) on refresh |
| Tracked download state separate from health status | Scene mapping and XEM as the fix for anime naming |
| Evidence aggregation at import from several sources | A fixed source-and-resolution quality ladder |
| Blocklist keyed by infohash with a fallback key | Regex-over-title custom formats as the only way to express anime preferences |
| Same-group rule for v2 upgrades (`AnimeVersionUpgradeSpecification`) | Move, copy and hardlink import as the core model; Kura's media is remote |
| Season-pack upgrade threshold (`SeasonPackUpgrade`: `All`, `Threshold`, `Any`) | Never auto-grabbing multi-season packs |
| Re-search at the scope that failed | Series and movies split across two applications |
| Recycle bin before replacement | Silent no-request season searches |

## Scryer

The repository exists and is what it claims: a self-hosted manager for movies, series and anime in one Rust binary, positioned as Sonarr, Radarr, Seerr and Bazarr combined. GPL-3.0, created 2026-02-26, 505 stars, v0.23.1, about 1.6 million lines of Rust with 363 migrations, SQLite or PostgreSQL, GraphQL API, WASM component plugins. The clone is shallow, so contributor count and release dates were not checked. `AGENTS.md` and `CONTRIBUTING.md` describe an agent-driven workflow, which suggests heavy AI authorship without proving it.

### Why it does not already solve Kura's problem

- **Metadata comes from a required hosted service.** The Scryer Metadata Gateway (SMG) supplies identity, anime mappings and numbering. Its source is not in the repository, and `AGENTS.md` states that there is no self-hosted SMG and never will be. Each instance enrolls with an instance ID and a signing keypair (`crates/scryer-infrastructure-metadata/src/metadata/enrollment.rs`). Enrollment uses a registration secret baked in at build time (`crates/scryer/build.rs`), so whether a plain source build can enroll is **unverified**. An optional discovery feature uploads library external IDs.
- **The catalogue is TVDB-shaped.** A comment in `crates/scryer-application/src/acquisition/anime_numbering.rs` says "Scryer's catalog follows TVDB's official order". AniDB, AniList and MAL IDs are attributes of a mapped cour, never the identity. An anime that exists only on AniDB has no way in.
- **No debrid or remote-mount model.** There is no debrid client. Remote media works only through tools that emulate a download client (nzbdav, decypharr, altmount), which the import code tolerates by re-creating symlinks and accepting `.strm` files. `ImportMode` is `HardlinkOrCopy` or `Move`.
- **No anime indexers in the tree.** Built-in indexer plugins are Newznab and Torznab. SeaDex is an optional rule pack from a remote catalogue; the repository has no SeaDex client.
- **General-purpose and very large.** Forking it for an anime-only tool is not practical.

### Anime-specific and novel ideas

- **Numbering bridge.** `AnimeNumberingBridge` (`crates/scryer-domain/src/lib.rs`) lists the "community seasons" of a series in air order. Each has AniDB, AniList and MAL IDs, titles, episode ranges mapped onto TVDB season and episode, an absolute start, and an episode count. This is an explicit, local replacement for scene mappings, derived from the AniBridge data set. Kura needs the same table with the direction reversed: AniDB entry as the key, TVDB placement as an attribute.
- **Season ordinal from the entry's own name.** `crates/scryer-domain/src/season_numbering.rs` reads "Season 3", "3rd Season", "III", "S3", "第3期" from titles, and deliberately does not treat "Part 2" as a season. Position in the list is not the season number, because split cours and movies take positions.
- **Two absolute scales.** Episodes carry a raw absolute number and a contiguous one that skips interleaved specials (`AbsoluteScale::{Raw, Contiguous}`), so one special does not shift every later episode.
- **Context-driven, multi-hypothesis parser.** `crates/scryer-release-parser` requires a `ReleaseParseContext` (facet, title, aliases, known episodes with season, episode, absolute number and titles). It produces competing typed readings (`ReleaseIdentity` variants such as `AbsoluteIdentity` and `RangePackIdentity`) with `parse_confidence`, `ambiguity_margin` and a disposition of `Parsed`, `Ambiguous` or `Unparseable`. Tests show "Title 2nd Season - 05" resolving to season 2 episode 5 and "Show S2 - 01-13 [Batch]" to season 2 episodes 1 to 13. This is the direct answer to Sonarr's `S2 - 01` failure.
- **Ranked numbering readings with review.** `anime_numbering.rs` returns `Unchanged`, `Resolved`, `Ambiguous` or `UnresolvedPack`. A non-literal reading that conflicts with the literal one must be corroborated before it wins. Ambiguous releases are parked as `NeedsReview` instead of being grabbed.
- **Explainable scoring, persisted.** `QualityProfileDecision` keeps a `scoring_log` of entries (`code`, `delta`, `source` of built-in, user rule or system rule, and `kind` of contribution, mandatory rejection or final-score rejection). It is stored in a `release_decisions` table with candidate score, current score and explanation JSON.
- **Rules as policy.** Release, lifecycle and request rules are written in Rego and run through `regorus`. Release rules see the parsed release, the profile, context (`is_anime`, `is_filler`, existing score) and, after download, real media info. TRaSH group tiers and anime bonuses (version, 10-bit, uncensored, dubs only, dual audio) ship as a bundled rule pack.
- **One admission check for grab and import.** `acquisition/admission.rs` is shared, so nothing is queued that import would refuse. Ties between releases go through an ordered gate: quality tier, revision, preferred language, optional languages, score.
- **Post-download gate.** `import/post_download_gate.rs` probes the file, re-runs rules with real media facts, and rejects, blocklists or holds for review.
- **Convergence.** `acquisition/convergence.rs` records a fingerprinted proof that an indexer was fully searched for a scope under a given profile version and language requirement. A converged scope then relies on RSS alone until the fingerprint changes.
- **Pack-first search with memory.** A season-pack search runs when missing episodes reach a threshold, and seasons whose pack recently failed are skipped.
- **Filler and recap flags** per episode, usable in rules.
- **TRaSH data embedded at build time.** Generated files pin a TRaSH revision and carry about 670 group matchers plus token rules. The generated headers record provenance but no licence notice; Kura should carry the MIT notice if it does the same.

States, for comparison with Sonarr: wanted items are `Wanted, Grabbed, Paused, Completed`; pending releases are `Waiting, Standby, Processing, Grabbed, Superseded, Expired, Dismissed, NeedsReview`; tracked downloads add `Missing`, `ImportedSeeding` and `ImportDismissed` to Sonarr's set.

## Seanime

Seanime is a Go anime server for one user: library scanner, AniList tracker, torrent and debrid streaming client, and built-in players. It has no media-server integration and no remote-mount awareness. It is GPL-3.0 and very active (v3.10.5, last commit 2026-11-21, 4,363 stars).

The fork `seilent/seanime` is an unmodified snapshot of upstream at v2.9.10 (2025-09-11); its head commit is authored by the upstream author and no fork-specific feature was found. It is still useful, because upstream v3.0.0 removed every built-in torrent provider in favour of JavaScript extensions, and the old Go providers for AnimeTosho, Nyaa and SeaDex survive in the fork.

### Identity

- Everything is keyed on the AniList media ID. `metadata.Platform` has only `anilist` and `mal`.
- Episode metadata comes from Seanime's own "Animap" service (`internal/api/animap`, URL stored base64-encoded in `internal/constants`), with `https://api.ani.zip/v1/episodes?anilist_id=N` as fallback (`internal/api/anizip`). Both return episodes keyed by the AniDB episode string (`"1"`, `"S1"`) with `anidbEid`, TVDB IDs, season number, episode number and absolute number, plus a mapping block of external IDs.
- `AnimeMetadata.GetOffset()` is `Episodes["1"].AbsoluteEpisodeNumber - 1`. Main and special counts are derived by counting keys that start with a digit or with `S`.
- A `MediaMetadataParent{MediaId, ParentId, SpecialOffset}` table patches AniList entries that AniDB treats as specials of a parent.
- anime-offline-database is optional (`internal/api/animeofflinedb`) and used only to widen the candidate set with AniList and MAL IDs.

Lesson: an AniList-first tool still ends up keying files by AniDB episode. Seanime stores `AniDBEpisode` on every local file. Kura starts where Seanime had to arrive.

### Scanner and matcher

Source: `internal/library/scanner` and `internal/library/anime`.

- Filenames and every parent folder are parsed with `github.com/5rahim/habari`.
- Candidates are the user's AniList collection plus relations by default. "Enhanced" mode adds the offline database.
- `GetTitleVariations` builds variants from the filename title, nearest folder title and parent folder titles, and appends season and part forms (`Season N`, `SN`, `Nth Season`, `Part N`, `Cour N`, roman numerals).
- Candidates are pre-filtered with an inverted token index that also indexes concatenated short-token pairs.
- `matchLocalFile` scores additively:

| Component | Score |
|---|---|
| Title | Exact 15; normalised equal 14; token match 12 down to 5; Sorensen-Dice at or above 0.90 gives 6, at or above 0.80 gives 3; main title +2; titles under 4 characters -5 |
| Season | Match +5, mismatch -8 |
| Part | Match +3, mismatch -5 |
| Year | Exact +4, within one year +2, otherwise -10 |
| Format (OVA, special, movie) | Plus or minus 5 |
| Folder distance | Distant parent folder titles -2 |

  The acceptance threshold is `thresholdMatch = 6.0`.
- Hydration (`hydrator.go`) converts absolute episode numbers to per-entry numbers. `NewMediaTreeAnalysis` walks AniList sequel and prequel edges, builds a `[minAbs, maxAbs]` range per entry from metadata, and may reassign the file to a different entry. If absolute numbers are missing it orders entries by first air date and accumulates episode counts.
- Specials and creditless files are classified by filename regex (`util/comparison/filtering.go`). An NC file gets `AniDBEpisode = "OP1"` or `"ED2"`. A file with no episode number in a multi-episode show becomes special `S1`.
- User rules (`scanner/config.go`): `MatchingRule{Pattern, MediaID}` forces a match by path regex; `HydrationRule` sets episode, AniDB episode (with `$1` and `{calc($1-12)}`) and type.
- Locked files whose library root is missing are "shelved" rather than deleted.

Weaknesses visible in code: specials are guessed from names, the tree analysis depends on an episode `"1"` existing, there is a hack for split parts (`usePartEpisodeNumber`), and the whole library is stored as a single JSON blob in one SQLite row.

### Torrent providers

From the fork's Go implementations:

- **AnimeTosho** (`https://feed.animetosho.org/json`): single episodes by `?eid=<AniDB episode ID>`, keeping torrents with one file; batches by `?aid=<AniDB anime ID>&order=size-d`, keeping torrents with more than one file. Without AniDB IDs it falls back to text queries with absolute-number variants. This is the strongest argument in the survey for AniDB-first identity: the largest anime index is already keyed by AniDB anime and episode IDs.
- **Nyaa**: RSS with category and filter parameters, plus HTML scraping.
- **SeaDex** (`https://releases.moe/api/collections/entries/records?filter=alID="N"&expand=trs`): keyed by AniList ID. The provider keeps Nyaa entries with an infohash but ignores `isBest`, `notes`, `incomplete` and `theoreticalBest`, and marks every entry as best.
- `torrents/analyzer` maps files inside a batch torrent to episodes by running the full library scanner over the torrent's file list. One matcher serves both library scanning and batch file selection.

Upstream's `torrents/autoselect` scores candidates with fixed weights (resolution 100 minus 10 per rank, group 50, codec 40, source 30, language 20, batch 20, best release 20, multi-audio 15). `shouldSearchBatch` searches batches only for shows that finished more than 14 days ago. `smartCachedPrioritization` lets a debrid-cached torrent jump ahead only if it scores at least 70% of the top score.

### Debrid

`internal/debrid/debrid/debrid.go` defines `Provider{AddTorrent, GetTorrentStreamUrl, GetTorrentDownloadUrl, GetInstantAvailability, GetTorrent, GetTorrentInfo, GetTorrents, DeleteTorrent}` with TorBox, Real-Debrid, AllDebrid and Premiumize implementations and a dummy provider with configurable latency.

| Provider | Cache check in Seanime |
|---|---|
| TorBox | `/torrents/checkcached`, 100 hashes per batch, with file lists |
| Premiumize | `POST /cache/check` |
| Real-Debrid | Returns empty; code comment says the endpoint no longer exists |
| AllDebrid | Stub; info is obtained by adding the torrent and polling |

Streaming adds the torrent, polls for a stream URL, verifies it and hands it to a player. No refresh path for expired links was found (**unverified** that none exists).

### Auto-downloader

`internal/library/autodownloader`:

- A rule (`AutoDownloaderRule`) binds one AniList media ID to release groups, resolutions, a comparison title (`contains` or `likely`), include and exclude terms, episode selection and a custom absolute offset.
- A profile (`AutoDownloaderProfile`) has conditions (term or regex with action `score`, `block` or `require`), `MinimumScore`, `DelayMinutes` and `SkipDelayScore`.
- It polls providers every 20 minutes by default and also runs targeted `"<group> <resolution>"` searches.
- `likely` title matching accepts Levenshtein distance under 4 or Dice above 0.8.
- A delayed item is replaced in place if a higher-scoring release arrives during the delay, and is released early if its score reaches `SkipDelayScore`.
- `isSeasonAndEpisodeMatch` skips multi-episode releases, so the auto-downloader never takes batches.

### AniList sync

Progress is pushed when playback passes 80%. A cache layer marks AniList as down after four failures in 30 seconds and queues updates. There is an offline platform with a sync queue and a "simulated" local account. MAL sync was removed.

## Riven

Riven requests media from watchlists, scrapes torrent indexers, adds cached torrents to a debrid service, exposes the result as a library and notifies a media server.

- The Python repository is GPL-3.0. Its last release is v0.23.6 (2025-08-24) and its last commit is 2026-06-26. `main` is an unreleased rewrite that removed the symlink library in favour of a FUSE filesystem.
- `rivenmedia/riven-ts` is a TypeScript rewrite (created 2025-12, pushed 2026-11-29, no releases, README says work in progress). It is the de facto successor. No formal deprecation notice for the Python repository was found.

### Lifecycle state machine

`src/program/media/state.py`:

```
Unknown, Unreleased, Ongoing, Requested, Indexed, Scraped, Downloaded,
Symlinked, Completed, PartiallyCompleted, Failed, Paused
```

The important property is that state is derived from facts, then cached. `MediaItem._determine_state` checks in order: media server updated gives Completed; available in the VFS gives Symlinked; sticky Paused or Failed; has a filesystem entry gives Downloaded; has a non-blacklisted stream gives Scraped; has a title and is released gives Indexed; and so on down to Unknown. Season and show states aggregate their children (all complete, partially complete, ongoing).

- Routing (`state_transition.py::process_event`) sends each state to the next service: Requested to indexer, Indexed to scraper, Scraped to downloader, Downloaded to filesystem, Symlinked to updater, Completed to post-processing.
- `EventManager` deduplicates events against queued and running work by item ID and related parent and child IDs, and prioritises items closest to completion.
- Re-scrape backoff by `scraped_times`: 30 minutes, then 2 hours, 6 hours and 24 hours. `max_failed_attempts` defaults to 0, so an item with no usable release retries forever.
- riven-ts separates `MediaItemState` from `ItemRequestState`. The request (what a user asked for) and the media (what exists) have different lifecycles.

### Debrid cache checks today

Providers on Python `main`: Real-Debrid, AllDebrid, Debrid-Link (TorBox existed in v0.23.6).

No instant-availability endpoint is used. `RealDebridDownloader.get_instant_availability` adds the torrent, selects all video files if the service asks, re-reads the status, and treats only `downloaded` as cached. `downloading` or `queued` means not cached. Every failure path deletes the torrent. On success the torrent ID and info are kept so the real download does not repeat the calls.

`Downloader.run` tries each stream on each configured service and blacklists a stream only when it fails everywhere. A per-service circuit breaker sets a one-minute cooldown and reschedules the item instead of failing it.

In riven-ts the cache check is a plugin hook served by StremThru (`packages/plugin-stremthru`), and there is a separate stream-link health-check hook.

### Unavailable and expired files

- Each item keeps `streams` and `blacklisted_streams`. `blacklist_active_stream` walks up from episode to season to show to find the stream that produced the file.
- In the VFS, `vfs/db.py::refresh_unrestricted_url` re-unrestricts a link on demand. If the debrid service reports the link unavailable, the active stream is blacklisted, the item is reset and re-queued, and `RivenVFS.open` waits up to 30 seconds for a replacement.
- The old symlink library repaired itself by scanning for dangling links, building a filename index of the whole mount, and retargeting by basename or resetting the item.

### Library output

| | Symlink library (v0.23.6) | RivenVFS (Python `main`) |
|---|---|---|
| Mechanism | Symlinks from `library_path` into an rclone mount at `rclone_path` | Read-only FUSE filesystem (pyfuse3) built from database rows |
| Layout | `shows/{title} ({year}) {imdb-tt…}/Season 02/{show} ({year}) - s02e05.ext`; separate `anime_shows` and `anime_movies` roots optional | Templates such as `{title} ({year}) {tvdb-{tvdb_id}}` and `Season {season:02d}`; `library_profiles` expose the same entry under several roots |
| Reads | Through rclone | Chunked HTTP range requests with sequential-read detection, prefetch, and an on-disk LRU chunk cache (default 10 GiB, 2 hours) |
| Dead links | Dangling symlink repair job | Re-unrestrict, then blacklist and re-scrape |
| External dependency | rclone or Zurg mount | None; Riven is the mount |

riven-ts keeps the FUSE approach (`apps/riven/lib/vfs`, 1 MiB chunks).

### Media-server notification and Silo

- Python Riven refreshes the parent directory of each new path: Plex by section and path, Emby by `/Library/Media/Updated`, Jellyfin by a full library refresh. The item becomes Completed after the updater runs.
- **Silo: yes, in riven-ts only.** `packages/plugin-silo` listens for `riven.media-item.download.success`, posts `{path}` to `api/v2/scan` for each distinct entry directory, and validates setup with `GET api/v2/scan/capabilities`. Settings are a server URL, an admin API key (it checks for an `sa_` prefix) and a library path. It references `docs/scan-api.md` in the Silo server repository. Python Riven and RTN contain no Silo reference.

### What breaks for anime in Riven

- Identity is TVDB, TMDB and IMDb only. Anime is detected by genre and language heuristics, which have a history of misclassification issues (#539, #672).
- Specials are dropped twice: `match_file_to_item` skips season 0 and episode 0, and `ANIME_SPECIALS_PATTERN` (`OVA`, `NCED`, `NCOP`, `NC`, `ED…`, `OP…`, `SP\d+`) rejects files by path. A bare `ED` or `OP` token in a title is a false positive.
- Absolute numbers fall back to counting sequentially across TVDB seasons, which is wrong whenever TVDB seasons differ from release cours.
- Release group is parsed but never scored. `dubbed` scores -1000 by default, which penalises dual audio.
- There is no upgrade path. Once an item is Downloaded, the scraper returns early. First cached release wins permanently.
- Torrentio and similar scrapers require an IMDb ID.

### rank-torrent-name

RTN (MIT) is a two-phase ranker: a hard gate, then an additive score.

- `fetch.check_fetch` rejects in order: trash, adult, exclude regexes, language, resolution, then per-attribute fetch flags. It returns the failed keys.
- `ranker.get_rank` sums fixed ranks per attribute (for example remux 10000, HEVC 500, WEB-DL 200, DV 3000, TrueHD 2000, dubbed -1000, upscaled -10000), plus 10000 for any `preferred` regex.
- Title similarity uses a Levenshtein ratio against the title and aliases, default threshold 0.85.
- `sort_torrents` orders by resolution first, then rank, keeping a fixed number per resolution bucket.
- The TypeScript port returns `scoreParts` and `failedChecks`; the Python version exposes only failed keys in an exception.

The shape is right for Kura. The vocabulary is not: no group tiers, no dual audio, no version, no subtitle attributes, no batch awareness, and resolution dominates everything.

## Shokofin

Shokofin is the Jellyfin plugin for Shoko Server. Shoko owns identity (AniDB, with file hashes); Shokofin projects it into Jellyfin through a generated symlink tree. MIT, active, v6.1.0. The local checkout is a personal fork on `origin/dev` plus one packaging commit; fork-only features live on another branch and were not reviewed.

### Correction to the brief

Path tags are not `[shoko-series-N]`. The generated form is `[Shoko Series=N]`, `[Shoko Episode=N]` and `[Shoko File=N]`: the provider name, `=`, and the ID. The parser also accepts `-` as the separator. No group tag is ever written to a path.

### VFS generation

Source: `Shokofin/Resolvers/VirtualFileSystemService.cs`, `ShokoResolver.cs`, `Configuration/MediaFolderConfigurationService.cs`, `Events/EventDispatchService.cs`.

- The VFS root defaults to `<Jellyfin data>/Shokofin/VFS/<libraryGuid>`. An earlier option to place it in the cache directory was removed because Jellyfin may clear the cache.
- When VFS mode is on, the plugin removes the real media folders from the Jellyfin library and adds the VFS path instead.
- Generation is lazy and scoped. The Jellyfin resolver calls `GenerateStructureInVFS` for the path being scanned. At the root it builds the whole library from Shoko's file list. For a sub-path it parses the IDs from the folder name and regenerates only that show, season or file. Results are memoised per path (15 minutes sliding, 120 minutes absolute).
- Links are absolute symlinks to the real file (`File.CreateSymbolicLink`). An existing link is rewritten if its target changed.
- Path mapping between Shoko and Jellyfin is discovered by sampling up to 101 files, asking Shoko for each by relative path suffix, and voting on the most common (managed folder, prefix) pair.
- Sidecars: subtitle and audio files that share the video's stem are linked beside it. Trickplay folders and subtitles that Jellyfin writes into the VFS are moved back to the source and linked.
- Cleanup is by set difference: anything with a managed extension that was not generated in this run is deleted, except user-placed files in recognised extras folders.
- Shoko file events arrive over SignalR, are debounced per file (about 5 seconds), and are dropped while a library scan runs. Old Jellyfin items are found by the `Shoko File` provider ID, not by path.
- Mount safety: `TryGetFileCheckerForMediaFolders` skips generation when a media folder is missing or empty, so a dropped mount does not wipe the library. The default existence check is one `File.Exists` per file; the iterative mode enumerates the whole tree once instead. There are no I/O timeouts.
- Generation aborts after 10 total exceptions or 3 failed series.

### Path layout

| Item | Format |
|---|---|
| Show folder | `{showName} [Shoko Series={showId}]` |
| Season folder | `Season {NN}`; specials always `Season 00` |
| Episode file | `{showName} S{ss}E{ee} [ReleaseGroup] [Resolution] [Shoko Series={seriesId}] [Shoko File={fileIds}]{.ptN}{ext}` (group and resolution brackets optional) |
| Movie, in a movie library | Folder `{showName} [Shoko Series={id}] [Shoko Episode={id}]`, file `Movie [Shoko Series=…] [Shoko File=…].ext` |

Names are sanitised, cut at 64 characters on a word boundary, and suffixed with an ellipsis. IDs are read back with `GetAttributeValue`, adapted from Jellyfin's own `[attr=value]` path parser.

### Seasons, specials, grouping

- `SeriesStructureType`: `AniDB_Anime` (default; one AniDB anime is one show), `Shoko_Groups` (a group becomes one show and each AniDB anime a season), `TMDB_SeriesAndMovies`.
- In group mode, seasons are numbered 1 to n in list order. `OrderType`: `Default` (Shoko's main series first), `ReleaseDate`, `Chronological`, `ChronologicalIgnoreIndirect`. The show ID is the group's main series.
- A series with AniDB "Other" episodes takes two consecutive season numbers; the alternate episodes go in the second.
- `SpecialOrderType`: `Excluded` (default), `AfterSeason`, `InBetweenSeasonMixed`, `InBetweenSeasonByAirDate`, `InBetweenSeasonByOtherData`. Specials always live in `Season 00`. Placement is metadata only (airs-before and airs-after fields anchored to the previous normal episode by air date).
- Movies can be separated from show libraries (`SeparateMovies`) and collections built per series or per group (`CollectionCreationType`: `None`, `Movies`, `Shared`).
- Per-series overrides are stored as Shoko custom tags, so the structure decision travels with the identity source.

### Stable identity

- Items carry provider IDs `Shoko File`, `Shoko Episode`, `Shoko Series`, `Shoko Group`, and optionally AniDB, TMDB and TVDB. An internal URI such as `shoko://file/<id>?seriesId=…&episodeIds=…` is stored as the custom provider ID.
- Jellyfin derives item identity from the path. A title change, a regroup, or a new main series changes the show folder name and creates new items. The plugin mitigates this after the fact: `BuildPathChangeMap` pairs old and new links by `fileId:seriesId`, and `UserDataMigrationService` rewrites user-data keys in Jellyfin's database.
- Missing episodes become virtual items with deterministic IDs.

The lesson for Kura is the failure, not the mitigation. A human-readable title in the path makes identity depend on something mutable.

### Multi-episode and partial files

- One file covering several episodes: a single link named for the first episode. `IndexNumberEnd` is set to first plus count minus one, which assumes consecutive episodes.
- Several files making one episode: detected from the cross-reference percentage group. Files get `.pt1`, `.pt2` and a combined `[Shoko File=a,b,c]` tag. Generation throws if the file count and cross-reference count disagree. Whether the media server stacks the parts is **unverified**.
- Several files for the same episode: same `SxxEyy` prefix with different file IDs. `MergeVersionsManager` merges them into one item with alternate versions.

### Extras

`Utils/Ordering.GetExtraType` classifies by AniDB episode type first, then by English title keywords.

| AniDB type or title | Extra type | Folder |
|---|---|---|
| Credits (NCOP, NCED) | ThemeVideo | `backdrops` by default; `extras` if configured |
| Trailer | Trailer | `trailers` |
| Special or Other titled "interview" | Interview | `interviews` |
| "behind the scenes", "making of", "premiere" | BehindTheScenes | `behind the scenes` |
| Cinema intro or outro, "manners movie" | Clip | `clips` |
| Parody and everything else | Unknown | `extras` |

No `theme-videos`, `featurettes` or `theme-music` folder is generated by this code path. Extras go in the show folder, and also in the season folder for non-zero seasons.

## Smaller projects

**seadexarr** (GPL-3.0, Python, active). It walks Sonarr and Radarr libraries, maps TVDB, TMDB or IMDb IDs to AniList through anibridge-mappings (MIT, released as `mappings.json`), fetches the SeaDex entry and adds the chosen torrents to qBittorrent. Selection order in `get_seadex_dict`: drop ignored tags, restrict to allowed trackers, public only if configured, narrow to `is_best` if any exist, narrow to dual audio (or non-dual) if any exist, then one torrent per release group by tracker priority. Two comparison modes: against existing files (release group per episode plus file size, to catch silent updates), or purely by torrent infohash. It re-checks an entry only when SeaDex reports an update. SeaDex fields used: `notes`, `is_incomplete`, per-torrent `tracker`, `release_group`, `url`, `infohash`, `is_best`, `is_dual_audio`, `tags`, and `files` with name and size.

**transpondarr** (Apache-2.0, Go, modernc SQLite, embedded UI; beta, one author, created 2026-07). The closest existing design to Kura's shape, but AniList-keyed, Torznab plus qBittorrent only, hardlink import, no debrid, no AniDB, no SeaDex. Points worth noting from its README: release group is the dominant quality axis; a per-title pinned group can mean "wait for this group"; after cutoff it takes only a v2 or repack from the same group at the same resolution; profiles are advisory for manual grabs and enforced only for automation; a notify-only mode rehearses automation; blocklist entries expire on an escalating schedule; a breaker stops blocklisting when many grabs fail together; the Wanted queue shows why each item has not been grabbed. It uses `anitogo` (MPL-2.0) for parsing.

**Others**: guetteur (Go, Nyaa RSS watcher, no licence stated), nyauser (Rust, dormant since 2024), courarr and animetarr (feed AniList seasonal lists into Sonarr). None changes the conclusions.

No maintained anime-only manager combines AniDB identity, debrid or usenet remote mounts, and a virtual library. That gap is Kura's reason to exist.

## Quality and release-preference model for anime

### What the surveyed projects do

| Project | Model | Explainable | Anime attributes |
|---|---|---|---|
| Sonarr with TRaSH | Quality ladder, then summed custom-format scores from title regexes | Matched formats listed; reasons for rejection typed | Only through regexes |
| RTN | Hard gate, then summed fixed ranks | Failed keys; score parts in the TS port | Almost none |
| Seanime autoselect | Fixed weights per preference list | No | Group, dual or multi audio, batch, best release |
| transpondarr | Group first, then resolution, source, dual audio, subs; minimum score; hard excludes | Shows the declined release and why | Yes |
| seadexarr | Filter chain over curated picks | Logs | SeaDex best, dual audio |

### TRaSH anime custom formats as default tiers

TRaSH Guides is MIT. The anime formats live in `docs/json/sonarr/cf/` and the profile in `docs/json/sonarr/quality-profiles/anime-remux-1080p.json`. The guide states its aim is the best release as per SeaDex, and credits SeaDex contributors.

Default scores:

| Format | Score | Notes |
|---|---|---|
| Anime BD Tier 01 to 08 | 1400, 1300, 1200, 1100, 1000, 900, 800, 700 | Each tier requires a Blu-ray, remux or DVD source and lists groups by title regex. Tier 01 has 8 groups; tiers 02 and 03 have 19 and 35. |
| Remux Tier 01, 02 | 975, 950 | Generic remux groups |
| Anime Web Tier 01 to 06 | 600, 500, 400, 300, 200, 100 | Requires a WEB source. Tier 01 is fansub muxes; tier 04 is official-sub rips with multi-subs; tier 05 is plain simulcast rips; tier 06 is older fansubs. |
| v0 | -51 | Pre-release version |
| v1, v2, v3, v4 | 1, 2, 3, 4 | v2 also matches `Repack`, `Proper`, `Rerip` |
| Anime Dual Audio, Uncensored, 10bit | 0 by default | The guide suggests 10 to prefer within a tier, 101 to prefer over one tier, 2000 to prefer over all tiers |
| Anime Raws, Anime LQ Groups, Dubs Only, AV1, VOSTFR | -10000 | Effectively hard rejections |
| Streaming service tags | 1 to 5 | Tie-breakers |

Profile: upgrades allowed, cutoff Bluray 1080p, minimum format score 100, upgrade until score 10000, minimum upgrade increment 1.

What to take from this:

- The tier lists are a ready default for group reputation, split by source class. The same group can sit in different tiers for BD and WEB, so reputation is a function of (group, source class).
- The 100-point spacing exists so that small preferences (10) break ties and larger ones (101) cross exactly one tier. Kura should model that directly as "prefer within tier", "worth one tier", "always", rather than asking users to do arithmetic.
- Scores of -10000 are rejections written as scores. Kura should make them rejections with reasons.
- Version scores of 1 to 4 are tie-breakers within the same group. Sonarr separately enforces same-group for v2 upgrades.
- The data is regex over titles. Importing it means extracting group names, not reusing the regexes. Several regexes encode exceptions (for example a group matched only when the title is not dual audio); those need hand translation.

### Recommended model for Kura

Represent a release as structured attributes with provenance, evaluate it in two phases, and store the full evaluation.

**Attributes**

| Attribute | Values | Typical evidence |
|---|---|---|
| Source class | BD, WEB, DVD, TV, LD or VHS, unknown | Title tokens; SeaDex; AniDB file source |
| Processing | Remux, encode, mini-encode, raw disc, WEB-DL, WEB-rip | Title tokens; size per minute; group defaults |
| Resolution | Height; upscale flag | Title; probe |
| Video codec | AVC, HEVC, AV1, other | Title; probe |
| Bit depth | 8, 10 | Title; probe |
| Dynamic range | SDR, HDR10, HDR10+, DV with profile | Title; probe |
| Audio tracks | Codec, channels, language, commentary flag, per track | Probe; title hints; AnimeTosho file info |
| Audio summary | Japanese only, dual, multi, dub only | Derived from tracks |
| Subtitle tracks | Language, format (ASS, SRT, PGS, VobSub), role (full, signs and songs, honorifics variant), default and forced flags, per track | Probe; title hints |
| Hardsub | Yes or no | Title; group defaults |
| Release group | Normalised name with aliases | Title; AniDB group ID |
| Group tier | Tier per source class | Default data set; user override |
| Version | v0 to vN; repack or proper mapped to a version | Title |
| Censorship | Censored, uncensored, unknown | Title; BD source implies likely uncensored |
| Packaging | Single episode, multi-episode, season or cour batch, complete series, with or without extras | File list; title |
| Coverage | Set of AniDB episode IDs the release contains | File-list mapping |
| Curated status | SeaDex best, SeaDex alternative, none; SeaDex notes and incomplete flag | SeaDex by infohash |
| Integrity | CRC32 in name, CRC verified, AniDB file hash match | Title; hash |
| Availability | Cached on provider X, usenet complete, seeders | Provider probes |

**Confirmed versus inferred**

Every attribute value carries a provenance and a confidence class:

| Class | Meaning | Examples |
|---|---|---|
| Confirmed | Measured from the file or matched by content hash | Media probe of the actual file; AniDB ed2k match; infohash match to a SeaDex entry |
| Declared | Stated by a trusted external catalogue for this exact release | AnimeTosho file metadata; SeaDex dual-audio flag; AniDB group release data |
| Parsed | Read from the release or file name | `[1080p]`, `Dual Audio`, `v2` |
| Inferred | Derived by rule | BD source implies uncensored; group X always ships ASS full subs; "Multi-Subs" implies English present |
| Unknown | No evidence | |

Rules:

- Store the value, the class, the source and the time for each attribute. Keep all observations; compute an effective value by precedence (confirmed over declared over parsed over inferred).
- Record conflicts instead of resolving them silently. A title that says dual audio and a probe that finds one track is a finding to show, and a reason to mark the release or group.
- Hard requirements can demand a minimum class. "Must have English full subtitles, confirmed or declared" behaves differently before and after a grab: before, a parsed-only release may be accepted provisionally; after probing, a failed confirmation triggers rejection, blocklisting of that release for that reason, and a re-search.
- Profiles state how to treat unknown for each requirement: reject, accept, or accept with a penalty.
- With remote media, probing costs a ranged read. Probe once per file, store the result, and never re-probe on scan.

**Two-phase evaluation**

Phase 1, hard rejections. Each is a typed reason with the attribute and evidence that triggered it:

- Wrong anime or no episode coverage for the request.
- Blocklisted (with the blocklist entry's own reason).
- Required attribute missing or unknown under a reject-unknown policy (audio language, subtitle language and role, minimum resolution).
- Forbidden attribute present (dub only, hardsub, raw without subtitles, forbidden codec, upscale, forbidden group).
- Group on the low-quality list for this source class.
- Size out of bounds per episode minute.
- Coverage conflict: multi-anime pack with unmappable files, or ambiguous numbering.
- Not available by any enabled acquisition route (a temporary rejection).
- Would not be an upgrade, or upgrade not allowed (see Upgrade safety).

Temporary and permanent rejections are distinct, as in Sonarr.

Phase 2, explainable score. Recommended structure, lexicographic by band so that small preferences cannot outvote large ones:

1. Curated band: SeaDex best, then SeaDex alternative, then uncurated. Optional, on by default.
2. Tier band: group tier for the release's source class. Unknown groups get a configurable default tier per source class.
3. Preference band: user preferences expressed as "break ties", "worth one tier", or "always" (dual audio, uncensored, 10-bit, HEVC, lossless audio, ASS full subs, remux versus encode).
4. Tie-breakers: version, packaging fit for the request, availability (cached now), size closeness to a target, indexer priority.

Store the result as a list of contributions (`band`, `attribute`, `value`, `confidence class`, `points or rank`, `reason text`), not as a single integer. The UI can then show why release A beat release B, and a profile change can be simulated against stored evaluations without re-searching.

**Profile shape**

- Named profiles (for example "Best BD, Japanese with English subs", "Dual audio", "Small encodes", "Simulcast first, upgrade to BD").
- A profile has: hard requirements, forbidden values, banded preferences, default tier for unknown groups, unknown-handling policy, cutoff definition, upgrade policy, and batch policy.
- The cutoff should be a predicate ("SeaDex best, or BD tier 3 or better with required audio and subs confirmed"), not a number.
- Per-anime overrides: pinned group, pinned release (infohash), and exceptions.

## Batch optimisation and upgrade safety

### Ideas found

| Idea | Where | Note |
|---|---|---|
| Search the batch first for finished shows, per episode for airing shows | Sonarr `SearchAnimeSeason`; Seanime `shouldSearchBatch` (finished more than 14 days) | Both use "has everything aired" as the switch |
| Rank more episodes higher for anime | Sonarr `DownloadDecisionComparer` | |
| A pack is an upgrade only if enough episodes improve | Sonarr `SeasonPackUpgrade` (`All`, `Threshold`, `Any`) with `SeasonPackUpgradeThreshold` | Missing episodes count as upgradable |
| Do not replace a file that covers more episodes | Sonarr `SameEpisodesGrab`, `SameEpisodesImport` | |
| A v2 must come from the same group | Sonarr `AnimeVersionUpgradeSpecification`; transpondarr after-cutoff rule | |
| Minimum upgrade increment | Sonarr `MinUpgradeFormatScore` | Stops churn from trivial score gains |
| Map files in a pack to episodes and skip those already satisfied | Riven `match_file_to_item`; Seanime `analyzer` | Riven attaches the stream at season or show level |
| Scrape a season as a unit and do not decompose it | Riven `process_event` | Preserves pack matching |
| Distinguish batch from single by file count | Seanime AnimeTosho provider | Cheap and reliable when file lists are available |
| Select only the needed files in a torrent | Seanime `SelectFileId` on Real-Debrid | Debrid services differ on per-file selection |
| Reuse the probe when adding for real | Riven keeps the torrent ID from the cache check | Avoids double adds |
| Delay window with replace-in-place and early release on high score | Seanime `DelayMinutes`, `SkipDelayScore`; Sonarr delay profiles | |
| Cached availability may outrank only within a margin | Seanime `smartCachedPrioritization` (70% of top score) | Stops "first cached wins" |
| Compare by release group and file size, or by infohash, to detect silent re-releases | seadexarr | |
| Re-check curated picks only when the curator updates | seadexarr | |
| Escalating blocklist expiry and a failure breaker | transpondarr | Prevents an outage from blocklisting the library |
| Recycle bin before replacement | Sonarr, Scryer | |
| Pack search only above a missing-episode threshold; skip seasons whose pack recently failed | Scryer `task_runner.rs` | |
| Proof that a scope was fully searched under a profile fingerprint, then RSS only | Scryer `convergence.rs` | Stops repeated backlog searches |
| Per-file disposition inside a pack (`Import`, `Ignore`, `Hold`) with a reason | Scryer `series_plan.rs` | |
| Same admission check at grab and at import; probe after download and re-evaluate | Scryer `admission.rs`, `post_download_gate.rs` | Prevents grab and reject loops |

### Gaps in all of them

- None reasons about a batch as a set-cover problem over episode IDs. Sonarr refuses multi-season packs. Riven has no upgrades. Seanime's auto-downloader skips batches.
- None separates "acquire a reference to remote content" from "import a file". With debrid and usenet mounts, adding a complete-series batch costs almost nothing in transfer, so the usual reason to avoid re-grabbing (bandwidth and disk) is replaced by different costs: provider API quota, cache-probe churn, media-server rescans, and loss of watch state or identity when paths change.

### Recommendations for Kura

- Treat every release as a coverage set of AniDB episode IDs with per-file mapping. Plan acquisition as choosing the smallest set of releases that satisfies the wanted set at the best evaluation, preferring one consistent group per anime.
- Make consistency a preference: a mixed-group season is worse than a uniform one at slightly lower tier. Expose it as a band-3 preference.
- Upgrade per anime (or per cour), not per episode, when the candidate is a batch. Require that the batch is an upgrade for at least a configured share of the episodes it would replace and a downgrade for none, unless the profile allows downgrades for consistency.
- Do not replace anything until the new release is verified: files mapped, required attributes confirmed by probe, and readable through the mount. Then switch the library projection atomically and keep the old reference for a grace period.
- Keep library paths stable across upgrades so the media server sees a changed file, not a new item.
- When adding a batch to a provider, select only the files needed if the provider supports it; otherwise accept the whole batch but project only mapped files.
- Never let cache availability pick the release outright. Use it as a band-4 tie-breaker with a bounded margin, plus an explicit "wait for cache" or "request uncached" policy.
- Record why each upgrade happened and what it replaced, with a one-step revert while the old reference is retained.

## What Kura should do differently

**Identity**

- Make the AniDB anime the unit of identity and the AniDB episode ID the unit of matching. Seasons are a projection for the media server, not a storage concept.
- Never key file links by (season, episode). Renumbering upstream must not orphan files. Link files to episode IDs and keep the link when numbering changes.
- Model AniDB episode types (normal, special, credits, trailer, parody, other) explicitly. Specials and creditless openings are items, not regex rejections.
- Movies and OVAs are anime entries like any other. No second application and no second profile system.
- Treat cross-source mapping (AniList, MAL, TVDB, TMDB) as attached data with provenance and versioning, and keep it locally. Do not depend on a single hosted mapping service at runtime.

**Parsing and matching**

- Parse with context and keep competing readings with a confidence and an ambiguity margin, as Scryer's parser does. `S2 - 01` is unambiguous once the candidate anime and its relations are known. Resolve aliases through relation data and a local alias table that users can edit, instead of an external scene-mapping service.
- Use one matcher for release titles, torrent file lists and library files, as Seanime does, with additive, stored, explainable scores and a threshold.
- Convert absolute numbers to per-entry numbers through the relation chain with per-entry ranges, as Seanime's tree analysis does, but from AniDB episode counts rather than guessed offsets.
- Provide user rules for the residue: force-match by pattern, per-anime episode offset, pinned group.
- Search by AniDB IDs where the index supports it (AnimeTosho `aid` and `eid`), and fall back to text queries with alias and absolute-number variants.

**Evaluation**

- Typed attributes with confirmed, declared, parsed and inferred provenance. No regex-over-title scoring in the core.
- Hard rejections as typed reasons, separate from scoring. Permanent and temporary rejections distinguished.
- Banded, explainable scoring with stored contributions. Ship TRaSH-derived group tiers (MIT, with notice) as editable defaults and SeaDex as an optional curated band.
- Use one admission function for grab-time and verify-time decisions, and re-evaluate with probed facts after acquisition.
- Park ambiguous numbering for review with the competing readings shown. Do not grab on a guess, and do not leave the item silently stuck.
- Record when a scope has been fully searched under the current profile, so backlog searches stop until the profile or the indexer set changes.
- Profiles are advisory for manual grabs and enforced for automation. Offer a notify-only mode.
- Every wanted item shows why it has not been acquired.

**Lifecycle**

- Derive state from facts (has reference, has verified files, projected, media server notified) rather than storing a state field that can drift. Cache the derived state for queries.
- Keep the request lifecycle separate from the media lifecycle.
- Bound every retry with backoff and a terminal state that a person can see. No infinite re-scrape.
- Deduplicate queued work by item and related IDs.
- Use a per-provider circuit breaker that reschedules instead of failing, and a breaker that stops blocklisting during an outage.

**Remote media**

- Treat a provider reference (debrid torrent, usenet item) as the acquired object. Verification is: files mapped, attributes probed once, readable through the mount.
- Cache checks: use a provider's own endpoint where one exists (TorBox, Premiumize); otherwise add, inspect and always delete on failure, reusing the added item on success.
- Handle expiry as a normal event: detect on read or by health check, try to refresh, then blacklist that reference for the item and re-acquire. Keep the library entry in place and marked unavailable rather than removing it.
- Refuse to regenerate or clean the library projection when a mount is missing or empty.
- Avoid per-file stat calls and recursive directory listings on remote mounts. Keep the file inventory in the database and reconcile by provider listing.

**Library projection and Silo**

- Paths must be derived from stable IDs. If a human-readable title appears in a path, the ID is still the identity and a title change must not create a new item. Prefer paths that do not change on rename or regroup; if Silo identifies items by path, keep titles out of the identifying segment or fix them at first projection.
- Generate lazily per subtree where possible, clean by set difference, and never delete user-placed files.
- Decide grouping (one show per AniDB anime, or grouped seasons) once per anime and persist the decision, including season numbers. Do not recompute season numbers from list order on each run.
- Represent multi-episode files, multi-part episodes and alternate versions deliberately, and test each against Silo's scanner.
- Map AniDB credits and trailers to Silo's extras conventions explicitly.
- Notify Silo per changed directory through its scan API after verification, as the riven-ts plugin does, and check scan capabilities at setup.

## Unresolved questions

1. `FIX_ANIME_SEASON_SEARCH` was named in the research brief. It does not occur in Sonarr or any repository read here, and a web search for the exact string found nothing. Its origin is unknown. The real Sonarr mechanism for the problem it names is `AnimeStandardFormatSearch` and the alias-only season search described above.
2. Does Silo identify library items by path, by embedded ID tags, or by provider IDs supplied through a plugin? This decides whether Kura can use human-readable paths safely. The riven-ts plugin shows only that `POST api/v2/scan` with a path exists.
3. Does Silo's scanner support an `[id=value]` path attribute, multi-part stacking (`.pt1`), multi-episode ranges, alternate versions, and extras folders? Shokofin's layout relies on Jellyfin's behaviour for all five.
4. Licence choice. If Kura is AGPL-3.0, GPL-3.0 code (Seanime's matcher, the `habari` parser, Sonarr's parser regexes) can be combined but not relicensed. Decide whether Kura accepts GPL-3.0 parts or implements independently. `anitogo` (MPL-2.0) is the unencumbered Go parser, but its last commit is 2023.
5. Licence and terms for data sources not confirmed here: SeaDex entries, anime-offline-database, Anime-Lists and Fribb mapping lists, ani.zip, and AniDB's own API terms and rate limits.
6. The live SeaDex record schema was not confirmed; field names come from two clients. Check `isBest`, `dualAudio`, `tags`, `notes`, `incomplete`, `theoreticalBest`, file lists and update timestamps against the API.
7. SeaDex is keyed by AniList ID. An AniDB-first Kura needs an AniDB to AniList mapping whose errors will surface as wrong curated picks. Which mapping source, and how are one-to-many cases handled?
8. Current debrid cache-check behaviour per provider (Real-Debrid, AllDebrid, TorBox, Debrid-Link, Premiumize) was taken from Seanime and Riven code, not from provider documentation. AllDebrid and Debrid-Link mechanics are unverified.
9. Per-file selection inside a torrent differs by provider. Which providers allow selecting a subset, and does a subset change cache status?
10. How should group tiers be maintained after the initial import from TRaSH? Options are periodic re-import with user overrides preserved, or deriving tiers from SeaDex picks over time.
11. Usenet has no infohash. What is the release identity for blocklisting and SeaDex matching on usenet (Sonarr uses title, indexer and publish date)?
12. riven-ts has no LICENSE file. Its Silo plugin is the only known third-party Silo integration; confirm the licence before reading it as more than behavioural reference.
13. Whether Seanime's current JavaScript provider extensions still query AnimeTosho by AniDB IDs was not checked; the Go implementations read here are from v2.9.10.
