# 0031. A show a request asked for carries its TMDB series

Date: 2026-12-06. Status: Accepted. Amends [0022](0022-show-id-modes.md) in one point: a show's mode may be set by a publish, not only by a person, when a request created it. Amends [0027](0027-sonarr-compatible-request-api.md) in one point: a requested season number is also read in TMDB's layout.

## Context

Silo marks a season request complete only when its own library holds the series under the request's TMDB ID with the seasons complete (`silo-server` `internal/requests/seasons.go`, `pluginCompletionStands`; `internal/requests/presence.go`, which looks for `media_items.tmdb_id` or a TMDB row in `media_item_provider_ids`). A show in mode `none` or `synthetic_imdb` never has that ID, so on 2026-12-06 four requests Kura had delivered stayed "queued" in Silo (`docs/sonarr-compat.md`).

Setting those shows to `tmdb` by hand afterwards was not enough. A scan of a folder whose `tvshow.nfo` changed merges the NFO's text but keeps the identity the item already has while its stored ID stands (`internal/metadata/local_reapply.go`, `localItemIdentityOutcome`; `internal/metadata/service.go`, `foldProviderResult`). Each item needed Silo's manual metadata refresh. The ID has to be in the first `tvshow.nfo` Silo reads.

The objection in ADR 0022 to TMDB IDs is that TMDB's season layout differs from AniDB's and that two libraries holding one TMDB show merge. The second is the case 0022 refuses, and still does. The first is real. Once Silo has matched a show by TMDB it puts each file on the episode of TMDB's season and number that the file name states (`internal/catalog/episode_file_link.go`), and makes a placeholder episode for a number TMDB lacks (`internal/metadata/service.go`, `SynthesizeFallbackEpisodes`). A Kura show is one season per AniDB anime, so where TMDB numbers the franchise otherwise Silo shows files as the wrong episodes:

- a split cour, one TMDB season of 25 episodes that AniDB counts as two anime, published as `S01` and `S02`: `S02E01` is shown as TMDB's `S2E01` when TMDB has a season 2;
- one AniDB anime over several TMDB seasons, published as one season of hundreds of episodes;
- a film or spin-off that Kura files as a season whose number TMDB gives another season.

Silo's request plugin also sends Silo's season numbers, which are TMDB's, to Kura as Sonarr's (TVDB's) numbers, with no translation (`silo-plugins-requests-arr`, `internal/arr/sonarr.go`, `monitorOnlySeasons`; `silo-server` `internal/requests/provider.go`, `routerDescriptor`). Seerr does the same. Where TVDB and TMDB number a series differently, Kura monitored the anime of the TVDB season of that number.

## Decision

1. The setting `sonarr_compat.show_id_mode`: `tmdb` (the default) or `inherit`.
2. With `tmdb`, the publish that stores a new show gives it the show ID mode `tmdb` when one of its anime has a monitor of origin `sonarr_compat`. It does so before the show's first `tvshow.nfo` is planned, and before any synthetic ID would be assigned.
3. Only when the show's seasons are TMDB's (`library.TMDBLayoutProblem`): each member's season N is TMDB's season N of the show's series, holding every regular episode of that anime under its AniDB number and no other anime's (`mapping.Index.TMDBSeasonExact`), or a member TMDB places in no numbered season, at a number TMDB has no season of. Season 00 is not compared; its numbers are Kura's own. The rules of 0022 apply as well: a reference library's franchise, or a first member with no TMDB series link. Otherwise the show keeps following the presentation, and the skip is logged: a request stays "queued" in Silo rather than Silo showing files as the wrong episodes.
4. A show that exists already is never changed, whatever is requested later. Its mode stays a person's action, and a media server that matched it keeps that match.
5. The change is an ordinary `presentation.show_id_mode_changed` event, with `reason: "request"`; a person can set the show back to `inherit` like any other.
6. A publish that adds a season to a stored show in mode `tmdb` that breaks that agreement changes nothing and emits `presentation.show_tmdb_layout_mismatch`. Every show reports `tmdb_layout_problem`.
7. The Sonarr-compatible API reads a requested season number in the TVDB layout and in the layout of the one TMDB series the TVDB series' anime are tied to (`app.SeriesOfRequest`). When both name the same anime, or TMDB has no such season, TVDB's are taken, as before. When TVDB has no such season, TMDB's are taken (problem code `tmdb_season`). When they name different anime, nothing is picked for that season (`ambiguous`). The facade lists TMDB's extra season numbers in a series, with statistics counted from TMDB's placements, and not in its episode lists. A change of the monitored seasons keeps every anime either layout places in them. The import from a real Sonarr reads TVDB's layout only.

## Consequences

- A show created by a Silo request whose seasons are TMDB's is matched by TMDB in Silo from its first scan, and Silo can mark the request completed. Not yet seen on a running Silo for a show created this way (the four of 2026-12-06 were changed by hand and refreshed in Silo).
- A requested show whose seasons are not TMDB's stays without a TMDB ID, and its request stays "queued" in Silo.
- A season that the two layouts read differently is no longer requested automatically: the request answers with an `ambiguous` problem, and a person adds the monitor. Before, Kura took TVDB's reading, which for a client that sends TMDB's numbers was the wrong anime.
- Silo applies TMDB's metadata to such a show. Kura's folder, season numbers and file names do not change.
- A request for an anime that joins a show already published (a new season of a show the library has) leaves that show's mode alone; if it is not `tmdb`, the request stays "queued" in Silo until a person sets the mode and refreshes the item in Silo.
