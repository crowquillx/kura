# AniDB

Kura can ask AniDB for two things:

- **Metadata**: an anime's titles in every language, its description, dates, relations and episode list with titles and air dates. This comes from AniDB's HTTP API and feeds the sidecar files Kura writes for Silo, the title index, and the search planner.
- **File records**: for a file whose ED2K hash an external index supplied, the AniDB file record for that hash and the file's exact size. This comes from AniDB's UDP API and is what makes an identification `verified`, labelled "hash from index". Kura never reads the file.

**Since 2026-12-01 AniDB is the gap filler, not the first source** ([ADR 0023](adr/0023-anizip-first-anidb-gap-filler.md)). ani.zip is asked first for both things, and AniDB supplies what ani.zip does not have. See "ani.zip comes first" below for what that leaves to AniDB.

**Both are off, and stay off until you have done something at AniDB first.** Kura ships no AniDB client name. Without one, Kura sends nothing to AniDB and works exactly as it does without this feature.

**Nothing on this page has been tested against AniDB.** The clients are written from the documents listed in `internal/anidb/README.md` and tested against fakes. Expect to find differences the first time a registered client is used, and read the job results and `kura anidb status` when you do.

## What you must do at AniDB

AniDB requires every client program to be registered, and bans clients that are not, or that misbehave. The steps below are what the documentation Kura's research could reach says. Where a step is marked *second-hand*, nobody working on Kura has seen the page it describes.

1. **Have an AniDB account.** The UDP API needs a login for every command but `PING`. The HTTP API needs no login.
2. **Register a project and its clients.** *Second-hand.* The research states the requirement ("If you want to create a client you have to register it"; "All users of the HTTP XML API need to be registered and have to provide their registered client identifier and version number on each request") and that the UDP client and the HTTP client are registered **separately**. It does not describe the form. As far as is known, registration is done while logged in to anidb.net, by adding a project and then adding a client to it for each API, each with a name (lower-case letters and digits) and a version number starting at 1.
3. **Use your own client names.** Never enter the name of another program's client. A ban falls on the name.
4. **Decide whether to ask AniDB first.** Kura looks files up with a hash it did not compute: the index computed it from a download of the same torrent. Whether AniDB accepts that use has not been asked (`docs/research.md`, question I1). The research advises asking before relying on it. Metadata needs no such question.

Pages, by the names the research gives them. The wiki answers automated clients with a challenge page, which is why Kura's research could not read it; a browser can:

| Page | Address |
|---|---|
| AniDB wiki | `https://wiki.anidb.net/` |
| UDP API definition | `https://wiki.anidb.net/UDP_API_Definition` |
| HTTP API definition | `https://wiki.anidb.net/HTTP_API_Definition` |
| API overview and the title dump rule | `https://wiki.anidb.net/API` |

The wiki's host is from the research. The page addresses are the usual ones for pages of those titles and were not opened during this work.

## Entering it in Kura

In the web interface: **Settings → AniDB**. The screen has the configuration (client names and versions, user name, a write-only password with a remove control, the channel switches, the daily budgets, the UDP port, keep-alive and the two schedules), the limiter status of each channel with a back-off or a ban shown above everything else, and a test. Since 2026-12-01 "Test" sends the values in the form when they differ from the stored ones, **without saving them** (`draft: true` in the answer), so a client name or a password can be tried first; an empty password field stands for the stored password. A draft goes through the same limiters, budgets and reply cache as everything else, and the stored UDP session is logged out for it, because both use one local port.

The same through the API:

```sh
curl -X PUT "$KURA/api/v1/settings/anidb" -H "X-Api-Key: $KEY" -H 'Content-Type: application/json' -d '{
  "enabled": true,
  "http_client": "yourhttpclient", "http_client_version": 1,
  "udp_client":  "yourudpclient",  "udp_client_version": 1,
  "username": "your-anidb-user", "password": "your-anidb-password"
}'
```

