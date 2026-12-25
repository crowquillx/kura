# internal/indexer

Searches indexers, normalises what they return, plans the queries for an anime and places every result on AniDB episode coordinates.

**One live search so far.** On 2026-12-01 a search ran against a real Prowlarr whose indexers are debrid scraper Torznab feeds; the default categories, the batch rules and the title cleaning below changed because of it. RSS, direct Torznab and Newznab indexers and Nyaa have not been run live. The tests use fakes (`internal/testfakes`) written from [docs/research/acquisition-and-storage.md](../../docs/research/acquisition-and-storage.md), section 8.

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
- `Download(link)` fetches the file behind a download link the indexer listed (the acquisition engine uses it for an NZB): the same rate limiter, request counter, body cap and address rule as a search, no cache, no added header (the link may point at another host and carries its key as given). A redirect is not followed and comes back as `bad_response`. Not run against a live indexer or Prowlarr.

## Search planning

`Plan(aid, titles, wanted, index, options)` returns the queries in the order to send them, deduplicated and capped (default 8).

- Titles come from a `TitleSource`. `IndexTitles` serves the dataset titles: the main title, then official English and romanised titles, then synonyms, at most two. `MergedTitles` adds the titles of a richer source, AniDB's own list, after them.
- `QueryTitle` turns punctuation into spaces and drops a trailing year.
- Per wanted episode: the AniDB-relative number, the series-absolute number when `ToProvider(ref, "tvdb", "absolute")` gives a different one, and `SxxEyy` from `ToProvider(ref, "tvdb", "aired")`.
- Batch forms: the bare title, `Title Batch`, `Title BD`, `Title Sxx`. A main title that ends in its season (`Vinland Saga Season 2`, `2nd Season`, `S2`; `SeasonStem`) is also searched as `Stem S2` and `Stem S02`, right after the titles, and gets no `Title Sxx`: release groups write the season so, and an index that matches every word does not find their releases by the AniDB title.
- Up to two wanted episodes: the bare title, the episode queries, then the batch forms. More: the batch forms first.
- `PlanOptions.Only` keeps the batch forms alone (`OnlyBatch`: the titles and their batch forms) or the episode queries alone (`OnlyEpisodes`). The engine's pack-first search of a finished anime sends the first, then the second for what no pack covers.

## Resolution

`Resolve` runs `identify.Identify` on the release title, with the search context when there is one. It returns the coverage (a set of `EpisodeRef`), the confidence, the anime, and `OffTarget` when the release belongs to another anime than the one searched.

A title with no episode number resolves only as a batch of exactly one candidate anime; its coverage is then every regular episode the datasets know, with `Assumed` set. It is a batch when something marks it (a batch, complete or season word, `Files` above 1) or, for an anime of several episodes, when its size is from 80 MB to 15 GB per regular episode. The confidence is 0.75 when the size fits and either a marker is there or the size is at least three times the largest plausible episode; otherwise 0.50, which the engine does not grab without a person. A year in the title more than 1 away from the anime's stops the assumption (`year_mismatch`), and so does a stated number of episodes the anime does not have (`episode_count_mismatch`); a title that names a volume or a disc range is not a batch. `otherWork` caps any resolved web release in 2160p, HDR or Atmos of an anime from before `NativeUHDWebYear` at 0.50 (`likely_other_work`), as it does a stated count whose size per episode fits none. `Recheck` applies the guards that need the anime's year to a result resolved without one, and `WebBatchPolicy` caps an assumed web or scene-style batch that nothing vouches for (`batch_unvouched`); both are called by `acquire.Engine.Judge`, which knows the year from stored metadata, the profile's groups and SeaDex. `Resolve` itself fetches nothing: the year and the episode count reach it through the title index and `identify.Context`. The table is in [docs/acquisition.md](../../docs/acquisition.md#batches-without-numbers).

## Limits

- No paging: one request of up to `MaxResults` (100) per query.
- Categories are sent as configured. With none configured both 5000 (TV) and 5070 (TV/Anime) are sent: an indexer that files anime under plain TV returns nothing for 5070 alone. Custom category IDs from caps are not added automatically.
- `t=movie` is not used.
- Whether Prowlarr's `/api/v1/search` answers an empty query was not checked; RSS therefore uses the per-indexer feed.
- The dataset titles are few. An alternate title that the datasets lack is not searched, and a result under such a title resolves to nothing.
