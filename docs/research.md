# Research synthesis

This page states what the Phase 0 research concluded and where the evidence is. The evidence itself is in five reports, all dated 2026-11-30:

| Short name | File | Subject |
|---|---|---|
| Silo | [research/silo.md](research/silo.md) | Silo Media Server, its plugin SDK and existing plugins |
| AniDB | [research/anidb-identification.md](research/anidb-identification.md) | Identifying files against AniDB without reading them |
| Mappings | [research/mappings-and-parsing.md](research/mappings-and-parsing.md) | Mapping datasets, metadata sources, SeaDex, filename parsers |
| Acquisition | [research/acquisition-and-storage.md](research/acquisition-and-storage.md) | Decypharr, NZBDav, Altmount, debrid APIs, Torznab, Prowlarr |
| Prior art | [research/prior-art.md](research/prior-art.md) | Sonarr, Scryer, Seanime, Riven, Shokofin, quality models |

The research read source code and made a small number of live requests to public services. Nothing was tested against a running Silo, a private Decypharr instance, or the AniDB API. "Verified" below means verified in source, not in operation, unless it says otherwise.

## Verdicts on the five highest-risk assumptions

From specification section 25.

| # | Assumption | Verdict |
|---|---|---|
| 1 | Hashless AniDB file and episode identification | Viable with caveats |
| 2 | Complex cross-provider episode mappings | Viable with caveats |
| 3 | Decypharr and NZBDav file manifest availability | Viable with caveats |
| 4 | Silo's native plugin capabilities | Viable with caveats |
| 5 | Silo's ability to avoid scan-time remote media probing | Blocked today; a small upstream change unblocks it |

### 1. Hashless AniDB identification: viable with caveats

Decisive evidence:

- AniDB resolves a file record only by `fid`, by `size + ed2k`, or by anime + group + episode number. There is no lookup by size alone, CRC32, MD5 or SHA-1. (AniDB, section 1.1)
- The ED2K does not have to come from the local file. An index that downloads each torrent publishes per-file `ed2k` and exact size keyed by info hash. Two samples resolved to real AniDB file records with matching MD5, SHA-1, CRC32 and size. (AniDB, sections 2.4 and 2.6)
- The original AnimeTosho is frozen and its feed host no longer resolves. A successor serves the same JSON API. (AniDB, section 2.1)
- The chain "torrent H → file F with size S and ED2K E → AniDB record for (S, E)" assumes the debrid service serves the bytes of H. Kura never checks that. (AniDB, section 4.1)

Caveats:

- The successor index publishes no terms and no rate limits, and is run by one operator. Its own `aid`/`eid` are title-parse guesses; `anidb_fid` was null in every sample. (AniDB, sections 2.5 and 2.7)
- The AniDB check in the samples went through `files.ani.zip`, an unofficial mirror its client author calls "semi-private". The UDP `FILE size+ed2k` call was not made. (AniDB, section 2.6)
- AniDB UDP needs a registered client and a user account per install, and allows one packet every four seconds sustained. Whether AniDB accepts a client that submits hashes it did not compute is unanswered. (AniDB, section 1.5 and question 5)
- Torrents the index skipped (over about 25 GB), private releases and usenet posts from other uploaders have no index entry. (AniDB, sections 2.7 and 5)
- Two samples are not a coverage measurement. (AniDB, question 9)

Consequence for Kura: the tier-1 label is "verified by AniDB file record, hash from index" with `content_verified=false`, and Phase 1 does not depend on any external index. See [identification.md](identification.md).

### 2. Cross-provider episode mappings: viable with caveats

Decisive evidence:

- Anime-Lists expresses offsets, absolute ordering, one-to-many, many-to-one and explicit absence. Animap adds AniDB and TVDB episode IDs, an explicit "lands nowhere", and a flag for placements that rest only on a default. (Mappings, sections 2.2 and 2.6)
- One linear segment row with step sizes expresses every case found, including Naruto, Monogatari, split cours and films. (Mappings, sections 6.3 and 6.6)
- `internal/mapping` implements this and resolves the worked examples from the real files. Parsing, merging and indexing both files takes about 0.8 s and about 150 MB of live heap. (`internal/mapping/README.md`)

Caveats:

