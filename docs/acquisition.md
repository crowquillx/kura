# Acquisition

Status: 2026-11-30. The engine exists and is tested end to end against fakes. **Nothing in it has been run against a live Prowlarr, indexer, Decypharr, qBittorrent, SABnzbd, SeaDex or index.** The fakes are written from the documents under [research/](research/); see `internal/testfakes/README.md`.

How Kura finds a release, decides on it, gets it from a backend, imports it and, later, replaces it. The quality decision itself is in [quality.md](quality.md). The package notes are in `internal/acquire/README.md`, `internal/indexer/README.md`, `internal/monitor/README.md`.

## The pieces

| Thing | What it is | Where |
|---|---|---|
| Indexer | A Prowlarr instance, or a direct Torznab or Newznab indexer | `/api/v1/indexers` |
| Backend | A download client instance: Decypharr (torrent or usenet), qBittorrent, SABnzbd, or a manual directory | `/api/v1/backends` |
| Quality profile | A versioned JSON document of rules | `/api/v1/quality-profiles` |
| Monitor | One per AniDB anime: a mode and a profile | `/api/v1/monitors` |
| Acquisition | One release Kura is getting or has got, with its history | `/api/v1/acquisitions` |
| Blocklist | Releases not to take, with a reason and an expiry | `/api/v1/blocklist` |
| Audit | Every destructive call made to a backend | `/api/v1/backend-audit` |

## From a monitor to a link

