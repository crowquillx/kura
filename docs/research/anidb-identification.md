# Identifying anime files against AniDB without reading them

Research date: 2026-11-30. Every fact below carries its source. Live requests were limited to a handful per service; none were sent to the AniDB UDP or HTTP APIs.

## Summary

- AniDB's only public "give me the file record" lookups are `FILE` by `fid`, by `size+ed2k`, and by anime + group + episode number. There is no lookup by size alone, CRC32, MD5 or SHA-1.
- The ED2K hash does not have to come from the local file. AnimeTosho-style indexes download each torrent, hash every file, and publish `ed2k` + exact byte size keyed by torrent info hash. A real ED2K taken from such an index resolved to a real AniDB `fid`/`aid`/`eid` in both samples tried here, without touching any video.
- The original AnimeTosho (animetosho.org) is frozen. Ingestion stopped on 2026-05-09 and its feed and storage hosts no longer resolve. A successor, "Anime Tosho NEW" (animetosho.net), runs the same JSON API with per-file hashes and is live. Its AniDB `fid` field is always null in the samples; its `aid`/`eid` are title-parse guesses.
- `files.ani.zip` is an unofficial mirror of AniDB file records with `GET /file/ed2k/{hash}` and `GET /file/{fid}`. It works without an AniDB account and returned records minutes old. Its client author calls it "semi-private", and no terms were found.
- A hashless design is workable if identity is stored as a claim with provenance, and "verified" is reserved for a match against an AniDB file record.

## Sources and how they were read

| Source | How | Notes |
|---|---|---|
| AniDB UDP API definition | Mirror of the wiki page in `alysson-souza/webaom`, `docs/udp-api-definition.md` | The wiki itself (`wiki.anidb.net`) answers non-browser clients with a Cloudflare 403 challenge, and the Wayback Machine was unreachable. The mirror carries the wiki's own header: version 0.03.730 (2015-03-25), `protover` 3. |
| AniDB HTTP API and title dump rules | Secondary: `tsukeero/anidb-udp-client`, `future-work-plans/http-client.md` (notes checked live by its author on 2026-10-29/30), a search snippet of the wiki page, and Shoko's source | Not read first-hand. Treated as unverified where it matters. |
| ShokoServer | Shallow clone of `ShokoAnime/ShokoServer` at `c5f20fc` | v6 release provider architecture. |
| Shoko plugins | `ShokoAnime/Shoko.Plugin.OfflineImporter`, `funniray/AnizipShokoProvider` (`22c35ab`), `Jurrer/ShokoAniE` | No AnimeTosho-based release provider exists in the ShokoAnime org or in GitHub code search. |
| AnimeTosho (legacy) | animetosho.org pages (home, `/about`, `/about/data`, `/about/shutdown2`, one view page, one file page) and the now-public source: `animetosho/animetosho-updater`, `animetosho-website`, `animetosho-setup`, `anidb-tcp-client` | Code is CC0 / public domain per its READMEs. |
| Anime Tosho NEW | 8 requests to `feed.animetosho.net` and `animetosho.net/about` | Live. |
| ani.zip | 2 requests to `files.ani.zip`, 1 to `api.ani.zip` | Live. |
| Nyaa | 2 RSS requests | Live. |
| Nakama (`shoko-companion`) and `faketosho` | Local source reading | See sections 3.6 and 2.8. |

## 1. AniDB

### 1.1 Lookups that resolve a file

From the UDP API definition, `FILE: Retrieve File Data`:

```
FILE fid={int4 id}&fmask={hexstr fmask}&amask={hexstr amask}
FILE size={int8 size}&ed2k={str ed2khash}&fmask=...&amask=...
FILE aname={str anime name}&gname={str group name}&epno={int4 episode number}&fmask=...&amask=...
FILE aname={str anime name}&gid={int4 group id}&epno=...
FILE aid={int4 anime id}&gname={str group name}&epno=...
FILE aid={int4 anime id}&gid={int4 group id}&epno=...
```

Replies: `220 FILE` (data list), `322 MULTIPLE FILES FOUND` (`{fid 0}|{fid 1}|...`), `320 NO SUCH FILE`.

| Lookup | Needs | Returns | Use without hashing |
|---|---|---|---|
| `size + ed2k` | Exact byte size and ED2K | One file record | Yes, when the ED2K comes from an index (section 2) |
| `fid` | AniDB file id | One file record | Yes, to read `size`, `crc32`, `md5`, `sha1` of a candidate and compare |
| `aid/aname + gid/gname + epno` | Anime, group, episode number | One record or a list of fids | Yes, as candidate discovery. The docs say both "Only the first matching file is returned when aname, gname and epno is used" and list `322 MULTIPLE FILES FOUND`; which one applies to which variant is unresolved |

There is no `FILE` variant by size alone, CRC32, MD5 or SHA-1. The document says of the masks: "There is **no** provision to retrieve all fields", and requesting an unused or reserved bit returns an "illegal input" error.

### 1.2 What a file record contains

`fid` is always the first field. The rest is selected by `fmask` (5 bytes) and `amask` (4 bytes), in table order.

| fmask byte | Bit 7 | Bit 6 | Bit 5 | Bit 4 | Bit 3 | Bit 2 | Bit 1 | Bit 0 |
|---|---|---|---|---|---|---|---|---|
| 1 | unused | `aid` | `eid` | `gid` | mylist id | other episodes | IsDeprecated | state |
| 2 | size | ed2k | md5 | sha1 | crc32 | unused | video colour depth | reserved |
| 3 | quality | source | audio codec list | audio bitrate list | video codec | video bitrate | video resolution | file type (extension) |
| 4 | dub language | sub language | length in seconds | description | aired date | unused | unused | anidb file name |
| 5 | mylist state | mylist filestate | mylist viewed | mylist viewdate | mylist storage | mylist source | mylist other | unused |

| amask byte | Fields (bit 7 to bit 0) |
|---|---|
| 1 | anime total episodes, highest episode number, year, type, related aid list, related aid type, category list, reserved |
| 2 | romaji name, kanji name, english name, other name, short name list, synonym list, unused, unused |
| 3 | `epno`, ep name, ep romaji name, ep kanji name, episode rating, episode vote count, unused, unused |
| 4 | group name, group short name, unused ×5, date aid record updated |