| Field | Meaning | Default |
|---|---|---|
| `enabled` | The switch for everything. Off, nothing leaves Kura for AniDB. | off |
| `http_enabled`, `udp_enabled` | The two channels, separately. | on |
| `http_client`, `http_client_version` | The client registered for the HTTP API. | none |
| `udp_client`, `udp_client_version` | The client registered for the UDP API. | none |
| `username`, `password` | Your AniDB account, for the UDP API. The password is write-only: it is accepted and never returned. | none |
| `http_daily_budget` | Most HTTP requests per UTC day (1 to 200). | 100 |
| `udp_daily_budget` | Most UDP packets per UTC day (1 to 2000). | 500 |
| `udp_local_port` | The local UDP port; 0 lets the operating system choose. | 0 |
| `udp_keepalive` | A `PING` on a quiet session, to keep a NAT mapping. | off |
| `metadata_backfill` | Fetch metadata for library anime on a schedule. | on |
| `file_lookups` | Ask for file records on a schedule. | on |

A field you leave out keeps its value. You can use metadata without an account: set only the HTTP client. You can use file lookups without metadata: set only the UDP client and the account.

Two more settings are ordinary settings (`PATCH /api/v1/settings`):

- `metadata.title_language_order`, default `["en", "x-jat", "ja"]`: which title goes into `tvshow.nfo` and which episode title into each episode's `.nfo`.
- `metadata.anidb_images`, default `false`: download posters. See "Posters" below before turning it on.

Then test:

```sh
curl -X POST "$KURA/api/v1/settings/anidb/test" -H "X-Api-Key: $KEY"   # or: kura anidb test
```

The test sends one UDP `PING`, one UDP `AUTH` and one HTTP request for anime 1. It goes through the same limits as everything else, so it takes several seconds and counts against the budgets.

## What Kura does once it is on

| Job | Every | Does |
|---|---|---|
| `anidb_metadata` | 15 minutes | Up to 8 anime per run: library anime first (never fetched, then oldest fetch), then monitored anime that are not in the library. While `anizip` is ahead of `anidb` in `metadata.source_order`, the anime ani.zip already covers come after all the others. Stops at the daily budget. |
| `anidb_file_lookups` | 5 minutes | Finds files for which an index supplied an ED2K and the exact size. Asks ani.zip's file API about up to 20 per run, then AniDB about up to 10 of those ani.zip has no record for. A file a person identified by hand is not asked about. The job also runs with AniDB off, for the ani.zip channel alone. |
| `anidb_keepalive` | 10 minutes | Only with `udp_keepalive` on. |

`POST /api/v1/anime/{id}/refresh-metadata` (and `kura anidb fetch --aid N`) refresh one anime now, within the same rules.

When metadata changes, Kura rewrites the sidecar files of that show and tells the media server to rescan the show's directory. It does not touch a link.

## ani.zip comes first

### Metadata

`metadata.source_order` (default `["anizip", "anilist", "anidb"]`) is the order the three sources are read in. For each field the first source that has a value supplies it; a field a source leaves empty is taken from the next. With the default order AniDB therefore supplies:

- what neither ani.zip nor AniList has for an anime or an episode: an anime ani.zip does not know, an episode title or a summary it lacks, a description when AniList has none;
- the tags, always: no other source has them;
- the full title list in every language, which is not merged at all: it feeds the title index of the identifier and the search planner, whatever the order;
- AniDB's own relations, for the franchise panel of an anime.

To put AniDB first again, as before 2026-12-01: `kura settings set metadata.source_order anidb,anilist,anizip`. The API field `metadata_sources` of an anime says where each field came from.

The backfill spends its budget on the gaps first. An anime counts as covered by ani.zip when Kura holds an ani.zip reply for it with a show title, at least one regular episode, and a title for every regular episode that has aired. Covered anime are fetched after all the others, not skipped. `metadata.due_covered` in `GET /api/v1/anidb/status` counts them. "Refresh metadata" on one anime, and `kura anidb fetch --aid N`, ask AniDB regardless.

### File records

For a file with an ED2K from an index, Kura asks `files.ani.zip` first (`GET /file/ed2k/<hash>`):

| ani.zip answers | Then |
|---|---|
| a record with the file's exact size and that hash, whose episodes Kura can name | The file is `verified`, labelled "hash from index, file record from ani.zip". AniDB is never asked about it. |
| a record of another size or another hash | Not a match. The reason is stored (`mismatch`); the lookup goes on to AniDB. |
| a matching record with an episode ID Kura cannot translate | The record is kept and tried again every hour without a new request (`unresolved`). AniDB is not asked. |
| 404 | The lookup goes on to AniDB in the same run. ani.zip is asked again after 1 hour, 6 hours, 1 day, 3 days and 1 week, then never. |
| 429, 5xx, a refusal, nothing | The channel stops: for the time `Retry-After` names, otherwise 15 minutes, doubling up to a day. Lookups it has not answered wait; they are not passed to AniDB meanwhile. |

