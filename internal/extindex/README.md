# internal/extindex

An optional client for the AnimeTosho-successor JSON API, by info hash. Off by default: setting `index.animetosho.enabled`; the host is `index.animetosho.base_url`.

**Not validated against a live service.** The tests use a fake written from [docs/research/anidb-identification.md](../../docs/research/anidb-identification.md), section 2.4. The successor has one operator and no published terms.

`Client.Torrent(infoHash)` calls `GET /json?show=torrent&btih=<hash>` and returns the torrent's file list: per file the name, the exact size, the ED2K and the CRC32. Both hits and misses are cached for a day; requests are spaced 3 seconds apart.

`Client` implements `identify.ExternalIndex`:

- `FilesByInfoHash` returns the file list.
- `AniDBFile` always returns `ErrAniDBLookupNotImplemented`. Kura has no AniDB client.

What the file list is used for: `Torrent.Manifest(name, size)` returns manifest evidence when the index lists a file of exactly that base name and size. That raises the confidence of an identification and records the ED2K for a later AniDB lookup. **It never produces tier `verified`.** `verified` needs an AniDB file record, and nothing obtains one.
