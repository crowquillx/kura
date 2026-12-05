# internal/tmdb

Reads TV series records from The Movie Database (TMDB) for one purpose: the poster of each season, the specials (season 0) included, which no other source of Kura's has ([ADR 0029](../../docs/adr/0029-tmdb-season-posters.md)). It is the only package that talks to TMDB, and it imports only `netguard`.

```go
c := tmdb.New(tmdb.Config{BaseURL: tmdb.DefaultBaseURL, Key: key}, cache)
res, err := c.Get(ctx, 61663, false)          // res.Series.Season(0).PosterPath
url := c.ImageURL(s.PosterPath, tmdb.PosterSize) // https://image.tmdb.org/t/p/w780/…
```

## Conduct

| Rule | Value |
|---|---|
| Request | `GET /3/tv/{series_id}` only |
| Key | The operator's own; Kura ships none. A read access token (with dots, a JWT) goes in `Authorization: Bearer`; a v3 key in `api_key`. The key never appears in an error: `netguard` strips the URL from transport errors |
| Spacing | 250 ms between requests (`DefaultInterval`) |
| Cache | The caller's `Cache` (SQL table `tmdb_series`). A reply is used for 30 days (`MaxAge`) and never fetched twice within 12 hours (`MinAge`), forced or not. A 404 is cached like a reply |
| Retention | The application deletes replies older than 180 days (TMDB's terms allow six months) |
| Failures | One retry after a `429` or `5xx`, honouring `Retry-After`. A `401` is `ErrUnauthorized` and is not cached. When TMDB cannot be reached, an older cached reply is returned with the error |
| Reply cap | 2 MiB |
| Disabled | Without a base URL or a key (`ErrDisabled`); the cache still answers |

## Parsing

`Parse` is tolerant: a number written as a string is read, a field of another type is empty, a season that cannot be read or repeats a number is skipped. Only a body that is not a JSON object, or one without a series ID, is an error. An image path is kept only if it is one segment with a leading slash, letters, digits, `_`, `-` and `.`, and ends in `.jpg`, `.jpeg` or `.png`, so a reply cannot steer an image URL to another host or path. There is a fuzz test.

## What is and is not validated

The tests run against `testfakes.TMDB`, written from TMDB's published API reference (`docs/research.md`, "TMDB"). **The client was never run against TMDB**, and no real reply was seen. No test contacts TMDB.