Settings (ordinary settings; Settings → Metadata in the web interface):

| Setting | Meaning | Default |
|---|---|---|
| `metadata.anizip.file_lookups` | The switch of this channel. It also needs `metadata.anizip.enabled`. Off, file lookups go to AniDB alone. | on |
| `metadata.anizip.files_url` | The host. | `https://files.ani.zip` |
| `metadata.anizip.files_daily_budget` | Most requests per UTC day (1 to 5000). Requests are one second apart. | 500 |

`GET /api/v1/anidb/status` reports the channel under `anizip_files` (state, requests used today, back-off, lookups by what ani.zip said) and counts found lookups by source under `file_lookups_found_by`. `kura anidb status` prints the same.

**`files.ani.zip` is unofficial.** The author of the one program known to use it calls it "semi-private"; it has no published terms. Kura's client was written from three replies read by hand and has never been run against the service. Kura sends it the ED2K hash of a release and nothing else. The episode an ED2K belongs to arrives as AniDB's episode ID; Kura translates it with what it has stored and with ani.zip's mapping of the anime, and never guesses.

**The channel does nothing until a file has an ED2K.** Only the external index supplies one (`index.animetosho.enabled`, off by default), and only for torrents Kura acquired itself.

## The limits, and what a ban looks like

The reasoning is in [ADR 0014](adr/0014-anidb-politeness-in-code.md).

- Four seconds between two requests of a channel. Always.
- A daily budget per channel. When it is used up, jobs end early and say `daily_budget_used`.
- The same anime is never requested twice within 24 hours, whoever asks. A finished anime is refreshed after 7 days, an airing one after 1 day.
- A file AniDB knows is asked about once. A file it does not know is asked about again after 1 hour, 6 hours, 1 day, 3 days and 1 week, and then never. A file ani.zip has a record for is not asked about at all.
- **If AniDB answers with a ban, Kura stops that channel for 24 hours.** You see it in `GET /api/v1/anidb/status` (`banned`, `backoff_until`, `backoff_reason`), in `GET /api/v1/health` (`anidb.banned`), in the metric `kura_anidb_banned`, and in `kura anidb status`. There is no control to lift it early. Changing the settings does not lift it either. Kura's 24 hours are its own choice: AniDB does not document how long a ban lasts, and a ban at AniDB may outlast Kura's wait, in which case the first request afterwards is answered with a ban again and Kura waits again.
- A wrong password, or a client name AniDB refuses, is tried once and then not again until you change the settings.

## Network

- The HTTP API is plain HTTP on port 9001 of `api.anidb.net`. No account detail travels over it; your client name does.
- The UDP API is on port 9000. **Your AniDB user name and password travel over it unencrypted**: Kura does not implement the API's optional encryption. Use a password you use nowhere else. See [security.md](security.md#anidb-credentials).
- In a container the UDP socket sits behind NAT. Kura logs in again when a session has been idle for 30 minutes, which also covers a mapping that expired; `udp_keepalive` is there if that proves not to be enough.
- The command line and a running server share the limits (they are in the database) but not the UDP session: `kura anidb test` beside a running server logs in a second time from another port.

## Posters

`metadata.anidb_images` downloads each anime's picture from AniDB's image host into `<data dir>/anidb/images/` and publishes it as `poster.<ext>` in the show folder, as a regular file Silo copies. It is off by default because **the terms for automated downloads from that host are not known** (`docs/research.md`, question I12), and the host's address is not from the research either. A download is limited to 4 MiB, must be a JPEG, PNG, WebP or GIF by its content, goes through the same four-second spacing with its own daily budget of 50, and is never repeated once cached.

## Turning it off

`{"enabled": false}` stops everything at once. Stored metadata, sidecars already written and identifications already made stay as they are. File lookups through ani.zip go on; `metadata.anizip.file_lookups` switches those off.
