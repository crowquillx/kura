# 0023. ani.zip is read first; AniDB fills the gaps

Date: 2026-12-01. Status: Accepted. Changes the planned order of [identification.md](../identification.md#external-evidence-plan), which kept `files.ani.zip` out of the path. Keeps [0014](0014-anidb-politeness-in-code.md) as it is.

## Context

Kura has three sources of metadata (ani.zip, AniList, AniDB's HTTP API) and, until now, one source of file records (AniDB's UDP API). Two things were decided before the owner had a registered AniDB client:

- The merge put AniDB first: it "wins every field it has".
- File records came from AniDB only. The research knew of `files.ani.zip` and left it out: "not in the planned path. If it is ever offered, it is off by default and labelled 'via mirror'" (`research.md`, "Where Kura departs from the research").

On 2026-12-01 the owner registered AniDB clients, switched both channels on, and asked for the opposite order: ani.zip first for metadata and for file lookups, AniDB only where ani.zip has nothing.

The reasons that support it:

- AniDB is the scarce resource. It bans, its budget is 100 HTTP requests and 500 UDP packets a day, and one packet takes four seconds. A request Kura does not send cannot count against the client name.
- ani.zip answers by AniDB ID and by ED2K with AniDB's own IDs, so what it returns fits Kura's identity model without translation beyond episode ID to coordinate.

What is known about `files.ani.zip`, and it is little:

- `GET /file/ed2k/{ED2K}` and `GET /file/{file ID}` answer with one JSON object or 404. The research read two replies by ED2K (`research/anidb-identification.md`, section 2.6); one more, by file ID, was read by hand on 2026-12-01. None of the three had an entry in `relations`.
- The one program known to use it, the Shoko plugin `funniray/AnizipShokoProvider`, says in its source that it "uses a semi-private API". The field names of a `relations` entry (`animeId`, `episodeId`, `startPercentage`, `endPercentage`) are the ones that plugin reads, in the spelling of the rest of the reply. Kura has not seen them in a reply.
- No terms, no rate limit, no operator and no statement of completeness or freshness were found. **Kura's client has never been run against the service.** Everything is tested against a fake built from the shape of the reply.

## Decision

1. **A setting orders the metadata sources**: `metadata.source_order`, default `["anizip", "anilist", "anidb"]`. For every field (titles, descriptions, dates, status, images, and per episode the title, air date, summary, length and still) the first source in the list that has a value supplies it, and a source that has none leaves the field to the next. A source left out of the list is read after the ones named. The dataset title stays last. AniDB's tags are kept whatever the order, because no other source has tags, and the AniDB episode ID of an episode is AniDB's when AniDB has it.
2. **The AniDB metadata backfill takes the gaps first.** While `anizip` is ahead of `anidb` and ani.zip is on, the anime ani.zip already covers go to the end of the queue. "Covers" means: a stored ani.zip reply with a show title, at least one regular episode, and a title for every regular episode that has aired (an episode without an air date counts as aired). They are not skipped: only AniDB has the full title list the identifier and the search planner read, the tags and AniDB's relations. A refresh of one named anime is not affected.
3. **File lookups ask `files.ani.zip` first.** For a file whose ED2K and exact size an index supplied, Kura asks `GET /file/ed2k/{ED2K}`. A record whose `fileSize` is the file's size and whose `ed2k` is the hash asked for, and whose every episode ID translates to a coordinate, ends the lookup: the file becomes `verified`, and AniDB is never asked about it. A 404 sends the lookup on to AniDB's UDP API, if that is configured. A record of another size or another hash is not a match; why is stored, and the lookup goes on to AniDB.
4. **The claim says where its record came from.** Evidence from this channel has provenance `anizip-files` and the label "hash from index, file record from ani.zip" in the summary and in the evidence, beside AniDB's file ID. `content_verified` stays false. The tier is still `verified`: the record is AniDB's, the size is exact, and the hash is the index's. What changed is that a third party relays the record, and the label names it.
5. **An episode ID is never guessed.** `episodeId` is AniDB's episode ID. Kura translates it from what it holds (stored AniDB metadata, the library's rows, the datasets) and otherwise from ani.zip's mapping of the anime the record names, fetched on demand. A record with an episode ID nothing translates, or one that Kura's data puts under another anime than the record does, is kept and tried again every hour without a second request to the file API. AniDB is not asked about it meanwhile.
6. **Politeness in code**, as ADR 0014 does for AniDB: Kura's own `User-Agent` (`Kura/<version>`), one second between requests, a daily budget (`metadata.anizip.files_daily_budget`, default 500, at most 5,000), a reply cap of 256 KiB, no retry inside a call, the address guard of `internal/netguard`. A hit is never asked for again. A 404 is asked again after 1 hour, 6 hours, 1 day, 3 days and 1 week, the schedule of ADR 0014, and then never. Any status but 200 and 404 (429, 5xx, and equally 401 or 403), a reply over the cap, or no reply stops the channel: for the time `Retry-After` names when it is there (at least one minute, at most a day), otherwise 15 minutes, doubling with each failure in a row up to a day. The budget and the stop are persisted.
7. **On by default while ani.zip is on.** The channel needs `metadata.anizip.enabled` and has its own switch, `metadata.anizip.file_lookups` (default on). The host is `metadata.anizip.files_url`.

## Consequences

- With an index and AniDB both in use, most file lookups never reach AniDB, and the UDP budget goes to files ani.zip does not know.
- Kura now sends ED2K hashes of the releases it holds to a third party that publishes no terms. The hash names a release, not a person or a path; it is still information about what the library contains. `metadata.anizip.file_lookups` switches it off.
- This departs from the earlier position that the mirror, if offered at all, is off by default. It is on by default because the owner asked for ani.zip to come first; the label and the switch are what is left of that caution.
- The channel does nothing until some file has an ED2K, and only the external index supplies one (`index.animetosho.enabled`, off by default), for torrents Kura itself acquired. An imported library has no hashes.
- While ani.zip's file API is stopped (a back-off, or the budget used up), a lookup it has not answered waits. It is not passed to AniDB in the meantime: that would spend AniDB's budget exactly when ani.zip is down. An operator who wants AniDB at once switches the channel off.
- A record ani.zip holds whose episode IDs never translate keeps its file out of AniDB's queue for good. Its state is `unresolved`, with the reason, in `anizip_files.lookups` of `GET /anidb/status`.
- A `verified` claim now rests on one more party than before: the backend serves the torrent's bytes, the index hashed the torrent, and ani.zip relays AniDB's record truthfully. A wrong record with the right size and hash would be believed. A disagreement with what the names say still goes to review (`anidb_disagrees`).
- With ani.zip first, the show title and the poster of a show come from ani.zip where it has them, not from AniList. A stored show folder, season number or file-name title does not change (ADR 0015); `tvshow.nfo`, the episode `.nfo` files and the images do, at the next publish or metadata refresh. Setting the order to `["anilist", "anizip", "anidb"]` gives the titles and covers of before with AniDB still last.
- If the service changes its reply or closes, lookups fall to AniDB after the 404 schedule or stop on the back-off, and nothing else in Kura depends on it.
