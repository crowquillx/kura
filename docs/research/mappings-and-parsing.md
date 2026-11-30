# Mappings, metadata sources, SeaDex and filename parsing

Research for Kura (Go, SQLite, anime-only, AniDB-first). Evidence was collected on 2026-11-30 from live repositories, release assets and a few sample API requests. Statements marked "from memory" were not re-verified on that date. Sample release names used to exercise parsers are synthetic unless they come from a SeaDex response.

## 1. Summary of decisions

| Question | Recommendation |
|---|---|
| Identity anchor | AniDB anime ID and AniDB episode (type + number, plus AniDB episode ID where known). |
| AniDB ↔ AniList / MAL / Kitsu (whole entries) | anime-offline-database, now continued at `cedya77/anime-offline-database`. Fribb is a convenient pre-joined copy of the same data. |
| AniDB ↔ AniList when one side splits the other | AniBridge mappings v3 (ranges and ratios) and Animap (`entries[].parts`). |
| AniDB ↔ TVDB episodes | Anime-Lists `anime-list-master.xml` is the primary source. Animap adds TVDB episode IDs and a flag for "default only" placements. AniBridge is a second opinion. |
| AniDB ↔ TMDB episodes | No source is trustworthy enough alone. Use Anime-Lists `tmdbtv`/`tmdbseason`/`tmdboffset` first, AniBridge second, and mark the edge low confidence until both agree. |
| AniDB ↔ TMDB / IMDb movies | Anime-Lists `tmdbid`/`imdbid` (comma-separated lists), cross-checked with Animap `tmdb_movies`. |
| Per-episode titles, air dates, TVDB episode IDs | AniDB itself is authoritative. ani.zip is an optional, unofficial enrichment and must never be required. |
| Best-release data | SeaDex (`seadex.moe`), keyed by AniList ID. |
| Filename parser | Write a deterministic tokenizer in Go. Do not import habari (GPL-3.0). Use the Anitomy and habari test corpora as inspiration and SeaDex `files[].name` as a live corpus. |
| "Animap", "Courmap", "Tanuki" | Animap: real, active dataset. Courmap: real but its repository and API were offline on 2026-11-30. Tanuki: a 2023 Go filename parser by the Seanime author, not a mapping dataset. |

## 2. Mapping datasets

### 2.1 Overview

| Dataset | URL | Last update seen | Licence | Format | Episode level | Providers |
|---|---|---|---|---|---|---|
| Anime-Lists | `github.com/Anime-Lists/anime-lists` | 2026-11-29 (titles), 2026-11-23 (mappings) | none published | XML | yes | AniDB → TVDB, TMDB, IMDb |
| Fribb anime-lists | `github.com/Fribb/anime-lists` | 2026-11-24 (automated, roughly weekly) | none published | JSON array | offsets only | AniDB, AniList, MAL, Kitsu, TVDB, TMDB, IMDb, others |
| anime-offline-database (manami) | `github.com/manami-project/anime-offline-database` | archived 2026-07-04, final release `2026-27` | ODbL-1.0 | JSON, JSONL, zst | no | MAL, AniList, AniDB, Kitsu, others |
| anime-offline-database (continuation) | `github.com/cedya77/anime-offline-database` | release `2026-47`, 2026-11-22 (weekly) | ODbL-1.0 (GitHub reports a custom licence file) | JSON, JSONL, zst, in releases | no | same |
| AniBridge mappings | `github.com/anibridge/anibridge-mappings` | asset rebuilt 2026-11-22; repo push 2026-11-07 | MIT | JSON, min JSON, zst | yes (ranges, ratios) | AniDB, AniList, MAL, TMDB, TVDB, IMDb |
| Animap | `github.com/cplieger/animap` | release `v2026.11.30` | code Apache-2.0, data ODbL-1.0 | one JSON file, about 11 MB | yes (runs, episode IDs) | AniList, AniDB, MAL, TVDB, TMDB movies |
| Courmap | `courmap.com` | org created 2026-10-18; repo 404 on 2026-11-30 | code Apache-2.0, data ODbL (per site) | SQLite dump, static JSON, HTTP API | yes | AniDB, AniList, MAL, Kitsu, TVDB, TMDB, absolute |
| anime-relations | `github.com/erengy/anime-relations` | 2026-11-07 (`last_modified: 2026-10-19`) | public domain (CC0) | text rules | yes (redirects) | MAL, Kitsu, AniList |

Other projects seen but not examined in depth: `Kometa-Team/Anime-IDs` (MIT, generated ID table), `beeequeue/arm-server` (AGPL-3.0, HTTP ID lookup), `shinkro/community-mapping` (MIT, MAL ↔ TVDB/TMDB), `notseteve/AnimeAggregations` (Unlicense). TheXEM was not checked.

### 2.2 Anime-Lists (`anime-list-master.xml`)

Raw file: `https://raw.githubusercontent.com/Anime-Lists/anime-lists/master/anime-list-master.xml` (3.5 MB). The repository also publishes `anime-list.xml`, `anime-list-full.xml`, `anime-list-todo.xml`, `anime-movieset-list.xml` and a copy of AniDB's `animetitles.xml`. No licence file exists. Kura should download it at run time and not vendor or redistribute it.

Counts in the copy downloaded on 2026-11-30: 17,153 `<anime>` elements; 6,361 with an empty `tvdbid`; 3,108 with a non-numeric `tvdbid` marker; 75 with `defaulttvdbseason="a"`; 1,826 with `defaulttvdbseason="0"`; 650 with a numeric `episodeoffset`; 1,429 with a `<mapping-list>` holding 1,894 `<mapping>` rows; only 54 mapping rows carry `tmdbseason`.

Attributes on `<anime>` (every element carries all nine): `anidbid`, `tvdbid`, `defaulttvdbseason`, `episodeoffset`, `tmdbtv`, `tmdbseason`, `tmdboffset`, `tmdbid`, `imdbid`. Children: `<name>`, `<mapping-list>`, `<before>`, `<supplemental-info>`.

Attributes on `<mapping>`: `anidbseason` (`1` regular, `0` specials), `tvdbseason`, `tmdbseason`, `start`, `end`, `offset`. Text content is a `;`-delimited list of `anidb-tvdb` pairs.

How each case is expressed:

| Case | Expression |
|---|---|
| Same numbering | `defaulttvdbseason="N"`, no offset. |
| Split cour (second AniDB entry continues a TVDB season) | `defaulttvdbseason="N" episodeoffset="K"`. TVDB episode = AniDB episode + K. |
| Absolute ordering | `defaulttvdbseason="a"`: AniDB episode number equals the TVDB absolute number. Season boundaries then come from `<mapping start end offset>` rows per `tvdbseason`. |
| Range with offset | `<mapping anidbseason="1" tvdbseason="2" start="36" end="83" offset="-35"/>`. |
| Individual episodes | `<mapping anidbseason="0" tvdbseason="0">;1-2;</mapping>`. |
| One AniDB episode = several TVDB episodes | `;1-3+4+5+6;` (27 entries use `+`). |
| Several AniDB episodes = one TVDB episode | `;1-1;2-1;3-1;`. The form `1+2-1` is invalid. |
| AniDB episode with no TVDB counterpart | mapped to `0`, "if and only if there's a conflict" (428 entries contain a `-0` pair). Absence is otherwise implicit. |
| AniDB trailer and other episodes | numbers from 201 (`T1` = 201) and from 401 (`O1` = 401) in `anidbseason="0"`. |
| Movies, one-shot OVAs, TV specials not on TVDB | `tvdbid` holds a marker: `movie` (1,178), `OVA` (424), `ova` (7), `tv special` (111), `web` (99), `music video` (119), `other` (40), `hentai` (1,289). IDs go in `tmdbid` and `imdbid`, which may be comma-separated lists. |
| Special placement | `<before>;1-13;2-14;</before>`: AniDB special number, then the regular episode it precedes. |

