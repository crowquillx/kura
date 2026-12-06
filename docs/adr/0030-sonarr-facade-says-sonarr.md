# 0030. The Sonarr-compatible API says it is Sonarr

Date: 2026-12-05. Status: Accepted. Replaces point 9 of [0027](0027-sonarr-compatible-request-api.md); the rest of 0027 stands.

## Context

ADR 0027 made Kura's `/api/v3` answer `system/status` with `appName: "Kura"`, so that a client could tell it was not Sonarr, and accepted that a client checking `appName == "Sonarr"` would refuse it.

Silo's own request plugin for Sonarr and Radarr (`silo.requests.arr`, Silo-Community/silo-plugins-requests-arr, AGPL-3.0, read at v0.1.13 for its request shapes) is such a client. When a connection is saved or tested it asks `GET /api/v3/system/status` and takes the connection only when `appName` is `Sonarr` or `Radarr` (`DetectService`, `internal/arr/status.go`). It is the direct way to route a Silo request to Kura: Silo's routing rules send `is_anime` requests to one connection, and no Seerr is needed in between. Kura's own `request_router.v1` plugin (ADR 0008) does not exist yet.

The same plugin also reads three things Kura did not answer:

- `GET /api/v5/settings/metadata`, to tell Sonarr v4 from v5. A 404 means v4. Kura served its web interface there, with status 200.
- `GET /api/v3/queue/details?seriesId=`, a request's downloads.
- `GET /api/v3/config/downloadclient`, whether a failed download is followed by a search for another release.

And it sends `SeasonSearch` (`seriesId`, `seasonNumber`) when a request names seasons of a series Kura already has.

## Decision

1. `system/status` answers `appName: "Sonarr"`. `instanceName` stays `"Kura"` and `kuraVersion` stays, so a person and a client that looks can still tell. `version` stays `4.0.0.0`.
2. `/api/v5/` answers 404 with Kura's error object, for any caller: Kura has no v5 API.
3. `GET /api/v3/queue/details` returns the records of `/api/v3/queue` as a bare list, of one series with `seriesId`.
4. `GET /api/v3/config/downloadclient` answers `autoRedownloadFailed: true`: Kura goes on to the next candidate after a failed download.
5. `SeasonSearch` searches the enabled monitors of the anime the datasets place in that season.

## Consequences

- A Silo connection of kind Sonarr can point at Kura with a `sonarr_compat` key, and a routing rule can send anime requests to it.
- A client can no longer tell Kura from Sonarr by `appName`. Nothing in Kura relied on that; a client that asks for a Sonarr feature Kura lacks gets the refusal or the no-op 0027 describes.
- Not validated against a running Silo: the shapes come from the plugin's source and are tested against Kura's own test client.
