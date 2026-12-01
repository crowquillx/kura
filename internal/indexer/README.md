# internal/indexer

Searches indexers, normalises what they return, plans the queries for an anime and places every result on AniDB episode coordinates.

**Not validated against a live service.** Nothing here has been run against a real Prowlarr, a real Torznab or Newznab indexer, or Nyaa. The tests use fakes (`internal/testfakes`) written from [docs/research/acquisition-and-storage.md](../../docs/research/acquisition-and-storage.md), section 8.

## Clients

| Kind | Calls | Key |
|---|---|---|
| `prowlarr` | `GET /api/v1/indexer` (capabilities), `GET /api/v1/search` (search), `GET /{id}/api?t=search` per enabled upstream indexer (RSS) | `X-Api-Key` header on the REST routes; `apikey=` on the feed, which accepts nothing else |
| `torznab`, `newznab` | `GET <base>/api?t=caps`, `t=search`, `t=tvsearch` | `apikey=` |

- Prowlarr's JSON is the primary path: it carries the info hash and the magnet. Its Torznab XML carries the hash and no `magneturl`, so for RSS items the magnet is built from the hash.
- `t=tvsearch` is sent only when the caps list `season` and `ep`; otherwise the same text goes as `t=search`.
- `torznab:attr` and `newznab:attr` are read alike. A Newznab `<error>` document with HTTP 200 is an error; codes 100 to 102 are `auth`.
- One `Client` per indexer holds the rate limiter (default 30 requests a minute), the response cache (default 10 minutes, 256 entries) and the cached caps. Reuse it.
- Retries, `Retry-After`, the body cap (16 MiB), timeouts and the address rule come from `internal/netguard`.
- An `Error` has a code (`auth`, `rate_limited`, `unavailable`, `bad_response`, `blocked_address`, `indexer_error`) and never holds the request URL.

## Search planning

`Plan(aid, titles, wanted, index, options)` returns the queries in the order to send them, deduplicated and capped (default 8).

- Titles come from a `TitleSource`. `IndexTitles` serves the dataset titles: the main title, then official English and romanised titles, then synonyms, at most two. A richer source plugs in there.
- `QueryTitle` turns punctuation into spaces and drops a trailing year.
- Per wanted episode: the AniDB-relative number, the series-absolute number when `ToProvider(ref, "tvdb", "absolute")` gives a different one, and `SxxEyy` from `ToProvider(ref, "tvdb", "aired")`.
- Batch forms: the bare title, `Title Batch`, `Title BD`, `Title Sxx`.
- Up to two wanted episodes: the bare title, the episode queries, then the batch forms. More: the batch forms first.

## Resolution

`Resolve` runs `identify.Identify` on the release title, with the search context when there is one. It returns the coverage (a set of `EpisodeRef`), the confidence, the anime, and `OffTarget` when the release belongs to another anime than the one searched.

A title with no episode number resolves only when it is marked as a batch and exactly one anime is a candidate; its coverage is then every regular episode the datasets know, with `Assumed` set and confidence 0.50. The engine does not grab such a release without a person.

## Limits

- No paging: one request of up to `MaxResults` (100) per query.
- Categories are sent as configured (default 5070). Custom category IDs from caps are not added automatically.
- `t=movie` is not used.
- Whether Prowlarr's `/api/v1/search` answers an empty query was not checked; RSS therefore uses the per-indexer feed.
- The dataset titles are few. An alternate title that the datasets lack is not searched, and a result under such a title resolves to nothing.
