# internal/anidb

Kura's two AniDB clients and the rules they keep.

- `HTTP`: the HTTP API, `request=anime`, for anime and episode metadata.
- `UDP`: the UDP API, for file records by exact size and ED2K (`FILE`), plus `AUTH`, `LOGOUT`, `PING`, `EPISODE` and a minimal `ANIME`.
- `Images`: poster download from AniDB's image host, off unless the operator turns it on.
- `Limiter`: the one queue of a channel. Every request of every client goes through it.

**Nothing in this package has been run against AniDB.** No test contacts AniDB: AniDB bans clients that misbehave, and a test suite is exactly such a client. The tests use an in-process UDP server on a loopback socket and an `httptest` server (`internal/testfakes/anidb.go`). A test that passes shows that Kura does what the documents below say AniDB expects. It shows nothing about AniDB.

## Disabled until configured

AniDB requires every client to be registered, and the HTTP and the UDP API are registered separately. Kura has no registered client of its own to ship. Until an operator enters a client name and version (and, for commands that need a session, an account), every call returns `ErrNotConfigured` and sends nothing; with the channel switched off it returns `ErrDisabled`. `docs/anidb.md` is the operator's page.

## Politeness, enforced here

The reasons are in [ADR 0014](../../docs/adr/0014-anidb-politeness-in-code.md). The rules:

| Rule | Value | Where |
|---|---|---|
| Spacing between two requests of a channel | 4 s, with no burst allowance | `Limiter.MinInterval` |
| Daily budget, per UTC day | HTTP 100, UDP 500, images 50 | `Limiter.DailyBudget` |
| Re-fetch age of an anime | 7 days when finished, 1 day when airing | `HTTP.Anime` |
| Floor of that age, for every caller and every setting | 24 h (`MinRefetch`) | `HTTP.minAge` |
| Ban reply (`<error>banned</error>`, HTTP 500, UDP `555`, `504`) | 24 h back-off, never retried, lifted only by time | `Limiter.Backoff` |
| Server error (UDP `600` to `602`, other HTTP 5xx) | back-off 5 min (UDP) or 15 min (HTTP), doubling | `Limiter.Fail` |
| No reply to a UDP packet | back-off 10 min, doubling to 24 h; the session is dropped | `UDP.send` |
| Refused login or client (`500`, `502`, `503`, an HTTP error document) | back-off 1 to 6 h, lifted by a configuration change | `Limiter.ClearSoft` |
| Retries | none anywhere: a second attempt is a second request | — |

The limiter's state (time of the last request, requests used today, back-off) is persisted through `StateStore` after every change and read again before every decision. A state that cannot be stored refuses the request. So a restart resets nothing, a second client built after a configuration change joins the same queue, and the command line beside a running server sees the server's back-off. Two processes are not serialised against each other beyond that: both read the last request time before sending, and a race between them can put two requests closer than four seconds once.

The UDP rule in the documentation allows one packet every two seconds for short bursts and one every four seconds over an extended time. Kura implements only the second.

## The UDP client

- One socket, bound once to one local port (`UDPConfig.LocalPort`, 0 for a port chosen by the operating system) and kept until `Close`.
- One exchange at a time. Every packet carries a `tag`; a reply with another tag is dropped, so a late answer to a command that timed out is never taken for the answer to the next one.
- One session, reused. `501 LOGIN FIRST` and `506 INVALID SESSION` drop it; the command is sent once more after a new `AUTH`, and a second refusal is `ErrInvalidSession`. A session without a session command for 30 minutes is not offered again.
- `enc=UTF8` at `AUTH`. Compression is not requested and a compressed packet is refused.
- NAT keep-alive (`KeepAlive`, a `PING` after 25 quiet minutes) is off by default. It keeps a port mapping, not the session.
- `Close` sends `LOGOUT` when a session is held.
- An error never contains a command, because a command holds the password or the session key. The password is never logged.
- The destination address passes `netguard.AddressAllowed`, as every HTTP client's does.