`state` is a bit field:

| Value | Meaning |
|---|---|
| 1 | `FILE_CRCOK`: file matched official CRC |
| 2 | `FILE_CRCERR`: file did not match official CRC |
| 4 / 8 / 16 / 32 | version 2 / 3 / 4 / 5 |
| 64 | uncensored |
| 128 | censored |

Multi-episode and partial files: the primary `eid` is one field, and "other episodes" (byte 1, bit 2) is a list where "episode IDs will be followed by an integer **percentage** that indicate the percentage of the related episode this file covers. Typically 100%, there are cases where it will be 50, 30, or other values. This value provides no indication where, within an episode, the file represents."

Documented example:

```
> FILE size=177747474&ed2k=70cd93fd3981cc80a8ea6a646ff805c9&fmask=7FF8FEF8&amask=C000F0C0&s=xxxxx
< 220 FILE
312498|4688|69260|4243|0||0|1|177747474|70cd93fd3981cc80a8ea6a646ff805c9|b2a7c7d591333e20495de3571b235c28|7af9b962c17ff729baeee67533e5219526cd5095|a200fe73|high|DTV|Vorbis (Ogg Vorbis)|104|H264/AVC|800|704x400|japanese|english'english'english|1560||1175472000|26|26|01|The Wings to the Sky|Sora he no Tsubasa|????|#nanoha-DamagedGoodz|Nanoha-DGz
```

Shoko requests `fmask=7700C0D900`, `amask=000000C0` (`Shoko.Server/Providers/AniDB/UDP/Info/RequestGetFile.cs`): ids, other episodes, deprecated, state, quality, source, languages, description, aired date, filename, group names. It does not request size, hashes or length, because it already hashed the file. A hashless client should also ask for byte 2 (size, ed2k, md5, sha1, crc32) and length, for example `fmask=77F8C0F900&amask=000080C0`. That mask is derived from the table and untested.

### 1.3 Related commands

- `EPISODE eid={eid}`, `EPISODE aid={aid}&epno={n}`, `EPISODE aname={name}&epno={n}` return `{eid}|{aid}|{length}|{rating}|{votes}|{epno}|{eng}|{romaji}|{kanji}|{aired}|{type}`. Length is in minutes. `epno` carries a prefix for specials: S, C (credits), T (trailer), P (parody), O (other); `type` is 1 to 6 in that order.
- `GROUPSTATUS aid={aid}[&state={n}]` returns one line per group: `{gid}|{group name}|{completion state}|{last episode number}|{rating}|{votes}|{episode range}`. It lists which groups released which episode ranges, not files. Results are filtered by the languages in the user's profile, and "additional groups will be silently discarded" when a packet is full.
- `GROUP`, `ANIME`, `UPDATED` exist; none of them list files.

### 1.4 Files of an episode, or of a group for an anime

- UDP: only `FILE aid+gid+epno` (one fid or a fid list), then `FILE fid=` per candidate.
- HTTP `request=anime`: episodes, no files.
- Website: anime, episode and group pages list files with size, CRC and hashes. That is website-only. The API rules forbid using AniDB to build a copy ("Anti Leech Protection"), and the site sits behind a Cloudflare challenge.
- A full local file table existed only through AniDB's private TCP API, which AnimeTosho had and which needs a key that is not available (`animetosho/anidb-tcp-client` README: "this application doesn't work ... I will *not* provide an API key").

### 1.5 UDP rules

Quoted from the UDP API definition:

- Registration: "If you want to create a client you have to register it". `AUTH` requires `client={str clientname}&clientver={int4 clientversion}` and can answer `503 CLIENT VERSION OUTDATED` or `504 CLIENT BANNED - {str reason}`. Shoko uses its own registered names (`ommserver` for UDP, `animeplugin` for HTTP); a new project must register its own and must not reuse them.
- Login: every command except `PING`, `ENCRYPT`, `ENCODING`, `AUTH` and `VERSION` needs a session, so each Kura install needs an AniDB user account.
- Short term: "A Client MUST NOT send more than 0.5 packets per second (that's one packet every two seconds, not two packets a second!)". Enforced "after the first 5 packets".
- Long term: "A Client MUST NOT send more than one packet every four seconds over an extended amount of time."
- Over the limit: "all further UDP packets from that client will be dropped without feedback until the client's packet rate is back down to acceptable levels." Also "Abusive clients may be banned completely", with `555 BANNED {reason}` as a reply to any command.
- Caching: "A client should locally cache FILE/EP/ANIME/GROUP/... info wherever possible for extended amounts of time." A scanner "shall only check those files which were unknown to AniDB at the time of the last check." And: "Later versions of the API might enforce this by banning clients which ask for the same information more than once every week/month."
- Anti-leech: "The API should not be used to 'download' AniDB. If such attempts are detected you will get banned."
- Replies never exceed 1400 bytes; long string fields are truncated without warning.

Shoko's defaults as a working reference: base rate 2 s, slowing to 6 s after sustained use (`Shoko.Server/Settings/AnidbRateLimitSettings.cs`), and it waits 1.5 hours after a UDP ban and 12 hours after an HTTP ban before trying again (`Shoko.Server/Providers/AniDB/AniDbBanState.cs`). Those waits are Shoko's choice, not documented AniDB ban lengths.

### 1.6 HTTP API

Not read first-hand (see sources). What the secondary sources and Shoko agree on:

- URL: `http://api.anidb.net:9001/httpapi?request=anime&client={name}&clientver={int}&protover=1&aid={aid}`. Plain HTTP, gzip XML. Shoko builds exactly this (`Shoko.Server/Providers/AniDB/HTTP/RequestGetAnime.cs`).
- The client must be registered, separately from the UDP client. Wiki snippet: "All users of the HTTP XML API need to be registered and have to provide their registered client identifier and version number on each request."
- `request=anime` returns the episode list with eids:

  ```xml
  <episodes>
    <episode id="1" update="2011-07-01">
      <epno type="1">1</epno>
      <length>25</length>
      <airdate>1999-01-03</airdate>
      <rating votes="28">3.31</rating>
      <title xml:lang="en">Invasion</title>
    </episode>
  </episodes>
  ```

  `episode id` is the `eid`; `epno type` is 1 to 6 as in the UDP `EPISODE` command.