Trimmed real sample:

```xml
<anime anidbid="239" tvdbid="78857" defaulttvdbseason="a" episodeoffset="" tmdbtv="46260" tmdbseason="a" tmdboffset="" tmdbid="" imdbid="">
  <name>Naruto</name>
  <mapping-list>
    <mapping anidbseason="1" tvdbseason="1" start="1" end="35"/>
    <mapping anidbseason="1" tvdbseason="2" start="36" end="83" offset="-35"/>
    <mapping anidbseason="1" tvdbseason="5" start="180" end="220" offset="-179"/>
  </mapping-list>
</anime>
<anime anidbid="9453" tvdbid="102261" defaulttvdbseason="0" episodeoffset="" tmdbtv="46195" tmdbseason="0" tmdboffset="" tmdbid="" imdbid="">
  <name>Nekomonogatari (Kuro): Tsubasa Family</name>
  <mapping-list>
    <mapping anidbseason="1" tvdbseason="0">;1-3+4+5+6;2-3;3-4;4-5;5-6;</mapping>
  </mapping-list>
</anime>
```

Known gaps:

- No AniList, MAL or Kitsu IDs.
- No episode IDs on either side, so a TVDB renumbering silently invalidates rows.
- 6,361 entries have no TVDB ID at all. New seasons often lag.
- TMDB episode mapping is thin. Most TMDB placements are a copy of the TVDB season and offset, which is wrong whenever TMDB and TVDB number a show differently.
- "Not on TVDB" is not stated unless there is a conflict, so absence and "unknown" cannot be told apart.
- AniDB credit (`C`) and parody (`P`) episodes have no encoding.
- A default placement and a human-verified placement look identical. Animap flags this difference.
- Inconsistent casing in markers (`OVA` and `ova`).

### 2.3 Fribb `anime-list-full.json`

Raw file: `https://raw.githubusercontent.com/Fribb/anime-lists/master/anime-list-full.json` (7.5 MB, 39,846 entries, 16,085 with `anidb_id`). Generated by `Fribb/anime-lists-generator` from anime-offline-database and Anime-Lists. The README names the `cedya77` continuation as its upstream. No licence file.

Field names found: `type`, `anidb_id`, `anilist_id`, `mal_id`, `kitsu_id`, `anime-planet_id`, `anisearch_id`, `animecountdown_id`, `animenewsnetwork_id`, `livechart_id`, `simkl_id`, `imdb_id` (array), `themoviedb_id` (object with `tv` or `movie`), `tvdb_id`, `season` (`{tvdb, tmdb}`), `episode_offset` (`{tvdb, tmdb}`).

```json
{"type":"TV","anidb_id":10760,"anilist_id":20792,"mal_id":28701,"kitsu_id":10052,
 "imdb_id":["tt3621796"],"themoviedb_id":{"tv":61415},"tvdb_id":278626,
 "season":{"tvdb":1,"tmdb":1},"episode_offset":{"tvdb":12,"tmdb":12}}
```

It carries the default season and offset but drops `<mapping-list>`, so it cannot express specials, absolute ordering or split episodes. Treat it as an identity table only.

### 2.4 Anime Offline Database

The original repository was archived on 2026-07-04 with final release `2026-27` (41,537 entries, 14,517 with AniDB). The continuation at `cedya77/anime-offline-database` is built by `cedya77/modb-app`, seeded from that final release, and published weekly as release assets: `anime-offline-database-minified.json` (61 MB), `.jsonl`, `.zst` variants (about 6 MB), and per-provider dead-entry lists. Its README statistics block was stale (week 36) while the release was week 47.

Root fields: `$schema`, `license`, `repository`, `scoreRange`, `lastUpdate`, `data`. Each anime has `sources` (provider URLs), `title`, `type`, `episodes`, `status`, `animeSeason`, `picture`, `thumbnail`, `duration`, `score`, `synonyms`, `studios`, `producers`, `relatedAnime`, `tags` (root fields are from the upstream README; the per-anime field list is from memory, and the 61 MB file was not downloaded). There is no episode data. Licence is ODbL-1.0, so a database Kura redistributes that derives from it must be share-alike. Downloading at run time into a user's own instance does not trigger that.

The continuation is five months old and maintained by one person. Kura should pin by release tag and keep the last good import.

### 2.5 AniBridge mappings (schema v3)

The local AniBridge checkout (`v2.2.0`, 2026-08-26) consumes `https://github.com/anibridge/anibridge-mappings/releases/download/v3/mappings.json.zst`. The release tag is a moving `v3`; assets are replaced in place. Assets on 2026-11-30: `mappings.json` (14.9 MB), `mappings.json.zst` (1.7 MB), `mappings.min.json` (9.4 MB), `provenance.zip`, `stats.json`, `stats.md`. `$meta` was `{"schema_version":"3.0.3","generated_on":"2026-11-22T09:11:00Z"}`. The README says "updated daily", but the asset was eight days old.

Its own sources are Anime-Lists, the `cedya77` offline database, AnimeAggregations, `shinkro-mapping`, QLever (Wikidata), and the AniList, MAL, TMDB and TVDB APIs, plus `mappings.edits.yaml` (17,269 lines of manual edits).

Schema:

- Top level: an object keyed by source descriptor. `$meta` is the only non-descriptor key.
- Descriptor: `provider:id[:scope]`. Providers: `anidb`, `anilist`, `mal`, `imdb_movie`, `imdb_show`, `tmdb_movie`, `tmdb_show`, `tvdb_movie`, `tvdb_show`.
- Scope: `sN` for show seasons (`s0` specials). For AniDB, the episode type: `R`, `S`, `O`, `C`, `T`, `P`. None for AniList, MAL and movies.
- Value: map of target descriptor to a map of source range to target range.
- Source range: `x`, `x-y` or open `x-`.
- Target range: `x[-y][,x2[-y2]...][|ratio]`. A ratio `|n` means each source episode spans n target episodes. `|-n` means each source episode spans 1/n of a target episode (n sources per target).
- Mappings are one-directional. `A → B` does not imply `B → A`.

Counts from `stats.json`: 78,905 distinct descriptors, 262,230 target descriptors, 9,255 validation issues. Source descriptors by kind: `mal` 21,610; `anilist` 19,596; `anidb:R` 15,739; `tvdb_show` 7,991; `tmdb_show` 6,767; `tmdb_movie` 2,825; `imdb_movie` 2,750; `tvdb_movie` 1,118; `anidb:S` 501; `anidb:O` 7. In the downloaded file 686 entries use a ratio, 32 use comma segments and 328 use open ranges. No `anidb → tvdb_show` entry uses a ratio, and no entry is an explicit null.

Trimmed real sample:

```json
"anidb:239:R": {
  "anilist:20": {"1-220": "1-220"},
  "tvdb_show:78857:s1": {"1-35": "1-35"},
  "tvdb_show:78857:s2": {"36-83": "1-48"},
  "tvdb_show:78857:s5": {"180-220": "1-41"}
},
"anidb:13473:R": {"anilist:100780": {"1-3": "1-12|-4"}},
"anilist:400": {"tvdb_show:75911:s1": {"1-24": "1-15,17-22,24-26"}}
```

Weaknesses observed in the data:

- `anidb:13033:R` (Owarimonogatari 2017) maps only to `tmdb_show:46195:s5` `{"1-2":"1-2"}`. TVDB, AniList and MAL edges are missing.
- `anidb:8357:R` (Kizumonogatari, three AniDB episodes for three films) maps only episode 1. Films II and III are reachable from the TVDB side but not from AniDB.
- `anidb:239:R → tmdb_show:46260:s1` covers `1-52` and nothing for episodes 53 to 220.
- `anidb:11827:R → tmdb_show:46195:s0` says `21-32`, while `anilist:21520 → tmdb_show:46195:s0` says `22-33`. One of them is wrong.
- AniDB special scopes are rare (501 `S` against 15,739 `R`), and credits, trailers and parodies are effectively absent.
- No episode IDs.

How `renkei-core/internal/mapping` imports it: `ParseDocument` accepts JSON or zstd, hashes the canonical bytes with SHA-256, requires `$meta.schema_version` major 3, and validates every descriptor and range. Rows go to `mapping_versions` (source, version, schema version, content hash, asset URL, one active per source), `mapping_nodes`, `mapping_edges`, `mapping_ranges` (`source_start`, `source_end`, `target_spec` text, `ratio`), an append-only `mapping_provenance`, and `mapping_overrides`. Open ranges are stored with sentinel `99999999`. Reverse edges are synthesised only when the forward edge is bijective. Anime-Lists and Fribb are parsed into the same graph as fallbacks. Two lessons for Kura: keeping `target_spec` as text pushes parsing into every query, and a generic provider graph makes AniDB-first lookups indirect. Kura can use a narrower, AniDB-anchored schema (section 6).

### 2.6 Animap, Courmap, Tanuki

**Animap** (`cplieger/animap`). Created 2026-10-05, released weekly, last release `v2026.11.30`. Go code under Apache-2.0, data under ODbL-1.0. One file, `animap.json`, with a `.sha256` and a cosign bundle. It started from anime-offline-database and Anime-Lists and is now kept in a private database and checked against AniDB episode lists, TVDB and TMDB. A Go reader module, `mapread`, is in the repository. The name also collides with AniBridge's internal `animap` database table, which is unrelated.

Top level: `version` (2), `generated_at`, `sources`, `attribution`, `anime` (16,326 rows), `entries` (21,275 rows).

```json
{"anidb_id":9977,"type":"TV","tvdb_id":278626,"mal_ids":[22297,27821],
 "last":{"regular":13,"special":1,"credit":4,"promotion":24},"episodes_listed":true,
 "episodes":[
  {"kind":"regular","start":1,"end":1,"anidb_episode_ids":[162417],
   "tvdb":[{"season":0,"episode":1,"episode_ids":[4800275]}]},
  {"kind":"regular","start":2,"end":13,"anidb_episode_ids":[162416,162861,"..."],
   "tvdb":[{"season":1,"episode":1,"episode_ids":[4946747,4946748,"..."]}]}]}
{"anilist_id":19603,"type":"TV","ids":{"anidb":[9977],"mal":[22297]},
 "parts":[{"anidb_id":9977,"kind":"regular"}]}
```

Strengths: AniDB episode IDs and TVDB episode IDs, an explicit empty `"tvdb": []` for "lands nowhere", a `default: true` flag where a placement rests only on an Anime-Lists default, a per-target `series` when a special is filed under another show, and `tmdb_movies` per run. Weaknesses: eight weeks old, one maintainer, the source database is private, no TMDB TV episode mapping, share-alike data licence, and the README states it was built with AI assistance. Use it as a cross-check and as the source of episode IDs, with Anime-Lists still imported independently.

**Courmap** (`courmap.com`). The documentation site was up. It describes "works" with per-provider "projections", an "absolute" fansub sequence, a TypeScript library `@courmap/client`, a Sonarr proxy (`ghcr.io/courmap/proxy`), an HTTP API at `api.courmap.com` (60 requests per minute per client), static files at `data.courmap.com/v1/`, and a weekly SQLite dump. On 2026-11-30 `github.com/courmap/courmap` returned 404, the API did not answer, `data.courmap.com/v1/meta.json` returned 404, and the project's own status repository showed the API and data down since 2026-11-15 and the data release down since 2026-11-19. The GitHub organisation was created on 2026-10-18. Do not depend on it. Its design ideas are still useful: a release name resolves to `ok`, `ambiguous` (with candidates) or `unmatched`, never to a silent guess.

**Tanuki** (`5rahim/tanuki`). A Go filename parser, "Anitogo fork", MPL-2.0, by the Seanime author, last pushed 2023-11-20. It predates habari and is abandoned. No mapping dataset with this name was found.

### 2.7 ani.zip

Request: `GET https://api.ani.zip/mappings?anidb_id=6327` returned HTTP 200, 24.9 KB, `cache-control: public, max-age=900`, served through Cloudflare. The root path returns 404 and no documentation, terms or rate limits were found. Seanime uses it (`internal/api/anizip`).

Top-level keys: `titles`, `episodes`, `episodeCount`, `specialCount`, `images`, `mappings`.

`mappings` keys: `animeplanet_id`, `kitsu_id`, `mal_id`, `type`, `anilist_id`, `anisearch_id`, `anidb_id`, `notifymoe_id`, `livechart_id`, `thetvdb_id`, `imdb_id`, `themoviedb_id`.

`episodes` is keyed by the AniDB episode label: `"1"` to `"12"`, `"S1"` to `"S6"`, `"O1"` to `"O3"`. Trimmed real values:

```json
"1":  {"tvdbShowId":102261,"tvdbId":830421,"seasonNumber":1,"episodeNumber":1,
       "absoluteEpisodeNumber":1,"title":{"ja":"ひたぎクラブ 其ノ壹","en":"Hitagi Crab, Part 1","x-jat":"Hitagi Crab Sono Ichi"},
       "airDate":"2009-07-03","airDateUtc":"2009-07-03T12:30:00Z","runtime":25,
       "episode":"1","anidbEid":104713,"length":25,"airdate":"2009-07-03","rating":"6.42"},
"S1": {"tvdbShowId":102261,"tvdbId":1124541,"seasonNumber":1,"episodeNumber":13,
       "absoluteEpisodeNumber":13,"episode":"S1","anidbEid":109104}
```

For Koyomimonogatari (`anidb_id=11827`) episode 1 returned `seasonNumber: 0`, `episodeNumber: 21`, `airedBeforeSeasonNumber: 4`, `airedBeforeEpisodeNumber: 1`, `tvdbId: 5442151`. Other fields seen: `overview`, `summary`, `image`.

Assessment: the data is a join of AniDB episode data, TVDB episode data and an Anime-Lists style mapping. It is a single-operator service with no contract, and it redistributes AniDB and TVDB content whose licences Kura cannot pass on. Use it only as an optional, cached, user-enabled enrichment. Never make a core feature depend on it.

## 3. Metadata sources

