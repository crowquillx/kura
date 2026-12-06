# 0031. A show a request asked for carries its TMDB series

Date: 2026-12-06. Status: Accepted. Amends [0022](0022-show-id-modes.md) in one point: a show's mode may be set by a publish, not only by a person, when a request created it.

## Context

Silo marks a season request complete only when its own library holds the series under the request's TMDB ID with the seasons complete (`silo-server` `internal/requests/seasons.go`, `pluginCompletionStands`; `internal/requests/presence.go`, which looks for `media_items.tmdb_id` or a TMDB row in `media_item_provider_ids`). A show in mode `none` or `synthetic_imdb` never has that ID, so on 2026-12-06 four requests Kura had delivered stayed "queued" in Silo (`docs/sonarr-compat.md`).

Setting those shows to `tmdb` by hand afterwards was not enough. A scan of a folder whose `tvshow.nfo` changed merges the NFO's text but keeps the identity the item already has while its stored ID stands (`internal/metadata/local_reapply.go`, `localItemIdentityOutcome`; `internal/metadata/service.go`, `foldProviderResult`). Each item needed Silo's manual metadata refresh. The ID has to be in the first `tvshow.nfo` Silo reads.

The objection in ADR 0022 to TMDB IDs is that TMDB's season layout differs from AniDB's and that two libraries holding one TMDB show merge. For a requested show the first is already the requester's frame: the request names a TMDB series and its seasons. The second is the case 0022 refuses, and still does.

## Decision

1. The setting `sonarr_compat.show_id_mode`: `tmdb` (the default) or `inherit`.
2. With `tmdb`, the publish that stores a new show gives it the show ID mode `tmdb` when one of its anime has a monitor of origin `sonarr_compat`. It does so before the show's first `tvshow.nfo` is planned, and before any synthetic ID would be assigned.
3. The rules of 0022 apply unchanged: the show keeps following the presentation when a reference library holds its franchise or its first member has no TMDB series link. The skip is logged.
4. A show that exists already is never changed, whatever is requested later. Its mode stays a person's action, and a media server that matched it keeps that match.
5. The change is an ordinary `presentation.show_id_mode_changed` event, with `reason: "request"`; a person can set the show back to `inherit` like any other.

## Consequences

- A show created by a Silo request is matched by TMDB in Silo from its first scan, and Silo can mark the request completed. Not yet seen on a running Silo for a show created this way (the four of 2026-12-06 were changed by hand and refreshed in Silo).
- Silo applies TMDB's metadata to such a show. Kura's folder, season numbers and file names do not change.
- A request for an anime that joins a show already published (a new season of a show the library has) leaves that show's mode alone; if it is not `tmdb`, the request stays "queued" in Silo until a person sets the mode and refreshes the item in Silo.