- The two datasets disagree on 2,051 ranges in the 2026-11-30 files: 1,923 on TVDB episodes and 128 on TMDB movies; on 2,148 in the 2026-12-07 files. (`internal/mapping/README.md`)
- No source is trustworthy alone for AniDB↔TMDB TV episodes. (Mappings, section 1)
- Anime-Lists has no licence and no episode IDs. Animap and the offline-database continuation are each a few months old with one maintainer. (Mappings, sections 2.2, 2.4, 2.6)
- Courmap was offline. Franchise-wide absolute numbering across separate AniDB entries is in no dataset. (Mappings, section 2.6 and question 13)

### 3. Decypharr and NZBDav manifests: viable with caveats

Decisive evidence:

- Decypharr gives per-file names and exact sizes without content reads, through `torrents/files`, `/api/browse`, SABnzbd `get_files`, and `readdir` + `stat` on the mount. (Acquisition, sections 1, 3 and 9)
- Mount `lookup`, `getattr` and `readdir` are served from Decypharr's local store, with no provider call and no content read. (Acquisition, section 4, "Stat cost")
- Decypharr's own symlinks point at `<mount>/__all__/<folder>/<basename>`, and `readlink` gives the playback path. (Acquisition, section 1, "Symlink layout")

Caveats:

- Decypharr's manifest has basenames only, is filtered by extension and size, and has unstable order. (Acquisition, section 1)
- There is no cache check over HTTP. The add is the check. (Acquisition, section 2)
- `rmdir` and `unlink` inside the mount delete the torrent at the provider. No backend counts references. (Acquisition, sections 4 and 5)
- NZBDav is unmaintained and has no `get_files`; its manifest is a WebDAV or mount listing. Support it only through the generic SABnzbd adapter. (Acquisition, section 6)
- The research describes Decypharr `v2.7.2`. The version of any deployed instance must be checked. (Acquisition, question 1)

### 4. Silo's plugin capabilities: viable with caveats

Decisive evidence:

- The SDK has `metadata_provider.v1`, `request_router.v1`, `watch_sync_provider.v1`, `scan_source.v1`, `event_consumer.v1` and others. (Silo, section 1)
- Local `.nfo` files and sidecar images are a built-in first-tier metadata source and need no plugin. (Silo, section 6)
- `POST /api/v2/scan` accepts a path and an admin API key. (Silo, section 5)

Caveats:

- AniDB is not an identity namespace anywhere in Silo. Deterministic item IDs exist only for TVDB, TMDB and IMDb. (Silo, section 4)
- Episode numbering comes from the file name. A provider cannot renumber files, and `EpisodeOrders` is restricted to `tvdb` and `tmdb`. (Silo, section 6)
- No capability supplies stream information. `media_analyzer.v1` returns intro and credits ranges only. (Silo, section 1)
- Requests and watch sync identify items by TMDB, TVDB and IMDb IDs only. (Silo, section 7)
- Plugins have no scan trigger through `RuntimeHost`; they call the admin HTTP API. (Silo, section 1)

Kura's owner further limits any Silo plugin to metadata-type capabilities. See [ADR 0008](adr/0008-silo-plugin-boundary-metadata-only.md).

### 5. Avoiding scan-time probing in Silo: blocked today

Decisive evidence:

- A scan opens only new or changed files. An unchanged file costs one `stat`. (Silo, section 2)
- For a new file Silo reads the first and last 64 KiB for OSHash and runs `ffprobe` with a two-minute timeout. No per-library or global switch skips this, and no plugin hook replaces it. (Silo, section 2)
- Silo already probes lazily at playback and on detail pages through `PlaybackProbeEnsurer`. A per-library "defer probe" flag would touch three call sites in `internal/scanner/scanner.go`. No upstream issue requests it yet. (Silo, section 2, "Smallest upstream change")

