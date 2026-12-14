# internal/anizip

Reads episode metadata from ani.zip (`https://api.ani.zip/mappings?anidb_id=N`), keyed by AniDB anime ID: per AniDB episode label (`1`, `S1`, …) the titles by language, air date, runtime, overview, still and AniDB episode ID, plus show-level images and the AniList ID the service ties the anime to. It is the only package that talks to ani.zip.

**ani.zip is an unofficial, undocumented community service. It publishes no terms of use and no rate limit, and it can change or disappear without notice.** Setting `metadata.anizip.enabled` (default on) switches it off; nothing in Kura depends on it. Without it episodes are published with their numbers only, unless AniDB is configured.

```go
c := anizip.New(anizip.Config{BaseURL: anizip.DefaultBaseURL}, cache)
res, err := c.Get(ctx, 239, false) // res.Mapping.Episodes, res.Mapping.Image("Fanart")
```

## Conduct

- At most one request per second.
- Every reply is cached by the caller's `Cache` (SQL table `anizip_cache`): 7 days for an anime whose last regular episode aired more than 30 days ago (the service states no status), 1 day otherwise, and never a second request for the same anime within 12 hours, forced or not. A `404` is cached like a finished anime.
- A reply is capped at 8 MiB. One retry after a `429` or a `5xx`, honouring `Retry-After`.
- When the service cannot be reached, an older cached reply is returned together with the error. A failure is never cached.
- A client without a base URL is disabled (`ErrDisabled`) and serves the cache only.

## Parsing

`Parse` is tolerant, because nothing documents the reply: a number written as a string, a timestamp where a date is expected, `null`, or a field of another type is read as empty; an episode entry that cannot be read is counted in `Mapping.Skipped`; only a body that is not a JSON object is an error. `overview` is used before `summary`, `airDate` before `airdate`, `runtime` before `length`. `airDateUtc` (seen in a real reply, `docs/research/mappings-and-parsing.md`, section 2.7) becomes `Episode.AirTime` when it is a full RFC 3339 time, normalised to UTC; a bare date there is ignored. There is a fuzz test.

## The file-record API (`files.go`)

`Files.ByED2K(ctx, ed2k)` asks `GET https://files.ani.zip/file/ed2k/{ED2K}` for AniDB's record of the file with that hash: file ID, anime ID, **episode ID** (AniDB's eid, not an episode number), size, hashes, version, group, and `relations` for the further episodes a multi-episode file covers. `internal/app` asks it before AniDB's UDP API and decides what a record is worth ([ADR 0023](../../docs/adr/0023-anizip-first-anidb-gap-filler.md)); this package only fetches and parses.

**This API is less known than the mapping API.** The one program known to use it (a Shoko plugin) calls it "semi-private". Kura's knowledge of the reply is three replies read by hand, none with a relation, and the field names that plugin reads. **The client has never been run against the service.**

```go
c := anizip.NewFiles(anizip.FilesConfig{BaseURL: anizip.DefaultFilesURL, Version: "1.2.3"}, state)
rec, err := c.ByED2K(ctx, "000000000000000000000000000A0003") // rec.ID, rec.AnimeID, rec.EpisodeID, rec.FileSize
```

| Rule | Value |
|---|---|
| `User-Agent` | `Kura/<version> (anime library manager; file record lookup)`: Kura's own name, never another program's |
| Spacing | 1 s between requests (`FilesInterval`) |
| Daily budget, per UTC day | 500 unless configured (`FilesConfig.DailyBudget`); a request over it is `ErrFilesBudget` and is not sent |
| A 404 | `ErrFileNotFound`. The caller keeps the negative cache and its schedule |
| Any status but 200 and 404, a reply over 256 KiB, no reply | The channel stops (`*FilesBackoffError`): for the time `Retry-After` names (1 minute to 24 hours), else 15 minutes, doubling with each failure in a row up to 24 hours. A success ends the doubling |
| Retries | None |
| State | Day, requests used, back-off: read before every decision and stored after every change through `FilesState`; a state that cannot be stored refuses the request |
| A 200 that is not a record | `ErrFileReply` |

`ParseFile` is tolerant like `Parse`: a number as a string, a missing group, a relation in snake case or without percentages are read; a relation without an episode ID is dropped; an empty or reversed percentage range is read as the whole episode. A reply without a file ID is an error. There is a fuzz test. The stored back-off reason holds a status code and never an address.

A client without a base URL is disabled (`ErrDisabled`).

## What is and is not validated

The tests run against `testfakes.AniZip`, whose replies were shaped after real ones seen by hand. The client was run against the live service once, by hand, on 2026-11-30 (six anime; see `docs/development-status.md`). The image URLs of those replies were all on `artworks.thetvdb.com`. No automated test contacts ani.zip. The file client is tested against `testfakes.AniZipFiles`, whose record has the shape of a real reply and synthetic values; it was never run against the live service.
