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

`Parse` is tolerant, because nothing documents the reply: a number written as a string, a timestamp where a date is expected, `null`, or a field of another type is read as empty; an episode entry that cannot be read is counted in `Mapping.Skipped`; only a body that is not a JSON object is an error. `overview` is used before `summary`, `airDate` before `airdate`, `runtime` before `length`. There is a fuzz test.

## What is and is not validated

The tests run against `testfakes.AniZip`, whose replies were shaped after real ones seen by hand. The client was run against the live service once, by hand, on 2026-11-30 (six anime; see `docs/development-status.md`). The image URLs of those replies were all on `artworks.thetvdb.com`. No automated test contacts ani.zip.
