# Architectural decision records

One record per significant decision: context, decision, consequences. A record is not edited to change a decision; a new record supersedes it.

| # | Decision | Status |
|---|---|---|
| [0001](0001-language-and-storage-stack.md) | Go, SQLite, embedded React interface, modular monolith | Accepted |
| [0002](0002-anidb-coordinates-as-identity.md) | AniDB coordinates as canonical identity | Accepted |
| [0003](0003-datasets-at-run-time-in-memory-index.md) | Datasets downloaded at run time, indexed in memory | Accepted; the authority for AniDB↔TVDB episodes amended by 0033 |
| [0004](0004-own-deterministic-parser.md) | Own deterministic release-name parser | Accepted |
| [0005](0005-metadata-only-filesystem-interface.md) | Metadata-only filesystem interface | Accepted |
| [0006](0006-kura-owned-symlink-library.md) | Kura-owned symlink library with stable link names | Accepted; "one show folder per AniDB anime" revised by 0015; "no provider ID in any NFO" amended by 0022 |
| [0007](0007-identification-claims-and-tiers.md) | Identification as claims with provenance, in four tiers | Accepted |
| [0008](0008-silo-plugin-boundary-metadata-only.md) | Silo plugin boundary: metadata only | Accepted |
| [0009](0009-agpl-3.0-licence.md) | AGPL-3.0-only licence | Accepted |
| [0010](0010-decypharr-integration-model.md) | Decypharr integration: one category, own reference counting | Accepted |
| [0011](0011-argon2id-and-x-crypto.md) | argon2id password hashes; `golang.org/x/crypto` as a dependency | Accepted |
| [0012](0012-anime-native-quality-model.md) | Anime-native quality model: typed attributes with provenance, banded scoring | Accepted |
| [0013](0013-not-cached-and-the-uncached-backend.md) | A cache miss is a state; an "uncached" backend instance replaces the second download client | Accepted |
| [0014](0014-anidb-politeness-in-code.md) | AniDB's rules are enforced in the client, persisted, and not overridable by callers | Accepted |
| [0015](0015-franchise-presentation-and-frozen-names.md) | Franchise presentation as the default mode; show folders, season numbers and file-name titles assigned once | Accepted; "no `<uniqueid>` in a franchise show" amended by 0022; "season numbers assigned once" amended by 0026 |
| [0016](0016-owned-elsewhere-refuses-by-default.md) | An anime another library already holds is not acquired by default (`acquire.owned_elsewhere=refuse`) | Accepted |
| [0017](0017-scheduled-backups-on-by-default.md) | Scheduled backups are on by default; the key file stays out of them | Accepted |
| [0018](0018-folder-consensus-at-0.85.md) | A release-folder consensus identifies at a fixed confidence of 0.85 | Accepted |
| [0019](0019-webhooks-from-the-event-log.md) | Outbound webhooks are derived from the event log | Accepted |
| [0020](0020-anilist-lists-never-delete.md) | An AniList list creates monitors and never deletes anything | Accepted |
| [0021](0021-compact-stored-parses-evidence-and-capped-events.md) | Stored parses and evidence are compact, and bulk runs cap per-file events | Accepted |
| [0022](0022-show-id-modes.md) | A show may carry a provider ID, by an explicit mode (`none`, `synthetic_imdb`, `tmdb`); amends "no provider IDs in NFOs" of 0006 and 0015 | Accepted |
| [0023](0023-anizip-first-anidb-gap-filler.md) | ani.zip is read first for metadata and for file records (`files.ani.zip`, unofficial); AniDB fills the gaps. Changes the merge order and the lookup order | Accepted |
| [0024](0024-sonarr-profile-as-scoring-source.md) | A quality profile may carry a synced copy of a Sonarr quality profile (qualities, custom formats, scores) that replaces the typed ranking; adds `regexp2` (MIT); amends 0012 | Accepted |
| [0025](0025-home-network-security-defaults.md) | Security defaults for a home network: no Host check unless `--allowed-host`, CSRF refuses only a positive cross-site signal, any non-empty password, long sessions, no setup token from the local network | Accepted |
| [0026](0026-season-order-follows-release-date.md) | A franchise show's seasons follow release date by default; a plan renumbers a show that is out of order while its mounts are healthy; manual order per show, `frozen` per presentation; amends 0015 | Accepted |
| [0027](0027-sonarr-compatible-request-api.md) | A Sonarr-compatible `/api/v3` for request managers: a series is a TVDB series, a request becomes one monitor per AniDB anime; only keys with the scope `sonarr_compat` | Accepted |
| [0028](0028-obfuscated-usenet-releases.md) | Obfuscated usenet releases: a single file takes the grab's episode; the NZB is fetched and an obfuscated pack avoided (`search.obfuscated_packs`); scrambled files borrow a catalogue name by exact size; a pack is assigned in one step by a person. No content reads | Accepted |
| [0029](0029-tmdb-season-posters.md) | TMDB supplies season and specials posters, nothing else, with the operator's own key (sealed), off without one; a TMDB season shared between AniDB anime is not used; replies kept 30 days and deleted after 180 | Accepted |
| [0030](0030-sonarr-facade-says-sonarr.md) | The Sonarr-compatible API answers `appName: "Sonarr"` (Silo's request plugin refuses anything else), 404 under `/api/v5/`, `queue/details`, `config/downloadclient` and `SeasonSearch`; replaces point 9 of 0027 | Accepted |
| [0031](0031-requested-shows-carry-tmdb.md) | A new show that holds an anime a Sonarr-compatible request asked for takes show ID mode `tmdb` before its first `tvshow.nfo` (`sonarr_compat.show_id_mode`, default `tmdb`), so Silo can see the request fulfilled; 0022's refusals stand, and an existing show is never changed | Accepted |
| [0032](0032-new-shows-wait-for-relations.md) | In mode `franchise` a publish does not start a new show for anime whose relations no source has read yet, for up to `publish.new_show_wait_minutes` (default 60), and queues their metadata; the Shows page flags a season whose franchise lives in another show and offers the move | Accepted |
| [0033](0033-animap-primary-mapping-source.md) | Animap ranks first on every edge it covers (TVDB episodes, movies, AniList entries); a stated placement beats an inherited default; Animap's reading rule for unnamed episodes is applied; an Animap download must match its `.sha256` sidecar; amends 0003 | Accepted |
| [0034](0034-radarr-compatible-request-api.md) | A Radarr-compatible API under the URL base `/radarr` for requests of films: a movie is one TMDB movie mapped to AniDB anime through the datasets; a request becomes monitors of origin `sonarr_compat` with reference `tmdb_movie:<id>`; the same key scope; extends 0027 | Accepted |

## Writing a new record

Copy the shape of an existing one. Number it in sequence. Keep it to a page. State what was decided, not what might be. Link the research section that supports it. A new dependency always needs a record that names its licence.