| Source | Access | Limits and terms | Role in Kura |
|---|---|---|---|
| AniDB title dump | `anidb.net/api/anime-titles.xml.gz` (from memory: fetch at most once per day) | Anime-Lists mirrors it as `animetitles.xml`, updated 2026-11-29 | Local title search and identification. |
| AniDB HTTP API | registered client name and version required; from memory, one request per two seconds and bans for repeat fetching | AniDB data is CC BY-NC-SA 4.0 according to Animap's source notes | Authoritative episode list, types, titles, air dates. Cache indefinitely and refresh rarely. Covered by the AniDB research document. |
| AniList GraphQL | `POST https://graphql.anilist.co`, no key for public reads | Live response header on 2026-11-30: `x-ratelimit-limit: 30` (the documented normal limit is 90 per minute, from memory). Documentation pages refused automated fetches, so the terms were not re-read. | Relations graph, airing schedule, list sync, SeaDex key. |
| MyAnimeList API v2 | client ID header; OAuth2 with PKCE for user lists (from memory) | not verified | Optional list sync. |
| Jikan v4 | unofficial MAL scraper, no key | request from this network failed; limits not verified | Avoid. Prefer the MAL API or AniList. |
| TMDB | API key required | Free for non-commercial use with attribution. Required notice: "This product uses the TMDB API but is not endorsed or certified by TMDB." A TMDB logo must appear in an About or Credits section. The FAQ does not say whether an open-source app may ship a key. | Artwork and media-server compatible numbering. Ask each user for their own key. |
| TVDB v4 | key through signup | "Available for both commercial projects and to individual developers." Attribution with a link to TheTVDB.com is required. The page offers "significant discounts" for open-source projects but lists no prices or criteria. | Sonarr, Plex and Jellyfin compatible numbering. Do not embed a project key until the licence model is settled. |
| Kitsu | JSON:API, no key for reads | A mapping lookup by AniDB ID worked: `GET /api/edge/mappings?filter[externalSite]=anidb&filter[externalId]=10760&include=item` | Optional. Low priority. |

AniList sample (real, trimmed) showing what the relations graph returns for franchise grouping:

```json
{"id":20792,"idMal":28701,"format":"TV","episodes":13,"season":"SPRING","seasonYear":2015,
 "relations":{"edges":[
   {"relationType":"PREQUEL","node":{"id":19603,"format":"TV","type":"ANIME"}},
   {"relationType":"ALTERNATIVE","node":{"id":21318,"format":"SPECIAL","type":"ANIME"}},
   {"relationType":"ALTERNATIVE","node":{"id":131587,"format":"MANGA","type":"MANGA"}}]},
 "airingSchedule":{"nodes":[{"episode":1,"airingAt":1428159600},{"episode":2,"airingAt":1428764400}]}}
```

Notes for AniList use:

- Filter relation nodes to `type: ANIME`. Walk `PREQUEL` and `SEQUEL` for the main chain, and treat `SIDE_STORY`, `PARENT`, `SPIN_OFF`, `ALTERNATIVE`, `SUMMARY` and `OTHER` as weaker links. Use `relationType(version: 2)`.
- `airingSchedule` and `nextAiringEpisode` give per-episode air times in the AniList numbering, which is per AniList entry.
- OAuth (from memory): authorization code grant with client ID, secret and redirect URI, or implicit grant; tokens last about a year and there is no refresh token. A self-hosted app needs each user to register their own API client or to paste a token. Verify before building.
- At 30 requests per minute, batch IDs with `Page` and `id_in`, and cache relation graphs.

## 4. SeaDex

`https://releases.moe` now answers `301` to `https://seadex.moe`. The backend is PocketBase.

Request made: `GET https://seadex.moe/api/collections/entries/records?filter=alID=5081&expand=trs`. Totals on 2026-11-30: 3,009 records in `entries` and 9,360 in `torrents`.

Entry fields: `id`, `alID`, `comparison` (comma-separated slow.pics URLs), `notes`, `incomplete`, `theoreticalBest`, `trs` (array of torrent record IDs), `created`, `updated`, `collectionId`, `collectionName`. With `expand=trs` the torrent records are under `expand.trs`.

Torrent fields: `id`, `infoHash`, `tracker`, `releaseGroup`, `isBest`, `dualAudio`, `tags`, `url`, `groupedUrl`, `files` (`[{name, length}]`), `created`, `updated`.

Trimmed real response:

```json
{"page":1,"perPage":30,"totalItems":1,"totalPages":1,"items":[{
  "alID":5081,"id":"2ygrmhl0by7kvu7","incomplete":false,"theoreticalBest":"",
  "comparison":"https://slow.pics/c/F7EMi1Ep, https://slow.pics/c/n1m3laYX",
  "notes":"smol is own encode + MTBB\nMTBB is own encode + heavily modified Commie",
  "updated":"2025-03-28 19:23:23.554Z",
  "expand":{"trs":[
    {"id":"7tzxvsw0wn6lekc","tracker":"Nyaa","releaseGroup":"MTBB","isBest":true,"dualAudio":false,
     "infoHash":"1d12d31b817887f33a20a28b6df168da4e4567aa","url":"https://nyaa.si/view/1776125","tags":[],
     "files":[{"length":2280353951,"name":"[MTBB] Bakemonogatari - 02v3 (BD 1080p) [9326F524].mkv"}]},
    {"id":"sl64u1hyjaxdc2k","tracker":"AB","releaseGroup":"MTBB","isBest":true,"dualAudio":false,
     "infoHash":"<redacted>","url":"/torrents.php?id=2119&torrentid=1096781","tags":[],
     "files":[{"length":2280353951,"name":"[MTBB] Bakemonogatari - 02v3 (BD 1080p) [9326F524].mkv"}]}]}}]}
```

Findings:

- Private-tracker torrents keep the record but set `infoHash` to the literal string `"<redacted>"` and give `url` as a site-relative path. `files` with names and byte lengths is still present, so a local file or a client torrent can be matched by name and size without the hash.
- One AniList entry often has several torrents: the same release on a public and a private tracker, and alternatives where `isBest` is false.
- One torrent can cover several AniList entries. In the sample, files numbered 13 to 15 sit in the Bakemonogatari entry. `groupedUrl` exists for grouped releases.
- The key is the AniList ID, so Kura needs AniDB → AniList to use it. AniList entries and AniDB entries do not always align (section 6.6).
- No published rate limit, licence or terms were found. The `/about` path returned nothing useful. PocketBase supports `perPage` up to 500, `filter`, `sort`, `fields`, `expand` and `skipTotal`. A full sync is about 7 requests for entries, and an incremental sync can filter on `updated`.
- `Ravencentric/seadex` (Python, MIT, pushed 2026-11-01) queries `perPage=500&expand=trs&filter=alID=…&skipTotal=true` and converts `"<redacted>"` to `None`.
- `bbtufty/seadexarr` (GPL-3.0, pushed 2026-11-30) walks Sonarr and Radarr, maps TVDB, TMDB and IMDb IDs to AniList through AniBridge mappings, then filters torrents by ignored tags, allowed trackers, public only, `isBest`, and dual audio. It compares against existing files by release group, parsed episode and file size, or by torrent hash, and re-checks an entry only when SeaDex `updated` changes.

Guidance for Kura: mirror both collections into local tables with the SeaDex record ID and `updated`, poll at a low rate (hourly at most, incremental), send a descriptive User-Agent, and treat `files[].name` as a parser test corpus.

## 5. Filename parsers

### 5.1 Candidates

| Parser | Language | Licence | Last push | Notes |
|---|---|---|---|---|
| `erengy/anitomy` | C++ | MPL-2.0 | 2026-07-27 | v2 rewrite in progress on `develop`, needs C++23. Test corpus `test/data.json`, 182 cases. |
| `igorcmoura/anitopy` | Python | MPL-2.0 | 2024-04-02 | Port of Anitomy v1. Dormant. |
| `nssteinbrenner/anitogo` | Go | MPL-2.0 | 2023-12-22 | Port of Anitomy and Anitopy. Dormant. |
| `5rahim/tanuki` | Go | MPL-2.0 | 2023-11-20 | Anitogo fork with fixes. Abandoned in favour of habari. |
| `5rahim/habari` | Go | GPL-3.0 | 2026-02-08 | Seanime's parser. Tokenizer plus keyword dictionary. 218 passing cases and 11 documented failures in `test/`. |
| `Rapptz/anitomy-rs` | Rust | MPL-2.0 | 2024-09-19 | Pure Rust port. |
| Sonarr `Parser.cs` | C# | GPL-3.0 | 2026-11-30 | 149 regexes in one file, 43 commented as anime patterns. |
| `dreulavelle/PTT` (`parsett`) | Python | MIT | 2026-02-14 | General torrent title parser with some anime handling. |
| `dreulavelle/rank-torrent-name` | Python | MIT | 2026-03-05 | Ranking layer on top of PTT. |
| `MunifTanjim/go-ptt` | Go | MIT | 2026-02-16 | Go port of parse-torrent-title. Not tested here. |