`FILE size=…&ed2k=…` is sent with `fmask=77F8C0E000` and `amask=00008040`: anime, episode and group IDs, other episodes, the deprecated flag, the state bits (CRC ok or bad, version, censored), size, ED2K, MD5, SHA-1, CRC32, quality, source, audio and subtitle languages, length, the episode number and the group's short name. The hashes in a record are AniDB's. Kura compares none of them with content, because it has read no content.

## What comes from where

Kura's source for AniDB's rules is `docs/research/anidb-identification.md`. That document did not read AniDB's wiki: the wiki answered with a Cloudflare challenge. It read a mirror of the UDP API definition, version 0.03.730 from 2015, and secondary notes about the HTTP API. Everything here is therefore second-hand at best.

**From the research document** (section in brackets):

- The forms of `FILE`, its replies `220`, `320` and `322`, and that the `fid` is the first field (1.1).
- The `fmask` and `amask` tables and the `state` bits (1.2). The masks Kura sends are built from the table; the research calls a similar mask "derived from the table and untested".
- "Other episodes" as episode IDs with percentages and no position (1.2).
- The fields of an `EPISODE` reply and the episode-number prefixes S, C, T, P, O with types 1 to 6 (1.3).
- `client` and `clientver` at `AUTH`; `503`, `504`, `555`; the rate rules; "dropped without feedback"; the 1400-byte limit (1.5).
- The HTTP URL, its parameters, gzip, the shape of the episode list, `<error>Banned</error>` in the body, and the limits (1.6). The research itself marks this section "not read first-hand".

**Not in the research document.** These were written from the implementer's recollection of the UDP API definition and of the HTTP API's document format. No source was read for them during this work. Treat each as unverified until a registered client has been run:

- The server addresses, `api.anidb.net:9000` (UDP) and the image host `cdn.anidb.net/images/main/`.
- The `AUTH` parameters `user`, `pass`, `protover=3` and `enc=UTF8`; that the session key is the first word after the code in `200 {key} LOGIN ACCEPTED` and `201 {key} LOGIN ACCEPTED - NEW VERSION AVAILABLE`; `500 LOGIN FAILED`; the session parameter `s`; that user names are sent in lower case.
- `LOGOUT` with `203` and `403`; `PING` with `300 PONG`.
- The `tag` parameter and that a reply starts with the tag.
- The meaning of `501`, `502`, `505`, `506`, `598`, `600`, `601` and `602`.
- The escaping: `&` as `&amp;` and a newline as `<br />` in a request value; in a reply, `<br />` for a newline, a backtick for an apostrophe and `/` for `|`.
- The syntax of the "other episodes" field, `eid,percent'eid,percent`, and of language lists separated by `'`.
- That a compressed packet starts with two zero bytes.
- That the server ends a session after about 35 idle minutes (Kura uses 30).
- The `ANIME` command, its 7-byte mask and its replies `230` and `330`. Kura's flows do not use it.
- In the HTTP document: `<titles>` with `xml:lang` and `type`, `<relatedanime>`, `<ratings>`, `<picture>`, `<tags>` with `weight`, `<description>`, `<startdate>`, `<enddate>`, `<type>`, `<episodecount>`, `<summary>` in an episode; the `code` attribute of `<error>`; the text of the not-found error.

## Known gaps

- Not validated live, in any part.
- `comp=1`, `ENCRYPT`, `nat=1` and the address check that goes with it are not implemented.
- A reply longer than one packet is truncated by AniDB without warning; nothing detects it.
- `322 MULTIPLE FILES FOUND` for a size and hash is reported as an error and treated as "not found" by the caller.
- The session is not persisted: every process start that needs the UDP API logs in once.
- The image host's terms for automated downloads are unknown (`docs/research.md`, question I12), so `Images` is off by default.