- Limits as reported by the secondary source: requesting the same dataset more than once a day can get the client banned; at most one request every 2 seconds. Errors come as a body such as `<error>Banned</error>`, not as HTTP status codes.
- There is no search request and no file data.

### 1.7 Daily title dump

- Location: `anime-titles.xml.gz` and `anime-titles.dat.gz` under `anidb.net/api/` (Shoko: `https://anidb.net/api/anime-titles.xml.gz`, `Shoko.Server/Server/Constants.cs`).
- Rule as quoted by the secondary source from the wiki API page: "YOU DO NOT REQUEST THIS FILE MORE THAN ONCE PER DAY".
- The same source reports that on 2026-10-29 Cloudflare answered curl and Node `fetch` with a 403 challenge for this file, while a browser got it. Whether a registered, well-behaved client can still download it automatically is unresolved, and it decides whether Kura can keep its own title index.
- `.dat` format: `<aid>|<type>|<language>|<title>`, types 1 main, 2 synonym, 3 short, 4 official, 5 kana, 6 title card; titles can contain `|`. About 17,000 anime and 102,000 titles in October 2026.

## 2. AnimeTosho

### 2.1 Status

| Date | Event | Source |
|---|---|---|
| 2026-05-09 | "all updates to Anime Tosho have now been permanently stopped" | animetosho.org home page |
| 2026-09-16 | "The storage/feed server will expire early-mid October and will be shut down... all feeds and API requests will stop working" | animetosho.org home page |
| 2026-11-30 | `feed.animetosho.org` and `storage.animetosho.org` return NXDOMAIN; animetosho.org still serves HTML | DNS and HTTP checks |
| May 2027 | "I'm planning to terminate this website in May 2027" | `/about/shutdown2` |

Any design that depends on `feed.animetosho.org` or `storage.animetosho.org/dbexport` is already dead. What remains is the frozen website, a one-time data dump, the open source code, and successors.

### 2.2 What the original did

From animetosho.org `/about` and `animetosho-updater/README.md`:

- Mirrored TokyoTosho's anime category, Nyaa.si's English-translated anime category, and nekoBT's English-tagged releases. AniDex was scraped historically.
- Downloaded each torrent, computed hashes per file, extracted subtitles, attachments and mediainfo, uploaded to DDL hosts and to Usenet, and stored the NZB.
- Skipped "Most torrents over 16GB in size", plus duplicates and oversized versions such as BD remuxes. A skipped torrent has no file rows and no hashes. Sample: Nyaa 2107610, a 16.18 GB SubsPlease batch, shows "This torrent has not been fetched due to skipping policy".
- Timing: "most single files get mirrored in minutes to hours; batches or larger entries could take days".

### 2.3 Per-torrent and per-file fields

Legacy schema (`animetosho-updater/schema/toto_repl.sql`) and export description (`animetosho-setup/updates/dbexport-readme.php`):

| Level | Fields |
|---|---|
| Torrent (`toto_toto`) | `id`, `tosho_id`, `nyaa_id`, `nyaa_subdom`, `anidex_id`, `nekobt_id`, `name`, `link`, `magnet`, `totalsize`, `dateline`, `added_date`, `completed_date`, `torrentname`, `torrentfiles`, `stored_torrent`, `stored_nzb`, `nyaa_class`, `nyaa_cat`, `btih`, `btih_sha256`, `isdupe`, `deleted`, `aid`, `eid`, `fid`, `gids`, `resolveapproved`, `sigfid`, `srcurl`, `ulcomplete` |
| File (`toto_files`) | `id`, `toto_id`, `type` (0 regular, 1 archive), `filename` (with path), `filesize`, `crc32`, `md5`, `sha1`, `sha256`, `tth`, `ed2k`, `bt2` (BitTorrent v2 per-file root), `crc32k` (CRC32 of the first 1 KB); the export adds `torpc_sha1_*` piece-hash digests |
| File info (`toto_fileinfo`) | Mediainfo text, packed (Zstd + MsgPack) |
| Attachments | Subtitle tracks, fonts, chapters, with language and track number |

The AniDB association lives on the torrent row only. There is no per-file `aid`/`eid`/`fid`.

### 2.4 The JSON API

The legacy handler is `animetosho-website/pages/feed.php`; the successor serves the same shape.

| Query | Meaning |
|---|---|
| `json?show=torrent&id={at id}` | One torrent with files |
| `json?show=torrent&btih={40 hex}` | By v1 info hash (non-duplicate entry) |
| `json?show=torrent&nyaa_id={id}` | By Nyaa id; also `sukebei_id`, `tosho_id`, `anidex_id`, `nekobt_id`. Exactly one must be given |
| `json?q={text}` | Text search over titles; supports `-word`, `"phrase"`, `word*` |
| `json?eid={eid}` | Listing filtered by AniDB episode (confirmed live). The schema has matching indexes for `aid` |
| `api?t=search...` | Newznab/Torznab; no key needed |
| `rss2`, `atom`, `rss2?only_tor=1`, `rss2?only_nzb=1` | Feeds |

There is no query by file hash, file size or filename. The only way from a file to its hashes is through its torrent.

Real response from the successor, `https://feed.animetosho.net/json?show=torrent&id=708825` (trimmed; `btih=d2abfd18...` and `nyaa_id=2192199` return the same object):