Seanime (`5rahim/seanime`, GPL-3.0, pushed 2026-11-21) pins `github.com/5rahim/habari v0.1.12`. `seilent/seanime` is not a GitHub fork (no parent link). Its `main` stops at upstream commits from September 2025 and pins `habari v0.1.7`. Its other branches are named for multi-user support, qBittorrent cookie handling, mediastream fixes, direct-play AAC, AniList caching and Nyaa/AnimeTosho search fixes. A blob comparison of the two default branches shows 816 changed and 585 missing files, which is mostly upstream moving ahead. No parser changes were identified in that copy, but its feature branches were not diffed.

### 5.2 habari output model

Fields of `habari.Metadata`: `SeasonNumber`, `PartNumber`, `Title`, `FormattedTitle`, `AnimeType`, `Year`, `AudioTerm`, `DeviceCompatibility`, `EpisodeNumber`, `OtherEpisodeNumber`, `EpisodeNumberAlt`, `EpisodeTitle`, `FileChecksum`, `FileExtension`, `FileName`, `Language`, `ReleaseGroup`, `ReleaseInformation`, `ReleaseVersion`, `Source`, `Subtitles`, `VideoResolution`, `VideoTerm`, `VolumeNumber`. Numbers are strings and ranges are two-element slices.

Its documented failures are instructive: square brackets inside a title (`Evangelion_1.0_You_Are_[Not]_Alone`), a bracketed title mistaken for a group (`[Keroro].148.[Xvid.mp3]`), a title after the episode number, a resolution without `p`, a number in the title read as an episode (`The iDOLM@STER 765 Pro`), and `EX01`.

### 5.3 Behaviour on test inputs

Go was not installed, so the Go parsers were not executed. `anitopy` (Anitomy v1 behaviour, which anitogo and tanuki port) and `PTT` were run. Checksums in these inputs are invented.

| Input | anitopy | PTT |
|---|---|---|
| `Naruto.103.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv` | title `Naruto`, episode `103`, version `4`, but `FLAC2.0` becomes the episode title and the group `JySzE` is lost | title, episode 103, group `JySzE`, FLAC, dubbed; version lost |
| `[Judas] Mushoku Tensei S2 - 03v2 [1080p]…` | season `2`, episode `03`, version `2` | season 2, episode 3; version lost |
| `[Erai-raws] Shingeki no Kyojin - The Final Season - 01 ~ 16 [1080p]` | episode `01`, episode title `~ 16` (range missed) | episodes 1 to 16 |
| `[HorribleSubs] One Piece - 1017-1018 [1080p].mkv` | no episode; title `One Piece - 1017-1018` | episodes 1017, 1018 |
| `[MTBB] Bakemonogatari - 13v4 (BD 1080p) [BE614119].mkv` | episode `13`, version `4`, checksum | episode 13; checksum reported as `episode_code`; version lost |
| `[Commie] Steins;Gate - NCOP2 [BD 720p AAC] [A1B2C3D4].mkv` | type `NCOP`, episode `2`, but title `Steins;Gate - NCOP` | title `Steins;Gate - NCOP2`, no type |
| `[Coalgirls]_Toradora!_SP1_(1280x720_Blu-ray_FLAC)_[7E3A1F5B].mkv` | type `SP`, episode `1`, title `Toradora! SP` | title `Toradora! SP1`, no type |
| `[Lilith-Raws] 葬送のフリーレン - 第05話 [Baha][WEB-DL][1080p]…` | no episode; title keeps `第05話` | no episode; title keeps `第05話` |
| `[Kametsu] Fate Stay Night Unlimited Blade Works - S00E01 (BD 1080p Hi10 FLAC) [DEADBEEF].mkv` | season `00`, episode `01` | season 0, episode 1 |
| `[Anime Time] Naruto Shippuden (001-500) [Dual Audio][1080p]…` | episodes `001`, `500` | episodes 1 to 500 expanded |
| `[Doki] Kizumonogatari I - Tekketsu-hen (1920x1080 Hi10P BD FLAC) [0F1E2D3C].mkv` | title correct, no episode | title correct, no episode |

### 5.4 Comparison

| Capability | Anitomy family (anitopy, anitogo, tanuki) | habari | Sonarr regexes | PTT / RTN |
|---|---|---|---|---|
| Bare absolute number | yes | yes | yes, many patterns, including four-digit | yes |
| `S2 - 03` | yes (`anime_season`) | yes (in its corpus) | yes | yes |
| Ranges `01-12`, `01 ~ 16` | hyphen in some shapes; tilde and four-digit ranges failed | yes for `~` (corpus) | yes | yes, but expands to a list |
| Version `v2` | yes | yes (`release_version`) | captured as `version` group | lost |
| CRC32 | yes | yes | `hash` group | mislabelled `episode_code` |
| Batch folders | weak; no "complete" notion | season ranges and volumes | season pack and multi-season pack patterns | `complete`, `volumes` |
| Specials, NCOP, NCED, OVA | `anime_type` keyword, leaves it in the title | `AnimeType`, plus `Sxx[SP/OVA/OAD]xx` handling added 2026-02 | special episodes via `S00` and an "OVA special" pattern | none |
| Japanese `第05話` | failed in this run (C++ Anitomy has a pattern for it; not run) | not verified | no | failed |
| Dotted scene names | partly; lost the trailing group and misread `FLAC2.0` | not run | designed for them | best of those run |
| Licence fit for a permissive Go project | MPL-2.0, file-level copyleft | GPL-3.0, whole-program copyleft | GPL-3.0 | MIT |
| Maintained | C++ only | yes, single author | yes | yes |

### 5.5 Recommendation

Write Kura's own deterministic parser in Go.

- habari is the only maintained Go option and it is GPL-3.0. Importing it makes Kura GPL-3.0. That is a project licence decision, not a technical one.
- anitogo and tanuki are dormant ports of Anitomy v1 and share its failures above.
- Sonarr's regex list is GPL-3.0, tuned for a TVDB-first world, and every pattern bakes in an assumption about whether a number is absolute.
- PTT-style parsers drop the fields anime needs most: version, CRC, episode type.

Design rules:

1. Tokenize first (brackets, delimiters, words, numbers), classify tokens with a keyword table, then run ordered, named rules. No backtracking regex over the whole name.
2. Emit every candidate with its byte span and the rule that produced it. Two inputs that differ must never yield the same output silently.
3. The parser does not decide what a number means. It reports "number 103, no season marker". A resolver that knows the AniDB entry and the mapping data decides whether it is AniDB-relative, franchise-absolute or TVDB-seasonal.
4. Parse the folder path and the file name separately, then merge. Batch folders supply group, title, season and source that files omit.
5. Return `ambiguous` with alternatives where rules conflict.
6. Keep a golden corpus: Anitomy's `data.json` (MPL-2.0 test data, keep attribution), cases written from scratch for the Sonarr and habari failure classes, and file names harvested from SeaDex `files[].name`.

