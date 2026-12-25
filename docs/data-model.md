# Data model

This page maps every entity in specification section 5 to where it lives, explains the segment model that carries episode mappings, and describes provisional identities and overrides.

**Source of truth for the schema** is `internal/store/migrations/` (`0001` to `0006` on 2026-11-30: the initial schema, the append-only event triggers, accounts, source findings, event retention, and the provisional episode count). Table and column names below were first read from `0001_init.sql` on 2026-11-30, while that package was still being written, and were updated the same day for `0004` to `0006`. If this page and the migrations disagree, the migrations are right and this page needs fixing.

## Core ideas

- **AniDB coordinates are identity.** An episode is `(aid, kind, number)`: `domain.EpisodeRef`. `kind` is one of AniDB's six episode types: `R` regular, `S` special, `C` credit, `T` trailer, `P` parody, `O` other. Each type is numbered separately. The label is `7`, `S2`, `C1`.
- **The AniDB eid is an attribute.** It may be unknown when an episode row is created and arrive later.
- **Seasons exist only in presentations.** No table keys a file by season and episode number.
- **Films are anime entries.** A film is an AniDB anime with one or more regular episodes. There is no second model.
- **Five separate things**: episode identity, release, physical file, storage location, presentation. Changing one does not rewrite another.

## Entity map

"In memory, derived" means the data is rebuilt at start-up from raw dataset files and is not stored in SQL (ADR 0003).