1. **Wanted.** The monitor's mode, the episode counts the datasets and the stored metadata know, the air dates the metadata gives and what the library holds give the wanted episodes (`internal/monitor`). A missing episode is wanted once it has aired and `monitor.air_delay_hours` (3) has passed; an anime no metadata dates is wanted by the datasets' count, as before ([Air dates](#air-dates)). An episode with an acquisition under way is wanted and not searched for again.
2. **Search plan.** For the anime and its wanted episodes: the main and one alternate title; per episode the AniDB-relative number, the series-absolute number and `SxxEyy`; batch forms. Deduplicated, at most `search.max_queries` (8). For an anime that has finished airing with at least `search.pack_min_missing` (3) regular episodes missing, packs come first: the batch queries alone, then single episodes only for what no acceptable pack covers; a pack search that found nothing, with every indexer answering, is not repeated for `search.pack_retry_hours` (168), and meanwhile only episode queries are sent (`last_search.pack_search` records it).
3. **Search.** Every query goes to every enabled indexer. Results are normalised into one release model and deduplicated by info hash.
4. **Resolve.** Every result is placed on AniDB episode coordinates with the same code that identifies files. The release title is one origin of evidence; the search context (which anime the query was for) is another. A result that resolves to another anime is kept and flagged `off_target`. A title that names no episode is read as a batch under the rules in [Batches without numbers](#batches-without-numbers). A result whose info hash is a SeaDex torrent record is described from that record ([SeaDex records](#seadex-records-as-the-description-of-a-result)).
5. **Decide.** Each result is evaluated against the profile and compared with the library: typed rejections, a score with every point attributed, then `grab`, `upgrade` or `skip`.
6. **Plan.** A release is a coverage set. The optimiser picks the releases that cover the wanted episodes at the lowest cost and says why ([quality.md](quality.md#which-releases-to-take)).
7. **Grab.** Each chosen release becomes an acquisition in state `pending`, with the other accepted releases that cover the same episodes as fallbacks. Its episodes are claimed.
8. **Submit.** The acquisition's job sends the release to the first enabled backend that takes its protocol, under that backend's one category. A usenet release an indexer listed goes as its NZB, which Kura fetches and reads first ([Usenet grabs and obfuscated packs](#usenet-grabs-and-obfuscated-packs)).
9. **Available.** When the backend reports the job complete and its folder is there, Kura reads the folder: `ReadDir`, `Readlink` on each symlink, `Stat` for the size. Where the backend has a manifest, each size is compared with it; a difference is a hard failure.
10. **Import.** Each media file becomes an asset with the info hash, the exact size, the acquisition and the score. It is identified from the release name, the file name, the search context and manifest evidence ([identification.md](identification.md#acquired-files)).
11. **Publish.** With `publish.auto` on, the tree is published. The planner prefers the higher quality score, so a better file takes over the same link path.
12. **Notify.** The directories that hold links to the new files are queued for the media server.
13. **Settle.** What the acquisition replaced is retired, if nothing references it any more.

## Batches without numbers

A title that names no episode, such as `[Arid] Cowboy Bebop [Dual-Audio][BDRip 1448x1080 x264 FLAC]`, resolves only as a batch of one anime: the searched one when the title matches it, otherwise the single anime that carries the title. Its coverage is every regular episode the datasets know, flagged `coverage_assumed`, with reason `batch_without_numbers`.

| What the release shows | Result |
|---|---|
| A marker (a batch, complete or season word, or `files` above 1), and a size that fits the run | confidence 0.75 |
| No marker, a size that fits the run and is at least 45 GB (3 times the largest plausible episode) | confidence 0.75 |
| A marker, and a size that is unknown or does not fit | confidence 0.50 |
| No marker, a size that fits the run and is below 45 GB | confidence 0.50 |
| No marker, and the size is unknown or does not fit, or the title names a volume, or the anime has one regular episode | not a batch (`no_episode_number`) |
| A year in the title more than 1 away from the anime's first year | not a batch (`year_mismatch`) |
| A stated number of episodes (`全10集`, `10 Episodes`, `10 eps`) that the anime does not have | not a batch (`episode_count_mismatch`) |
| A web release at 2160p, or with HDR, Dolby Vision or Atmos, of an anime that first aired before 2015 | confidence 0.50 (`likely_other_work`) |
| A stated number of episodes whose size per episode is outside 80 MB to 15 GB | confidence 0.50 (`likely_other_work`) |
| An assumed batch from a web source, or with a scene-style name and no stated source, that nothing vouches for | confidence 0.50 (`batch_unvouched`) |

- A size fits the run when it is from 80 MB to 15 GB per regular episode (`MinEpisodeBytes`, `MaxEpisodeBytes` in `internal/indexer/resolve.go`). `files` of 0 is unknown, not one file.
- 0.75 is above the default `acquire.min_confidence` (0.70), so such a batch is grabbed automatically; 0.50 is not, and a person can grab it from an interactive search.
- The year guard needs the anime's year. The datasets carry one for few anime; the title index adds the year of stored AniDB, AniList or ani.zip metadata. When no source gives a year the guard does not apply.
- The year guard needs the anime's year. `Engine.Judge` gets it from stored metadata (`App.AnimeFacts`: datasets, the title index, the AniDB record, the ani.zip cache) and applies the guard again to results that were resolved without one, RSS items included (`indexer.Recheck`). The resolver itself stays pure and fetches nothing. When nothing stored gives a year and AniList or ani.zip may be asked, the ordinary metadata refresh of that anime is queued, so a later search has one. For a pack of a later season (`Show (2013) S02`) the year may be that of the anime the season is, or of the anime of the series' first season.
- **The stated count.** A count equal to the anime's regular episodes (or that plus its specials) is a batch marker. `[01-10]` inside a longer anime is a range, not a count, and stays a partial batch.
- **`likely_other_work`** applies to every resolved web release, a single episode included. No anime from before 2015 has a native 2160p, HDR, Dolby Vision or Atmos web release; a streaming service's release with those signs under the same name is nearly always another work (`NativeUHDWebYear` in `internal/indexer/resolve.go`). It needs the anime's year; without one it does not apply. Blu-ray sources are not touched: UHD Blu-ray remasters of old anime exist.
- **`batch_unvouched`** (`indexer.WebBatchPolicy`, applied in `Engine.Judge`, not to SeaDex picks). An assumed batch is the weakest kind of match: only the title ties it to the anime. For a web source that is not enough to grab without a person, because live-action series and other works of the same name are web releases. A *scene-style* name (`Title.S01.1080p.NF.WEB-DL.DDP5.1.H.264-GROUP`: the first thing in the name is not a bracketed group) needs a batch or complete marker **and** a group from the profile's tiers; an anime-style name (`[Group] Title [WEB 1080p]`) needs one of the two. A scene-style name with no stated source is treated the same way. Blu-ray, DVD and TV sources keep the table above. The candidate keeps its coverage, shows the flag `likely_other_work` and can be grabbed from an interactive search.
- What still passes: a single episode or an episode range of another work at 1080p or below without HDR or Atmos (`Title.S01E05.1080p.NF.WEB-DL`) resolves like an episode of the anime, at the confidence its numbering gives. `batch_unvouched` is about assumed batches only. Nothing identifies those releases; the language rules reject the ones that state a foreign language.

## SeaDex records as the description of a result

An indexer can list a torrent under the name, the size and the file count of one file of it. When a result's info hash equals a SeaDex torrent record that lists its files, `Judge` (`internal/acquire/seadex_overlay.go`) describes the result from the record:

- size: the sum of the record's file lengths; files: its file count;
- coverage: the union of the episodes its video file names resolve to for the anime, with the search context. When no name gives an episode and there is at least one video file per regular episode, every regular episode, flagged `coverage_assumed` (reason `seadex_file_count`; otherwise `seadex_file_list`);
- confidence 0.95;
- attributes: parsed from the name of the largest video file; the group from the record when the name has none; dual audio from the record; audio and subtitle languages the indexer declared in structured fields are kept;
- `display_title`, for example `[JySzE] Cowboy Bebop (SeaDex best, 274 files)`. `title`, the info hash, the magnet and the download URL stay the indexer's; an acquisition made from the result is titled by `display_title`.

A record that gives no coverage changes nothing. A redacted record has no hash and is never used this way.

## Three ways in

| Path | Trigger | Grabs |
|---|---|---|
| Air-time search | When an episode becomes wanted by its air date (air time plus `monitor.air_delay_hours`), and 1, 3, 8 and 24 hours later while the monitor covers it and the library does not hold it at the cutoff. The wanted sweep queues it (so it runs at most `search.sweep_interval_minutes` late) under the monitor's search dedupe key; the floor applies. `search.air_search` switches it off. | What the plan chooses |
| Wanted sweep | Every `search.sweep_interval_minutes` (15): at most `search.sweep_batch` (5) monitors that still want an episode or an upgrade, oldest-searched first, none searched in the last `search.sweep_cooldown_hours` (24), and none on an indexer that would pass `search.indexer_hourly_cap` (60) requests in the hour. `POST /wanted/search` with `{"kind": "missing" \| "upgrades" \| "all"}` queues one for every monitor now ([The wanted sweep](#the-wanted-sweep)). | What the plan chooses |
| Scheduled search | Off by default since 2026-12-03. With `search.interval_hours` above 0, every monitor on its own timer, plus a jitter of up to a tenth that is fixed per monitor, with no cap. Never more often than `search.floor_minutes` (30). `POST /monitors/{id}/search` runs one now. | What the plan chooses |
| RSS sync | Every `rss.interval_minutes` (15). Reads each indexer's feed, resolves every item with no search context, and judges the items of each monitored anime against that monitor's wanted episodes. An item was released, so an episode counts for RSS from the moment it aired, without the delay. | What the plan chooses |
| Interactive search | `POST /search` | Nothing. `POST /search/grab` takes one candidate because a person said so. |

The profile is enforced for the first two and advisory for a person: a rejected candidate can be grabbed from an interactive search when it has a download payload and resolves to episodes.

## Air dates

Added on 2026-12-03. `App.AiringSchedule` reads, per anime, what is stored and sends nothing:

- the air date of each regular and special episode, merged in the order of `metadata.source_order` (ani.zip, AniList, AniDB by default; AniList's records carry no per-episode dates);
- ani.zip's exact air time (`airDateUtc`) where it lies between a day before and two days after that date, else the date alone, which counts as aired at the end of its UTC day;
- AniList's `nextAiringEpisode`, when the anime is tied to exactly one AniList entry: its time for that episode, and every earlier regular episode as aired (AniList's numbering of the entry is taken to be AniDB's);
- whether the anime has finished: AniList's status when there is a record, else ani.zip's finished mark (its last episode aired 30 days ago) or an AniDB end date in the past.

The rules for an episode without a date are in `internal/monitor/README.md`. The highest episode is the higher of the datasets' count and the metadata's, so a show whose dataset count is unknown or stale wants the episodes the metadata lists once they air. Mode `future` goes by air date: an episode that airs at or after the monitor was created.

None of this is validated live: the ani.zip field was seen in one reply by hand, AniList's field is from its schema, and both are tested on fakes.

## The wanted sweep

Added on 2026-12-03, job `wanted_sweep`. A scheduled run first queues the air-time searches that are due: a monitor whose episode's air-time step lies after its last search and within the last 26 hours. It then visits monitors, oldest last search first (never searched first), skipping those searched within the cooldown or just queued for an air-time search, and runs `RunMonitorSearchWith` on each. A monitor with nothing grabbable is recorded as searched and costs no request; it counts as visited, not searched. The run stops after `search.sweep_batch` searches that sent queries, ten times as many visits, or ten minutes.

The cap: Kura counts every request it sends to each indexer (searches, RSS, a person's searches) over the last hour, in memory. Before each monitor the sweep keeps only the indexers that can take `search.max_queries` more under `search.indexer_hourly_cap`; when none can, it stops. Only the sweep holds back; the count is lost at a restart. A sweep a person starts (`POST /wanted/search`, `App.SearchWanted`) visits every enabled monitor, past the cooldown and the batch size, searching only for what its kind names; a monitor with nothing of that kind is not recorded. When a cap or the time budget stops it, a new job with the monitors it did not reach is queued, delayed until an indexer has room. The answer is `202 {"job_id": …, "created": …}`; `created` is false when a sweep of that kind is already queued or running.

## Duplicate grabs

Three things prevent them.

- **Job dedupe keys.** One search job per monitor (`monitor_search:<id>`; an air-time search uses the same key), one RSS sync, one scheduled wanted sweep (`wanted_sweep`) and one a person started per kind (`wanted_sweep:manual:<kind>`), one advance job per acquisition (`acquisition:<id>`).
- **A unique index** over (anime, episode) for acquisitions that are in flight. A second grab for an episode that is on its way inserts nothing and is counted as `duplicates_prevented`.
- **One live acquisition per info hash.** A backend holds one entry per hash (Decypharr: globally, whatever the category).

**A release another manager holds.** Because Decypharr keeps one entry per hash whatever the category, an add of a release that Sonarr, Radarr or a person already added changes nothing at the backend: the entry stays in their category. Before a torrent add, Kura asks the backend for the hash (since 2026-12-05). When the entry is in another category, Kura does not add, records the job, and makes the acquisition `external`: it reads the entry, finds its folder under that category (`<download_dir>/<their category>/<name>`, or beside Kura's category folder when `download_dir` ends in it), imports the files, and never cancels, forgets or removes the entry. Before, Kura recorded such a job as its own and a stall, a removal or a re-grab could have cancelled or deleted another manager's download. Tested against the fake only. A release another manager has only in Decypharr's library, with no queue entry, cannot be seen this way (see the known weaknesses).

A release whose files went missing is not "in the library" (since 2026-12-03; before, the hash of a `missing` asset kept the release flagged `in_library`, so neither a search nor a hand-off could take it again). When the episodes are searched again, a candidate with that info hash is put first among the choice's candidates: on a debrid backend the provider usually still has it cached, and adding it again is the cheapest heal. If the old acquisition (`permanently_removed`, managed, same backend) still has its entry in Kura's category at the backend, that entry is dropped first with `Forget` (`torrents/delete` with `deleteFiles=true`: the queue entry and Decypharr's own symlink folder, never the content at the provider), audited as `forget`, because Decypharr would otherwise answer the add with "already there" and leave the dangling links in place. The same is done for an entry of the hash in Kura's category that Decypharr failed (state `error`), whichever acquisition made it (since 2026-12-05): an add would otherwise be answered "already there" and fail at once with the old error, so a retry could never work. Not validated against a live Decypharr: whether a re-add of a dropped hash really asks the provider again is an assumption.

## Lifecycle

`acquisitions.state`. Every transition is one row in `acquisition_history` with its cause, written in the same transaction as the state change, and one `acquisition.transition` event.

| State | Meaning | In flight |
|---|---|---|
| `pending` | Recorded. Nothing sent. | yes |
| `searching` | Choosing the next candidate release and a backend. | yes |
| `submitted` | A backend accepted it. | yes |
| `processing` | The backend is downloading or post-processing. | yes |
| `not_cached` | The debrid cache does not hold the candidate. | yes |
| `available` | Complete and readable. Then imported; `import_step` says how far. | no |
| `failed` | Gave up. A person can retry. | no |
| `temporarily_unavailable` | A file was missing once on a healthy mount. | no |
| `mount_unavailable` | The mount is not healthy. Says nothing about the files. | no |
| `auth_failure` | The backend refused the credential. Returns to the state it interrupted when the backend answers again. | no |
| `permanently_removed` | A file was missing in two consecutive checks on a healthy mount. Its assets are marked missing and the monitor wants the episodes again. Looked at again every `acquire.removed_recheck_hours`: back to `available` when the files are there again, `retired` when other files hold its episodes. | no |
| `replacement_pending` | A better release for one of its episodes is on its way. | no |
| `retired` | Replaced, and nothing references it; or removed by a person (history cause `removed`). | no |

"Searching" is the choice of a candidate, not the indexer search: that happens before the acquisition exists.

An acquisition whose job keeps ending in an error fails after 30 such runs in one state with cause `too_many_errors`; a transition or a new candidate starts the count again (since 2026-12-05; before, the count ran over the acquisition's life, so errors spread over days of normal polling could fail a healthy download). A backend that cannot be reached, or answers that it is busy (HTTP 429 or 5xx), while it holds the job (`submitted`, `processing`, `available`) is not counted: the job waits for it, and the error is shown as the reason. An outage of Decypharr therefore no longer fails every acquisition it holds.

**Refusals.** A provider that refuses a release for now (Decypharr's `502` with code `provider_error`, or a SABnzbd add that added nothing) is asked again with the job's backoff, three times in all (`RefusedAttempts`); then the release is blocklisted for `acquire.not_cached_block_hours` with reason `refused_by_provider` and the next candidate is tried. Before 2026-12-05 the refusals counted towards `too_many_errors` and failed the acquisition with candidates left untried. A `404` without Decypharr's `torrent_not_cached` code is no longer read as a cache miss (it is a wrong base URL or a proxy), and an add answered with any status but `200` gives no job.

**A job the backend no longer lists.** One answer that the backend does not know the job is not enough (since 2026-12-05): Decypharr lists nothing for a moment after it starts, and a SABnzbd job can move from the queue to the history between two requests (the usenet adapter now asks the queue first). The first such answer is stored (`acquisitions.gone_at`, migration `0026`) and the reason shown; the job is given up with cause `job_gone` only when the backend has not listed it for 10 minutes. A job that comes back clears it.

**Stall timeout.** A job that its backend reports as queued, downloading or processing whose progress has not changed for `acquire.stall_timeout_hours` (default 6; 0 disables) is given up with cause `stalled`: the job is cancelled at the backend (audited), the release is blocklisted for `acquire.failed_block_hours`, and the acquisition goes on with its next candidate, or fails when there is none. The clock starts when the backend accepted the candidate and starts again whenever the reported progress changes, so a slow download is not a stall and one stuck at 40 % is (since 2026-12-03; before, only a progress of 0 counted). The last progress and when it was first seen are stored with the acquisition and survive a restart.

**Resolve deadline.** A job the backend reports complete whose folder never appears under the download folder, or whose links point at nothing on the mount (a wrong `import.path_map`, a mount that does not show the entry), is given up after `acquire.resolve_timeout_hours` (default 6; 0 disables), counted from the first time the backend reported it complete, with cause `unresolvable` and a detail that says which of the two it was. The release is blocklisted for `acquire.failed_block_hours` and the next candidate is tried. The job is left at the backend: nothing destructive is asked for. Added on 2026-12-03; before, such a job waited for ever. Files that resolved when the job completed and no longer do when the import reads them keep the acquisition `available` with the reason shown, and after the same deadline it fails with cause `unresolvable` (since 2026-12-05; before, it waited for ever without a reason); the release is not blocklisted, because the mount is the likelier cause.

**Why a backend failed a job.** Decypharr's qBittorrent route says only `error`; the reason is read from its REST listing (`GET /api/torrents?search=<hash>`, `last_error`) and kept with the acquisition, without any word that looks like a link, a magnet or a key.

### Not cached

With Decypharr the add is the cache check. A 404 with code `torrent_not_cached` is the state `not_cached`:

- The release goes on the blocklist for `acquire.not_cached_block_hours` (6).
- The engine moves to the acquisition's next candidate.
- When a backend instance is marked `uncached` and the profile's `uncached` policy allows it, the release is sent there instead: `prefer_best` at the first miss, `fallback` after the last candidate missed. `fallback` takes the best candidate that missed the cache; one that was skipped for another reason (blocklisted, refused, held by another acquisition) is not downloaded.
- When nothing is left, the acquisition fails with cause `every_candidate_missed_the_cache`.

The `uncached` flag on a backend instance replaces a second download client per category. The reasoning is [ADR 0013](adr/0013-not-cached-and-the-uncached-backend.md).

### Usenet grabs and obfuscated packs

Since 2026-12-03 ([ADR 0028](adr/0028-obfuscated-usenet-releases.md)). Before, a usenet candidate went to the backend as its link (`mode=addurl`) and the backend fetched the NZB itself, so Kura never saw what the release held.

**The fetch.** For a usenet candidate that an indexer listed (its `indexer_id` names an enabled indexer row; not a handed-over `.nzb`, not a link a person handed over), Kura fetches the NZB from the download link through that indexer's client, after a backend is chosen and before the submit:

- The same rate limit, outbound address rule and request counter as a search. The fetch counts once against `search.indexer_hourly_cap`: it is the request the backend would otherwise have made of the indexer, now made by Kura. It is not held back by the cap, which only the wanted sweep obeys.
- The body is capped at 16 MiB (`MaxHandFile`) and read with the hand-over parser (`ParseNZB`). Redirects are not followed.
- The link carries the indexer's key. It is sent as the indexer gave it and appears in no error, event, log line or stored column; it stays sealed in the stored candidate as before.
- The NZB is uploaded (`mode=addfile`) instead of the link. The `submitted` transition records `nzb_uploaded`.
- **Fallback.** When the fetch fails for any reason (no answer, an HTTP error, a redirect, a body over the cap, an answer that is not an NZB), Kura writes an `acquisition.nzb_fetch_failed` event (indexer, failure code, a sentence built by Kura; no link) and hands the backend the link as before. A grab is never lost to Kura's own fetch; the backend's fetch decides, as it did. Only a cancelled job stops the step.

**The file list.** The files the NZB names are stored with the acquisition in the NZB's order, `acquisitions.nzb_files` ([data-model.md](data-model.md#added-on-2026-12-03-migration-0023)), and returned as `nzb_files` by `GET /acquisitions/{id}`. It describes the candidate that was submitted; it is `[]` for a torrent and for a usenet release submitted by its link. An acquisition's page lists it in order, and "Assign files" uses it to suggest which file is which episode ([identification.md](identification.md#assigning-a-downloads-files-together)).

**An obfuscated pack** is an NZB that names at least two video files (by container extension: `.mkv`, `.mp4`, `.avi`, `.m4v`, `.webm`, … as `importer.IsVideo`) of which at least two have scrambled names: the parser flags the name `Obfuscated` (one run of 16 or more letters and digits with no separator, hexadecimal or mixed). par2, nfo, sfv and the like are not video files. Not a pack of this kind:

- one scrambled video file: the release's name says what it is;
- one scrambled file among named ones: one file goes to review, and the named ones narrow it down;
- an NZB of RAR, 7z or zip volumes only: the backend shows the members of an archive under their own names;
- an NZB whose subjects quote no file names: nothing can be read from it.

Once its files arrive, nothing tells the episodes of an obfuscated pack apart, so every file would go to review. `search.obfuscated_packs` decides:

| Value | What happens |
|---|---|
| `avoid` (default) | The candidate is passed over with outcome `obfuscated_pack` (cause `obfuscated_pack`) and the next candidate is tried. When no candidate is left, or every later one failed, the acquisition goes back to the best candidate it passed over this way, once (`acquisitions.last_resort` = 1; history cause `obfuscated_last_resort`, or the event `acquisition.last_resort` while it is still choosing), and submits it with cause `obfuscated_last_resort`; the outcome reason says it was a last resort. If that fails too, the acquisition fails. |
| `allow` | Submitted like any other release. `nzb_obfuscated` is set. |
| `reject` | Passed over with outcome `obfuscated_pack` and never submitted. When nothing else is left the acquisition fails with cause `obfuscated_pack`. |

In the web interface the setting is under Settings → General → Searching. An acquisition's page shows a candidate passed over as "scrambled names", an acquisition taken as a last resort with a "last resort" badge and a sentence, and how many files its NZB names.

A release a person grabs from an interactive search (action `manual`) is always submitted: the person's choice counts as `allow`. The pack is not blocklisted: a different policy, or a retry, may take it. A retry clears `last_resort`.

Not validated: neither the fetch nor the upload has been run against a live indexer, a live Prowlarr or a live Decypharr. Prowlarr proxies an indexer's NZB through its own download link unless the indexer is set to redirect; Kura does not follow a redirect, so such an indexer's releases go by link and are never checked for obfuscation.

### Restart

Everything the engine knows is in the database. A step reads the state, does one thing and writes one transition; a compare-and-swap on the state makes a repeated step harmless.

- A job that was submitted and not recorded is found again by listing the backend's category, by info hash for a torrent and by name for an NZB. An NZB is therefore not submitted twice, although no SABnzbd-like backend deduplicates. The NZB is fetched again before that check, so such a restart costs one more request of the indexer.
- The import steps are `imported`, `published`, `notified`, `settled`. Each can be repeated.
- A removal that was requested and has no outcome is sent again.

The tests stop the engine at twelve points of the first grab and of the upgrade, reopen the application on the same data directory, and check that the result equals an uninterrupted run.

## Upgrades

The order is fixed:

1. The replacement is confirmed available: complete at the backend, files on the mount with the sizes the backend lists.
2. Its files are identified.
3. The link is retargeted atomically (one `rename` over the old link, inside a journal entry).
4. The change is persisted (the journal commit and the owned manifest).
5. The media server is told.
6. The previous acquisition is retired, and only when nothing references it.

While the replacement is on its way the old acquisition is `replacement_pending` and its link is untouched. If the replacement fails, the old one goes back to `available`.

The link path does not change: link names carry no release details (ADR 0006). The episode row is the same. The old asset keeps its identification and is marked `retired`.

## Ownership, references and removal

An acquisition is `managed` (Kura submitted it) or `external` (Kura found it, for example a manual directory, and only reads it).

Kura counts references itself; no backend does. An acquisition is referenced when:

- a published link points at one of its files, or
- one of its files is the only present asset of an episode, or
- another live acquisition holds the same info hash.

An acquisition is retired only when none of these holds. Retiring changes Kura's records. Whether the backend is then asked to delete the content is a separate decision:

- only for a `managed` acquisition,
- only with `acquire.remove_replaced` on. **It is off by default**: replaced content stays at the backend,
- always a call to the backend's API, never a filesystem operation: on Decypharr `DELETE /api/torrents/<category>/<hash>?removeFromDebrid=true` while the queue entry exists, and `DELETE /api/browse/torrents/<hash>` (the library entry and its provider torrents) once it does not, because the queue route answers `500` for a hash without a queue entry (read in v2.7.2's source; seen on a running Decypharr on 2026-12-05, where a removal after a cancel failed and left the content),
- recorded in `backend_audit` before the call (`requested`) and after it (`ok`, `error` or `refused`). The table is append-only.

**Kura never unlinks, removes or renames anything under a mount.** On Decypharr's mount an `rmdir` deletes the torrent at the provider. The filesystem interface Kura uses for mounts has no method that changes anything, and the end-to-end tests compare the mount tree with what the backend put there.

### Removal by a person

`POST /api/v1/acquisitions/{id}/remove` with `{"blocklist": bool, "reason": "..."}` (both optional), the "Remove" button on an acquisition's page, or `kura acquisition remove --id N [--blocklist] [--reason TEXT]` ends an acquisition for good, from any state. `kura acquisition list [--state S]` shows the IDs.

1. With `blocklist`, the current release goes on the blocklist until a person removes it. Without it the next search may take the same release again.
2. An unfinished managed job is cancelled at its backend, unless step 5 will delete its content: then the removal ends the job itself. On Decypharr a cancel deletes the queue entry, which is what names the provider torrent of a job that has not finished, so a cancel first left the torrent on the provider account (since 2026-12-05).
3. The acquisition becomes `retired` with cause `removed`. Its episodes are free for another grab, and it can be neither retried nor cancelled.
4. The files it imported are retired. A retired asset is in no plan of the publisher and counts for no episode, so a link moves to another available asset of the same episode or is removed: at once with `publish.auto` on, otherwise at the next publish. The links to the removed files do not count against the publisher's removal gate.
5. The backend is asked to delete the content, through its API, when the acquisition is `managed` and nothing uses the content any more: no published link points at its files, no other library item holds the same info hash, no other live acquisition holds it. **`acquire.remove_replaced` is not needed**: that setting is about content Kura replaced by itself; here a person asked. An `external` acquisition's content always stays.
6. A search of the acquisition's monitor is queued, past the floor between searches.

Every backend call is in `backend_audit` (`cancel`, `remove`; `requested`, then `ok`, `error` or `refused`). The answer says what happened to the content: `removed`, `kept` with the reason, `error`, or `none`. When the content was kept or the call failed, for example because automatic publishing is off and the links were still there, the same call can be repeated after a publish and asks the backend again.

`POST /acquisitions/{id}/blocklist` only blocklists the release and cancels an acquisition that is on its way. On an `available` or `failed` acquisition it changes nothing else: the files stay in the library, the content stays at the backend, and a failed acquisition stays `failed`.

A cancel of an acquisition that is on its way asks the backend to drop the job (`torrents/delete` with `deleteFiles=true` on Decypharr, which removes the queue entry and Decypharr's own symlink folder and leaves the debrid account alone). It is audited too.

## Health

Every `acquire.health_interval_minutes` (60) a reconciliation pass checks imported acquisitions with metadata calls only.

- The storage root of the files is probed first. Not healthy: `mount_unavailable`, and nothing is concluded about the files. An unmounted FUSE path looks exactly like a mass deletion.
- On a healthy root the files are observed with listings (since 2026-12-03): one job list per backend that submits jobs (`torrents/info` in Kura's category for Decypharr) and one `ReadDir` per acquisition folder, shared by every acquisition in the pass. A file the folder lists is present; a file it does not list, or a folder that does not exist, is missing; any other error is the mount. A Stat on a debrid mount can make the mount ask its provider about that one file; a folder listing is one question. The job list is evidence only (the transition's detail records `backend_job`) and never decides presence: Decypharr's queue and the debrid mount are separate records, and a Forget drops the queue entry and keeps the content. A backend Kura only reads (a manual directory), or one whose list could not be read in the pass, falls back to one Stat per file. The report counts `listings`, `dir_reads` and `stats`. Not validated against a running Decypharr or a real FUSE mount. Missing once: `temporarily_unavailable`. Missing again in the next pass: `permanently_removed`, the assets are marked missing, and the monitor wants the episodes again. The published link stays for the grace period of `library.missing_grace_hours`.
- Present again: back to `available`.
- A confirmed loss (`permanently_removed`, or a broken entry that reaches the `replace` step) queues a search of the acquisition's monitor at once (since 2026-12-03), keeping `search.floor_minutes`, instead of waiting for the scheduled search. The sooner the replacement is imported, the likelier it lands at the same link path while the media server still keeps the item and its watch state; see [remote-storage.md](remote-storage.md), "Kura's grace and the media server's".
- A brake on mass misses (since 2026-12-03). A Decypharr restart, a changed folder layout or a partial listing looks exactly like a mass deletion, and two passes would have made every acquisition `permanently_removed`. The pass now observes every imported acquisition first. When more than `acquire.missing_brake_percent` (50) of a storage root's acquisitions, and at least three of them, miss files on a mount that probes healthy, the root is probed again past the pass's cache. Unhealthy now: `mount_unavailable`, as above. Still healthy: the root is braked for the pass. Its missing files count against no acquisition (no transition, no missing check), an `acquisition.reconcile_braked` event names the root and the counts, and the report counts `braked_roots` and `brake_held`. Acquisitions whose files are there are handled as usual. A loss that persists keeps tripping the brake; it needs a person (Settings → `acquire.missing_brake_percent`, 0 disables) or a smaller share. Not validated against a running Decypharr.
- A `permanently_removed` acquisition is looked at again every `acquire.removed_recheck_hours` (24; 0 never), since 2026-12-03; before, the state was terminal and a provider outage longer than two passes lost the files for good. Files back on a healthy mount: `available` again (cause `targets_present_again`), its assets `available`, the history keeps every step. A mount that is not healthy concludes nothing. Nothing references it any more (other files hold its episodes, or a re-grab of the same release took its files over): `retired` (cause `removed_and_replaced`).

### What the backend says about its own entries

Added on 2026-12-01, **not validated against a running Decypharr**. `docs/research/acquisition-and-storage.md`, "Repair", describes Decypharr's repair worker and ends: Kura "must poll `GET /api/repair/health?status=broken` and act itself". The Decypharr torrent adapter does that as a backend capability (`repair_health`): one GET per reconciliation pass. Kura never calls a repair, fix or clear route; the one write it sends is the check described below.

A broken entry is matched to acquisitions, and through them to assets, by info hash; a report that names files marks only the assets with those file names. An acquisition reported broken becomes `temporarily_unavailable` with cause `backend_reports_broken` while its files still stat: the backend knows before the mount shows it. It returns to `available` (cause `backend_cleared_and_targets_present`) only when the backend no longer lists it and its files are there. A report that could not be read concludes nothing in either direction, and a backend version without the route is not an error. The report never marks an asset missing and never leads to `permanently_removed`: the published link stays while the backend repairs the entry.

A report that does not go away (since 2026-12-03, **not validated against a running Decypharr**): `acquire.broken_grace_hours` (24) after the report made the acquisition unavailable, Kura asks Decypharr to check the entry again (`POST /api/repair/health/{name}/check`, the only write Kura sends to its repair API) and reads the entry's own health on the next pass (`GET /api/repair/health/{name}`). Still `broken`: the same release is added again in place (Decypharr's stale queue entry is forgotten first, audited), which on a debrid backend asks the provider for a fresh copy. A grace period later, still reported broken: a second check; still `broken`: the episodes are wanted again, the scheduled search grabs the next candidate (not the same release), and the replacement takes the link over once it is imported. Until then the link stays on the broken file. Only `broken` acts: `unknown`, `repairing`, `stale` and `unsupported` wait, with a check asked for again each grace period. The routes and states come from Decypharr v2.7.2's repair guide as the task that added them cites it, not from `docs/research/`; the shape of the per-entry reply is a guess.

What is assumed: the reply's envelope (a bare list, or an object wrapping one, are both read) and that a broken file carries the info hash of its torrent. The fake is written from the research text alone.

## Setting up Decypharr for Kura

From the research ([research/acquisition-and-storage.md](research/acquisition-and-storage.md)), untested live:

- Add a category `kura` to Decypharr's `categories`.
- Turn `use_auth` on and give Kura the API token. Kura sends it as a bearer token and never logs in.
- Leave `download_uncached` off on the instance Kura uses first. For uncached downloads configure a second instance with it on, and mark that backend `uncached` in Kura.
- `skip_multi_season: true`, so a multi-season pack is not split into synthetic entries. Since 2026-12-05 Kura also imports a split pack: it finds the per-season entries by the IDs Decypharr gives them, waits for every one, and imports their folders as one acquisition. Seen on a running Decypharr; one folder per pack is still simpler.
- `folder_naming: infohash` makes mount paths stable across a rebuild of Decypharr's database.
- Know what `hearsay.publish` and `hearsay.participate` do: by default Decypharr shares cache hits and misses, by content hash, with a public peer network.
- In Kura: add the mount as a storage root of kind `mount` with sentinel `__all__`; set the backend's `download_dir` to Decypharr's download folder as Kura sees it; if Kura and Decypharr see the mount under different paths, add an `import.path_map` entry from Decypharr's path to Kura's. The targets of Decypharr's links are translated with it before they are stat'ed (since 2026-12-03; before, such a job never resolved).

## Taking the scoring from Sonarr

A Kura quality profile can take its allowed qualities, custom formats and scores from a Sonarr quality profile and keep them in sync ([quality.md](quality.md#scoring-from-a-sonarr-profile), [ADR 0024](adr/0024-sonarr-profile-as-scoring-source.md)). Sonarr only; Radarr is refused. Kura reads three routes of Sonarr with `GET` (`/api/v3/system/status`, `/api/v3/qualityprofile`, `/api/v3/customformat`) and writes nothing there. Tested against a fake built from real replies; **not run against a live Sonarr**.

1. **Register the instance.** The key is read from a file or standard input, never from the command line. When the instance is on a private address, `network.allow_private` must be on, as for every other service.

   ```sh
   kura arr add --name sonarr --url http://sonarr:8989 --api-key-file /path/to/key --profile "Anime Remux"
   kura arr test --name sonarr      # who answers, and the quality profiles it has
   ```

   In the web interface: Settings → Downloading → Arr sources → "Add Sonarr instance" (name, address, API key, profile to sync); the key is write-only there too.

   Through the API: `POST /api/v1/arr-sources` with `{"name": "sonarr", "kind": "sonarr", "base_url": "http://sonarr:8989", "api_key": "...", "profile": "Anime Remux"}`, then `POST /api/v1/arr-sources/{id}/test`. `profile` is the Sonarr profile a sync takes when it names none.

2. **Create a Kura profile from it, or convert one.**

   ```sh
   kura profile from-arr --source sonarr --arr-profile "Anime Remux" --name "Anime Remux"
   kura profile sync-arr --profile Default --source sonarr --arr-profile "Anime Remux" --dry-run
   kura profile sync-arr --profile Default --source sonarr --arr-profile "Anime Remux"
   ```

   Through the API: `POST /api/v1/quality-profiles/from-arr` with `{"source": "sonarr", "arr_profile": "Anime Remux", "name": "Anime Remux"}`, or `POST /api/v1/quality-profiles/{id}/sync-arr` with `{"source": "sonarr", "arr_profile": "Anime Remux", "dry_run": false}`. A new profile starts from Kura's default document; a converted one keeps every typed field. Either way the profile is then linked: later syncs need no arguments.

   The answer is a summary of the difference: formats added, removed and changed, score changes, changed settings, and the formats that were left out with the reason. With `--dry-run` nothing is stored.

3. **Check it.**

   ```sh
   kura profile list
   kura arr status
   kura profile explain --profile "Anime Remux" --title "[Group] Show - 01 (BD 1080p) [Dual Audio]"
   ```

   `explain` prints the Sonarr quality, the matching formats with their scores, the format score against the minimum, and every rejection. `--seadex best` treats the title as SeaDex's pick. The profile page of the web interface shows the same origin, the counts and a "Sync now" button; the explain panel and a search result list the matching formats.

After that the job `arr_sync` refreshes every linked profile every `arr.sync_interval_hours` (24; 0 disables it; `kura arr sync` runs it now). A sync that changes a profile writes the event `quality_profile.arr_synced` with the difference. A sync that fails keeps the last good copy, writes `quality_profile.arr_sync_failed` once, and shows in `kura arr status`, on the profile (`arr_sync.state` is `failing`, with `last_error`) and in `GET /api/v1/health` under `arr` (`synced_profiles`, `failing`); it does not make health fail. A custom format with a pattern that does not compile, or with a condition type Kura does not know, is left out, named in the summary and listed in the profile under `arr.skipped`.

`kura profile unlink-arr --profile NAME` (`DELETE /api/v1/quality-profiles/{id}/arr-link`) stops the sync and keeps the copy; with `--remove` (`?remove=true`) the profile goes back to Kura's own model. An instance that profiles are linked to cannot be removed.

Settings → Arr sources in the web interface registers an instance, lists the registered ones, tests them, and holds the import below. Changing or removing one is still the command line or the API.

## Importing monitors from Sonarr

A registered Sonarr instance can also be read for its series, to start Kura's monitors from what Sonarr monitors. Sonarr is only read (`GET /api/v3/series`, `/tag`, `/qualityprofile`); nothing is written to it, and no path it reports is kept or shown. The mapping is the one the Sonarr-compatible API uses ([sonarr-compat.md](sonarr-compat.md), ADR 0027).

```sh
kura arr import --name sonarr                         # a dry run: one row per AniDB anime, nothing written
kura arr import --name sonarr --tag anime --mode missing --kura-profile 2
kura arr import --name sonarr --apply                 # creates the suggested rows (marked * in the dry run)
kura arr import --name sonarr --apply --select 11:800002,12:800003 --search
```

Through the API: `POST /api/v1/arr-sources/{id}/import/preview` and `POST /api/v1/arr-sources/{id}/import` with `keys`; in the web interface, Settings → Arr sources → Import from Sonarr, a table of rows to tick and an Apply button.

- **Which series.** Those of type `anime` (`--filter all` takes every series), and with `--tag`, only those with that Sonarr tag.
- **Rows.** Each TVDB series and its seasons are mapped to AniDB anime; a series gives one row per anime, or one row with AniDB ID 0 when it maps to none. Season 0 is left out unless Sonarr monitors it. A season the datasets do not place is `unmapped`, one several anime could hold is `ambiguous`; nothing is guessed.
- **Mode.** An anime of a season Sonarr monitors (in a monitored series) is proposed with `--mode` (`all`, the default, or `missing`) and ticked. The anime of an unmonitored season or series is proposed with mode `none` and not ticked; ticking it monitors it without acquiring anything.
- **Profile.** The Kura profile synced from the series' Sonarr quality profile on that instance; otherwise `--kura-profile`; otherwise the row is `no_profile` and cannot be applied.
- **Conflicts.** `already_monitored` (Kura has a monitor; it is never changed), `owned_elsewhere` (a reference library holds the anime and `acquire.owned_elsewhere` is `refuse`), `no_profile`, `unmapped`, `ambiguous`. Only `new` rows can be applied.
- **Apply** reads Sonarr again and creates the monitors of the selected rows that are still `new`, with origin `sonarr_import` and `origin_ref` `sonarr:<source>:<series id>`; the others are listed as skipped. `--search` queues a search of each new monitor whose mode is not `none`. Applying twice creates nothing the second time.

Not validated live: tested against Kura's fake of Sonarr's `/api/v3/series` and `/tag`, whose rows are synthetic. Sonarr's real answer has many more fields; the import reads `id`, `title`, `tvdbId`, `year`, `seriesType`, `monitored`, `qualityProfileId`, `tags` and `seasons[].seasonNumber`/`monitored`.

## Anime another library already holds

Added on 2026-12-01. A storage root of kind `reference` is a library another tool owns (a Shoko-driven symlink tree, for example). Kura lists it, reads the AniDB IDs in its file and folder names (`[AniDB Anime=N]`, `[anidb-N]`, `{anidb-N}`), and never reads a link in it, stats what a link points at, or writes there. An anime is **owned elsewhere** when it, or a member of its franchise, is in a reference root; the franchise is the one a franchise presentation would put it into. The media server would otherwise show the franchise twice.

`acquire.owned_elsewhere` decides what acquisition does about it:

| Value | Monitors and RSS | Interactive search and grab |
|---|---|---|
| `refuse` (default) | A scheduled search sends no query and records the reason on the monitor (`last_search.skipped`, event `monitor.skipped`). RSS passes the items over and counts them. | Every candidate is marked `owned_elsewhere`; a grab answers `409 owned_elsewhere` unless it carries `override_owned_elsewhere: true`. The override is in the acquisition's history. |
| `warn` | Grab, and record it: event `acquisition.owned_elsewhere`. | Candidates are marked; no override is needed. |
| `allow` | Grab. The event is still written. | Candidates are marked. |

Every grab passes one check (`Engine.Grab`), so no path goes around it. The importer is not a path: what an external manager already placed in the library is imported whatever a reference library holds ("it never refuses to see reality"), and the conflict is raised afterwards: `GET /api/v1/ownership/conflicts`, `ownership_conflicts` on the dashboard, `owned_elsewhere` on every anime object, `kura ownership list`, event `ownership.conflict` when it appears and `ownership.resolved` when it goes.

Limits: the franchise of an anime Kura holds no metadata for is known only where another anime's stored relations, or a manual franchise override, name it; so the first grab of a sequel whose prequel is in the reference library is caught only if one of the two has metadata. `POST /acquisitions` (adopting a folder that is already at a backend) is not held back, for the same reason the importer is not.

## Candidate outcomes

Since 2026-12-01 each candidate stored with an acquisition carries what became of it once the acquisition reached it: `outcome: {state, reason, at}` with state `not_cached`, `rejected`, `submitted`, `skipped` or (since 2026-12-03) `obfuscated_pack`; null while it was not reached. A `not_cached` or `skipped` outcome stays when the acquisition moves on; `obfuscated_pack` is written whenever the candidate's NZB is read again, and a candidate submitted as a last resort becomes `submitted`. `GET /api/v1/acquisitions/{id}` returns it, so the interface no longer matches history rows to candidates by title. The stored download links of candidates are encrypted (see [security.md](security.md#secrets)).

## Settings

| Key | Default | Meaning |
|---|---|---|
| `acquire.owned_elsewhere` | `refuse` | What to do with an anime a reference library already holds: `allow`, `warn`, `refuse` |
| `acquire.remove_replaced` | false | Ask the backend to delete replaced, unreferenced, managed content |
| `acquire.not_cached_block_hours` | 6 | Blocklist time after a cache miss |
| `acquire.failed_block_hours` | 72 | Blocklist time after a backend failure |
| `acquire.min_confidence` | 0.70 | Lowest coverage confidence grabbed without a person |
| `acquire.stall_timeout_hours` | 6 | Hours a backend job's progress may stay the same before it is cancelled and the next candidate tried; 0 disables |
| `acquire.resolve_timeout_hours` | 6 | Hours a job the backend reports complete may stay without its files on the mount before the next candidate is tried; 0 disables |
| `acquire.health_interval_minutes` | 60 | Reconciliation interval; 0 disables |
| `monitor.air_delay_hours` | 3 | Hours after an episode aired before a search wants it; RSS does not wait |
| `search.interval_hours` | 0 | Scheduled search interval per monitor, uncapped; 0 (the default since 2026-12-03) disables |
| `search.air_search` | true | Search a monitor when an episode becomes wanted by air date, then 1, 3, 8 and 24 hours later |
| `search.sweep_interval_minutes` | 15 | Wanted sweep interval (and how late an air-time search may be); 0 disables both |
| `search.sweep_batch` | 5 | Monitors one scheduled sweep searches |
| `search.sweep_cooldown_hours` | 24 | Least time between a monitor's last search and a scheduled sweep of it |
| `search.indexer_hourly_cap` | 60 | Requests per indexer per hour past which the sweep leaves it out; 0: no cap |
| `acquire.removed_recheck_hours` | 24 | How often the files of a `permanently_removed` acquisition are looked for again; 0 never |
| `acquire.broken_grace_hours` | 24 | Hours a backend may report an acquisition broken before Kura asks it to check again; still broken, the same release is added again, then a replacement is wanted. Only the state `broken` acts; 0: only marked unavailable |
| `acquire.missing_brake_percent` | 50 | Share of a storage root's acquisitions (at least three) that may miss files in one pass before the pass is treated as a mount or backend problem and moves none of them toward removal; 0 disables |
| `search.floor_minutes` | 30 | Least time between two searches of one monitor |
| `search.max_queries` | 8 | Queries per search per indexer |
| `search.pack_min_missing` | 3 | Missing regular episodes of a finished anime from which packs are searched first; 0: never |
| `search.pack_retry_hours` | 168 | How long a pack search that found nothing is not repeated |
| `search.obfuscated_packs` | `avoid` | What to do with a usenet release whose NZB is an obfuscated pack: `avoid` (next candidate; this one only as a last resort), `allow`, `reject`. A person's grab is always `allow` |
| `rss.interval_minutes` | 15 | RSS sync interval; 0 disables |
| `arr.sync_interval_hours` | 24 | How often quality profiles linked to a Sonarr instance are synced; 0 disables |
| `index.animetosho.enabled` | false | External index lookups |
| `index.animetosho.base_url` | `https://feed.animetosho.net` | Its host |

SeaDex has its own object: `GET` and `PUT /api/v1/settings/seadex` (`enabled`, `base_url`, `cache_hours`). Off by default. In the web interface it is Settings → Downloading → SeaDex.

## Not done, and doubtful

- **One live search, nothing else.** On 2026-12-01 an interactive search for AniDB anime 23 ran against a real Prowlarr with debrid scraper feeds; what it showed is in [development-status.md](development-status.md). No release was grabbed. Submission, import and everything after it are still validated on fakes only.
- A torrent release without an info hash cannot be grabbed. Private trackers often give none.
- NZBs are not hashed; usenet release identity (research question A10) is the indexer GUID, or title, size and indexer.
- Obfuscated-pack detection reads names only. An NZB whose subjects quote no names, or whose scrambled names do not look like the parser's `Obfuscated` pattern (shorter than 16 characters, words with separators), passes as not obfuscated. A pack passed over is fetched again if the acquisition goes back to it.
- No paging of indexer results, no `t=movie`, no custom category discovery.
- The search uses dataset titles only: the main title and one alternate. A release under a title the datasets lack is not found by title, and resolves to nothing if it is.
- A batch whose title names no episode is assumed to hold every regular episode of the one candidate anime. Since 2026-12-01 it is grabbed without a person when its size and one more sign support it ([Batches without numbers](#batches-without-numbers)); nothing checks the assumption before the import.
- The completion callback, file selection and Decypharr's library browse are not used. Backend health (`/api/repair/health`) is read since 2026-12-01, on a fake only.
- Backend queue entries are kept (`Forget` is not called after import).
- No revert of an upgrade, no recycle period, no delay profile.
- The interactive search result is kept in memory for 15 minutes and is lost at a restart.
- Altmount and NZBDav have no dialect of their own and no fake.
- An acquisition that waits for its backend is polled by a job every minute. The callback Decypharr can send is not used.
