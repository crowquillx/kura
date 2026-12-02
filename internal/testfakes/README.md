# internal/testfakes

`httptest` fakes of the external services Kura talks to, and the synthetic dataset the acquisition tests run on. Only tests import this package.

Every fake but `Sonarr` is written from the documents under `docs/research/` and from nothing else. None is a recording of a live service; `Sonarr` serves two saved replies of one. A test that passes against a fake shows that Kura does what the research document says the service expects; it shows nothing about the live service.

| Fake | Written from | Behaviour it pins |
|---|---|---|
| `Prowlarr` | acquisition-and-storage.md, section 8 | `X-Api-Key`; JSON search with `infoHash`, `magnetUrl` and a proxied `downloadUrl` that carries the key; per-indexer XML feed with `infohash` and no `magneturl`; 429 with `Retry-After` |
| `Torznab` | section 8 | `t=caps`, `t=search`, `t=tvsearch`; an `<error>` document with HTTP 200 |
| `Decypharr` | sections 1 to 5 | Bearer token; mandatory category; a synchronous add that is the cache check (404 `torrent_not_cached`, 451, 400, 502); `hashes` not split on `|`; `pausedUP` with progress 1; flat symlinks under `<download>/<category>/<name>/` into `<mount>/__all__/<name>/`; one entry per hash; deletes that never touch the provider except `DELETE /api/torrents/...?removeFromDebrid=true`; SABnzbd modes including a `get_config` that counts calls; `GET /api/repair/health` with the `EntryHealth` fields of the research's "Repair" section (`SetBroken`, `ClearBroken`, `SetHealthStatus`; the envelope of the reply is not in the research and is the fake's guess: a bare list, or an object when asked), counting reads and refusing every non-GET on a repair route |
| `SeaDex` | mappings-and-parsing.md, section 4 | PocketBase list shape with `expand.trs`; `<redacted>` hashes |
| `AnimeTosho` | anidb-identification.md, section 2.4 | `json?show=torrent&btih=`; upper-case hashes on some entries |
| `AniZipFiles` | anidb-identification.md, section 2.6, and one reply by file ID read by hand on 2026-12-01 | `GET /file/ed2k/{ED2K}` and `GET /file/{id}`; 404 for an unknown hash; a status and a `Retry-After` on demand; records the `User-Agent`. `AniZipFileSample` has the fields, order and types of the real reply and synthetic values; `relations` entries use the field names a Shoko plugin reads, which no seen reply confirms |
| `AniDBUDP` | anidb-identification.md, sections 1.1 to 1.5; and, for what that document lacks, the UDP API definition as `internal/anidb/README.md` describes it (from recollection, unverified) | A loopback UDP socket. `AUTH` with `protover=3`, `enc=UTF8`, client name and version (`500`, `503`, `504`, `505`); sessions (`501`, `506`); `LOGOUT`, `PING`; `FILE` by size and ED2K with the reply built from the requested `fmask` and `amask` out of its own copy of the mask tables; an unused mask bit is `505`; `EPISODE`; the tag echoed first; reply escaping; scripted replies (`555`, `6xx`, silence); a stale packet before the reply |
| `AniDBHTTP` | anidb-identification.md, section 1.6, and the document format as that README lists it | `request=anime` with `client`, `clientver`, `protover=1`; gzip; `<error>` documents for a ban, an unknown client and an unknown anime; HTTP status failures; an image host under `/images/main/` |
| `Sonarr` | Not from the research: from two replies of a real Sonarr v4, `GET /api/v3/qualityprofile` (the profile "Anime Remux") and an excerpt of `GET /api/v3/customformat` (32 of its 55 formats, select options cut away), under `testdata/sonarr/`. The formats are the public TRaSH Guides and Dumpstarr anime formats | `X-Api-Key` (401 without it, and with a key in the query); the three routes Kura reads; read-only; a status on demand; scores, profile fields and formats changed between two syncs |

`FakeClock` is a clock whose `Sleep` advances it and returns at once, so the tests observe the four-second spacing without waiting for it. `AniDBAnimeXML` renders a synthetic anime document; nothing in it is AniDB data.

The dataset (`data.go`, `testdata/`) is three invented anime: "Kura no Shiro" (aid 800001), "Kura no Shiro Zoku" (800002) and "Nagai Tabi (2019)" (800003).