```json
{
  "id": 708825,
  "title": "[SubsPlease] Shinja Zero no Megami-sama to Hajimeru Isekai Kouryaku - 08v2 (1080p) [93B33EBD].mkv",
  "source": "nyaa", "source_id": "2192199", "nyaa_id": 2192199,
  "info_hash": "d2abfd18dc81c871a209288409c917de23aeecd8", "info_hash_v2": null,
  "anidb_aid": 19822, "anidb_eid": 318228, "anidb_fid": null, "anidb_gid": 16325,
  "tvdbid": 472640, "tvdb_season": 1, "tmdbid": "288588", "imdbid": null,
  "is_batch": false, "is_dupe": false, "is_seadex": false, "deleted": false,
  "num_files": 1, "total_size": 919569782, "primary_file_id": 1450632,
  "status": "complete", "timestamp": 1796053006,
  "nzb_url": "https://feed.animetosho.net/nzb/708825",
  "torrent_url": "https://storage.animetosho.net/legacy_tosho/storage/torrents/d2a/bfd18...torrent?filename=...",
  "magnet_uri": "magnet:?xt=urn:btih:d2abfd18...",
  "files": [
    {
      "id": 1450632, "torrent_id": 708825, "is_archive": false, "processed": true,
      "filename": "[SubsPlease] Shinja Zero no Megami-sama to Hajimeru Isekai Kouryaku - 08v2 (1080p) [93B33EBD].mkv",
      "size": 919569782,
      "crc32": "93B33EBD",
      "ed2k": "6B75DB9839C7A3D2B991A56C956DF33C",
      "md5": "BBE962C724A6026DD44A8295BE3F74FA",
      "sha1": "09F189630EBE993C5193DB14DAB04B077EBECF2E",
      "sha256": "07E3AD5E69700C3E86447CAF45B5F30EA52F9952C3067185FD60651CBD9CFC14",
      "bt2": null,
      "info": { "mediainfo": "General\nUnique ID : 0 (0x0)\nComplete name : ..." },
      "links": { "gofile": "...", "multiup": "..." }
    }
  ],
  "attachments": [
    { "id": 3844152, "type": "subtitle",
      "info": { "format": "ASS", "language": "English", "language_code": "eng", "name": "English subs", "tracknum": 3, "default": true, "forced": false },
      "url": "https://storage.animetosho.net/attachments/1000e/3e5b.xz?filename=..." }
  ]
}
```

Listing items (`json?q=...`, 75 per page) carry the torrent-level fields only: `id`, `title`, `torrent_name`, `info_hash`, `nyaa_id`, `num_files`, `total_size`, `timestamp`, `status`, `anidb_aid`, `anidb_eid`, `anidb_fid`, `nzb_url`, `torrent_url`, `magnet_uri`, `seeders`, `leechers`.

Batch sample, `json?show=torrent&id=704035` (`[SubsPlease] Yamato yo Towa ni - Rebel 3199 (23-26) (1080p) [Batch]`, Nyaa 2184945): `is_batch: true`, `anidb_aid: 17141`, `anidb_eid: null`, `anidb_fid: null`, four files, each with its own `filename`, `size`, `crc32`, `ed2k`, `md5`, `sha1`, `sha256`. For example:

```json
{ "id": 1439895, "filename": "[SubsPlease] Yamato yo Towa ni - Rebel 3199 - 23 (1080p) [568522D5].mkv",
  "size": 1482667872, "crc32": "568522D5", "ed2k": "09128547CB32B9433921F7FEA7684A61" }
```

Details that matter when matching: `info_hash` is lower-case on new entries and upper-case on at least one imported legacy entry, and hash casing also varies, so normalise both.

### 2.5 Is AnimeTosho's own aid/eid/fid reliable enough to skip AniDB?

No, with one exception that no longer exists.

How the original assigned them (`animetosho-updater/cron-adb.php`, `anifuncs.php`):

1. Parse title, episode and group from the torrent name (`parse_filename`), then match the title against AniDB titles (`anidb_search_anime`).
2. Look for a file in its private AniDB mirror by CRC, then size, then eid (`anidb_resolve_name_getfile`). The code's own comments: "if filesize + crc match gives one file, we'll consider it accurate", "eid filtering (not so reliable cause relies on parsing)".
3. If still no fid, search the mirror by ED2K, restricted to the candidate anime: "we restrict this to the same anime, as I've seen instances of AniDB getting it wrong".
4. Record confidence in `resolveapproved`: `0=not approved, 1=(auto) fid found, 2=manual approved, 3=close match with fid found`. The website shows `(!)` next to the series when the value is 0.
5. Retry window: "we'll allow AniDB 2 days to update eid/fid info".

So the legacy `aid`/`eid` are a title-parse inference unless `fid` is set and `resolveapproved` is 1 or 2. For batches `eid` is 0.

The successor has no AniDB file mirror. In every sample, including 75 recent SubsPlease entries and one imported legacy entry, `anidb_fid` was null. Its `anidb_aid` and `anidb_eid` therefore sit in the inferred tier. In the two samples checked they agreed with AniDB's own record.

### 2.6 Does `ed2k + size` from the index resolve at AniDB without touching the file?

Yes for the samples, checked through the AniDB mirror at `files.ani.zip` so that no AniDB API call was needed:

| | Sample 1 | Sample 2 |
|---|---|---|
| Release | `[DKB] Tensei shitara Slime Datta Ken - S04E05 ... [EF379B5A].mkv` (Nyaa 2107583) | `[SubsPlease] Shinja Zero no Megami-sama ... - 08v2 (1080p) [93B33EBD].mkv` (Nyaa 2192199) |
| Index size / ed2k | 307126546 / `e81aa9c6f2d07928f11d68e97edf3c02` | 919569782 / `6b75db9839c7a3d2b991a56c956df33c` |
| AniDB record | fid 4128926, aid 18884, eid 310395, gid 16317 | fid 4294285, aid 19822, eid 318228, gid 16325, version 2, `crcMatches: true` |
| Index's own aid / eid | 18884 / 310395 | 19822 / 318228 |
| MD5, SHA-1, CRC32, size | identical on both sides | identical on both sides |

`GET https://files.ani.zip/file/ed2k/e81aa9c6f2d07928f11d68e97edf3c02`:

```json
{"id":4128926,"animeId":18884,"episodeId":310395,"fileSize":307126546,
 "md5":"00A4AA2132E891A3364D601C143E613B","crc32":"EF379B5A","ed2k":"E81AA9C6F2D07928F11D68E97EDF3C02",
 "extension":"mkv","releasedAt":1778198400,"qualityType":"VERY_HIGH","sourceType":"WWW","notes":"",
 "createdAt":1778271216,"updatedAt":1778286483,"userCount":1,
 "sha1":"1ABF1C4B0BEB104C33FAB2F9664BAE5ED71313F7","length":1440,"type":"VIDEO","avdumpVerified":true,
 "group":{"id":16317,"name":"DKB0512","tag":"DKB"},
 "relations":[],"version":1,"crcMatches":null,"hasChapters":true,"isCensored":null}
```

The UDP `FILE size+ed2k` command takes the same two inputs, so the same hash should resolve there and return the authoritative record. That UDP call was not made in this research. What "without touching the file" rests on is covered in section 4.1.

### 2.7 Freshness, limits and terms

- Successor `/about`: "most single files appear in minutes to hours; batches or larger entries may take longer... processing normally takes no more than 24 hours". Skips "Most torrents larger than 25 GB".
- One measured case: Nyaa post 15:36:46 UTC, NZB articles posted 15:40:13 UTC, complete with all hashes when queried 7.6 hours later.
- Limits: none documented. Responses are behind Cloudflare with `cache-control: public, max-age=30`. "Newznab/Torznab endpoints are public; no account or API key is required."
- Terms: none published. The processing software is closed ("Will the Anime Tosho NEW bot script be made publicly available? No"), and the service is donation-funded by one operator. Treat it as replaceable.
- Other successors named by the original operator (ameNZB, aninzb, TsukiHime, Otakuness, SceneNZBs, AniFix) were not evaluated beyond their front pages; none visibly documents per-file ED2K.

### 2.8 The legacy data dump, and `faketosho`

- `/about/data`: a 1.01 TB torrent (`at-data.torrent`) with MariaDB dumps (`database-dump.7z`), all fetched `.torrent` files keyed by BTIH, all NZBs keyed by torrent id, attachments and screenshots, plus `.torrent` archives of Nyaa, Sukebei, AniDex and nekoBT. The database dump alone is also offered as an NZB.
- Licence statement: "Feel free to share or use this data in any way you like."
- Exclusion: "Data mirrored from AniDB will not be provided". Whether the `aid`/`eid`/`fid`/`resolveapproved` columns on `toto_toto` survive in the dump is unresolved.
- Value for Kura: an offline `(btih, path, size) → ed2k/crc32/md5/sha1` table for everything AnimeTosho fetched up to 2026-05-09.

`faketosho` (local repo) is not an AnimeTosho replacement for this purpose. It scrapes Nyaa HTML listing pages (`https://nyaa.si/?f=0&c=1_2&q=&p={n}`) and the nekoBT Torznab feed every 30 minutes with a 2 s page delay, and stores `title`, `url`, `source`, `posted_at`, `size` (human-readable text). It has no info hash, file list or hash columns. Its release key is built from the title alone: `[group, series, season, episode, version, repack, crcs]`.

## 3. Shoko

### 3.1 The v6 flow

1. A hash provider computes ED2K (and optionally others) for the file. A video is keyed by `(ED2K, FileSize)`; every release table uses that pair (`StoredReleaseInfo.ED2K`, `.FileSize`).
2. `VideoReleaseService.ScheduleFindReleaseForVideo` builds a chain of enabled providers in priority order, one job per provider (`Shoko.Server/Services/VideoReleaseService.cs`). A stored `StoredReleaseInfo_MatchAttempt` records which providers were tried.
3. Each `IReleaseInfoProvider.GetReleaseInfoForVideo(ReleaseInfoContext)` returns a `ReleaseInfo` or null. Null or zero cross-references means "no match, try the next". Throwing `MetadataProviderUnavailableException` means "try me again later".
4. Cross-references are validated per source (`IReleaseCrossReferenceValidator`). The AniDB validator fills a missing anime id from the local episode cache or a UDP `EPISODE` request (`AnidbReleaseCrossReferenceValidator.cs`).
5. The release is saved with the provider's name. Unknown anime are fetched and series are created from the cross-references.

Only the provider named "AniDB" is enabled by default; new providers are appended last and start disabled (noted in `Jurrer/ShokoAniE` `docs/plan.md` against `VideoReleaseService.cs`).

### 3.2 The built-in AniDB provider

`Shoko.Server/Providers/AniDB/Release/AnidbReleaseProvider.cs`:

- Release id is `anidb://{ED2K}+{size}`. It sends `FILE size=…&ed2k=…`.
- It refuses to query while UDP-banned, and caches results in memory for 30 minutes.
- Episode links: one cross-reference per entry in the primary episode field and in "other episodes". Because AniDB gives a percentage but no position, Shoko lays partial entries end to end from 0. The source says: "These percentages will probably be wrong, but we can tolerate that for now".
- `GetRescanDelay`: when a stored release still has unknown source or no media info, it is re-queried on a backoff of 6 h, 1 d, 3 d, 1 w, 3 months (`RescanDelayHours = [6, 24, 72, 168, 2160]`), then never again.

### 3.3 What a release record contains

`Shoko.Abstractions/Video/Release/IReleaseInfo.cs`:

| Group | Fields |
|---|---|
| Identity | `ID`, `ProviderName`, `ReleaseURI`, `Version`, `FileSize`, `OriginalFilename`, `Hashes` |
| Flags | `IsCensored`, `IsChaptered`, `IsCreditless`, `IsCorrupted`, `IsDeprecated`, `IsPublic` |
| Description | `Source` (TV, Web, DVD, BluRay, ...), `Group` (`ID`, `Source`, `Name`, `ShortName`), `MediaInfo` (audio and subtitle languages), `Comment`, `Metadata`, `ReleasedAt` |
| Links | `CrossReferences`: each has `IDs` (for example `anidb://episode/1` and `anidb://series/1`), `PercentageStart` in [0, 99], `PercentageEnd` in [1, 100] |
| Control | `PreventRescan`, `DeferToNext`, `CreatedAt`, `LastUpdatedAt` |

### 3.4 `PreventRescan`, `DeferToNext`, user releases

