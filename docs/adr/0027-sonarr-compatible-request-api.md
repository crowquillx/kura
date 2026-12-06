# 0027. A Sonarr-compatible API for request managers

Date: 2026-12-03. Status: Accepted. Adds a second API surface beside `/api/v1`; it changes none of the invariants of [0002](0002-anidb-coordinates-as-identity.md), [0006](0006-kura-owned-symlink-library.md) or [0022](0022-show-id-modes.md). Described for operators in [sonarr-compat.md](../sonarr-compat.md).

## Context

People ask for anime through request managers: Seerr (the successor of Overseerr and Jellyseerr) above all, and dashboards such as LunaSea, nzb360 and Homepage's widgets read the same servers. None of them knows Kura. Each knows Sonarr's API, `/api/v3`, and addresses a show by its TVDB series ID with seasons in TVDB numbering. Kura addresses an anime by its AniDB ID and has no seasons outside a presentation.

Seerr's Sonarr client (`server/api/servarr/sonarr.ts` and `base.ts` of its public repository, read for the shapes only on 2026-12-03) sends the key as the query parameter `apikey`, reads `system/status` (`version`, `urlBase`), `qualityProfile`, `rootfolder`, `languageprofile` only for a major version up to 3, and `tag`; adds a series by looking it up with `series/lookup?term=tvdb:<id>` and then `POST /series`, or `PUT /series` when the lookup has an `id`; reads `episode?seriesId=`, `PUT`s `episode/monitor`, reads `queue`, and sends the command `MissingEpisodeSearch`. Paths are matched by Sonarr without regard to case, and Seerr writes `qualityProfile`.

## Decision

1. **Kura serves a minimal `/api/v3`** with what those clients call and nothing more: `system/status`, `qualityprofile`, `languageprofile`, `rootfolder`, `tag` (list, create, rename), `series/lookup`, `series` (list, get, add, update, delete), `episode`, `episode/monitor`, `queue` and `command`. Paths under `/api/v3` are matched case-insensitively. Every route is in the route table with its access rule and in `api/openapi.yaml`.
2. **A facade "series" is one TVDB series, and its ID is the TVDB ID.** Nothing is stored to map one to the other. A series is "in the library" when a monitor exists for one of its AniDB anime. Its seasons come from the mapping index: the TVDB seasons in which the datasets place regular episodes of an AniDB anime (`mapping.Index.SeriesPlacements`). A TVDB series is the natural franchise of a request: its seasons are, in most cases, the sequels.
3. **A request becomes one monitor per AniDB anime** of the requested seasons, in the mode of the setting `sonarr_compat.mode` (`all` by default, or `missing`), with the Kura quality profile whose ID is `qualityProfileId`. `addOptions.searchForMissingEpisodes` and the commands queue a monitor search. A season in which the datasets place no anime, or that only an anime in absolute order could hold while several do, is reported and not guessed: the request fails when nothing could be mapped, and the answer names what was left out when part could.
4. **The ownership guard applies.** An anime a reference library holds, itself or through its franchise, is not monitored while `acquire.owned_elsewhere` is `refuse`; the answer says so.
5. **The facade changes only what it made.** It creates monitors and marks them (`monitors.origin = 'sonarr_compat'`, `origin_ref = 'tvdb:<id>'`); it switches off and deletes only those. A monitor a person made, an AniList rule's monitor or an imported one is never changed by it. Deleting a series never touches a file (`deleteFiles` is ignored); per-episode monitoring (`episode/monitor`) is accepted and has no effect, because a Kura monitor is per anime.
6. **Authentication is an API key with the scope `sonarr_compat`,** in the `X-Api-Key` header or the `apikey` query parameter, which Seerr uses. A key without that scope, and a session cookie, are refused on these routes, and such a key is refused on every other route. The query parameter is read on these routes only, and the access log never holds a query string.
7. **No provider ID enters the library.** The TVDB ID appears in this API's answers and in `monitors.origin_ref`, and nowhere else: not in a path, not in an NFO. ADR 0022's modes are untouched.
8. **What leaves Kura is named fields.** A root folder is a presentation, named `/kura/<presentation>`, which is a label and not a path; a series has no path. The queue holds the release title, the state, the protocol and the backend's name; never a magnet, a download URL, a mount path or a secret.
9. **The facade says it is Kura.** *Replaced by [0030](0030-sonarr-facade-says-sonarr.md): it now answers `appName: "Sonarr"`, because Silo's request plugin refuses anything else.* `system/status` answers `appName: "Kura"` and `version: "4.0.0.0"`, the version a client needs to treat it as Sonarr v4. A client that insists on `appName == "Sonarr"` will refuse it.

## Consequences

- A request from Seerr reaches Kura's monitors, searches and quality profiles without a Sonarr in between.
- The facade is as good as the datasets' TVDB placements. A TVDB season that Anime-Lists and Animap do not place is reported as unmapped; a long show in absolute order with several AniDB anime cannot be requested by season.
- A Sonarr behaviour that has no Kura counterpart (series types, per-episode monitoring, root folders as disk paths, language profiles, `deleteFiles`) is accepted and ignored, or refused, and documented as such. A client that relies on one will not get it.
- Sonarr's API is emulated from its public interface as Seerr calls it. No Sonarr or Seerr code is copied (ADR 0009).
- One more route family and one more scope to keep. Nothing of it is validated against a running Seerr.