Token classes the parser must emit:

| Class | Examples | Notes |
|---|---|---|
| `release_group` | `[SubsPlease]`, trailing `-JySzE` | leading bracket or trailing hyphen form |
| `title` | `Sousou no Frieren` | plus `title_alt` for `Title A / Title B` and bracketed alternates |
| `title_native` | `葬送のフリーレン` | script detection, no transliteration |
| `year` | `(2012)` | |
| `season` | `S2`, `2nd Season`, `Season 2`, `II` | keep the raw form; Roman numerals are only a hint |
| `part` / `cour` | `Part 2`, `Cour 2` | distinct from season |
| `episode` | `03`, `E03`, `#03`, `第05話`, `Episode 3` | with `marker` (none, `E`, `SxxEyy`, `第…話`) and digit width |
| `episode_range` | `01-12`, `01 ~ 16`, `1017-1018`, `(001-500)` | start and end, never expanded |
| `episode_alt` | `S06E32 … [Episode 83]`, `12 (37)` | second numbering in the same name |
| `episode_fraction` | `11.5`, `07A` | recaps and split halves |
| `episode_kind` | `SP`, `OVA`, `OAD`, `ONA`, `Movie`, `NCOP`, `NCED`, `OP`, `ED`, `PV`, `CM`, `Menu`, `Preview`, `Recap` | with its own index (`NCOP2`) |
| `volume` | `Vol.1`, `Vol. 1 & 2` | disc batches |
| `release_version` | `v2`, `03v2`, standalone `.v4.` | integer |
| `checksum` | `[8C5B2A1F]` | eight hex digits in brackets, CRC32 |
| `resolution` | `1080p`, `1920x1080`, `[720]` | normalised height plus raw |
| `source` | `BD`, `BluRay`, `DVD`, `WEB-DL`, `WEBRip`, `TV`, `Baha`, `CR`, `AMZN` | medium and service kept apart |
| `video_codec` / `bit_depth` / `hdr` | `x264`, `HEVC`, `AV1`, `Hi10P`, `10bit`, `HDR`, `DV` | |
| `audio_codec` / `channels` | `FLAC`, `FLAC2.0`, `AAC`, `Opus`, `E-AC-3 5.1` | split `FLAC2.0` into codec and channels |
| `audio_flags` | `Dual-Audio`, `Multi-Audio`, `Dub` | |
| `subtitle_flags` / `language` | `Multi-Subs`, `CHT`, `Eng Sub`, `VOSTFR` | |
| `release_flags` | `REPACK`, `PROPER`, `FINAL`, `END`, `Batch`, `Complete`, `Remux`, `Uncensored`, `patch` | `END` and `FINAL` are ambiguous with titles |
| `container` | `mkv`, `mp4` | |
| `unknown` | anything left | kept, with span, for debugging |

## 6. Mapping data model

### 6.1 Principles

1. AniDB is the coordinate system. Every mapping row starts at an AniDB anime and an AniDB episode type and number range.
2. A mapping row is a linear segment, not a single pair. Almost all real mappings are long runs.
3. "Not present at this provider" is a stored fact, distinct from "unknown".
4. Provider coordinates are volatile. Store the provider's own episode ID next to the season and number whenever a source supplies it.
5. Imported data is immutable per import. Overrides are separate rows that reference AniDB coordinates, not import row IDs.
6. The table the application reads is derived and can be rebuilt at any time from imports plus overrides.

### 6.2 Tables

```sql
-- One row per dataset or API.
CREATE TABLE mapping_source (
  id        INTEGER PRIMARY KEY,
  name      TEXT NOT NULL UNIQUE,     -- 'anime-lists', 'aod', 'anibridge', 'animap', 'user'
  url       TEXT NOT NULL,
  licence   TEXT NOT NULL,            -- 'none', 'ODbL-1.0', 'MIT'
  priority  INTEGER NOT NULL          -- default rank; per-edge rank in mapping_authority
);

-- One row per fetched file that passed validation.
CREATE TABLE mapping_import (
  id              INTEGER PRIMARY KEY,
  source_id       INTEGER NOT NULL REFERENCES mapping_source(id),
  upstream_ref    TEXT NOT NULL,      -- git commit SHA, release tag, or ETag
  upstream_time   TEXT,               -- $meta.generated_on, generated_at, commit date
  schema_version  TEXT,               -- '3.0.3', '2', 'anime-lists-xml'
  sha256          TEXT NOT NULL,
  byte_size       INTEGER NOT NULL,
  fetched_at      TEXT NOT NULL,
  row_counts      TEXT NOT NULL,      -- JSON: entries, segments, per-provider counts
  status          TEXT NOT NULL,      -- 'staged', 'active', 'superseded', 'rejected'
  reject_reason   TEXT,
  UNIQUE (source_id, sha256)
);

-- Which source wins for which kind of edge.
CREATE TABLE mapping_authority (
  edge_kind  TEXT NOT NULL,           -- 'anidb-anilist', 'anidb-tvdb-ep', 'anidb-tmdb-ep', ...
  source_id  INTEGER NOT NULL REFERENCES mapping_source(id),
  rank       INTEGER NOT NULL,        -- 1 wins
  PRIMARY KEY (edge_kind, source_id)
);

-- Whole-entry identity links: AniDB anime to a provider object.
CREATE TABLE anime_link (
  id          INTEGER PRIMARY KEY,
  import_id   INTEGER REFERENCES mapping_import(id),
  anidb_aid   INTEGER NOT NULL,
  provider    TEXT NOT NULL,          -- 'anilist','mal','kitsu','tvdb','tmdb','imdb'
  kind        TEXT NOT NULL,          -- 'anime','series','movie'
  external_id TEXT NOT NULL,
  relation    TEXT NOT NULL           -- 'same','part_of','contains','overlaps'
);

-- Episode segments. The core table.
CREATE TABLE episode_segment (
  id            INTEGER PRIMARY KEY,
  import_id     INTEGER REFERENCES mapping_import(id),
  anidb_aid     INTEGER NOT NULL,
  ep_type       TEXT NOT NULL,        -- 'R','S','C','T','P','O'
  src_start     INTEGER NOT NULL,
  src_end       INTEGER,              -- NULL = open ended
  provider      TEXT NOT NULL,
  kind          TEXT NOT NULL,        -- 'series','movie','anime'
  external_id   TEXT,                 -- NULL only when state = 'absent'
  ordering      TEXT NOT NULL,        -- 'aired','absolute','dvd','entry'
  season        INTEGER,              -- NULL for 'absolute', 'entry' and movies
  tgt_start     INTEGER,
  tgt_end       INTEGER,
  src_per_step  INTEGER NOT NULL DEFAULT 1,
  tgt_per_step  INTEGER NOT NULL DEFAULT 1,
  state         TEXT NOT NULL,        -- 'mapped','absent','default'
  note          TEXT
);

-- Stable per-episode identifiers, when a source supplies them.
CREATE TABLE episode_xref (
  import_id     INTEGER REFERENCES mapping_import(id),
  anidb_aid     INTEGER NOT NULL,
  ep_type       TEXT NOT NULL,
  ep_number     INTEGER NOT NULL,
  anidb_eid     INTEGER,
  provider      TEXT NOT NULL,
  provider_episode_id TEXT NOT NULL,
  part_index    INTEGER NOT NULL DEFAULT 1
);

-- User layer.
CREATE TABLE mapping_override (
  id            INTEGER PRIMARY KEY,
  created_at    TEXT NOT NULL,
  action        TEXT NOT NULL,        -- 'replace','add','suppress','pin'
  anidb_aid     INTEGER NOT NULL,
  ep_type       TEXT,                 -- NULL = whole anime
  src_start     INTEGER,
  src_end       INTEGER,
  provider      TEXT NOT NULL,
  payload       TEXT NOT NULL,        -- JSON list of segments in the episode_segment shape
  reason        TEXT,
  shadow_hash   TEXT,                 -- hash of the upstream rows it replaced when written
  review_state  TEXT NOT NULL         -- 'ok','upstream_changed','redundant'
);

-- Rebuilt after every import activation and override change.
CREATE TABLE episode_segment_effective (
  -- same columns as episode_segment, plus:
  origin_kind   TEXT NOT NULL,        -- 'import','override','derived'
  origin_id     INTEGER NOT NULL,
  confidence    TEXT NOT NULL         -- 'verified','agreed','single','default','conflict'
);
```

