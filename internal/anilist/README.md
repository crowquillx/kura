# internal/anilist

Reads anime records and their relations from AniList's public GraphQL API (`https://graphql.anilist.co`). No account, no key: reads need none. Since 2026-12-01 it also holds the account part (below). It is the only package that talks to AniList.

Kura uses it for two things when AniDB is not configured: the facts of a show (titles in English, romanised and native form, description, dates, status, genres, studios, score, cover and banner) and the relations that tie anime into a franchise.

Each record also carries `nextAiringEpisode` (`Media.NextAiringEpisode`: the episode number in AniList's numbering of the entry and its air time as a Unix time), added on 2026-12-03 to the same query at no extra request. The application reads it for when a monitored episode becomes wanted and for when an airing anime is refreshed. The field is from AniList's published schema and the research notes (`docs/research/mappings-and-parsing.md`, section 3); **it has not been read from the live API**, and the fake returns it as the schema describes it.

```go
c := anilist.New(anilist.Config{Endpoint: anilist.DefaultEndpoint}, cache)
media, err := c.Media(ctx, []int{20, 1735}, false)
found, truncated, err := c.Walk(ctx, []int{20}, map[string]bool{"PREQUEL": true, "SEQUEL": true}, 0, false)
```

## Conduct

- One query, `Page.media(id_in: …, type: ANIME)`, for up to 50 anime per request. A franchise walk asks for one level of the relation graph per request.
- At most `PerMinute` requests in any minute (default 20) and at least `Interval` between two (default 1.5 s). AniList documents a limit per minute (90, lowered to 30 while the API is degraded).
- A `429` is answered by waiting for `Retry-After` once; a second one fails the call. Nothing else is retried more than once.
- Every record is cached by the caller's `Cache` (SQL table `anilist_media`): 7 days for a finished anime, 1 day otherwise, and never fetched again within 12 hours whoever asks. An ID AniList does not know is cached as such.
- When AniList cannot be reached, whatever the cache holds is returned together with the error. A failure is never cached.
- A client without an endpoint is disabled (`ErrDisabled`) and serves the cache only. The application passes no endpoint in tests.
- Replies are capped at 4 MiB. Errors carry no URL.

## Search (`Client.Search`, since 2026-12-02)

`Search(ctx, text, limit)` asks `Page.media(search: …, type: ANIME, sort: [SEARCH_MATCH])` for at most `MaxSearch` (25) anime, with the same fields as `Media`, and puts every record it gets into the cache. The text is trimmed and cut to 100 characters. It passes the same limiter as every other request. The application asks it only when a person searches with "Search AniList too" and the text has at least three characters, and remembers each search for 10 minutes. **Tested against the fake only**; the search query has not been sent to the live API.

## What is and is not validated

The tests run against `testfakes.AniList`, written from AniList's published schema. The client was run against the live API once, by hand, on 2026-11-30 (six anime, 42 records fetched; see `docs/development-status.md`). No automated test contacts AniList.

Not handled: pagination of the answer (a request never asks for more than one page holds) and AniList's `X-RateLimit-Remaining` header (the client's own limit is lower than the documented one).

## The account part (`account.go`, since 2026-12-01)

`OAuth.AuthorizeLink`, `Client.Exchange`, `Viewer`, `Lists` and `SaveProgress`: the authorization-code grant and the queries that need a token. Every request passes the same per-minute gate and spacing as the anonymous ones. `Lists` reads `MediaListCollection` in chunks of 500 entries and joins the chunks of one list. A refused token is `ErrUnauthorized`; a refused exchange is `ErrOAuth` with the endpoint's error word and never its message, which may echo the request. `SaveProgress` is the outbound mutation; the application never calls it with anything, because it has no watch data.

**Never run against AniList.** Written from the published documentation as recalled: the two OAuth addresses, whether `state` is echoed to the redirect URI, the JSON body of the token request, the `401` shape of a refused token, and the fields of `MediaListCollection` are all unverified. The fake in `internal/testfakes` was written by the same hand from the same recollection.