- `PreventRescan`: "no provider will attempt to rescan this release regardless of the backoff schedule. Part of the release like any other field: a save without it clears it". `TryScheduleRescanForVideo` returns early when it is set.
- `DeferToNext`: the result is saved, but "the provider chain continues to the next provider... A later provider may replace this result with a more authoritative one." This is Shoko's built-in notion of a provisional match.
- User releases: `SaveReleaseForVideo(video, release, providerName = "User")`. The rescan logic removes `"User"` from the provider list, so a hand-made link is never re-queried on its behalf.

### 3.5 Multi-episode and partial files

- Whole episodes in one file: one cross-reference per episode, each 0 to 100.
- Partial coverage: a range such as 0 to 50. Saving clamps ranges to [0, 100], swaps reversed bounds, turns an empty range into 0 to 100, and drops a 0 to 100 entry when a partial one exists for the same episode (`VideoReleaseService.cs`, around the percentage handling).
- `files.ani.zip` returns `relations` with explicit start and end percentages (`AnizipFileEpisodeRelation.StartPercentage`, `EndPercentage`), which is more than the UDP API gives.

### 3.6 Other providers

| Provider | What it does | Hash needed |
|---|---|---|
| `funniray/AnizipShokoProvider` | `GET https://files.ani.zip/file/ed2k/{hash}` and `/file/{id}`; maps `animeId`, `episodeId`, `relations`, `group`, `version`, `crc32`, `md5`, `sha1`, `sourceType`, `qualityType`. Its client comment: "Uses a semi-private API." | ED2K only |
| `ShokoAnime/Shoko.Plugin.OfflineImporter` | "importing releases based on file names". Parses names, searches AniDB titles locally, reads ID tags such as `[anidb-123]` or `{anidb=a123,456}` from the file and its folders, and applies auto-match rules by location, group and episode range. With no rules it only links by hand | None for matching |
| `Jurrer/ShokoAniE` (AniDB tag fallback) | Reads `[anidb-<eid>]` from the filename after a transcode changed the hash. Sets `PreventRescan = true` because no AniDB file record exists | None for matching |
| `revam/dotnet-shoko-plugin-tmdb-file-matcher` | Filename to TMDB matching (seen in code search, not read) | — |

No AnimeTosho-based provider was found.

Nakama's recognition feature (`shoko-companion`, `internal/service/recognition*.go`, `internal/anibridge/`) proposes links for files Shoko could not match:

- Episode identity comes from Sonarr (TVDB series id, season, episode), not from filename parsing.
- TVDB to AniDB mapping uses AniBridge v3 `mappings.json`, then Anime-Lists `anime-list-full.xml`. A rule is auto-applicable only for a finite, single-segment, equal-length range. TVDB season 0 is always blocked for manual review.
- Eids come from Shoko's cached AniDB episodes; it never calls AniDB itself. Requests for missing anime metadata are capped at 25 per call with a 6 hour cooldown (migration `000021_anidb_metadata_requests`).
- It writes a `"User"` release through `POST /api/v3/ReleaseInfo/File/{fileID}` with one cross-reference per episode at 0 to 100.
- Nothing is applied automatically. Items are blocked when a file spans two anime, when two source episodes resolve to one eid, or when the file was correlated only by path and size. On FUSE or symlink libraries path and size is the best it can get, so batch apply is refused there.

### 3.7 Lessons for a hashless design

