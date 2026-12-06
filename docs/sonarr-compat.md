# The Sonarr-compatible API

Kura answers a small part of Sonarr's `/api/v3`, so that a request manager can send it requests as it would send them to Sonarr. The decision record is [ADR 0027](adr/0027-sonarr-compatible-request-api.md); the code is `internal/api/sonarr.go` (routes) and `internal/app/requests.go` (mapping and monitors).

**Not validated live.** The routes were written from the shapes Seerr's Sonarr client sends and reads (`server/api/servarr/sonarr.ts` and `base.ts` in Seerr's public repository, read on 2026-12-03 for field names only) and tested against Kura's own test client. No running Seerr, Overseerr, Jellyseerr, LunaSea, nzb360 or Homepage instance has been pointed at Kura.

## Setting it up in Seerr

1. In Kura, create a quality profile if there is none (Settings → Quality), and an API key with the access **Sonarr-compatible API only** (Settings → API keys, scope `sonarr_compat`).
2. In Seerr, add a Sonarr server: Kura's host and port, the API key, SSL as Kura is reached, no URL base (unless a reverse proxy adds one). Mark it as the server for anime if Seerr should send only anime there.
3. "Test" should list Kura's quality profiles and one root folder per presentation. Pick both; the root folder changes nothing (below).

Only a key with the scope `sonarr_compat` is taken, in the `X-Api-Key` header or the `apikey` query parameter (Seerr uses the parameter). A key without that scope is refused with `403`, a session cookie with `401`, and a `sonarr_compat` key is refused everywhere outside `/api/v3`. A key in a query string can end up in a reverse proxy's access log; Kura's own log never holds a query string.

## Setting it up in Silo

Silo's own "Sonarr & Radarr Requests" plugin (`silo.requests.arr`) can send requests to Kura directly, without a Seerr in between (since 2026-12-05, [ADR 0030](adr/0030-sonarr-facade-says-sonarr.md)).

1. In Kura, create an API key with the scope `sonarr_compat`, as above.
2. In Silo, under the request settings, add a connection of that plugin: Kura's URL as Silo's container reaches it, and the key. Silo detects "Sonarr 4.0.0.0". Pick a Kura quality profile and any root folder (a label, below). The plugin's monitor policy, series type, season folder and tag settings are accepted and ignored.
3. Point the series route for anime (the rule `anime`) at the new connection. Requests that are not anime keep their own route.

A request names a TVDB series and, usually, seasons; Kura monitors the AniDB anime of those seasons and searches them (below). Silo asks `GET /api/v3/queue/details?seriesId=` for progress and `GET /api/v3/series/{id}` for completion: the plugin reports a request complete when the requested seasons' `statistics` count a file for every episode, so a season of an airing anime stays "downloading" until its last episode is in. Silo accepts that report for a season request only when its own library holds the series under the request's TMDB ID with those seasons complete (`silo-server` `internal/requests/seasons.go`, `pluginCompletionStands`). Kura's NFOs carry no TMDB ID unless a show's ID mode is `tmdb` (ADR 0022), so with the default mode such a request stays "queued" in Silo after Kura has delivered it. **Seen on a running Silo** on 2026-12-06: four requests reached Kura and were monitored, grabbed, imported and published; the plugin's calls were answered; Silo kept them "queued" for that reason. Setting those shows to ID mode `tmdb` and publishing was not enough on its own: Silo's scan reads a changed NFO's text but keeps an identity it already holds, so each item also needed Silo's manual metadata refresh (`POST /api/v2/admin/items/{content_id}/refresh-metadata`). After it, Silo marked the four requests completed (seen on 2026-12-06). Since then a publish stores a new show that holds a requested anime in mode `tmdb` before its first `tvshow.nfo` (setting `sonarr_compat.show_id_mode`, default `tmdb`; [ADR 0031](adr/0031-requested-shows-carry-tmdb.md)), so Silo should match it by TMDB at its first scan and need no refresh (not yet seen live). A requested anime that joins a show already published leaves the show's mode as it is.

## What a series is

A facade series is **one TVDB series**, and its `id` is the TVDB ID. Kura stores nothing to tie the two: the mapping datasets do (Anime-Lists, Animap).

- Its **seasons** are the TVDB seasons in which the datasets place regular episodes of an AniDB anime, and the seasons of its TMDB series that TVDB has no season of the same number for, counted from TMDB's placements (their episodes are counted in the season's `statistics` and not listed by `/api/v3/episode`). Season 2 of a TVDB series is usually a sequel, which AniDB counts as its own anime, so a TVDB series is in most cases a franchise or part of one. A season can hold several anime (a split cour), and one anime can span several seasons (a long show).
- A series without any such season (a long show the datasets place only in absolute order) is shown with a single season 1, which stands for its one anime.
- A series is **in the library**, and has an `id`, when Kura holds a monitor for one of its anime, whoever made it.
- `kura` in every series lists its anime with their monitors (`aid`, `title`, `monitor_id`, `mode`, `enabled`, `origin`). Clients ignore it.

## What a request does

`POST /api/v3/series` (and `PUT` for a series in the library) reads `tvdbId`, `qualityProfileId`, `monitored`, `seasons[].monitored` and `addOptions.searchForMissingEpisodes`. Every other field is accepted and ignored.