| Specification entity | Where it lives | Notes |
|---|---|---|
| Franchise | Derived; `franchise_overrides` | A connected component over relations: AniDB's (`anidb_relations`) where Kura has them, otherwise AniList's (read from `anilist_media`), of the types in `metadata.franchise_relations`, with the manual overrides applied last. It is a presentation concern; no file is keyed to a franchise, and it matters only until an anime is placed in a show. See `internal/library/README.md`, "Franchise". |
| Presentation show | `presentation_shows` | Since 2026-11-30 (`0009_franchise_metadata.sql`). One show of a franchise presentation: `folder_name`, `title`, `year`. Written at the show's first publish; a plan never changes a row. `UNIQUE (presentation_id, folder_name)`. Since `0016_show_ids_and_key_scopes.sql` also `show_id_mode` (the show's own mode, empty when it follows `presentations.show_id_mode`) and `synthetic_imdb` (the show's synthetic IMDb ID, written once, unique). Since `0020_season_order.sql` also `season_order` (`release`, the default: plans keep the show in the order of release; `manual`: an order a person set) and `reordered_at` (when a plan last renumbered it, `''` when none did); `presentations.season_order` is `release` (default) or `frozen` ([ADR 0026](adr/0026-season-order-follows-release-date.md)). |
| Presentation season | `presentation_seasons` | The placement of one anime in a franchise presentation: `show_id`, `season`, `title` (the title its file names carry), `manual` (a person placed it). `PRIMARY KEY (presentation_id, anime_id)`, `UNIQUE (show_id, season)`. The show and the title are assigned once and changed only by the explicit actions rename and place ([ADR 0015](adr/0015-franchise-presentation-and-frozen-names.md)); `season` is also changed by a plan that puts a show in season order `release` into the order of release, and by the season-order and renumber actions ([ADR 0026](adr/0026-season-order-follows-release-date.md)). |
| AniList record | `anilist_media` | One AniList media object as the GraphQL API returned it (JSON `body`), by AniList ID, with `fetched_at`; `not_found = 1` for an ID AniList does not know. A cache of requests, and the source of show metadata and relations when AniDB is not configured. It holds records of anime the library does not have: the franchise walk fetches them. |
| ani.zip reply | `anizip_cache` | The reply for one AniDB anime (JSON `body`), with `fetched_at` and `finished`. The source of episode titles, air dates, overviews and stills when AniDB is not configured. |
| TMDB series | `tmdb_series` | One TMDB series record (JSON `body`, the reply of `GET /3/tv/{id}`) or `not_found`, with `fetched_at`. Read for season and specials posters only; used for 30 days, deleted by the prune job after 180 (migration `0024`, ADR 0029). The key is not here: it is sealed in the `tmdb` setting. |
| Metadata state | `metadata_state` | Per AniDB anime: the AniList IDs it is tied to and where that came from (`animap`, or `ani.zip` when the datasets have no link), when it was last refreshed, when it is due (`next_at`: for an airing anime a day, or two hours after its next known episode airs when that is sooner and at least twelve hours away; a month for a finished one; six hours after a failure), and a hash of what its sidecars are rendered from. |
| Image | `metadata_images`; files under `<data dir>/images` | One row per image URL: `kind` (`poster`, `banner`, `fanart`, `thumb`), `state` (`pending`, `ok`, `failed`, `refused`), extension and size. The file is named after the SHA-256 of the URL. The published tree holds copies. |
| Anime entry | `anime` | Stable internal `id`. `anidb_aid` is unique and may be NULL only when `provisional = 1`. `folder_name` is assigned once, at first publish. `episode_count` is what a person stated for a provisional anime, NULL otherwise. |
| Anime titles | `anime_titles` for library anime; in memory for all others | The index holds titles for every anime in the datasets, for matching. Rows are written only for anime the library contains. |
| Episode | `episodes` | Stable internal `id`. Unique on `(anime_id, kind, number)`. `anidb_eid` is nullable and unique when set. |
| External provider identifier | `anime_links` for library anime; in memory, derived, for all others | `provider`, `obj_kind`, `external_id`, and `source` (which dataset said so). The index answers lookups for anime not yet in the library. |
| Episode mapping | In memory, derived | `domain.Segment` rows built by `mapping.Merge` from the active dataset files. SQL would duplicate about 17,000 anime of third-party data that changes weekly and that the application reads as a whole. |
| Manual mapping override | `mapping_overrides` | Keyed by AniDB coordinates and provider. Applied last by `Merge`. See below. |
| Anime relationship | `anidb_relations`, `franchise_overrides` | Since 2026-11-30. One row per relation as an anime's own AniDB record states it (`aid`, `related_aid`, `type`), filled from the HTTP API. The **franchise ID** is derived, not stored: the lowest AniDB ID in the connected component over the relation types sequel, prequel, parent story, side story, summary, full story, alternative version and alternative setting, read in both directions; `franchise_overrides` puts one anime into a franchise by hand. Nothing is presented by franchise yet. AniList relation data is not read. |
| AniDB anime metadata | `anidb_anime`, `anidb_titles` | Type, episode count, dates, description, picture name, ratings and tags of one anime, and its titles by language and type. Provenance in `source` (`anidb-http`) and `fetched_at`; `content_hash` tells a refresh that changed nothing from one that did. Separate from `anime` and `anime_titles`, which hold what the library uses and are filled from datasets first. |
| AniDB episode metadata | `anidb_episodes`, `anidb_episode_titles` | Per AniDB episode ID: the coordinates, length in minutes, air date, summary, and titles by language. A refresh also writes `episodes.anidb_eid`, `title` (English), `title_romaji` and `title_native` of the library's own episode rows. |
| AniDB file lookup | `anidb_file_lookups` | One row per `(ED2K, exact size)` an index supplied for a file Kura holds. `pending`, `found` (with the file record and the episodes it maps to), `not_found` (asked again at `next_attempt_at`), `no_record` (the end of the schedule). A `found` row is what the identifier reads to make a claim `verified`; `source` says who supplied its record (`anizip-files` or `anidb-udp`). Since migration `0018` the row also holds ani.zip's side of the lookup, which is asked first: `anizip_state` (`pending`, `found`, `not_found`, `no_record`, `mismatch`, `unresolved`), `anizip_attempts`, `anizip_next_attempt_at`, the kept `anizip_record` and `anizip_note` (why a record was not a match, or which episode ID did not translate). The states above are then AniDB's side. |
| AniDB request state | `anidb_state`, `anidb_http_cache` | The limiter state per channel (last request, used today, back-off), and the gzip-compressed raw reply per anime with its fetch time. Not part of the library's state: they record requests. |
| Release | `media_assets.release` (JSON) for a file; `acquisitions.candidates` (JSON) for what an acquisition may use | The parsed release attributes of a file. An acquired asset also carries `info_hash`, `acquisition_id`, `quality_score` (NULL when never scored) and `ident_hints` (the search context, manifest evidence and release attributes to use again at re-identification). There is no separate `releases` table: the acquisition is what the files of one batch share. |
| Media asset | `media_assets` | One row per content file: `(storage_root_id, rel_path)`, `size`, `mtime`, `state`. `unreferenced` (migration `0010`, 2026-12-01) is 1 when no library link points at the file any more and Kura did not acquire it; see [remote-storage.md](remote-storage.md), "Assets of an imported library". `rel_path` is the path of the content itself, never of a link to it. |
| Media-to-episode association | `asset_episodes` | `(asset_id, episode_id)` with `percent_start` and `percent_end`, and the identification that created it. Several rows for a multi-episode file; partial ranges for a part of an episode. For a `verified` claim the range is AniDB's: 0 to 100 for a whole episode, 0 to N for a file AniDB says covers N percent of it. AniDB gives no position, so the start is always 0 and means "unknown". |
| Storage backend | `storage_roots` with `kind = 'mount'` | A mount root with its probe settings (`sentinel`, `allow_same_device`). |
| Acquisition backend | `backends` (`0007_acquisition.sql`) | A download client instance: kind, base URL, username, `secret` (in clear; never returned), the one `category`, `download_dir` (where finished jobs appear, as Kura sees the path), `uncached`, priority. |
| Indexer | `indexers` | Kind (`prowlarr`, `torznab`, `newznab`), base URL, `api_key` (in clear; never returned), categories, rate, and the outcome of its last RSS read. |
| Storage location | `media_assets` (root and relative path), and `asset_sources` | `asset_sources` records every library link through which an asset was found: the link path, and the link target exactly as written. One asset can have several. |
| Source finding | `asset_source_findings` | A statement about one library link while the asset's identity is settled. `kind` is `wrong_link` today: the link points at the file under another episode. `claimed` is the episode set the link's name resolves to, `actual` the set the file is, both as JSON lists of `{aid, kind, number}`. `detected_at` and `resolved_at`; rows are resolved, never deleted, and at most one is open per link and kind. See [identification.md](identification.md#wrong-identity-and-wrong-library-link). |
| Path namespace | `storage_roots.path` and `storage_roots.media_path` | The same root as Kura sees it and as the media server sees it. See [deployment.md](deployment.md#path-namespaces). |
| Acquisition | `acquisitions`, `acquisition_episodes`, `acquisition_history` | One release Kura is getting or has got. `state` is the lifecycle ([acquisition.md](acquisition.md#lifecycle)); `ownership` is `managed` or `external`; `candidates` is the ordered list of releases it may use, with their payloads (never returned by the API) and decisions; `import_step` records how far the import came. `acquisition_episodes` are the episodes it was made for: a unique index over `(anidb_aid, kind, number)` where `in_flight = 1` is what stops two grabs for one episode. `acquisition_history` is append-only, one row per transition with its cause. A unique index allows one live acquisition per info hash. Reference counts are not stored: they are computed from `published_links`, `asset_episodes` and `acquisitions` when something may be retired. |
| Blocklist | `blocklist` | `key` (`btih:<hash>` or `guid:<indexer>:<guid>`), reason, optional expiry. |
| Backend audit | `backend_audit` | Append-only. Every cancel, forget or remove asked of a backend: a `requested` row before the call, an outcome row after. |
| Quality profile | `quality_profiles` | A name and a JSON `document` with `schema_version`. See [quality.md](quality.md#the-profile-document). |
| Monitoring configuration | `monitors` | One per AniDB anime, keyed by `anidb_aid` and not by the anime row, so an anime can be monitored before anything of it is in the library. `mode`, `profile_id`, `episodes` (for mode `selected`), `baseline` (the episode counts when it was created, for mode `future`), and the outcome of the last search. |
| Library presentation | `presentations`, with `published_links`, `published_files`, `published_dirs` and `publish_journal` | A presentation is a root path, a mode and naming options. The `published_*` tables are the publisher's owned manifest. `mode` is `franchise` or `anidb`; a franchise presentation also has `presentation_shows` and `presentation_seasons` (above). |
| Metadata provenance | `dataset_imports`; `source` columns; in-memory `Segment.Source` and merge confidence | Every dataset file is recorded with its SHA-256, upstream reference, fetch time and row counts. Every effective mapping row names its source. |
| Identification evidence | `identification_evidence` | One row per piece of evidence: `kind`, `provenance`, `verdict` (`supports`, `conflicts`, `neutral`), `weight`, `detail`, `candidates`. |
| Identification result (claim) | `identifications` | `status`, `tier`, `confidence`, `manual`, `content_verified`, `current`, `superseded_by`. One current row per asset; history is kept. |
| Manual override | `identifications` with `manual = 1`; `mapping_overrides`; `match_rules` | Three kinds: a decision about one file, a correction to a mapping, and a remembered rule. |
| Synchronization event | `events` | Append-only. Media-server sync requests are `notify_media_server` jobs; their outcomes are events. Old events are deleted by retention, and only through the mark in `events_retention` (one row, `prune_before_id`): a `DELETE` of an event at or above the mark is refused by trigger, and the mark only rises. |
| Background job | `jobs` | See [architecture.md](architecture.md#job-system). A `notify_media_server` row is also the durable pending batch of changed directories, with `run_after` as its debounce; a directory the media server accepted moves from the payload's `dirs` to its `accepted` at once, so a retry sends only what is left. Finished jobs are deleted by retention (`retention.jobs_days`), except the newest job of each recurring key. |
| I/O observation | `io_counters` | Per storage root and job: metadata call counts, errors, timeouts, latency, and `content_opens` and `content_bytes_read`. Read only as totals per root. Retention folds the rows of deleted jobs into one row per root with the same sums; `snapshots` (`0028_io_counter_snapshots.sql`) is the number of scans a row stands for. |
| Settings | `settings` | Key and JSON value. The media-server configuration is one value under `media_server` and holds that server's API key. |
| User | `users` | The administrator created by first-run setup. `password_hash` is an argon2id PHC string. (`0003_auth.sql`) |
| Session | `sessions` | A login. `token_hash` is the SHA-256 of the cookie's random value; `expires_at` is the absolute end, and `last_seen_at` drives the idle timeout. |
| API key | `api_keys` | `key_hash` is the SHA-256 of the key; `prefix` is its first characters, for telling keys apart; `revoked_at` ends it. `scopes` (since `0016`) is a JSON list; empty means no limits. `user_id` may be NULL since `0017`: a system key, made by `kura apikey create` and owned by no user. |

Two constraints in the schema enforce design rules directly:

- `identifications.content_verified` has `CHECK (content_verified = 0)`. Kura never reads content, so nothing in this schema version can claim it did.
- `identifications` has `CHECK (status <> 'auto' OR tier <> 'weak')`. A weak claim is never applied automatically.

### Added on 2026-12-03 (migration `0023`)

- `acquisitions.nzb_files`: the files the NZB of a usenet acquisition names, as a JSON array of `{"name", "size", "index"}` in the order of the NZB's `<file>` elements (usually the posting order). `index` is the element's position among all of them, from 0, counting files whose subject quotes no name, which are left out. `'[]'` when Kura did not read the NZB: a torrent, a usenet release submitted by its link, an acquisition from before 0023. It describes the candidate that was submitted. The NZB's link is never stored here. [acquisition.md](acquisition.md#usenet-grabs-and-obfuscated-packs).
- `acquisitions.nzb_obfuscated`: 1 when that NZB is an obfuscated pack (two or more video files with scrambled names).
- `acquisitions.last_resort`: 1 when every other candidate failed and the acquisition went back to an obfuscated pack it had passed over (`search.obfuscated_packs` = `avoid`). A retry clears it.

### Added on 2026-12-01 (migration `0019`)

| Entity | Table | Notes |
|---|---|---|
| Arr source | `arr_sources` | A Sonarr instance a quality profile can take its scoring from: `name` (unique), `kind` (`sonarr`, by a `CHECK`), `base_url`, `api_key` (sealed, use `arr.api_key`), `profile` (the instance's profile a sync takes when it names none). |
| Arr link | `quality_profile_arr` | One row per Kura profile that is synced: `profile_id` (primary key, deleted with the profile), `source_id`, `arr_profile`, and how the last sync went: `last_attempt_at`, `last_success_at`, `last_changed_at`, `last_error`. The copy itself is the `arr` section of the profile's document, so a profile keeps scoring when the link or the instance is gone. |

### Added on 2026-12-01 (migration `0011`)

- `storage_roots.kind` gains `reference`: a library another tool owns, which Kura only lists.
- `reference_entries (storage_root_id, anidb_aid, show_folder, season_folder, first_seen_at)`: one row per AniDB anime and folder seen in a reference root. A scan inserts what is new and deletes what is gone.
- `ownership_conflicts (anime_id, anidb_aid, storage_root_id, show_folder, season_folder, via_aid, relation, detected_at)`: derived state, one row per library anime that is, or shares a franchise with, an anime in a reference root.
- No new table for secrets: sealed values replace the plaintext in the columns that held it, and the wrapped data key is the `settings` row `secrets.data_key`.
- A candidate in `acquisitions.candidates` gains `outcome`; its `magnet` and `download_url` are sealed.

### Added on 2026-12-01 (migrations `0012` to `0015`)

- `webhooks (name, url, url_host, secret, recipient, options, format, enabled, kinds, since_event_id)`: an outbound webhook or push service (`format`: `generic`, `discord`, `ntfy`, `gotify`, `pushover`, `telegram`, `apprise`; migration `0021`). `url`, `secret` and `recipient` are sealed; `options` is a JSON object of settings that are not secret (`priority`); `url_host` is the host in clear for display; `kinds` is a JSON list (empty means every kind); events up to `since_event_id` are not this webhook's.
- `webhook_deliveries`: one row per message and webhook, with the first and last event it stands for, its `count`, the `data` as sent, `status` (`pending`, `delivered`, `failed`), attempts, the last HTTP status and error, the end of its coalescing window and its next attempt. Deleted with its webhook, and pruned with the events. The reader's cursor is the `settings` row `webhooks.cursor`.
- `anilist_entries (media_id, list, status, progress, title, …, aids, mapped_by)`: the connected account's lists as last read, one row per anime and list; `aids` is the AniDB mapping, empty when none is known.
- `anilist_rule_monitors (monitor_id, anidb_aid, media_id, list, created_at, stopped_at)`: the monitors a list rule (or `anilist.auto_monitor_sequels`, list `auto:sequel`) created. Only these can be switched off by a sync. The account itself (client ID, sealed client secret and token, rules, last sync) is the `settings` row `anilist`.
- `monitors.origin`, `monitors.origin_ref` (migration `0021`): where a monitor came from. `''` is a person (and every monitor made before 0021); `sonarr_compat` a request through the Sonarr-compatible API, with `origin_ref` `tvdb:<id>`; `sonarr_import` an import from a Sonarr instance, with `sonarr:<source>:<series id>`. The Sonarr-compatible API switches off and deletes only its own.
- `sonarr_compat_tags (label, created_at)`: tags a client of the Sonarr-compatible API created; they change nothing in Kura.
- `identifications.origins`: a JSON list of the long strings the identification's evidence refers to (a link path, the release name). `identification_evidence.provenance` holds `<scheme>:` and a reference (the unit separator 0x1F and an index) where it named one; `importer.ExpandProvenance` joins them. Rows from before hold the full text and `[]`.
- `media_assets.release` and `asset_sources.parsed` hold a compact parse: no field that is empty, and no `raw` when it equals the row's own path (`parse.Result.Compact`, `parse.Expand`). Rows from before hold the full rendering and read the same.
- Indexes: `identifications_status` is now `(status, reason, tier) WHERE current = 1`; `published_links_target (target)` is new.

## The segment model

A mapping between AniDB and another provider is stored as **segments**, not as episode pairs. A `domain.Segment` is one linear run from AniDB episodes `SrcStart..SrcEnd` of one kind to a provider object.

| Field | Meaning |
|---|---|
| `AID`, `Kind`, `SrcStart`, `SrcEnd` | The AniDB side. `SrcEnd = 0` is open ended. |
| `Provider`, `ObjKind`, `ExternalID` | The target object: `tvdb` series, `tmdb` movie, `anilist` anime. `ExternalID` may differ from the anime's main link when a special is filed under another series. |
| `Ordering` | `aired`, `absolute` or `entry`. |
| `Season`, `HasSeason` | Meaningful only for `aired`. |
| `TgtStart`, `TgtEnd` | The provider side. |
| `SrcPerStep`, `TgtPerStep` | One step consumes this many AniDB episodes and this many provider episodes. `1:1` is usual. |
| `State` | `mapped`, `absent` (the provider is known not to have these episodes) or `default` (the placement rests only on an inherited default). |
| `ProviderEpisodeIDs` | The provider's own episode IDs for the target range, when a dataset supplies them. |
| `Source`, `Note` | Provenance. |

Design rules (`research/mappings-and-parsing.md`, section 6.1):

1. AniDB is the coordinate system. Every segment starts at an AniDB anime, kind and number range.
2. "Not present at this provider" is a stored fact (`absent`), distinct from "unknown" (no segment).
3. Reverse lookup is a query over the same segments. It can return several AniDB episodes, which is correct for many-to-one and is shown, not collapsed.
4. The episode kind belongs to the AniDB side only. An AniDB special can be a regular episode at the provider.

### Worked examples

These are produced by `internal/mapping` from the real files (see its README). Notation: `kind range → target`.

**Naruto: absolute ordering.** AniDB 239, TVDB 78857, Anime-Lists `defaulttvdbseason="a"`.

| Segment | State |
|---|---|
| `R 1-open → absolute 1-open` | default |
| `R 1-35 → s1 1-35` | mapped |
| `R 36-83 → s2 1-48` | mapped |
| `R 84-131 → s3 1-48` | mapped |
| `R 132-179 → s4 1-48` | mapped |
| `R 180-220 → s5 1-41` | mapped |

`R103` is absolute 103 and S03E20 at once. A release named `Naruto.103…` resolves by the AniDB number directly. A Sonarr path `Season 03/… S03E20` resolves through the `s3` segment. Both readings land on the same `EpisodeRef`, which is what lets Kura cross-check them.

**Monogatari: one-to-many.** Nekomonogatari (Kuro), AniDB 9453, Anime-Lists text `;1-3+4+5+6;2-3;3-4;4-5;5-6;`.

| Segment | Steps |
|---|---|
| `R 1 → s0 3-6` | `1:4` |
| `R 2-5 → s0 3-6` | `1:1` |

TVDB S00E04 is the second of four parts of `R1` and also all of `R3`. `FromProvider` returns both matches, with `PartIndex` and `PartCount` on the first. This is a dataset oddity that Kura reports as it is; a file named with that TVDB number is ambiguous and goes to review.

The many-to-one shape is the same model with the steps reversed: Rurouni Kenshin Requiem, AniDB 422, `;1-1;2-1;3-1;` becomes `R 1-3 → s0 1-1` with steps `3:1`.

**Split cour.** Fate/stay night UBW, AniDB 9977 and 10760, one TVDB season.

| Segment | State |
|---|---|
| `9977 R 1 → s0 1` | mapped |
| `9977 R 2-13 → s1 1-12` | mapped |
| `10760 R 1-open → s1 13-open` | default, offset 12 |
| `10760 S 1 → s0 2` | mapped |

Two AniDB entries share TVDB season 1. In Kura they are two shows, each numbered from 1. An open-ended default runs past the end of its anime; the resolver uses `AnimeRecord.Last` (from Animap) to drop a match that lies on such a tail when another match does not.

**Movie.** Mardock Scramble, AniDB 7439, Anime-Lists marker `movie` with three TMDB IDs.

| Segment |
|---|
| `R 1 → tmdb movie 73529` |
| `R 2 → tmdb movie 73530` |
| `R 3 → tmdb movie 122662` |

`ObjKind = "movie"` maps every source episode to one fixed target. The anime entry is an ordinary AniDB entry with three regular episodes. Reading several IDs by position is a convention the file does not state; see the README's known gaps.

**Absent.** Anime-Lists text `;1-0;2-0;3-0;` under `anidbseason="0"` becomes `S 1-3 absent`. `ToProvider` returns one target with `State = "absent"` and no episodes. Without a segment at all, the answer is "unknown". The two are different: "absent" lets Kura say "TVDB does not have this special", and "unknown" does not.

More cases (Koyomimonogatari, Owarimonogatari, Kizumonogatari, Attack on Titan Final Season, Link Click, the Rurouni Kenshin OVAs) are in `research/mappings-and-parsing.md`, section 6.6.

### Authority and confidence

`mapping.Merge` cuts segments at every boundary and compares what each source says per range.

| Confidence | When |
|---|---|
| `verified` | The segment comes from a user override. |
| `agreed` | Two or more sources give the same coordinates and at least one states them outright. |
| `single` | One source, stated outright. |
| `default` | Every source that speaks rests on an inherited default. |
| `conflict` | Sources differ. The winner by rank is kept; each differing row is listed beside it. |
| `derived` | Computed by `FromAbsolute`. Never stored. |

For AniDB↔TVDB episodes, movies and AniList entries, Animap is rank 1 and Anime-Lists rank 2; for TMDB TV episodes and absolute numbering, which Animap does not carry, Anime-Lists is rank 1 (ADR 0033). The full table is in the `internal/mapping` README. Before rank comes strength: a stated placement or absence beats a placement resting only on an inherited default, and an Anime-Lists `-0`, or an Animap absence read from AniDB's episode list past the last episode, gives way to any placement.

Note that this `verified` is a mapping confidence. It is not the identification tier of the same name.

## Provisional identities

A new simulcast episode, or an anime not yet in any dataset, has no AniDB coordinates Kura can confirm.

- `anime.provisional = 1` with `anidb_aid` NULL represents an anime Kura cannot yet tie to AniDB. The schema allows a NULL `anidb_aid` only for provisional rows.
- An episode row can exist with `anidb_eid` NULL. The coordinate `(aid, kind, number)` is the identity; the eid is filled in when a dataset or AniDB supplies it.
- A provisional identity never blocks import or publishing. It blocks only irreversible actions, such as retiring a file as a duplicate. (`research/anidb-identification.md`, section 6)
- **Implemented on 2026-11-30 for anime a person creates.** A file in review with reason `unknown_anime` can be confirmed as episodes of a provisional anime (`importer.Engine.ConfirmProvisional`, `POST /identifications/{id}/confirm` with `provisional`). Its episodes are `episodes` rows of that anime row: `(anime id, kind, number)`. It is published under its title, with link keys `ep:p<anime id>:<label>`.
- **Promotion** (`importer.Engine.PromoteAnime`, `POST /anime/{id}/promote`) gives the row its `anidb_aid` in one transaction, with type, year and titles from the dataset record, `anidb_eid` on its episodes where known, and its published-link keys renamed to `ep:<aid>:<label>`. Episode rows keep their `id`, kind and number, so `asset_episodes` and `identifications` are untouched.
- When the authoritative identity arrives, the provisional row is given its `anidb_aid`. The internal `id`, the `folder_name` and every association keyed on the internal `id` are unchanged. If it turns out the anime already exists under another row, that is a merge and goes to review. (Merge handling is planned.)
- Stronger evidence is requested on a schedule that ends. After the last attempt the identity is marked "no AniDB record" and is no longer re-queried. (Planned with the external-evidence work; see [identification.md](identification.md).)

## How manual overrides survive refreshes

There are three kinds of manual correction. None refers to a dataset row by its ID, so none can be orphaned by a refresh.

**Mapping overrides** (`mapping_overrides`). A row is keyed by `anidb_aid`, optional `kind`, optional episode range and `provider`. Its `action` is:

| Action | Effect |
|---|---|
| `replace` | Removes the effective segments in scope and inserts the override's segments. |
| `add` | Inserts segments without removing any. |
| `suppress` | Removes the effective segments in scope. |

Datasets are immutable per import. `Merge` ranks the imported sources first and applies overrides last, every time the index is built. An override change alone applies the overrides again to the data the datasets gave, without parsing them (`Effective.WithOverrides`). A dataset refresh therefore rebuilds the index and re-applies every enabled override. Inserted segments have confidence `verified`.

Not implemented yet, from `research/mappings-and-parsing.md`, section 6.5: a `pin` action, a hash of the upstream rows an override shadows (to flag "upstream changed" or "now redundant"), and export in the AniBridge edits shape.

**Identification decisions** (`identifications` with `manual = 1`). A user's confirmation or assignment for one asset. It is keyed by the asset, and the association rows are keyed by Kura's own `episodes.id`. Re-running identification after a dataset refresh does not replace a manual decision: user corrections take priority over automatic matching.

**Match rules** (`match_rules`). A remembered correction that applies to future files: scope `release_folder` or `title_group`, action `assign_anime`, `offset` or `ignore`, and `season`: the season a file's name must state for the rule to apply (a file that states none is always covered), or -1 for every file. A rule remembered from a confirmed file takes the season its name states, so a pack folder that holds several seasons gets one rule per season. The identifier applies rules before its own decision rule. Rules are listed and deleted through `/api/v1/match-rules`; creating or deleting one re-identifies the release folder it is scoped to.

## What changing a presentation does not touch

A presentation is a projection. Adding or changing one writes to `presentations`, the `published_*` tables and the journal. It does not touch `episodes`, `media_assets`, `asset_episodes` or `identifications`, and needs no re-acquisition. Watch state lives in the media server, keyed on the published path, which is why published paths are stable (ADR 0006).

Two modes exist: `franchise` (the default for a new presentation since 2026-11-30) and `anidb`. A franchise presentation adds `presentation_shows` and `presentation_seasons`, which belong to that presentation alone. Converting a presentation between the two (`POST /presentations/{id}/convert`) changes `presentations.mode` and moves links; the rows of the other mode are kept, so converting back reuses the names that were published before. `presentations.mode` has a `CHECK` on the two names; migration `0009` rebuilds the table to widen it, with foreign-key enforcement off for that one migration and a foreign-key check before it commits (the first line of the file asks the runner for this).

The other modes in specification section 6 (TVDB aired, TVDB absolute, TMDB season, custom) are projections through the same segments and are planned.