### 6.3 How one segment row expresses each case

`src_per_step` and `tgt_per_step` replace the AniBridge ratio and the Anime-Lists `+` notation. A step consumes `src_per_step` source episodes and `tgt_per_step` target episodes.

| Case | Row |
|---|---|
| One to one, same numbers | `R 1-12 → season 1, 1-12, steps 1:1` |
| Split cour | second AniDB entry: `R 1-13 → season 1, 13-25` |
| Absolute ordering | one row with `ordering='absolute'`, plus one `ordering='aired'` row per provider season |
| One to many (one AniDB episode is several provider episodes) | `R 1-2 → season 5, 1-7` cannot be linear, so two rows: `R 1 → 1-4, steps 1:4` and `R 2 → 5-7, steps 1:3` |
| Many to one (several AniDB parts are one provider episode) | `R 1-3 → season 0, 1-1, steps 3:1` |
| Episode missing from provider | `state='absent'`, `external_id` set, target columns NULL |
| Provider unknown for this anime | no row |
| Placement that is only an inherited default | `state='default'` |
| Movie | `kind='movie'`, `ordering='entry'`, `season` NULL, `tgt_start=tgt_end=1` |
| AniDB episode that is its own AniList entry | `kind='anime'`, `provider='anilist'`, `ordering='entry'` |
| Special filed under another series | `external_id` is that other series; nothing requires it to match `anime_link` |

Reverse lookup (provider coordinate to AniDB) is a query on the same table. No separate reverse rows are stored. A reverse query may return several AniDB episodes; that is correct for many-to-one and must be shown, not collapsed.

### 6.4 Authority per edge

| Edge | Rank 1 | Rank 2 | Rank 3 | Notes |
|---|---|---|---|---|
| AniDB ↔ AniList, MAL, Kitsu (entry) | anime-offline-database (continuation) | Animap `entries` | AniBridge | Fribb is the same data pre-joined; import it or AOD, not both. |
| AniDB ↔ AniList (episode ranges where entries do not align) | AniBridge | Animap `parts` | derived from equal episode counts | AOD has no ranges. |
| AniDB ↔ TVDB episodes | Anime-Lists | Animap | AniBridge | Animap also fills `episode_xref` and `state='default'`. |
| AniDB ↔ TMDB TV episodes | Anime-Lists (`tmdb*` attributes and `tmdbseason` rows) | AniBridge | none | Mark `confidence='conflict'` when they differ. Expect many. |
| AniDB ↔ TMDB / IMDb movies | Anime-Lists | Animap `tmdb_movies` | AniBridge | |
| Absolute numbering | Anime-Lists `defaulttvdbseason="a"` | computed from the AniDB prequel chain | ani.zip `absoluteEpisodeNumber` | A computed absolute sequence is `origin_kind='derived'`. |

Confidence is computed at rebuild time: `verified` for a user override, `agreed` when two or more sources give the same coordinates, `single` for one source, `default` when the only evidence is an inherited default, `conflict` when sources disagree. The winner is still chosen by rank, but conflicts are listed in the UI and block automatic renames.

### 6.5 Versioning, provenance and overrides

Import pipeline:

1. Fetch with `If-None-Match` or by comparing the release tag or commit SHA. Skip when unchanged.
2. Hash the bytes. A hash already imported is a no-op.
3. Parse and validate into `staged` rows. Reject the import when the schema major version is unknown, when parsing fails, or when any row count drops below 90 percent of the active import. Animap applies the same 90 percent rule to its own releases.
4. Diff staged against active per AniDB anime. Store a summary. Record which library anime are affected.
5. Activate in one transaction: mark the old import `superseded`, rebuild `episode_segment_effective`.
6. Keep the previous two imports per source for rollback. Keep the raw file for the active import.

Provenance: every effective row names its origin import or override. Every import names the upstream reference, time, hash and schema version. Moving tags such as AniBridge `v3` and raw `master` URLs are not versions; the hash and the fetch time are.

Overrides:

- An override is keyed by AniDB coordinates and provider, never by an import row ID, so it survives every refresh.
- `replace` removes all imported segments in its scope and substitutes the payload. This matches the AniBridge `mappings.edits.yaml` rule ("removes any existing mappings between the specified source and target scopes and replaces them").
- `add` adds segments without removing any. `suppress` removes without adding. `pin` freezes the current effective rows for a scope against future imports.
- When an override is written, store a hash of the imported rows it shadows. After each import, recompute. If the hash changed, set `review_state='upstream_changed'` and keep applying the override. If the upstream rows now equal the payload, set `redundant` and offer to delete it.
- Overrides export to and import from a plain YAML file in the AniBridge edits shape, so a user can contribute fixes upstream.
- Overrides are evaluated last. The rebuild order is: ranked imports, derived rows, then overrides.

### 6.6 Worked examples

All dataset values below were read from the files downloaded on 2026-11-30.

**Bakemonogatari (AniDB 6327, TVDB 102261, TMDB 46195).** Anime-Lists: `defaulttvdbseason="1"`, specials `;1-13;2-14;3-15;` to season 1 and `;4-1;` to season 0. Rows: `R 1-12 → tvdb s1 1-12`; `S 1-3 → tvdb s1 13-15`; `S 4 → tvdb s0 1`. AniList has 5081 for the series. ani.zip agrees that `S1` is TVDB S01E13. An AniDB special is a regular episode at the provider, which is why `ep_type` belongs to the source side only.

**Koyomimonogatari (AniDB 11827).** Anime-Lists: `defaulttvdbseason="0" episodeoffset="20"`, same for TMDB. Row: `R 1-12 → tvdb s0 21-32`. Animap adds the twelve TVDB episode IDs (first is 5442151). For TMDB, Anime-Lists and AniBridge's AniDB edge say `21-32`, while AniBridge's AniList edge says `22-33`. Row: `R 1-12 → tmdb s0 21-32, confidence='conflict'`. Season 0 numbers are the least stable coordinates in any provider, so this is where `episode_xref` matters most.

**Owarimonogatari (AniDB 11350) and Owarimonogatari 2017 (AniDB 13033).** The first is simple: `R 1-12 → tvdb s4 1-12`, with Anime-Lists also sending AniDB other-episodes `O1` and `O2` (`401`, `402`) to s4e1, a many-to-one row `O 1-2 → s4 1-1, steps 2:1`. The second is a one-to-many case where three sources differ. AniDB lists two long regular episodes. TVDB season 5 lists seven. Anime-Lists maps the regular episodes to `0` and maps AniDB other-episodes `O2, O3, O5…O9` to s5e1 to e7. Animap maps regular 1 to s5e1 to e4 and regular 2 onward from e5. AniBridge has only `tmdb s5 1-2`. Kura rows from Animap's reading: `R 1 → s5 1-4, steps 1:4`; `R 2 → s5 5-7, steps 1:3`; from Anime-Lists: `O 2-3 → s5 1-2`, `O 5-9 → s5 3-7`. Both are valid and can coexist because they start from different AniDB episode types. A file named after either numbering resolves.