1. Shoko separates "who says so" from "what it says". Keep that: every identity is a release record with a provider name.
2. Shoko's key is `(ED2K, size)`, which a hashless system cannot compute. Kura needs its own key, such as `(info hash, path in torrent, size)` or `(NZB id, filename, size)`, with ED2K as an attribute that may arrive later.
3. `DeferToNext` and the rescan backoff are the two halves of a provisional identity: accept a weaker answer now, and keep asking the stronger source on a schedule that ends.
4. `PreventRescan` is needed for anything with no AniDB file record, or it is flagged incomplete forever.
5. AniDB percentages have no position. Store ranges, but treat positions as unknown unless the source gave both ends.
6. Refusing to auto-apply ambiguous mappings (Nakama, OfflineImporter's rules) is the norm among the tools that match without hashes.

## 4. Torrent-level evidence

### 4.1 What "without touching the file" rests on

The chain is: Kura grabbed a torrent with info hash H → the index lists file F in H with exact size S and ED2K E → AniDB has a record for `(S, E)`.

- H fixes the content of a v1 torrent's pieces, so "file F of torrent H" names specific bytes.
- The index computed E from a real download of H.
- The assumption is that the debrid service serves the bytes of H for that path. Kura never checks this.

So the honest label is "AniDB file record, hash supplied by index for torrent H", not "locally verified". When Kura does not know H (a file found on a mount with no acquisition record), a filename and size match against the index is weaker and belongs one tier down.

### 4.2 Matching a batch torrent's file list

Torrent metadata gives each file's path and exact byte length. The index gives the same path and `size` per file plus hashes (section 2.4, batch sample). AniDB stores exact `size` per fid (fmask byte 2, bit 7). So:

- With an index hit by info hash: join on path and size, take `ed2k`, call `FILE size+ed2k` per file. One UDP packet per file, so a 12-file batch is about 48 seconds at the long-term rate.
- Without an index hit: per file, parse group and episode from the name, call `FILE aid+gid+epno` for candidates, then `FILE fid=` with byte 2 and compare `size` exactly and `crc32` against the CRC in the filename.

### 4.3 Is `size + CRC32-from-filename` a usable AniDB lookup?

Not as a lookup. No AniDB API searches by size or CRC. It is a usable confirmation once a candidate fid is known:

- AnimeTosho did exactly this against its private mirror and treated a unique size + CRC hit as accurate (section 2.5). Its `toto_files` table even has a `size_crc (filesize, crc32)` index.
- AniDB's `state` bits 1 and 2 say whether the file matched the "official CRC", and `files.ani.zip` exposes `crcMatches`.
- Limits: the CRC in a filename is the uploader's claim; many releases carry none; a v2 can reuse an episode number with a different size.

### 4.4 Hashes that cannot be derived from metadata

- ED2K is MD4 over 9,728,000-byte chunks of the file. A v1 torrent's piece hashes are SHA-1 over the concatenated payload, so ED2K cannot be derived from them.
- BitTorrent v2 and hybrid torrents carry a per-file root hash. The index stores it as `bt2` and the v2 info hash as `info_hash_v2`. Where present it lets a file be matched across different torrents without reading it. It was null in every sample.
- The legacy export's `torpc_sha1_*` fields were designed to detect the same content under a different info hash by comparing piece hashes for aligned files.

## 5. Usenet

- The NZBs that AnimeTosho and its successor list are their own Usenet uploads of the files they downloaded from the torrent (`toto_newsqueue`, the Nyuu uploader). They are byte-identical to the torrent's files, so the per-file hashes on the torrent record apply.
- The NZB is keyed by the index's torrent id (`nzb_url: https://feed.animetosho.net/nzb/708825`; legacy `stored_nzb`).
- The NZB itself carries no hash. The sample has plain subjects with the real filename and exact byte size, and PAR2 files:

  ```xml
  <file poster="Anime Tosho &lt;bot@animetosho.net&gt;" date="1796053213"
        subject="[1/9] - &quot;[SubsPlease] Shinja Zero no Megami-sama to Hajimeru Isekai Kouryaku - 08v2 (1080p) [93B33EBD].mkv&quot; yEnc (1/1437) 919569782">
  ```

- So for an index-sourced NZB: identify by index torrent id, join on filename and size, and use the index's `ed2k`.
- PAR2 file-description packets hold each file's full MD5, its length and its name. The smallest `.par2` in the sample is 15 KB. Fetching it would give a content hash without reading the video, to compare with the index's `md5` or AniDB's `md5` field. This follows from the PAR2 format and was not tested here.
- NZBs from other indexers (other uploaders, obfuscated names, RAR sets) have no such link. They fall back to name and size inference.

## 6. Brand-new simulcast episodes

Evidence available before, or without, an AniDB file entry:

| Evidence | Available | Source |
|---|---|---|
| Release title, group, episode, version, CRC in name, total size, info hash | At upload | Nyaa RSS: `nyaa:infoHash`, `nyaa:size` (human-readable), `nyaa:trusted`, `nyaa:remake`, `pubDate` |
| Exact file size and name | At upload | The `.torrent` (`https://nyaa.si/download/{id}.torrent`) |
| Per-file ED2K, CRC32, MD5, SHA-1 | Minutes to hours later | Index (one measured case: within about 4 minutes) |
| AniDB anime and episode ids | Usually before airing | `api.ani.zip/mappings?anidb_id={aid}` returned `anidbEid` together with `tvdbId`, `seasonNumber`, `episodeNumber`, `absoluteEpisodeNumber`, `airDateUtc` for each episode; also the AniDB HTTP `anime` XML |
| AniDB file record | Minutes to days later | See below |

How soon the AniDB file record appears, from the `createdAt` field on `files.ani.zip`:

- SubsPlease sample: Nyaa post 2026-11-30 15:36:46 UTC, AniDB file created 15:39:56 UTC. About three minutes. 67 users had it in their lists eight hours later.
- DKB sample: AniDB file created 2026-05-08 20:13:36 UTC. The post time is 17:19 on the frozen animetosho.org page and 20:19 UTC in the successor's import, so the gap is either about three hours after or six minutes before. The discrepancy is unresolved.
- AnimeTosho's code budgeted "2 days" for AniDB to catch up.

Two samples do not make a distribution. Large simulcast groups appear to be added almost at once; small groups, batches and raws may take days or never appear.

Implications for a provisional identity:

1. Create the identity at grab time from the release title: `aid` (title index), `epno`, then `eid`. Mark it inferred, with the parser and mapping version recorded.
2. Attach the torrent's exact file sizes and names immediately. They are the join key for everything later.
3. Poll the index for hashes by info hash on a short backoff (for example 5 min, 15 min, 1 h, 6 h, 24 h).
4. Once ED2K is known, query AniDB on a longer backoff that ends (for example 1 h, 6 h, 1 d, 3 d, 1 w, then stop and set a "no AniDB record" flag). Shoko's schedule and AnimeTosho's two-day window are the precedents.
5. When the AniDB record arrives, compare it with the provisional identity. If `aid` or `eid` differ, AniDB wins and the change is logged. If the record is `IsDeprecated` or a later version exists, record that.
6. Never let a provisional identity block import or playback. It should block only irreversible actions such as deleting a "duplicate".

## 7. Licensing and terms

| Source | Stated terms | Caching | Redistribution in fixtures |
|---|---|---|---|
| AniDB UDP / HTTP API | Registered client required; rate limits; "should not be used to 'download' AniDB" | Required, long-lived | Not addressed by the API documents. A search snippet of a wiki page says site content is under CC BY-NC-SA; this was not confirmed on anidb.net. Use hand-written fixtures shaped like the documented replies, with made-up ids |
| AniDB title dump | At most one download per day | Required | Same uncertainty. A project elsewhere ships a trimmed real dump as a fixture; that is not evidence of permission |
| AnimeTosho code | "Public Domain or CC0" (READMEs of `animetosho-updater`, `animetosho-website`) | — | Schemas and field descriptions may be reused |
| AnimeTosho data dump | "Feel free to share or use this data in any way you like" | Yes | Yes for AnimeTosho's own data (torrent rows, file hashes). Not for AniDB-derived data, which the operator withheld |
| Anime Tosho NEW API | None published. Public, no key | Responses cacheable 30 s by header; file hashes never change, so cache permanently once `status` is `complete` | Unstated. Keep fixtures to a few trimmed records or synthesise them |
| `files.ani.zip`, `api.ani.zip` | None found. `cache-control: public, max-age=900`. Client author calls the file API "semi-private" | Yes | Unstated; the content is AniDB-derived, so the AniDB uncertainty applies |
| Nyaa | No API terms found; RSS is public | Poll RSS, not HTML | Torrent titles and info hashes are facts; keep fixtures small |
| ShokoServer, OfflineImporter | MIT | — | Code ideas and interface shapes may be reused with attribution |
| AniBridge mappings, Anime-Lists | Not checked here | — | Check before bundling |

## Recommended identification pipeline

Evidence is ranked from authoritative to weak. Each identity stores its tier, its sources, and the time of the last check.

### Tier 1: verified by AniDB file record

The label "verified by AniDB file record" applies only when an AniDB `fid` was returned for this file's exact size and a content hash.

| Rank | Evidence | Label |
|---|---|---|
| 1a | Kura knows the torrent info hash; the index lists the file by path and exact size with an ED2K; AniDB UDP `FILE size+ed2k` returns a fid | Verified by AniDB file record (hash from index, by info hash) |
| 1b | As 1a, but the record came from `files.ani.zip` | Verified by AniDB file record (via mirror). Same data, unofficial source. Confirm by UDP when budget allows, or let the user disable the mirror |
| 1c | Usenet: NZB from the index (by its torrent id), file matched by name and exact size, ED2K from the index, AniDB returns a fid | Verified by AniDB file record (hash from index, by NZB) |

From the AniDB record take `fid`, `aid`, `eid`, `gid`, other episodes with percentages, version and CRC state, deprecated flag, source, quality, languages, length. These replace anything inferred.

### Tier 2: matched to an AniDB file record without a content hash

| Rank | Evidence | Label |
|---|---|---|
| 2a | Candidate fid from `FILE aid+gid+epno`; the fid's `size` equals the file's exact size and its `crc32` equals the CRC in the filename; exactly one candidate fits | Matched to AniDB file record by size + CRC (inferred) |
| 2b | As 2a with size only | Matched to AniDB file record by size (inferred, weaker) |
| 2c | File found on a mount with no acquisition record; filename and exact size match one index file; then as 1a | AniDB file record via name + size match (inferred link, verified record) |

These carry a real `fid` but the link from the local file to that fid is an inference. Show them as "matched", not "verified".

### Tier 3: inferred episode identity, no file record

| Rank | Evidence | Label |
|---|---|---|
| 3a | Explicit id tags in the path, such as `[anidb-<eid>]` | Inferred from tag |
| 3b | Download-client or *arr metadata (TVDB/TMDB series, season, episode) mapped through AniBridge or Anime-Lists, only for unambiguous one-to-one ranges | Inferred from mapping |
| 3c | Index's own `anidb_aid` / `anidb_eid` | Inferred by index (title parse) |
| 3d | Kura's own parse of the release title against the AniDB title index, with `epno` resolved to `eid` | Inferred from filename |

Agreement between two independent tier 3 sources raises confidence but does not change the tier.

### Tier 4: weak

- Filename parse inside a batch with no size or CRC confirmation.
- Position in a sorted file list.
- Duration or mediainfo heuristics. Reading media headers from a debrid mount costs a partial download; avoid by default.

Tier 4 never applies automatically.

### Order of operations

1. At grab: record info hash or NZB id, and each file's path and exact size. Create tier 3 identities from the title.
2. Query the index by info hash (`show=torrent&btih=`), falling back to Nyaa id. Join files on path and size. Cache hashes permanently once the torrent is complete.
3. For each file with an ED2K: look up the AniDB record (mirror first if enabled, UDP as the authority). Cache hits forever. Cache misses with a retry time.
4. For files with no index entry (skipped, too large, too new, or private): try tier 2 through `FILE aid+gid+epno`, within the UDP budget.
5. Reconcile: a tier 1 or 2 result replaces tier 3. Log any disagreement.
6. Stop retrying on a fixed schedule and mark "no AniDB record" explicitly, as Shoko's `PreventRescan` does.

### AniDB client conduct

- Register a UDP client and, if the HTTP API is used, a separate HTTP client. Never reuse another project's client name.
- One global queue for UDP: at most one packet every 2 s for short bursts, one every 4 s sustained. Stop entirely on `555`, `504`, or silence after sending, and resume after a long pause.
- Never repeat a successful lookup. Re-ask unknown files on a backoff measured in hours and days.
- HTTP: one request per 2 s, the same anime at most once per day, stop on `<error>Banned</error>`.
- Title dump: at most once per day, with a manual-import fallback in case automated download stays blocked.

## Unresolved questions

1. The current AniDB wiki text for the UDP, HTTP and API pages was not read first-hand (Cloudflare 403). The UDP mirror is version 0.03.730 from 2015; newer commands, masks or limits may exist.
2. Whether `FILE` by anime + group + episode returns the first match or `322 MULTIPLE FILES FOUND` for each variant, and how versions (v2, v3) and multiple resolutions from one group are distinguished.
3. Whether the AniDB title dump can still be downloaded by a registered non-browser client.
4. AniDB's data licence and whether small real excerpts may be shipped as test fixtures.
5. How and whether AniDB will register a client whose purpose is hashless lookup, and whether using `ed2k` values the user did not compute is acceptable to AniDB. Asking them before building on it is advisable.
6. `files.ani.zip`: who runs it, how it is fed, how complete and how fresh it is, what limits and terms apply, and whether its operator accepts a new client. It may depend on the same private access that AnimeTosho had.
7. Anime Tosho NEW: long-term availability, rate limits, whether it will publish a database export, whether `anidb_fid` will ever be filled, and how its `aid`/`eid` are derived.
8. Whether the legacy AnimeTosho dump contains the `aid`/`eid`/`fid`/`resolveapproved` columns, and how large the database dump is on its own.
9. Coverage numbers: what share of current Nyaa anime uploads get index hashes, and what share of those have an AniDB file record after 1 hour, 1 day and 1 week. Two samples were checked.
10. The three-hour discrepancy in the legacy DKB sample's post time between animetosho.org and the successor's import.
11. Whether PAR2 MD5 extraction is practical through usenet virtual filesystems, and whether BitTorrent v2 roots are common enough to matter.
12. ED2K has two historical variants for files whose size is an exact multiple of 9,728,000 bytes. Which one the index stores and which AniDB expects was not checked.
13. Whether debrid services ever alter files (remux, rename, repack) so that "file F of torrent H" no longer holds.