1. The monitored seasons are mapped to AniDB anime (`app.TVDBSeries.Resolve`):
   - a season the datasets place is all the anime placed there;
   - a season they do not place is reported as `unmapped`, except in a series with no aired season at all, where it is that series' one anime; if there are several, it is `ambiguous` and nothing is picked;
   - a season over which the datasets disagree is mapped by the winning dataset and reported as `conflict`;
   - request managers send TMDB's season numbers as if they were TVDB's (Seerr does, and so does Silo's plugin, which passes Silo's TMDB numbers on unchanged), so each number is also read in the layout of the one TMDB series the series' anime are tied to ([ADR 0031](adr/0031-requested-shows-carry-tmdb.md)). Where both name the same anime, or TMDB has no such season, TVDB's reading stands; where TVDB has no such season, TMDB's anime are taken (`tmdb_season`); where they name different anime, nothing is picked for that season (`ambiguous`) and a person adds the monitor.
2. Each anime gets a monitor in the mode of `sonarr_compat.mode` (`all` by default, or `missing`), with the Kura quality profile `qualityProfileId`. A monitor that already exists is left as it is. The monitor is marked as made by this API (`origin` `sonarr_compat`, `origin_ref` `tvdb:<id>`).
3. An anime a reference library holds, itself or through its franchise, is refused while `acquire.owned_elsewhere` is `refuse` (ADR 0016).
4. `searchForMissingEpisodes` queues a search of each new monitor.
5. When a publish first stores the show of such an anime in a franchise presentation, the show takes show ID mode `tmdb` (setting `sonarr_compat.show_id_mode`, ADR 0031), so its `tvshow.nfo` names the TMDB series the request named, but only when the show's seasons are TMDB's: each season N is TMDB's season N, holding the same episodes under the same numbers. Silo numbers a TMDB-matched show by TMDB and shows a file as the episode of TMDB's season and number in its name, so for a split cour, one anime over several TMDB seasons, or a season TMDB numbers otherwise, the show keeps no TMDB ID and the request stays "queued" in Silo. A show reports why under `tmdb_layout_problem`.

The answer is the series, with `kura.request.anime` (per anime: `created`, `enabled`, `exists`, `owned_elsewhere` or `unknown`) and `kura.request.problems`. When no season maps to an anime the answer is `400`; when nothing could be monitored, `409`. Seerr reports both as a failed request.

`PUT /api/v3/series` (or `/series/{id}`) with a season no longer monitored, or with `monitored: false`, switches off the monitors **this API made** for the anime no monitored season holds. `DELETE /api/v3/series/{id}` deletes them. Neither ever changes a monitor a person, an AniList rule or a Sonarr import ([acquisition.md](acquisition.md#importing-monitors-from-sonarr)) made, and neither touches a file: `deleteFiles` is ignored.

## Routes

| Route | What Kura answers |
|---|---|
| `GET /system/status` | `appName: "Sonarr"` (Silo's plugin takes nothing else; ADR 0030), `instanceName: "Kura"`, `version: "4.0.0.0"` (so a client treats it as Sonarr v4), `kuraVersion` |
| `GET /qualityprofile` | Kura's quality profiles, `id` and `name` |
| `GET /languageprofile` | One profile, `Any`. Seerr asks only a v3 |
| `GET /rootfolder` | One folder per presentation, `path` `/kura/<presentation>`: a label, not a path on any disk |
| `GET`, `POST /tag`; `PUT /tag/{id}` | Tags a client made. Kept so the client finds them again; they change nothing |
| `GET /series/lookup?term=` | `tvdb:<id>`, `anidb:<id>` (the TVDB series of an AniDB anime) or a title, searched in the titles Kura holds |
| `GET /series` (`?tvdbId=`), `GET /series/{id}` | The series in the library |
| `POST /series`, `PUT /series`, `PUT /series/{id}`, `DELETE /series/{id}` | Above |
| `GET /episode?seriesId=` | The regular episodes the datasets place in the series, in TVDB numbering, with `hasFile` and `kura.aid`, `kura.kind`, `kura.number`. An episode ID is `aid × 1,000,000 + kind × 100,000 + number` |
| `PUT /episode/monitor` | Accepted, does nothing: a Kura monitor covers an anime |
| `GET /queue` | Acquisitions under way: release title, a Sonarr status, protocol, the backend's name, the first episode |
| `GET /queue/details` (`?seriesId=`) | The same records as a bare list, of one series when asked |
| `GET /config/downloadclient` | `autoRedownloadFailed: true`: Kura tries the next candidate after a failed download |
| `POST /command` | `SeriesSearch` and `MissingEpisodeSearch` (`seriesId`) search every enabled monitor of the series' anime; `SeasonSearch` (`seriesId`, `seasonNumber`) those of the anime the datasets place in that season; `EpisodeSearch` (`episodeIds`) searches the whole anime of each episode; `RefreshMonitoredDownloads`, `RefreshSeries`, `RescanSeries` are accepted and do nothing |

Paths under `/api/v3` are matched without regard to case. Anything under `/api/v5/` answers 404: a client tells Sonarr v4 from v5 that way. Errors are Kura's error object, with `details.propertyName` and `details.errorMessage` as Sonarr names them.

## What never leaves Kura through it

No path on a disk (a root folder is a label and a series has no `path`), no download URL, magnet, indexer or backend credential, no secret. Statistics have no sizes (`sizeOnDisk` is 0). TVDB IDs appear in the answers and in `monitors.origin_ref`; never in a library path or an NFO (ADRs 0006, 0022).

## Limits

- As good as the datasets' TVDB and TMDB placements. A new season TVDB has and the datasets have not placed yet is `unmapped` until a dataset update.
- No series metadata beyond a title and a year: no overview, images, network or air dates. Seerr has its own from TMDB.
- Episode titles and air dates are empty; specials are not listed as episodes (an anime's monitor covers them).
- The queue has no progress: Kura does not read a backend's progress figures.
- Per-episode monitoring, series types, language profiles, root folders and tags have no Kura meaning and are ignored.
- Kura says it is Sonarr (`appName`); `instanceName` and `kuraVersion` say it is Kura.
