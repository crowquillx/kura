# internal/extindex

An optional client for the AnimeTosho-successor JSON API, by info hash. Off by default: setting `index.animetosho.enabled`; the host is `index.animetosho.base_url`.

**Not validated against a live service.** The tests use a fake written from [docs/research/anidb-identification.md](../../docs/research/anidb-identification.md), section 2.4. The successor has one operator and no published terms.

`Client.Torrent(infoHash)` calls `GET /json?show=torrent&btih=<hash>` and returns the torrent's file list: per file the name, the exact size, the ED2K and the CRC32. Both hits and misses are cached for a day; requests are spaced 3 seconds apart.

`Client` implements `identify.ExternalIndex`:

- `FilesByInfoHash` returns the file list.
- `AniDBFile(ed2k, size)` returns the AniDB file record for a hash the index supplied and the file's exact size, through `Client.AniDB`: a function `internal/app` installs. It asks ani.zip's file API first when that channel is on (ADR 0023) and otherwise, or when ani.zip has no usable record, the UDP client of `internal/anidb` through its limiter. This package never talks to AniDB itself. While no function is installed it returns `ErrAniDBLookupUnavailable`; while AniDB is off or unconfigured the function returns `anidb.ErrDisabled` or `anidb.ErrNotConfigured`. Not validated against AniDB.

What the file list is used for: `Torrent.Manifest(name, size)` returns manifest evidence when the index lists a file of exactly that base name and size. That raises the confidence of an identification and records the ED2K for the AniDB lookup. `Torrent.BySize(size)` returns the torrent's files of exactly that byte length, whatever their names, for a backend file whose own name is obfuscated; the importer accepts such a match only one-to-one. **The file list alone never produces tier `verified`.** `verified` needs an AniDB file record for that ED2K and the exact size; the scheduled job `anidb_file_lookups` of `internal/app` asks for it, at ani.zip's file API first and at AniDB for what ani.zip lacks, and the claim is then labelled "hash from index" (with "file record from ani.zip" when that is where the record came from) with `content_verified` false. This index is the only source of an ED2K in Kura: while it is off, no file has one and no file lookup is made anywhere.