**Kizumonogatari (AniDB 8357).** One AniDB entry with three episodes, three AniList entries, three TMDB movies. Anime-Lists: `tmdbid="357786,362584,362585"`, and `;1-2;2-19;3-20;` to TVDB season 0. Rows: `R 1 → tmdb movie 357786`; `R 2 → 362584`; `R 3 → 362585`; `R 1 → tvdb s0 2`; `R 2 → tvdb s0 19`; `R 3 → tvdb s0 20`; `R 1 → anilist 9260 (entry)`, and one row each for the other two AniList IDs. AniBridge maps only episode 1 from the AniDB side, so this needs Anime-Lists or an override.

**Fate/stay night UBW (AniDB 9977 and 10760, TVDB 278626, TMDB 61415).** Split cour, plus a prologue. Anime-Lists for 9977: `;1-1;` to season 0 and `start="2" end="13" offset="-1"` to season 1. For 10760: `defaulttvdbseason="1" episodeoffset="12"`. Rows: `9977 R 1 → tvdb s0 1`; `9977 R 2-13 → tvdb s1 1-12`; `10760 R 1-13 → tvdb s1 13-25`; `10760 S 1 → tvdb s0 2`. TMDB disagrees between sources: Anime-Lists puts the second cour at TMDB s1 offset 12, AniBridge puts it at TMDB s2 1-13. Mark conflict until checked against TMDB. AniList 19603 and 20792 map one to one to the AniDB entries, but AniDB counts the prologue as episode 1 of 13 while MAL lists it separately (27821), so `9977 R 1 → mal 27821 (entry)` and `9977 R 2-13 → mal 22297 1-12`. The second MAL row is inferred from Animap's `mal_ids` and AniBridge's `mal:27821` edge, not stated by any dataset.

**Attack on Titan Final Season (AniDB 14977, 16177, 17303; TVDB 267440).** Three AniDB entries, one TVDB season. Anime-Lists: season 4 with offsets none, 16 and 28. Rows: `14977 R 1-16 → s4 1-16`; `16177 R 1-12 → s4 17-28`; `17303 R 1-2 → s4 29-30`. AniBridge sends the third entry to TMDB as `s0 36` for one episode and lists it as an IMDb movie, while MAL has two episodes. Sources split on whether the finale specials are two episodes, several split episodes or a movie. Kura keeps AniDB's two episodes as truth and treats the TMDB placement as a conflict.

**Naruto (AniDB 239, 220 episodes).** Anime-Lists: `defaulttvdbseason="a"` plus five season ranges. Rows: one `ordering='absolute'` row `R 1-220 → tvdb 78857 abs 1-220`, and five `aired` rows: `1-35 → s1 1-35`, `36-83 → s2 1-48`, `84-131 → s3 1-48`, `132-179 → s4 1-48`, `180-220 → s5 1-41`. A release named `Naruto.103…` resolves by AniDB number 103 directly, which is s3e20.

**Naruto Shippuden (AniDB 4880, 500 episodes).** Same pattern, but Anime-Lists gives separate `tmdbseason` rows where TMDB season boundaries differ from TVDB (TMDB seasons 10 to 13 and 17 to 20 have their own ranges). The model needs no change: TVDB and TMDB rows are independent. A batch named `(001-500)` is an `episode_range` and resolves through the absolute row.

**Boruto (AniDB 12661, 293 episodes).** `defaulttvdbseason="1"`, no mapping list. One row: `R 1-293 → s1 1-293`. The three series are separate AniDB entries, so a franchise-wide absolute number (for example 721 for Boruto 1) is not in any dataset. Kura can derive it from the AniDB sequel chain as `origin_kind='derived'`, used only as a parser fallback.

**Link Click (AniDB 16290, 16531, 19078, 19882; TVDB 402033).** Anime-Lists maps the four AniDB entries to TVDB seasons 1 to 4 by default season only. Animap marks all of these runs `default: true`, meaning nobody has stated the placement beyond the default, and supplies TVDB episode IDs. Rows have `state='default'`. Defence against renumbering: store `episode_xref` (AniDB episode ID to TVDB episode ID). When Kura refreshes TVDB metadata and an episode ID sits at a different season or number than the segment says, flag the anime as drifted, stop automatic renames for it, and prefer the episode-ID route. No evidence of past renumbering was found in the datasets themselves; the one related commit found in Anime-Lists is "Mapping for Shiguang Dailiren S2" from 2023-07-15.

**OVA-heavy: Rurouni Kenshin (TVDB 70863).** AniDB 90 is the TV series with `defaulttvdbseason="a"` and season ranges. AniDB 73 (Tsuioku-hen, 4 OVA episodes) is `defaulttvdbseason="0" episodeoffset="1"`: `R 1-4 → s0 2-5`. AniDB 195 (Seisou-hen): `;1-6;2-7;`, `R 1-2 → s0 6-7`. AniDB 422 (Requiem movie, three AniDB parts): `;1-1;2-1;3-1;`, `R 1-3 → s0 1-1, steps 3:1`, plus IMDb `tt0184872`. AniDB 8595 (Shin Kyoto-hen): season 0 offset 7 and `tmdbid="145675,210227"`, two TMDB movies. Several TV-series specials are mapped to `0`: `S 1-3 → absent`, `S 5-6 → absent`, while `S 4 → s3 33`. The 2023 remake (AniDB 17065, 18323) is a different TVDB series (413578). Every case uses the same segment row; only `state`, the steps and `kind` change.

## 7. Unresolved questions

1. TMDB truth for the conflicts found (UBW second cour as s1e13 to 25 or s2e1 to 13; Koyomimonogatari s0 21 to 32 or 22 to 33). Needs a TMDB key. The answer decides whether Anime-Lists or AniBridge ranks first for TMDB.
2. Licence position for Anime-Lists, which publishes none. Run-time download is common practice, but nothing grants it.
3. Whether Kura will be GPL-3.0. That alone decides whether habari can be imported.
4. TVDB v4 terms for an open-source project: prices and the open-source discount criteria are not on the public page.
5. AniList OAuth details, token lifetime, the documented rate limit and the API terms. The documentation refused automated fetches. Only the live `x-ratelimit-limit: 30` header is confirmed.
6. SeaDex terms of use, rate limits, and the full vocabulary of `tracker` and `tags`. Ask the maintainers before polling on a schedule.
7. ani.zip operator, terms and data licence. Query parameters other than `anidb_id` were not tested.
8. Whether Courmap returns. Its repository, API and data host were all unavailable.
9. Longevity of the `cedya77/anime-offline-database` continuation and of Animap. Both are under six months old with one maintainer each.
10. habari, anitogo and tanuki were not executed (no Go toolchain on the research host). The comparison for them rests on their test corpora and on anitopy's behaviour.
11. How far `seilent/seanime` feature branches diverge from upstream. Only the default branch and branch names were examined.
12. Whether AniDB episode IDs and TVDB episode IDs taken from Animap may be stored and redistributed in a Kura export, given ODbL share-alike and AniDB's CC BY-NC-SA licence.
13. A source for franchise-wide absolute numbering across separate AniDB entries. None of the datasets provides one; `erengy/anime-relations` (about 550 rules, MAL/Kitsu/AniList IDs) is the closest and would need an AniList → AniDB hop.
14. Jikan and the MAL API were not reached from the research host.