Consequence for Kura: Kura itself reads zero bytes, and says plainly that Silo reads a bounded amount per new file until the flag exists upstream. See [silo-integration.md](silo-integration.md#the-probing-gap).

## Where the lead's decisions depart from a research recommendation

The reports recommend designs. The lead's decisions are final. These are the differences.

| Research recommendation | Decision |
|---|---|
| Ship a Kura plugin with `scan_source.v1` that feeds changes from Kura's journal. (Silo, "Incremental updates") | No `scan_source.v1` plugin. Kura calls `POST /api/v2/scan`. Plugins are metadata-only. (ADR 0008) |
| "Kura probes each release itself before linking it" and a read cache in front of the mount. (Silo, "No scan-time probing") | Kura reads zero content. Bounded analysis is a later, explicit opt-in. (ADR 0005) |
| Store segments, cross-references and an effective table in SQL. (Mappings, section 6.2) | Raw files plus an in-memory index. SQL holds import metadata and overrides only. (ADR 0003) |
| "Verify required attributes by probe" before an upgrade switches. (Prior art, "Recommendations for Kura") | Verification in the default mode is manifest and `Lstat` size only. Attributes stay `declared` or `parsed` unless the user opts into analysis. |
| Consult `files.ani.zip` first when enabled, UDP as the authority. (AniDB, "Order of operations") | Planned order was the index by info hash, then AniDB UDP `FILE`, then heuristics, with the mirror out of the path. **Changed on 2026-12-01 by ADR 0023:** the mirror is asked first and AniDB only for what it lacks, which is the research's order without "UDP as the authority" for a hit. |
| Anime-Lists rank 1 for AniDB↔TVDB episodes and movies, the offline database rank 1 for entries, Animap second. (Mappings, section 6.4) | Followed until 2026-12-08. **Changed by ADR 0033:** Animap, now built from a maintained database checked against AniDB, TheTVDB and TMDB before each release, ranks first on every edge it covers; Anime-Lists keeps TMDB TV episodes and absolute numbering. A stated placement beats an inherited default. |

## Corrections between reports

- **SeaDex location.** Prior art used `releases.moe` from client code and could not reach it. Mappings confirmed it redirects to `seadex.moe` and read a live response. Use Mappings, section 4.
- **AnimeTosho endpoint.** Acquisition (section 8) and Prior art (Seanime) cite `feed.animetosho.org`. AniDB (section 2.1) shows that host no longer resolves, and documents the successor's fields. Use AniDB, section 2.
- **Offline database licence.** Prior art marks it unverified. Mappings reports ODbL-1.0 for the original and the continuation, with GitHub showing a custom licence file for the continuation.
- **Licence wording.** Mappings calls Kura "a permissive Go project" in one table heading. Kura is `AGPL-3.0-only`. The conclusion (do not import habari) is unchanged.
- **Path tags.** Shokofin writes `[Shoko Series=N]`, not `[shoko-series-N]`. (Prior art, "Correction to the brief")

## Licensing

"Run time" means the user's instance downloads the data; Kura does not redistribute it.

### Code

| Project | Licence | What Kura may do |
|---|---|---|
| Silo server | AGPL-3.0-or-later with a platform-library exception | Read for behaviour. A patch to Silo is under Silo's licence. |
| Silo plugin SDK | Apache-2.0 | Link from a plugin under any licence. |
| Silo TVDB metadata plugin | AGPL-3.0 | Reference. |
| Silo Shoko plugin, third-party plugin catalog | MIT | Reuse ideas and, with notice, code. |
| Decypharr, NZBDav, Altmount | MIT | Client only. Kura talks to their APIs. |
| Prowlarr | GPL-3.0 | Client only. No code. |
| Sonarr, Scryer, Seanime, habari, Riven (Python), seadexarr | GPL-3.0 | Ideas only. No import, no port. |
| riven-ts | No LICENSE file | Treat as unlicensed. Behavioural reference only. |
| Shoko Server, Shokofin, OfflineImporter | MIT | Ideas and interface shapes, with attribution if code is reused. |
| rank-torrent-name, PTT, go-ptt | MIT | Ideas. Not used. |
| anitomy, anitopy, anitogo, tanuki, anitomy-rs | MPL-2.0 | Not used. Anitomy's test data may inform corpus cases, with attribution. |
| transpondarr | Apache-2.0 | Ideas. |
| AnimeTosho (legacy) code | CC0 or public domain | Schemas and field descriptions may be reused. |
| AniBridge mappings | MIT | Not imported yet. |

### Data and services

| Source | Licence or terms | Kura's use |
|---|---|---|
| Anime-Lists | None published | Run time only. Never vendored. |
| Fribb anime-lists | None published | Not used. |
| anime-offline-database (original and continuation) | ODbL-1.0 | Planned, run time only. |
| Animap | Data ODbL-1.0; code Apache-2.0 | Run time only. |
| AniBridge mappings data | MIT | Planned as a third opinion. |
| Courmap | Data ODbL per its site | Not used. Offline on 2026-11-30. |
| anime-relations | CC0 | Candidate for franchise-wide numbering. |
| AniDB UDP and HTTP APIs | Registered client; rate limits; no bulk download | Planned, behind a user setting and the user's account. |
| AniDB data | Reported as CC BY-NC-SA (not confirmed on the AniDB site) | Fixtures are synthetic. |
| AniDB title dump | At most one download per day | Planned, with a manual-import fallback. |
| Anime Tosho NEW API | None published | Planned, optional, off by default. |
| AnimeTosho legacy data dump | "Share or use in any way you like"; AniDB-derived data withheld | Possible offline hash table. Not planned. |
| `files.ani.zip`, `api.ani.zip` | None found; unofficial | Not in the planned path. Optional enrichment at most. |
| SeaDex | None found | Planned, optional. Ask the maintainers before scheduled polling. |
| TRaSH Guides | MIT | Planned default group tiers, with the notice. |
| AniList API | Terms not re-read; live limit header showed 30 per minute | Planned (Phase 4). |
| TMDB API | Non-commercial with attribution; user's own key; no cache longer than six months | Season posters only, with the operator's own key, off without one ([ADR 0029](adr/0029-tmdb-season-posters.md)). |
| TVDB v4 API | Attribution required; open-source terms unclear | Do not embed a project key. |
| Nyaa | No API terms found | RSS only, if used. |

## Architectural lessons adopted

| Lesson | Source | Where it lands in Kura |
|---|---|---|
| Key files to episode identity, never to (season, episode). Upstream renumbering must not orphan files. | Prior art, Sonarr "Renumbering churn" | ADR 0002 |
| An AniList-first tool still ends up keying files by AniDB episode. | Prior art, Seanime "Identity" | ADR 0002 |
| Model AniDB episode types explicitly. Specials and creditless openings are items. | Prior art, "What Kura should do differently" | `domain.EpKind` |
| A human-readable title in an identifying path makes identity mutable. Fix the name at first projection. | Prior art, Shokofin "Stable identity" | ADR 0006 |
| Silo stores the link path, not the target. Retarget the same path to keep the row. | Silo, sections 3 and 4 | ADR 0006 |
| Sharing a TVDB ID across AniDB entries merges or conflicts Silo items. | Silo, section 4, "Cross-library merging" | ADR 0006 |
| Separate "who says so" from "what it says". Keep a provisional match and keep asking on a schedule that ends. | AniDB, section 3.7 | ADR 0007 |
| The parser reports numbers; a resolver with context decides their meaning. | Mappings, section 5.5 | ADR 0004 |
| Resolve a release name to `ok`, `ambiguous` or `unmatched`, never to a silent guess. | Mappings, section 2.6 (Courmap); Prior art, Scryer | ADR 0007 |
| An unmounted FUSE path looks exactly like a mass deletion. Require a healthy probe and two observations. | Acquisition, section 10 | `fsmeta.MountProbe`; [remote-storage.md](remote-storage.md) |
| Record intent before a side effect and identity after it. Remove only what you created, after re-checking identity. | Acquisition, section 10 | `internal/publish` journal and owned manifest |
| The durable store is the queue; leases are fenced; enqueue is idempotent. | Acquisition, section 10 | [architecture.md](architecture.md#job-system) |
| Two narrow interfaces: a job-level backend and a filesystem-level mount. Capabilities are data. | Acquisition, "Recommended adapter design" | ADR 0010 |
| Typed rejections separate from scoring; stored, explainable score contributions. | Prior art, Sonarr "Decision engine" and Scryer | Phase 4 quality model |
| Attribute provenance: confirmed, declared, parsed, inferred. | Prior art, "Confirmed versus inferred" | Phase 4 quality model |
| Derive lifecycle state from facts; keep the request lifecycle apart from the media lifecycle. | Prior art, Riven | [remote-storage.md](remote-storage.md#lifecycle-states) |
| Imported datasets are immutable per import; overrides are keyed by AniDB coordinates. | Mappings, section 6.5 | ADR 0003 |

## Unresolved questions

Consolidated from the five reports and de-duplicated. "Owner" is the phase that must answer the question before it ships.

### Identification and AniDB

| # | Question | Source | Owner |
|---|---|---|---|
| I1 | Will AniDB register a client for hashless lookup, and accept `ed2k` values the user did not compute? | AniDB q5 | Phase 4 |
| I2 | Current AniDB UDP and HTTP rules. The wiki was not read first-hand; the mirror dates from 2015. | AniDB q1 | Phase 4 |
| I3 | Does `FILE` by anime + group + episode return the first match or a list, and how are v2 and multiple resolutions told apart? | AniDB q2 | Phase 4 |
| I4 | Can a registered non-browser client still download the title dump? | AniDB q3 | Phase 1 (title search) |
| I5 | AniDB's data licence, and whether real excerpts may be used as fixtures. | AniDB q4; Mappings q12 | Phase 1 |
| I6 | Anime Tosho NEW: terms, limits, longevity, coverage. | AniDB q7, q9 | Phase 4 |
| I7 | `files.ani.zip` and `api.ani.zip`: operator, terms, completeness. | AniDB q6; Mappings q7 | Phase 4 |
| I8 | Which ED2K variant the index stores and AniDB expects for sizes that are a multiple of 9,728,000 bytes. | AniDB q12 | Phase 4 |
| I9 | Do debrid services ever alter files, so that "file F of torrent H" no longer holds? | AniDB q13 | Phase 4 |
| I10 | Is PAR2 MD5 extraction practical through a usenet mount? Are BitTorrent v2 roots common? | AniDB q11 | Phase 6 |
| I11 | Does the legacy AnimeTosho dump keep its AniDB columns? | AniDB q8 | Phase 6 |
| I12 | **Unresolved.** What are the terms for automated downloads from AniDB's image host, and what is its address? The research names no image host and no terms. Kura's poster download (`metadata.anidb_images`) is off by default for this reason, and the address in `internal/anidb` (`cdn.anidb.net/images/main/`) is from recollection, not from a document. | Found while building `internal/anidb`, 2026-11-30 | Before enabling by default |
| I13 | **Unresolved.** The parts of the UDP protocol and of the HTTP document format that the research document does not contain: `AUTH`, `LOGOUT` and `PING` replies, the `tag` parameter, the escaping, the "other episodes" syntax, the session timeout, the `ANIME` mask, and every element of the HTTP document except the episode list. `internal/anidb/README.md` lists them one by one. They were written from recollection and are untested. | Found while building `internal/anidb`, 2026-11-30 | First run of a registered client |
| I14 | **Unresolved.** How long an AniDB ban lasts, for either API. Kura waits 24 hours by its own choice. | AniDB section 1.5 gives another project's waits only | First ban, ideally never |

### Mappings and metadata

| # | Question | Source | Owner |
|---|---|---|---|
| M1 | TMDB truth for the known conflicts (UBW second cour; Koyomimonogatari). Decides the rank order for TMDB. | Mappings q1 | Phase 2 |
| M2 | Licence position for Anime-Lists and Fribb. | Mappings q2; Prior art q5 | Phase 1 |
| M3 | Longevity of Animap and the offline-database continuation. Whether Courmap returns. | Mappings q8, q9 | Ongoing |
| M4 | A source for franchise-wide absolute numbering across AniDB entries. | Mappings q13 | Phase 1 |
| M5 | TVDB v4 terms for an open-source project. | Mappings q4 | Phase 2 |
| M6 | AniList OAuth details, documented limit and terms. Partly settled on 2026-11-30 for unauthenticated reads; see "AniList and ani.zip" below. OAuth (list sync) is still open. | Mappings q5 | Phase 4 |
| M10 | ani.zip: who runs it, under what terms, with what limits, and where its data comes from. Nothing is published. See "AniList and ani.zip" below. | 2026-11-30 | Open |
| M11 | Shoko's default for `AutoGroupSeriesRelationExclusions`. Kura's default relation set assumes "same setting", "character" and "other" are excluded, from recollection. | 2026-11-30 | Open |
| M7 | SeaDex terms, limits, `tracker` and `tags` vocabulary; one-to-many between AniList and AniDB entries. | Mappings q6; Prior art q6, q7 | Phase 4 |
| M8 | How group tiers are maintained after the first import from TRaSH. | Prior art q10 | Phase 4 |
| M9 | May episode IDs taken from Animap be exported, given ODbL and AniDB's licence? | Mappings q12 | Phase 5 |

### Silo

| # | Question | Source | Owner |
|---|---|---|---|
| S1 | Does an NFO-only show with no TMDB, TVDB or IMDb ID reach a stable matched state without repeated refreshes? | Silo q1 | Phase 2 |
| S2 | Does a scan re-read a changed `.nfo` or image, or must Kura call `refresh-metadata`? From the source (read 2026-11-30): a rescan of a matched item compares the path, size and modification time of its sidecars and re-applies local data on a difference (`metadata/local_sidecar.go`, `CheckLocalSidecars`), after a first pass that only records a baseline. **Not tested live.** | Silo q2 | Phase 2 |
| S3 | With untagged shows, does a request ever show as "in library"? | Silo q3 | Phase 2 |
| S4 | Would tagging only the AniDB entry whose numbering equals TVDB season 1 be safe? | Silo q4 | Phase 2 |
| S5 | Does realtime monitoring follow leaf links into a FUSE mount, and does its vanished-file event skip the root check? | Silo q5 | Phase 2 |
| S6 | Does a hung FUSE target stall a scan? | Silo q6 | Phase 2 |
| S7 | Is the 10-second playback probe budget enough for a cold remote file? | Silo q7 | Phase 2 |
| S8 | Do unprobed rows display correctly? Decides whether "defer probe" is acceptable upstream. | Silo q8 | Phase 2 |
| S9 | Episode numbers above 999 in season 0, and one show per AniDB entry at scale, in first-party clients. | Silo q9 | Phase 2 |
| S10 | Is a custom `anidb` provider ID from a metadata plugin persisted and returned? | Silo q10 | Phase 2 |
| S11 | How does Silo present an anime film published as a one-episode show, multi-episode files, multi-part files and extras? | Prior art q3 | Phase 2 |
| S12 | How does `user_config_schema` reach a plugin? | Silo q12 | Phase 2 |

### Acquisition and storage

| # | Question | Source | Owner |
|---|---|---|---|
| A1 | Which Decypharr version a given deployment runs, and whether it matches `v2.7.2` behaviour. | Acquisition q1 | Phase 3 |
| A2 | `DELETE /api/browse/torrents/{id}`: info hash or folder name? | Acquisition q2 | Phase 3 |
| A3 | Is there a Decypharr sweep for library entries with no queue entry? | Acquisition q3 | Phase 3 |
| A4 | Can any provider call happen on `open` before the first `read`? Kura does neither, but Silo does. | Acquisition q4 | Phase 2 |
| A5 | Manifests for uncached torrents on providers other than Real-Debrid. | Acquisition q5 | Phase 3 |
| A6 | Do folder names differ between providers for the same hash? | Acquisition q6 | Phase 3 |
| A7 | What survives Prowlarr for each indexer: info hash, magnet, NZB link, `guid`. | Acquisition q9, q10 | Phase 3 |
| A8 | Altmount history delete and the delete guard; NZBDav JSON casing. | Acquisition q11, q12 | Phase 3 |
| A9 | Is Decypharr's per-entry `callbackUrl` ever called? | Acquisition q13 | Phase 3 |
| A10 | Release identity on usenet for blocklisting and SeaDex matching. | Prior art q11 | Phase 3 |
| A11 | Per-file selection per provider, and whether a subset changes cache status. | Prior art q9 | Phase 6 |
| A12 | TorBox and Premiumize API details; Real-Debrid `instantAvailability`. | Acquisition q7, q8 | Phase 6 |

### AniList and ani.zip

Added on 2026-11-30, when both became metadata sources. These are notes by the implementer, not a research report: nothing here was fetched from the services' sites during the session, and the statements about terms are from recollection unless marked otherwise. **Read the current terms before relying on them.**

**AniList** (`https://graphql.anilist.co`).

- An official, documented, public GraphQL API. Reading public data needs no authentication.
- Rate limit: the documentation states 90 requests a minute, and has for some time stated that the limit is lowered to 30 while the API is in a degraded state; a `429` carries `Retry-After` and the replies carry `X-RateLimit-Limit` and `X-RateLimit-Remaining` (recollection). Kura stays at 20 a minute, 1.5 s apart, and batches up to 50 anime in a request.
- Terms (recollection of the API terms of use): free for non-commercial use; no mass collection or redistribution of the data as a competing service; attribution appreciated. Kura caches what it asks for, for the library's anime and their relations only, and republishes nothing. Whether writing AniList's description text into NFO files on the owner's own disk needs attribution is not settled; the provenance is recorded per field (`metadata_sources`).
- Seen in the one live run (six anime, 42 records): the query in `internal/anilist` is accepted as written; one AniDB anime can be tied to several AniList records (the television series plus specials: aid 239 to 20, 594 and 761), in which case Kura takes the record that started first for the show's facts and all of them for relations; `Naruto` to `Naruto: Shippuuden` to `Boruto` is a chain of `SEQUEL`/`PREQUEL` edges; covers and banners are on `s4.anilist.co`.

**ani.zip** (`https://api.ani.zip`).

- A community service that answers `GET /mappings?anidb_id=N` (and other ID kinds) with a JSON object: `titles`, `episodes` keyed by AniDB episode label, `images`, `mappings` (IDs at other databases). It is widely used by anime clients.
- **It publishes no documentation, no terms of use and no rate limit** that the implementer knows of, and names no operator to ask. Its episode data appears to join AniDB's episode list with TheTVDB's titles, overviews and stills; the licences of those sources apply to the data whatever ani.zip says, and were not examined.
- For that reason it is one setting (`metadata.anizip.enabled`), asked once a second at most, cached for a week, and nothing depends on it. If its use is not acceptable for a deployment, switch it off; AniDB's HTTP API (with a registered client) supplies episode titles and air dates instead, without overviews or stills.
- Seen in the one live run (six anime): the reply shape `internal/anizip` expects; every image URL was on `artworks.thetvdb.com`; `mappings.anilist_id` was present.

**Images.** AniList's and TheTVDB's image hosts were asked for 29 files in the live run. Their terms for automated downloads were not examined. Kura downloads each file once, for library anime only, and serves it to nobody but the owner's own media server and interface.

### TMDB

Added on 2026-12-05, when TMDB became the source of season posters ([ADR 0029](adr/0029-tmdb-season-posters.md)). Read from TMDB's developer documentation and terms on that day; **the client was never run against TMDB**, and no reply for a real series was seen.

- **Authentication** (developer.themoviedb.org/docs/authentication-application): API v3 takes either the `api_key` query parameter or the API read access token as `Authorization: Bearer`; the page says both "provide the same level of access". A bad key is HTTP 401, code 7 (developer.themoviedb.org/docs/errors).
- **Series record** (developer.themoviedb.org/reference/tv-series-details): `GET /3/tv/{series_id}` has `poster_path`, `backdrop_path` and `seasons`, whose elements have `air_date`, `episode_count`, `id`, `name`, `overview`, `poster_path`, `season_number` and `vote_average`. The documented example has season 0, named "Specials".
- **Not found**: the error table lists HTTP 404 with code 6 ("Invalid id") and code 34 ("The resource you requested could not be found"); which one an unknown series gets is not stated. Kura reads the status only.
- **Images** (developer.themoviedb.org/docs/image-basics, /reference/configuration-details): `https://image.tmdb.org/t/p/{size}{file_path}`; poster sizes in the example configuration are `w92` to `w780` and `original`. Logos may be SVG; Kura reads no logo from TMDB.
- **Rate limit** (developer.themoviedb.org/docs/rate-limiting): the old 40 per 10 seconds was removed on 2019-12-16; the upper limit is "somewhere in the 40 requests per second range" and may change; a 429 is to be respected.
- **Terms** (themoviedb.org/api-terms-of-use): no commercial use without a written agreement; the TMDB logo and the notice that the product "uses TMDB and the TMDB APIs but is not endorsed, certified, or otherwise approved by TMDB" are to be shown; no cache of any information for longer than six months, and a purge on termination; TMDB is not to be used as an image host for other material. Kura shows the shorter notice TMDB's attribution page uses ("This product uses the TMDB API but is not endorsed or certified by TMDB."); it does not show the TMDB logo, which the terms ask for and which is not settled.

### Closed by decision

| Question | Answer |
|---|---|
| Will Kura be GPL-3.0, and can it import habari? (Mappings q3; Prior art q4) | `AGPL-3.0-only`. No GPL code. Own parser. (ADRs 0004, 0009) |
| Does Silo identify items by path, tags or provider IDs? (Prior art q2) | By the link path for file rows, and by TVDB, TMDB or IMDb anchors for deterministic IDs. (Silo, sections 3 and 4) |
| Would upstream accept a `catalog_source`-style capability? (Silo q11) | Not pursued. It is outside the metadata-only boundary. (ADR 0008) |
| Origin of `FIX_ANIME_SEASON_SEARCH`. (Prior art q1) | Unknown and not needed. |
