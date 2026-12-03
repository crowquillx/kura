# internal/seadex

Reads SeaDex, the list of the best release per anime, and uses it two ways.

**Not validated against a live service.** The client has not been run against SeaDex. The tests use a fake written from [docs/research/mappings-and-parsing.md](../../docs/research/mappings-and-parsing.md), section 4. SeaDex publishes no terms and no rate limit; it is off by default.

- `Client.Entry(anilistID)`: `GET /api/collections/entries/records?filter=alID=<id>&expand=trs&perPage=500&skipTotal=true`. The base URL is configurable (default `https://seadex.moe`).
- `Client.ForAnime(index, aid)`: SeaDex is keyed by AniList ID, so the AniDB anime is mapped through `mapping.Index.Links`. An anime with no AniList link has an empty listing.
- Every answer, including "no entry", is cached (default 6 hours). Requests are spaced 2 seconds apart and carry a User-Agent that names Kura.

Marking search results: `Listing.Mark(infoHash, files)` returns `best`, `alt` or nothing. The info hash decides when both sides have one. For a private tracker SeaDex writes the literal `<redacted>` instead of the hash; such a record, and any release without a hash, matches only when the file list is equal: the same number of files, each with the same base name and the same byte length.

Manifest evidence: `Listing.Manifest(infoHash, name, size)` returns an `identify.ManifestEntry` when a SeaDex record of the anime lists a file of exactly that base name and size. `internal/identify` uses it to raise confidence (see [docs/identification.md](../../docs/identification.md)). `Listing.BySize(size)` returns every file of the anime's records with exactly that byte length, whatever its name and info hash (one entry per base name, the best-marked record's), for an acquired file whose own name is obfuscated; the importer accepts such a match only one-to-one.

## Limits

- No local mirror and no incremental sync: one request per AniList ID, cached.
- A torrent that spans several AniList entries is seen once per entry.
- SeaDex's `notes`, `incomplete` and `tags` are read and not used.
