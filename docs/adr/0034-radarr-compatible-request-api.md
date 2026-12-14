# 0034. A Radarr-compatible API for requests of films

Date: 2026-12-14. Status: Accepted. Extends [0027](0027-sonarr-compatible-request-api.md) to films; it changes none of the invariants of [0002](0002-anidb-coordinates-as-identity.md), [0006](0006-kura-owned-symlink-library.md) or [0022](0022-show-id-modes.md). Described for operators in [sonarr-compat.md](../sonarr-compat.md#films-the-radarr-compatible-api).

## Context

A request manager sends a film to a Radarr server, not to a Sonarr one. Seerr has one Sonarr and one Radarr per kind of request, and an operator who moves anime to Kura has to point both at it, or films keep going to a Radarr. Kura's Sonarr-compatible API (ADR 0027) takes only TVDB series.

Seerr's Radarr client (`server/api/servarr/radarr.ts` and `base.ts`, and its scanner `server/lib/scanners/radarr/index.ts` and `downloadtracker.ts`, of its public repository, read for the shapes only on 2026-12-14) sends the key as the query parameter `apikey`; reads `system/status`, `qualityProfile`, `rootfolder` and `tag`; adds a film by looking it up with `movie/lookup?term=tmdb:<id>`, then `POST /movie`, or `PUT /movie` when the lookup has an `id` and is not monitored, and treats a lookup with `hasFile` as done; sends `MoviesSearch` with `movieIds`; removes a film with `DELETE /movie/{id}?deleteFiles=true`; scans `GET /movie` and marks a film available when it has `hasFile`, and resets a film no Radarr lists; reads `queue` records by `movieId`. It builds every address as `<host>:<port><baseUrl>/api/v3`.

Radarr's API is also `/api/v3`, and four of its paths are Sonarr's too (`system/status`, `queue`, `command`, `qualityprofile`), with other shapes.

## Decision

1. **Kura serves the Radarr subset under the URL base `/radarr`**: `/radarr/api/v3/system/status`, `qualityprofile`, `rootfolder`, `tag` (list, create, rename), `movie/lookup`, `movie/lookup/tmdb`, `movie` (list, get, add, update, delete), `queue`, `queue/details`, `config/downloadclient` and `command`. A URL base is a setting of every Radarr client, and Radarr itself has one; serving both facades under one `/api/v3` would need a guess per request about which one the client thinks it talks to. `system/status` answers `appName: "Radarr"` and `urlBase: "/radarr"`. Paths are matched case-insensitively, as under `/api/v3`.
2. **A facade "movie" is one TMDB movie, and its ID is the TMDB ID.** Nothing is stored to map one to the other. The mapping datasets tie a TMDB movie to AniDB episodes (`mapping.Index.FromEntry` with object kind `movie`, Anime-Lists' `tmdbid` and Animap's `tmdb_movies`), usually the one regular episode of a film; Anime-Lists' list of IDs ties each to one episode of an anime that holds several films. A movie is "in the library" when a monitor exists for one of its anime, and has its file when every one of its AniDB episodes is in the library. Kura still has no movie code path: the film is published as the AniDB anime it is.
3. **A request becomes one monitor per AniDB anime of the movie,** as for a series: the mode of `sonarr_compat.mode`, the profile `qualityProfileId`, the ownership guard, a search on `addOptions.searchForMovie` or `MoviesSearch`. A movie the datasets do not tie to an anime is refused (`400`); one whose anime could not be monitored is `409`.
4. **The monitor's origin is `sonarr_compat`, its reference `tmdb_movie:<id>`.** `monitors.origin` admits no other value without a table rebuild, and the origin means "a request manager asked for it" either way; the reference tells a film's request from a series' (`tvdb:<id>`). The facade switches off and deletes only the monitors of that origin and reference. A monitor of a person, an AniList rule or an import is never changed, and no file is touched (`deleteFiles` is ignored).
5. **The same key scope.** `sonarr_compat` covers both facades. A request manager holds both servers with one key; a second scope would protect nothing a request manager does not already reach.
6. **No provider ID enters the library**, and nothing leaves Kura but named fields, as in ADR 0027: a movie has no `path` or `folderName`; the queue holds the release title, the state, the protocol and the backend's name.

## Consequences

- Seerr can use Kura as its Radarr for anime and see a requested film become available, without a Radarr.
- As good as the datasets' movie ties. A film that Anime-Lists and Animap do not tie to its TMDB movie cannot be requested.
- A film that sits in a franchise show is published there, as a season; a media server that looks for it as a film by TMDB ID will not find it there. Seerr's own availability comes from `hasFile`, not from the media server.
- Radarr's API is emulated from its public interface as Seerr calls it. No Radarr or Seerr code is copied (ADR 0009). Not validated against a running Seerr when written.
