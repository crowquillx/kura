# internal/testfakes

`httptest` fakes of the external services Kura talks to, and the synthetic dataset the acquisition tests run on. Only tests import this package.

Every fake is written from the documents under `docs/research/` and from nothing else. None is a recording of a live service. A test that passes against a fake shows that Kura does what the research document says the service expects; it shows nothing about the live service.

| Fake | Written from | Behaviour it pins |
|---|---|---|
| `Prowlarr` | acquisition-and-storage.md, section 8 | `X-Api-Key`; JSON search with `infoHash`, `magnetUrl` and a proxied `downloadUrl` that carries the key; per-indexer XML feed with `infohash` and no `magneturl`; 429 with `Retry-After` |
| `Torznab` | section 8 | `t=caps`, `t=search`, `t=tvsearch`; an `<error>` document with HTTP 200 |
| `Decypharr` | sections 1 to 5 | Bearer token; mandatory category; a synchronous add that is the cache check (404 `torrent_not_cached`, 451, 400, 502); `hashes` not split on `|`; `pausedUP` with progress 1; flat symlinks under `<download>/<category>/<name>/` into `<mount>/__all__/<name>/`; one entry per hash; deletes that never touch the provider except `DELETE /api/torrents/...?removeFromDebrid=true`; SABnzbd modes including a `get_config` that counts calls |
| `SeaDex` | mappings-and-parsing.md, section 4 | PocketBase list shape with `expand.trs`; `<redacted>` hashes |
| `AnimeTosho` | anidb-identification.md, section 2.4 | `json?show=torrent&btih=`; upper-case hashes on some entries |

The dataset (`data.go`, `testdata/`) is three invented anime: "Kura no Shiro" (aid 800001), "Kura no Shiro Zoku" (800002) and "Nagai Tabi (2019)" (800003).
