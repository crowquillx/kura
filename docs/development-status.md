# Development status

Last updated: 2026-12-25 (fixes across the server, command line and interface).

This file is the hand-over between sessions. It is updated in the same commit as any behaviour change. If you are starting cold, read [invariants.md](invariants.md), then this file, then go to "Next steps for a cold start" at the bottom.

**Fixes across the server, command line and interface, 2026-12-25.** The user-visible ones are listed under Unreleased, Fixed in [CHANGELOG.md](../CHANGELOG.md). What changes how the code behaves for a caller: only a missing dataset is answered with `no_datasets`, any other failure is an internal error; a dry-run publish creates no presentation; failed operations exit 1 with `--json` too; a decision in Review queues its publish, and is kept when that fails; `quality` scores use wider bands, and stored scores are not recalculated in bulk but when a release for the episode is imported; paged lists of the interface go back when the page shown is gone. No migration. Tested against the fakes only.

**Lookup, settings and sync fixes, 2026-12-25.** An AniDB file record whose episodes do not resolve waits on the retry schedule instead of ending every lookup run, and lookups of files that are gone or decided by hand no longer fill the batch. An episode moved between anime follows the newer AniDB document. Saving settings while the secrets are locked keeps the sealed secrets. A Sonarr sync keeps a profile edit or an unlink made while it was fetching. The oldest kept search is dropped first, and text limits count characters. Tested against the fakes only.

**Radarr-compatible API, 2026-12-14.** Seerr sends films to a Radarr server, and Kura answered only as a Sonarr, so anime films still went to a Radarr. Kura now serves the part of Radarr's API that Seerr calls under the URL base `/radarr` (`/radarr/api/v3`, 18 operations, [ADR 0034](adr/0034-radarr-compatible-request-api.md), [sonarr-compat.md](sonarr-compat.md#films-the-radarr-compatible-api)). A movie is one TMDB movie, tied to AniDB episodes by the datasets (`app.MovieOfTMDB`); a request makes monitors of origin `sonarr_compat` with reference `tmdb_movie:<id>`, and `hasFile` is true when every episode of the movie is in the library. Same key scope as the Sonarr facade. No migration. Details under "Radarr-compatible API, added on 2026-12-14".

**README, 2026-12-14.** The README is now a warning that Kura is not ready for use, a one-line description and the licence. Everything else it held is in [overview.md](overview.md). The repository history was squashed into one commit before it was made public.

**Weakness pass, 2026-12-14.** A pass over the weaknesses and open tasks this file lists, fixing those that need no live service. Eight changes: the I/O counter table is folded by retention (migration `0028`); a notify job records the directories the media server accepted in its own row, so a retry after a restart sends only what is left; `kura publish` and `kura presentation convert` queue the media-server scan; a resuming event stream is told when retention deleted events behind it (`stream.gap`); `episodes_missing` no longer counts an episode numbered above the known count; a Review confirm writes its decision, percent ranges and rule in one transaction; a mapping override is tested across a dataset refresh (task 6); and the heap bound of `TestRealDatasets` is read after a collection. Statements here that the workflows had not run and that nothing was published were stale and are corrected. Details, and what was looked at and left, under "Weakness pass, 2026-12-14". **Nothing of it ran against a live service or in a browser.**

**Batched publish journal, 2026-12-14.** A profile of `TestRoutePerformance` showed a publish of 25,000 links spending about 4.6 s of its 5.5 s of CPU in the SQLite journal: two write transactions per operation, the op encoded twice and read back to commit it. The journal calls now take batches (`Options.JournalBatch`, default 256). Link operations and removals are begun ahead a batch at a time, `mkdir` and `write_file` still one at a time, and finished operations are committed a batch at a time. Publish of 25,000 links through the API: 5.4 s and 5.6 s before, 2.2 s twice after. Details under "Batched publish journal, added on 2026-12-14". No migration; two queries changed, one added.

**Release workflow.** Full CI on v0.2.1 passed and both image platforms published. The binary check invoked `--help`, which exits with status 2. The corrected workflow checks the output of `kura version` against the tag, commit and build date. For recovery, dispatch from the workflow fix with tag input v0.2.1 after verifying the application and build sources match that tag. The packaging jobs check out the tag.

**Search results, 2026-12-11.** The v0.2.0 workflow found 29 pixels of horizontal overflow in the expanded search results at 1440 pixels in CI. The table now uses narrower cells and wraps long group and indexer names. A focusable scroll region contains any remaining width. Playwright also checks the expanded table at 1280, 1024 and 768 pixels. All seven local synthetic browser tests passed, along with type checking, lint, the web unit suite, make test and make vet.

**Release 0.2.1.** Includes the changes from the unpublished 0.2.0 tag and the search results fix. The 0.1.0 changelog entry was never tagged. Local `make test` and `make vet` passed. Check the Release workflow for publication status.

**Interface redesign, 2026-12-11.** The desktop sidebar groups pages under Overview, Manage and Tools. The phone keeps its bottom bar. The dashboard shows library counts and common actions first, with event details available in Activity. Library filters can be collapsed and cleared together while keeping the title search and sort. General settings can be filtered by title, description or key. Pending changes remain visible with a sticky save bar. Review folds the technical summary under “Identification details”. The dashboard illustration ships locally and missing posters use a deterministic landscape. No new dependencies or API changes.

**Checks.** TypeScript, ESLint, 314 web tests and all seven synthetic Playwright tests passed. A separate screenshot run exercised the filter controls with a mocked twelve-title library. Checked in headless Chromium at desktop and phone widths. Physical phones, screen readers and live services remain unverified.

**Summary of the Animap session of 2026-12-08.** Kura downloaded and parsed Animap beside Anime-Lists but ranked Anime-Lists first, so where they disagreed (about 2,000 ranges) Kura used Anime-Lists' hand-edited answer over Animap's checked one. Now Animap ranks first on every edge it has data for (TVDB episodes, movies, AniList entries), a stated placement beats an inherited default, Animap's reading rule for episodes its file does not name is applied, and an Animap download must match its `.sha256` sidecar. [ADR 0033](adr/0033-animap-primary-mapping-source.md). Details under "Animap as the primary mapping source, added on 2026-12-08".

**Summary of the artwork session of 2026-12-05.** The owner saw in Silo that every episode of a show showed the same image, that no show had a logo, and that a single-anime show had the same poster for the show, its season and its specials. Stills were queued only for episodes the library held at the anime's last metadata refresh, and a new file starts no refresh: a publish that adds links now queues the images of those anime. ani.zip's `Clearlogo` is now published as `clearlogo.<ext>`. TMDB became an optional source of season and specials posters, with the operator's own key, sealed, off without one ([ADR 0029](adr/0029-tmdb-season-posters.md), new package `internal/tmdb`, migration `0024`, `GET`/`PUT /settings/tmdb`, a card under Settings → Metadata). **Not tested against a running Silo, and the TMDB client never ran against TMDB.** Details under "Artwork, added on 2026-12-05".

**Summary of the obfuscated usenet session of 2026-12-03.** Every usenet file with a scrambled name went to review, even a single episode, because neither its name nor its folder gives an episode to the identifier. Now an acquisition of one video file grabbed for one episode gives that episode to the file when no name of it gives one (`grab_coverage`, `inferred`, 0.70), and an obfuscated file whose exact byte length is that of exactly one catalogue file of the anime (SeaDex regardless of info hash; the external index for the acquisition's own hash), one-to-one across the acquisition, is read under that file's name (`manifest_match` by size, `inferred`, 0.80). Library imports are unchanged. No migration. **Not run against a live Decypharr or indexer.** Details under "Obfuscated usenet releases, added on 2026-12-03".

**Summary of the pack assignment change of 2026-12-03.** The files of an obfuscated usenet pack that neither grab coverage nor a size match places went to review one by one, and a person had to assign each alone. Now "Assign files" (an acquisition's page; Review, on a file whose acquisition has two or more files in review) shows all of them with an episode select each, fills in a suggested pairing on request (the files in the NZB's order, matched by base name and size, against the covered episodes in number order, only when the counts are equal), previews, and confirms each file as a person's decision in one transaction with one auto-publish (`GET`/`POST /acquisitions/{id}/assignment`). An acquisition's page lists its NZB files. No migration. **Not run against a live Decypharr or indexer, and not checked in a browser.** Details under "Assigning an acquisition's files, added on 2026-12-03".

**Summary of the obfuscated usenet packs change of 2026-12-03.** A usenet pack whose files inside the NZB have scrambled names sent every file to review, and Kura could not see it coming: it handed Decypharr the NZB link. Now Kura fetches the NZB of an indexer's usenet candidate through that indexer's client (rate limit, outbound rule, counted once against the hourly cap), uploads it (`mode=addfile`), stores its file list in the NZB's order (`acquisitions.nzb_files`, migration `0023`), and by default passes over an obfuscated pack for the next candidate, taking it only as a last resort (`search.obfuscated_packs`: `avoid`, `allow`, `reject`; [ADR 0028](adr/0028-obfuscated-usenet-releases.md)). A failed fetch falls back to the link. **Not run against a live indexer, Prowlarr or Decypharr.** Details under "Obfuscated usenet packs, added on 2026-12-03".

**Summary of the air-date session of 2026-12-03.** The wanted set followed the dataset episode count only, so unaired episodes were searched again and again, and an anime whose count was unknown or stale wanted nothing. Now an episode is wanted once it has aired plus `monitor.air_delay_hours` (3), from stored ani.zip, AniList and AniDB dates in `metadata.source_order`. Airing anime refresh daily and shortly after each episode. A `wanted_sweep` job searches a few monitors at a time under a per-indexer hourly cap; `POST /wanted/search` starts one for everything. Finished anime are searched for packs first. `search.interval_hours` now defaults to 0, because the sweep replaces the uncapped timer. No migration. **Nothing of it ran against a live service.** Details under "Air dates and the wanted sweep, added on 2026-12-03".

**Summary of the season-order session of 2026-12-03.** The owner saw Silo list a franchise's seasons out of order by year, and asked for release order by default and a way to reorder in Kura that reaches Silo. Season numbers had been assigned once (ADR 0015); a show published before its dates arrived stayed in AniDB ID order. Now a franchise show follows release date by default: a publish renumbers a show that is out of order, moving its links, only while its mounts are healthy ([ADR 0026](adr/0026-season-order-follows-release-date.md), migration `0020`). A person can set a manual order per show (drag and drop in the Shows view, `PUT …/season-order`, `kura presentation season-order`). A presentation can be set to `season_order: frozen` for the old rule. Release dates use the best known date, and `tvshow.nfo`/`season.nfo` carry a year and a full premiere date. AGENTS.md invariant 6 and its "Never" line were amended. **Silo's ordering and its handling of moved season paths were read in its source, not tested.** Details under "Season order by release date, added on 2026-12-03".

**Summary of the Sonarr-compatible API, notification and Sonarr import session of 2026-12-03.** Request managers (Seerr and the like) speak only Sonarr's API, notifications reached only webhooks and Discord, and moving from Sonarr meant typing every series again. Added: a Sonarr-compatible `/api/v3` subset (18 operations, [ADR 0027](adr/0027-sonarr-compatible-request-api.md), [sonarr-compat.md](sonarr-compat.md)) where a TVDB series maps to AniDB anime through the datasets and a request becomes monitors, for keys with the new scope `sonarr_compat` only; ntfy, Gotify, Pushover, Telegram and Apprise as notification services; and an import of a Sonarr instance's series as monitors, with a dry run (`kura arr import`, the API, Settings → Arr sources). Migration `0021`. **Nothing of it ran against a live Seerr, Sonarr or push service.** Details under "Sonarr-compatible API, notification services and Sonarr import, added on 2026-12-03".

**Summary of the remote storage reliability session of 2026-12-03.** A review of how Kura handles media on a remote mount found that a short provider glitch made files missing for good, that the same release could never be grabbed again, that `import.path_map` was not applied to Decypharr's links (a completed job could wait forever), that Decypharr's broken report led nowhere, that one hung mount stalled every root, and that the mass-removal gate froze all publishing. All twelve findings were fixed: recovery from `permanently_removed`, same hash first, translated links with a resolve deadline, stall by unchanged progress, a per-root filesystem client, a brake on mass misses, health from job lists and folder listings, a check-then-re-add-then-replace path for broken entries, a gate that holds removals only, and refusal of overlapping roots. Migration `0022`. **Nothing of it ran against a live Decypharr, debrid mount or Silo.** Details under "Remote storage reliability, added on 2026-12-03".

**Summary of the calendar, queue, history and bulk actions session of 2026-12-03.** The interface lacked the screens a Sonarr user reaches for every day. Added:
- a download queue that Activity opens on, with progress, a reason when stuck, and bulk actions;
- one paged Wanted list across all monitors, with "Search all";
- a Calendar (agenda, week, month) and an iCal feed through a calendar-only key;
- a History tab and per-file quality on an anime's page;
- Library filters and a select mode for changing many monitors at once;
- "Re-identify" for any file;
- a manual Import page that browses a storage root, previews and imports a folder.

Eight routes; no migration. **Nothing was checked in a browser.** Details under "Calendar, queue, history and bulk actions, added on 2026-12-03".

**Summary of interface polish B of 2026-12-03.** The interface showed raw codes and kept their meaning in hover-only `title` attributes. Added:
- a plain label and sentence for every reason, rejection, flag and stuck code (`web/src/lib/reasons.ts`);
- the Why drawer in words;
- a glossary with an accessible `Term`, and a `Tooltip` that works on focus and tap;
- an interactive search with rejections explained inline, "Hide rejected", resolution and source columns, a scope choice (`POST /search` `only`), indexer progress and "Already have"/"In flight"/"SeaDex best" marks;
- a confirmation before removing a release from the blocklist.

Playwright passed on the synthetic seed. Details under "Interface polish B, added on 2026-12-03".

**Summary of interface polish A of 2026-12-03.** Navigation now matches an *arr: Dashboard, Library, Calendar, Wanted, Activity, Review and Settings at the top, everything else under "More", and four pages plus a More sheet on a phone. A search box and keyboard shortcuts (`/`, `g` and a letter, `?`) were added. A new System page shows scheduled tasks with their last and next run and "Run now", the health of every connection, the remote I/O counters and the version (`GET /system/tasks`, `POST /system/tasks/{key}/run`). The dashboard asks for an indexer, a backend and a monitor while one is missing. Setup puts the download steps first and offers a library-only setup. Settings are grouped in a sidebar with plain names, SeaDex has its own page, and a Sonarr instance can be added from the web. Cancelling a job asks first. Playwright passed on the merged branch. Details under "Interface polish A, added on 2026-12-03".

**Summary of the home-network security change of 2026-12-03.** The owner got "cross-origin" refusals opening `http://kura` on a phone and did not want a long password. Kura is meant for a home network only, so the defaults now favour use over hardening ([ADR 0025](adr/0025-home-network-security-defaults.md)): no Host check unless `--allowed-host` is given; CSRF refuses only `Sec-Fetch-Site: cross-site` or an `Origin` that names a public host other than this server (scheme and port ignored, local names and addresses always pass, no header passes); any non-empty password; sessions of 90 days idle and 365 days absolute; no setup token from loopback, private, link-local or carrier-grade NAT addresses. Tests: `internal/api` `TestRelaxedCSRF` (15 cases), `TestPasswordRules`, `TestSetupToken`, `TestSessionExpiryAndLogout`, `TestEndToEnd`; `cmd/kura` `TestServe` still covers the strict allow-list through `--allowed-host`. **Not tried from a real phone**: the first diagnosis (the Host allow-list's `421`, or the whole-origin comparison behind a proxy) was inferred from the code and missed the real cause. The phone still got "cross-origin request refused … an unknown origin": `Referrer-Policy: no-referrer` makes WebKit (Safari, every iPhone browser) send `Origin: null` with the page's own POST, and over plain HTTP no `Sec-Fetch-Site` comes with it. Fixed the same day: `Origin: null` passes like no origin (the SameSite=Lax cookie keeps other senders of `null` signed out), and responses carry `Referrer-Policy: same-origin` (ADR 0025, amendment). Tests: `TestRelaxedCSRF` null-origin cases, `TestRequestHandling` header. A Playwright run in Chromium over a plain-HTTP LAN address passed setup, login, password change and logout on both builds, because Chromium sends the real origin anyway; WebKit could not be run here (missing system libraries), so the Safari behaviour is from the Fetch standard's origin serialisation and the owner's error text, not observed.

**Summary of the adding anime and hand-off session of 2026-12-02.** Two owner requests: a way to add new shows to the library, and a way to pass a torrent or NZB a person found to Decypharr, linked to the anime it is for. It also fixes missing posters (below). Added: a catalogue search over every title the datasets and stored metadata hold, by AniDB or AniList address or ID, and optionally AniList's own search (`GET /catalog/search`); an "Add anime" page that starts a monitor and a search from a result; and a hand-off (`POST /acquisitions/handoff`) that takes a magnet, a `.torrent`, an NZB link or an `.nzb`, reads it, judges it, and makes it an acquisition whose import identifies the files as the anime named. No migration. **Not run against a live AniList or Decypharr**: the AniList search was tested against the fake only, and the uploads against the Decypharr fake. Details under "Adding anime and hand-off, added on 2026-12-02".

**Summary of the Sonarr profile session of 2026-12-01.** The owner's release taste lives in a Sonarr quality profile ("Anime Remux", Profilarr, TRaSH and Dumpstarr custom formats), and Kura's own groups table had grabbed what that profile refuses. Added: a quality profile may carry a synced copy of a Sonarr profile that decides what is allowed and what ranks higher ([ADR 0024](adr/0024-sonarr-profile-as-scoring-source.md)); Arr sources, a sync by command, API and schedule; the dependency `regexp2`; migration `0019`. **Not run against a live Sonarr**: tested against a fake that serves two saved replies of one. Details under "Scoring from a Sonarr profile, added on 2026-12-01".

**Summary of the ani.zip-first session of 2026-12-01.** The owner registered AniDB clients, switched AniDB on, and asked for ani.zip to come before AniDB for metadata and for file lookups ([ADR 0023](adr/0023-anizip-first-anidb-gap-filler.md)). Added: the setting `metadata.source_order` (default ani.zip, AniList, AniDB) that every merge follows per field; the AniDB metadata backfill takes the anime ani.zip covers last; a client for ani.zip's file-record API (`files.ani.zip`), asked before AniDB's UDP API in the job `anidb_file_lookups`, with its own budget, back-off and negative cache; migration `0018`. **Nothing of it has run against a live service**, and the file channel does nothing until the external index is enabled, because only the index supplies an ED2K. Details under "ani.zip first, added on 2026-12-01".

**Summary of the show ID session of 2026-12-01.** Silo asks marker providers only about shows that carry a TMDB, TVDB or IMDb ID; Kura's shows carried none, so the owner's marker plugin was never asked. Added: a show ID mode per franchise presentation with an override per show (`none`, the default; `synthetic_imdb`, an IMDb-shaped ID no real title has, assigned once and stored; `tmdb`, refused for a franchise a reference library holds), in the planner, the API, the command line and the Shows view; `GET /episodes/resolve`, a normalised placement of an AniDB episode at TMDB and TVDB as a pure function over the mapping index; `GET /presentations/resolve-episode`, from a synthetic show ID and a media server's numbers to the AniDB episode; and API key scopes with one scope, `read:mapping`. Migration `0016`, ADR 0022, 153 API operations. **Nothing in it was published to, or read by, a running Silo**: what Silo does with an ID in `tvshow.nfo` was read in its source. See "Show IDs, episode resolution and key scopes" below.

**Summary of the second session of 2026-12-01.** Four items, back end and web interface together. (1) The gaps the interface had reported were closed on both sides: stills and season posters from the image cache, a library-wide metadata refresh, server-side previews of the layout actions, the list of event kinds, a draft test of AniDB settings, by-AID lookups, the franchise override control and presentation conversion in the interface. (2) Outbound webhooks: `internal/notify`, signed `v1` messages and a Discord format, coalescing, retries, a delivery log, Settings → Notifications. (3) The AniList account: OAuth connect, a rule per list, dry run, scheduled sync, sequel and prequel suggestions, Settings → AniList; outbound has a switch that cannot be switched on. (4) A pass on the store: the synthetic library's database went from 269 MB to 154 MB, with the routes timed on it. Migrations `0012` to `0015`, ADRs 0019 to 0021, 150 API operations. **Nothing in it was run against a live service**: no message reached a real receiver, no account was connected to AniList, and the deployed instance was not upgraded. See "Second session of 2026-12-01" below.

**Summary of the backend session of 2026-12-01.** Eight items, all on the back end; `web/`, `.github/`, `deploy/`, `Dockerfile`, `compose.yaml` and `Makefile` were not touched. Added: storage roots of kind `reference` and an ownership guard (an anime whose franchise another library already holds is reported, and by default not acquired); a release-folder consensus and tie-breaking by every stored title, which take the reference library's review queue from 5 files to 1 without sizes and from 6 to 2 with them; `kura settings`; backup, restore and library rebuild with a scheduled backup job; encryption of stored secrets under a key file; reading Decypharr's repair report; and the API gaps the web interface had listed. Migration `0011`. Two new packages, `internal/secretbox` and `internal/backup`. **Nothing in it was run against a live service**: not Decypharr's repair route, not AniList for the tie candidates, not a real deployment's backup. See "Backend improvements added on 2026-12-01" below.

**Summary of the franchise and metadata session (2026-11-30).** Two owner-reported problems with the first deployment were addressed: the tree was laid out one show per AniDB anime where the owner's main library is one show per franchise, and Silo showed no metadata at all. Added: presentation mode `franchise` (the default for a new presentation; `anidb` stays selectable), with show folders, season numbers and file-name titles assigned once and stored, explicit renumber, rename and place actions, and a conversion that moves links; metadata from AniList and ani.zip without any account (both on by default, each with a switch), merged per field with provenance behind AniDB when that is configured; `season.nfo` and episode `.nfo` for every published show, and artwork (poster, backdrop, banner, season posters, episode stills) as regular files from an image cache; jobs `metadata_refresh` and `metadata_images`; seven API routes; `kura presentation` and `kura metadata`. **Why nothing showed** was traced in Silo's source and the fix was checked against Silo's own parsing code in a throwaway test; **nothing was tested against a running Silo**. AniList and ani.zip were asked once, by hand, for the reference library. See "Franchise presentation and metadata added on 2026-11-30" below, and [ADR 0015](adr/0015-franchise-presentation-and-frozen-names.md).

**Summary of the AniDB session (2026-11-30).** AniDB integration and episode metadata were added: `internal/anidb` (HTTP and UDP clients behind one persisted limiter per channel), the `verified` tier through `FILE size+ed2k`, stored anime and episode metadata, richer titles for identification and search, `season.nfo`, episode `.nfo` and optional poster sidecars, relations and a derived franchise ID, eight API routes and `kura anidb`. **None of it has been run against AniDB, and no test contacts AniDB.** Both clients are off until an operator registers a client at AniDB ([anidb.md](anidb.md)); without that, Kura behaves as before. Parts of the protocol are not in the research document and were written from recollection; `internal/anidb/README.md` lists them. See "AniDB integration added on 2026-11-30" below. `web/` was not touched.

**Summary of the acquisition session (2026-11-30).** The acquisition engine of Phase 3 and the scoring core of Phase 4 were added at the owner's request, before Phase 1 was finished: indexer clients and search planning, an anime-native quality model, SeaDex, download backends, the acquisition lifecycle, post-acquisition import with upgrades, monitoring, RSS sync, the optional external index, and 45 API routes. All of it is tested against `httptest` fakes written from the research documents. **None of it has been run against a live Prowlarr, indexer, Decypharr, qBittorrent, SABnzbd, SeaDex or index.** The web interface has had screens for it since later the same day (see "Web interface" at the end). See "Acquisition engine added on 2026-11-30" below.

**Summary.** Pre-alpha. Phase 0 is done (CI runs since 2026-12: see task 10). Phase 1 has a working slice from the command line and, since 2026-11-30, an HTTP server: `kura serve` runs the REST API, an event stream, a job worker and a scheduler, and after a publish it sends scan requests to Silo. A later session on 2026-11-30 closed a list of back-end gaps (see "Back-end gaps closed on 2026-11-30"). A first version of the web interface exists under `web/` (see "Web interface" at the end); the server serves whatever `web/dist` holds at build time (a placeholder page when it holds nothing). **Nothing has been tested against a running Silo**; the Silo client is tested against a fake written from Silo's source.

## Completed

### Radarr-compatible API, added on 2026-12-14

- **Why.** The owner asked for Seerr to use Kura in place of its anime Sonarr and Radarr. Seerr routes a film to a Radarr server, which Kura did not have.
- **What changed.** `internal/api/radarr.go`: 18 routes under `/radarr/api/v3`, marked `SonarrCompat` (same auth, `?apikey=`, case-insensitive paths, JSON `404` for unknown paths). `system/status` says `appName: "Radarr"` and `urlBase: "/radarr"`. `internal/app/radarrcompat.go`: `MovieOfTMDB` (the AniDB episodes of a TMDB movie through `FromEntry`, plus anime tied by a link alone), `TMDBMoviesOf`, `MovieOriginRef`. Monitors made by it have origin `sonarr_compat`, because `monitors.origin` has a CHECK constraint and the origin means a request manager either way; the reference `tmdb_movie:<id>` keeps them apart from series requests. The key scope's description, the setting `sonarr_compat.mode` and the web's key-scope text name both facades. No migration.
- **Tests.** `internal/api` `TestRadarrCompatAuth` (session `401`, unscoped key `403`, `?apikey=`, status, unknown path, the Sonarr facade unchanged, no key in the log) and `TestRadarrCompatRequestFlow` (Seerr's connection test with its casing; lookup by TMDB, IMDb and title; `lookup/tmdb`; the second film of a two-film anime is its episode 2 only; add with search; add again; library list and `?tmdbId=`; `MoviesSearch`; queue; `hasFile` after a manual import of the film; unmonitor and monitor again; a person's monitor listed, not changed by `PUT` or `DELETE`; delete removes only the facade's monitor and no file). The synthetic datasets get two invented films inside the test only. `TestOpenAPIMatchesRoutes` covers the new paths.
- **Checks run.** `gofmt -l`, `go vet ./...`, `go test ./...`, `golangci-lint run ./...` (0 issues); web `pnpm gen:api`, typecheck, lint, 314 unit tests.
- **Not validated live** when written: the shapes come from Seerr's Radarr client, scanner and download tracker, read for field names only. A film Kura publishes as a season of a franchise show is not a film to a media server; Seerr's availability comes from `hasFile`.

### Research (Phase 0)

- Five source-level reports in `docs/research/`: Silo, AniDB identification, mappings and parsing, acquisition and storage, prior art.
- Synthesis, licensing table and consolidated open questions in [research.md](research.md).
- Ten decisions recorded as ADRs 0001 to 0010.

### Code

| Package | What it does | Tests |
|---|---|---|
| `internal/domain` | `EpisodeRef`, `EpKind`, `Segment`, `AnimeRecord`, `Tier` | Used by the others |
| `internal/parse` | Deterministic release-name and path parser | Golden corpus (346 cases), fuzz |
| `internal/mapping` | Anime-Lists and Animap parsers, merge with authority and conflicts, resolver | Fixtures, fuzz, round trip, optional real-file test |
| `internal/fsmeta` | `FS`, `OSFS`, `Counting`, `PathMap`, `MountProbe`, `MemFS`, `AssertNoContentReads` | Unit |
| `internal/publish` | Plan, apply, journal, recover for the symlink library | Unit, crash injection, benchmark |
| `internal/store` | SQLite (WAL), migrations 0001 to 0028 (a migration may ask for foreign-key enforcement to be off while it rebuilds a table), sqlc queries, publish journal, fenced job leases, accounts, source findings, retention of jobs and events, mergeable delayed jobs | Unit |
| `internal/datasets` | Download, raw store by SHA-256, validation, `dataset_imports`, load | Unit |
| `internal/identify` | Evidence grouped by origin and the decision rule; source findings; size plausibility | Table-driven; optional real-data test with pinned counts |
| `internal/importer` | Walk a library through `fsmeta`, record assets, claims and source findings; confirm, reject, ignore; scoped re-identification; provisional anime and their promotion | Unit on `MemFS`; a synthetic performance test |
| `internal/library` | Naming and layout of both presentation modes, stored franchise layout, metadata merge, sidecar writers, desired state, provisional anime included | Unit |
| `internal/app` | Runtime wiring shared by the command line and the server: store, datasets, index with atomic swap, per-root counters, publish, job handlers, settings | Unit |
| `internal/worker` | Job runner on fenced leases: heartbeat, backoff, cancel, graceful shutdown; a stateless scheduler | Unit, including lease expiry and stale completion |
| `internal/mediaserver` | `Notifier`, Silo scan client, outbound address guard | Unit against `httptest`. Not validated against a live Silo |
| `internal/api` | REST API v1, sessions, API keys, CSRF, SSE, metrics, embedded-interface serving | Integration through `httptest` on a real SQLite file and a `MemFS` |
| `cmd/kura` | Command line; `serve` and `healthcheck` | Smoke test in manifest mode; a test that starts and stops the real server |
| `internal/netguard` | Outbound address rule and a polite HTTP client (rate limit, retries with `Retry-After`, body cap, URL-free errors) | Unit against `httptest` |
| `internal/release` | Normalised release model; typed attributes with provenance; dedupe and blocklist keys | Table-driven |
| `internal/quality` | Profile document, typed rejections, banded scoring, comparison with the library, batch optimiser | Table-driven; pure |
| `internal/indexer` | Prowlarr JSON, Torznab and Newznab clients; search planning; resolution to AniDB coordinates | Against fakes. Not validated live |
| `internal/seadex` | SeaDex client; marks by info hash or exact file list; manifest evidence | Against a fake. Not validated live |
| `internal/extindex` | AnimeTosho-successor client by info hash; manifest evidence; `AniDBFile` through a lookup the application installs; off by default | Against a fake. Not validated live |
| `internal/anidb` | AniDB HTTP API client (`request=anime`), UDP API client (`AUTH`, `LOGOUT`, `PING`, `FILE`, `EPISODE`), the persisted limiter, the poster downloader. Disabled until configured | Protocol tables, limiter on a fake clock, both clients against in-process fakes, fuzz seeds. **Never run against AniDB** |
| `internal/anilist` | AniList GraphQL client: batched media query, franchise walk, per-minute limit, cache through an interface | Against a fake on a fake clock. Run by hand against the live API once |
| `internal/anizip` | ani.zip client: episode metadata by AniDB ID, tolerant parser, cache through an interface | Against a fake on a fake clock; fuzz. Run by hand against the live service once |
| `internal/artwork` | Image cache: https, allow-listed hosts, type and size checks, atomic write | Against a TLS fake |
| `internal/monitor` | Monitor modes and the wanted set | Table-driven; pure |
| `internal/acquire` | Backend adapters (Decypharr torrent and usenet, qBittorrent, SABnzbd, manual), lifecycle state machine, import pipeline, reference counting, audit, health | Adapters against a fake here; the engine end to end in `internal/app` and `internal/api`. Not validated live |
| `internal/notify` | Webhook messages: event to message with named fields only, merge of a burst, the `v1` envelope, HMAC-SHA256 signature, Discord embed, one-attempt sender, back-off | Table-driven; the sender against `httptest`. Not validated live |
| `internal/testfakes` | Fakes of Prowlarr, Torznab, Decypharr (qBittorrent, SABnzbd and REST), SeaDex, the index, the AniDB UDP API (a loopback socket) and the AniDB HTTP API; a fake clock; a synthetic dataset | Used by the tests above |

### Tooling and documents

- `flake.nix` dev shell; `Makefile` that works without Go on `PATH`.
- README, AGENTS, ROADMAP, CHANGELOG, CONTRIBUTING and the documents under `docs/`.
- `Dockerfile` (distroless, non-root, health check through `kura healthcheck`), `compose.yaml` example, `.dockerignore`. Built and started once by hand on 2026-11-30, `linux/amd64` only: the image is 26.5 MB. The release workflow of v0.2.1 built and published both platforms (see "Release workflow" at the top).
- `api/openapi.yaml`: hand-written OpenAPI 3.1 for the 153 operations on 123 paths, kept in step with the route table by a test (methods and paths only).

## Current work

Nothing is half-written. The table that stood here on 2026-11-30 described `store`, `datasets`, `identify`, `importer`, `library` and `cmd/kura` as in progress; they exist and their tests pass (see "Completed" and "Test results").

What the HTTP server session of 2026-11-30 added, and did not add:

| Added | Not added |
|---|---|
| `kura serve`, `kura healthcheck`; the web interface | Artwork (covers were generated in the browser; since the franchise session the poster is shown when Kura has it) |
| REST API v1 with OpenAPI, SSE, Prometheus metrics | Validation of request and response bodies against the OpenAPI schemas |
| First-run setup with a setup token, password login and change, sessions, API keys, CSRF check, Host allow-list, login rate limit | User management, roles, TLS listener (one API-key scope, `read:mapping`, was added on 2026-12-01) |
| Job worker and scheduler; `scan_root`, `identify_rerun`, `publish`, `datasets_update`, `notify_media_server`, `prune` | Pruning of `io_counters` (folded by retention since 2026-12-14) |
| Silo scan client with coalescing, retries and an outbound address guard | Any run against a real Silo; sidecars beyond `tvshow.nfo` (added since: see the franchise session); any plugin |
| Review through the API: confirm (with a remembered rule, or as a provisional anime), reject, ignore, bulk by release folder, candidate search; list and delete match rules; scoped re-identification; source findings | A way to edit or disable a match rule; a way to dismiss a source finding |
| Docker image and Compose example; CI, release and nightly workflows (linted, not run then; all three run since, and v0.2.1 was released) | A published image or release (published since: v0.2.1) |

### Weakness pass, 2026-12-14

A pass over "Known bugs and weaknesses", "Outstanding tasks" and the "weaknesses left" lists of the sessions below, taking what could be fixed and tested without a live service. One migration (`0028`), two queries changed or added in `core.sql`, one added in `jobs.sql`. No ADR: no decision of an existing one changes.

| Weakness, as recorded | Change | Tests |
|---|---|---|
| `io_counters` rows are never pruned: 96 rows per root per day | `Store.FoldIOCounters`, called by the `prune` job with the cutoff of `retention.jobs_days`: per storage root, the rows before the cutoff that no job refers to become one row with their sums. `io_counters.snapshots` (migration `0028`, default 1) keeps the number of scans a row stands for, and `SumIOCounters` sums it, so no total a reader sees moves. A row whose job is kept, and the only old row of a root, stay. `io_counters_folded` in the job's result | `internal/store` `TestFoldIOCounters` (totals equal before and after, a second fold a no-op, a later fold takes the folded row again); `internal/api` `TestRetention` (`io_counters_folded` 2, totals unchanged) |
| A retried notify job remembers accepted directories only in memory; after a restart the whole batch is sent again | `worker.Job.Save` and `store.SaveJobPayload` (fenced by the lease epoch). `runNotify` moves an accepted directory from the payload's `dirs` to its `accepted` before it tries the next one; the in-memory map is gone. Found on the way: a directory accepted in the first attempt and changed again while the job waited for its retry was merged back into the row and then skipped by that map, so the media server never heard of the second change. It is now sent | `internal/api` `TestNotifyRetrySendsOnlyWhatIsLeft` (with and without a restart: one directory refused, the retry sends it alone, the re-added directory is sent twice in all, the result lists four answers); `internal/store` `TestJobLeasingAndFencing` (a stale and a late save are refused) |
| `kura publish` on the command line does not notify the media server | `kura publish` and `kura presentation convert` call `NotifyChanged` after a real run that changed something: a job row, sent by a running `kura serve` or the next one to start. The command sends nothing | `cmd/kura` `TestPublishQueuesMediaServerScan` (a dry run and an unchanged publish queue nothing) |
| An event-stream client that reconnects with a `Last-Event-ID` older than the retained log is not told that events are missing | One `stream.gap` message before the replay, `{last_event_id, first_retained_id, missed}`, without an `id`, in the forms `?format=` selects. The web client invalidates every query on it | `internal/api` `TestRetention` (behind the cut: the message and its numbers; at the cut: none); web `events.test.ts` |
| `episodes_missing` is `expected - have`; an episode numbered above the known count makes the figure too low | `animeAggsOf` reads the highest held number with the count, and for an anime that holds a number above the expected count counts again within it. `episodes_have` is unchanged | `internal/api` `TestMissingCountsOnlyExpectedNumbers` (list, anime page and dashboard; fails without the change) |
| Confirm writes the decision and then, separately, the percent ranges and the remembered rule | `importer.Engine.ConfirmWith` runs a function in the decision's transaction; the confirm handler writes the percent ranges and the rule there | `internal/importer` `TestConfirmWithIsOneWrite` (a failing addition leaves the asset in review) |
| Task 6: the override case is not re-checked | `TestImportFileActivateRejectLoad` now activates a newer file after the override is stored and loads again: the new file's rows are in the index and the suppressed mapping is still gone | `internal/datasets` |
| `TestRealDatasets` checks the heap in use, a reading that depends on garbage-collector timing, and failed once in a full parallel run | The test collects first and bounds the live heap with both datasets, the merge and the index reachable: 192 MB in three runs, against 300 MB | Run with the private files |

- **Checks.** `gofmt -l`, `go vet ./...` and `go test ./...` (34 packages with tests, on the tree that also holds the Radarr-compatible API) pass; so do `pnpm typecheck`, `pnpm lint` and `pnpm test` (315 tests) after `pnpm gen:api`. `go test -race` passes on the seven packages this pass touched (`store`, `worker`, `app`, `api`, `importer`, `datasets`, `cmd/kura`), not run on the rest; `golangci-lint run ./...` reports 0 issues. Playwright was not run.
- **Not validated live.** Nothing here met a running Silo: that Silo is not asked twice after a restart, and that it is asked after a `kura publish`, was tested against the fake. No browser was opened.
- **Flaky test, corrected on 2026-12-21.** `TestNotifyRetrySendsOnlyWhatIsLeft` failed in about one run in ten, and once in the nightly's `go test -race`: the test harness retried a failed job after 20 ms, so the retry could start before the test changed a directory again. The test now sets a long backoff (`harnessOptions.backoff`) and starts the retry with `FlushNotifications`. No product code changed.
- **Left, and why.**
  - A provisional confirm still writes its percent ranges in a second transaction, and the re-identification after a remembered rule is a job queued after the write.
  - The notify row is still written when the publish returns, not inside the publisher's transactions (the window recorded under `internal/app`).
  - `kura library rebuild` queues no scan request.
  - With `retention.jobs_days` at 0 the I/O counter rows are kept as before.
  - The parse still allocates 938 MB in total for about 15 MB of files; only the measurement changed.
  - Deleting a match rule still answers `204` without the job ID: a body there would change a documented answer.
  - Uploaded `.torrent` and `.nzb` files are still never deleted: which acquisitions may still need theirs (a retry, a broken-entry re-add) was not worked out.

### Batched publish journal, added on 2026-12-14

- **Why.** Profiling the synthetic library (1,000 anime, 50,000 files) found nothing that cost a large factor except the publish: 5.4 s for 25,000 links through the API, against about 0.7 s for the same plan and apply on the in-memory journal (`BenchmarkPublish50k`). `Journal.Begin` and `Journal.Commit` took about 4.6 s of the publish job's 5.5 s of CPU.
- **What changed.** `publish.Journal` takes batches: `Begin(ops)`, `Commit(ops)`, a new `Discard(ids)`, `Fail(id)`, `Pending()`. `Apply` begins the stageable kinds (`create_link`, `retarget_link`, `move_link`, `remove_link`, `remove_file`, `rmdir_empty`) ahead, up to `Options.JournalBatch` (default 256) per call, and discards those it then skips. `mkdir` and `write_file` are begun on their own; the reason is in `stageable` and in `internal/publish/README.md`. Finished operations are committed a batch at a time and at the end. A new step kind `journal.discard` reaches the `StepHook`. The SQLite journal stores each op once (no second write to add its ID), commits the op it is given instead of reading it back, and settles on a context without the publish's cancellation. Queries `SetJournalOpJSON` and `GetPendingJournalOp` were replaced by `DiscardJournalOp`. No migration. Not an ADR: ADR 0006's "begin, one atomic filesystem change, commit" still holds for every operation.
- **Tests.** `internal/publish` `TestCrashAtEveryStep` now runs each phase with batches of 1, 3 and the default (56, 41 and 35 crash points for the fresh publish; 62, 43 and 34 for the update), each recovering and converging; the bound on pending ops after a crash is one for batch 1 and two batches less one otherwise. Every `Apply` in the package's tests through `env.sync` now also checks that nothing is pending afterwards, which covers ops begun ahead and skipped for a mount that is down, drift and the removal gate. `internal/store` `TestJournalTransactionality` covers an all-or-none batch commit and discard, and a commit and discard after the context is cancelled. `internal/api` `TestRestartRecovery` crashes with a batch pending and checks that start-up recovery records exactly the pending links that are on disk.
- **Measured.** `TestRoutePerformance`, publish of 25,000 links: 2.2 s (twice; 5.4 s and 5.6 s before), one machine. `BenchmarkPublish50k` on the in-memory journal is unchanged (about 1.40 s, four runs each before and after). The rest of the publish is library inputs and planning (about 1 s) and the per-row SQL of the journal and manifest, now in batches.
- **Not done.** One journal row per batch instead of one per operation would remove most of the remaining journal cost, but needs a migration. Start-up dataset parsing allocates about 1 GB for 15 MB of files (about 1 s); not changed.

### Franchise presentation and metadata added on 2026-11-30

Read [`internal/library/README.md`](../internal/library/README.md) for the layout rules and where each comes from, [silo-integration.md](silo-integration.md) for what Silo reads and what was proved, [ADR 0015](adr/0015-franchise-presentation-and-frozen-names.md) for the decision, and [deployment.md](deployment.md#outbound-services) for the outbound services. The API rule held: routes and optional fields were added; one default changed (`POST /presentations` without `mode` now creates a `franchise` presentation), and `kura publish --root` creates one too.

| Area | What exists | Tests |
|---|---|---|
| Layout rules | `CleanSegment`, `RootSegment`, `FileTitle`, `SeasonZeroNumber`, `EpisodeTag`: the rules of the owner's Silo plugin, re-implemented (MIT, attribution in `naming.go`) | `internal/library` `TestCleanSegmentAndRootSegment`, `TestFileTitleDropsSplitPartTokens`, `TestSeasonZeroNumber` |
| Mode `franchise` | One show per franchise, one season per anime, all kinds of non-regular episode in `Season 00`; identity tags in file names; the same link keys as mode `anidb` | `TestFranchiseLayout`, `TestGroupsAndProvisionalInFranchiseMode` |
| Stability | `presentation_shows`, `presentation_seasons`; a late member takes its place only when that renumbers nothing, else it is appended and reported in `out_of_order_seasons`; stored names reported in `title_changes` | `TestSeasonNumbersAreStable`, `TestLateMemberTakesItsPlaceWhenThatRenumbersNothing`, `TestFrozenNamesAndTitleChanges` |
| Explicit actions | Renumber a show, rename a show (from metadata or as given), place an anime (other show, own show, season, title); API and `kura presentation` | `internal/app` `TestLayoutActions`, `TestPublishDoesNotWaitForMetadata`; `internal/api` `TestFranchiseThroughTheAPI`; `cmd/kura` `TestSmoke` |
| Conversion | `POST /presentations/{id}/convert`, `kura presentation convert [--dry-run]`: links moved with one rename each, old sidecars and empty folders removed, foreign entries untouched, no removal counted, a second run a no-op, the mode set back when nothing could be applied | `internal/app` `TestConvertPresentation`; `cmd/kura` `TestSmoke`, `TestRealManifest` (1,108 moves) |
| Franchise membership | AniDB relations preferred; otherwise AniList's of the types in `metadata.franchise_relations`, walked through anime the library does not hold; overrides (another franchise, own show) | `internal/app` `TestFranchiseGroups`, `TestAniDBRelationsArePreferred`; `internal/anilist` `TestWalkThroughAbsentAndCycles` |
| AniList client | One batched GraphQL query, 20 requests a minute, 1.5 s apart, SQL cache (7 days finished, 1 day airing, 12 hours floor), one wait on `429`, stale cache when unreachable | `internal/anilist` (6 tests on a fake clock) |
| ani.zip client | 1 request a second, SQL cache (7 days, 1 day, 12 hours floor), 8 MiB cap, tolerant parser with a fuzz test, stale cache when unreachable | `internal/anizip` (6 tests and `FuzzParse`) |
| Image cache | `https` only, allow-listed hosts, content type, 10 MiB, format from the bytes, atomic write; `metadata_images` records refused and failed URLs | `internal/artwork` (5 tests); `internal/app` `TestMetadataEndToEnd` |
| Merge with provenance | Until 2026-12-01: AniDB, then AniList (show) and ani.zip (episodes), then the dataset title. Since then the order of `metadata.source_order`, by default ani.zip, AniList, AniDB (see "ani.zip first"); per field; `metadata_sources` in the API | `internal/library` `TestMergePrecedence`, `TestStripHTML` |
| Sidecars | `tvshow.nfo` with plot, dates, status, genres, studio, rating; `season.nfo` with the member's title and plot; episode `.nfo`; `poster`, `fanart`, `banner`, season posters, episode stills, all regular files in the manifest | `internal/library` `TestFranchiseSidecars`; `internal/app` `TestMetadataEndToEnd` |
| Jobs | `metadata_refresh` (first sight, then weekly while airing and monthly when finished, six hours after a failure; a scan queues it before the automatic publish; three-minute budget), `metadata_images`; a change rewrites sidecars with `write_file` operations only and queues a media-server scan | `TestMetadataEndToEnd`, `TestPublishDoesNotWaitForMetadata`, `TestSourcesCanBeSwitchedOff` |
| No network in tests | `app.Options.Metadata` is "none" unless set; `cmd/kura` tests replace the real addresses in an `init` | `TestSourcesCanBeSwitchedOff`; `cmd/kura` `TestSmoke` (`metadata refresh` fails for want of a source) |
| API | `POST …/convert`, `GET …/shows`, `POST …/shows/{show_id}/renumber`, `POST …/shows/{show_id}/rename`, `PUT …/seasons/{anime_id}`, `GET /anime/{id}/poster`, `GET /metadata/status`; `mode` on create; four arrays on the plan; `preferred_title`, `description`, `poster_url`, `metadata_sources` on anime; five settings | `TestFranchiseThroughTheAPI`; the route, auth and OpenAPI tests read the route table (120 routes) |
| Web interface | Mode selector (franchise preselected), mode badge, the renumber and rename actions in the plan preview, preferred title, description and poster on the library grid and the anime page | `web` unit tests (90); the Playwright flow was not run |

**The one live run** (2026-11-30, by hand, the reference library's manifest under `local/`, manifest mode, temporary directories): `kura metadata refresh --thumbs 12`, then `kura publish`. Six anime refreshed; AniList returned 42 records, ani.zip six replies; 29 images downloaded (6 covers, 6 banners, 5 backdrops, 12 stills), 1,094 stills left waiting on purpose. Result: **3 shows, 1,108 links, 1,144 sidecars, 0 failed; a second publish planned nothing**:

```
Naruto (2002)/         Season 01  180 links  Naruto - S01E001 … S01E220                        [AniDB Anime=239]
                       Season 02  500 links  Naruto_ Shippuden - S02E001 … S02E500             [AniDB Anime=4880]
                       Season 03  293 links  Boruto_ Naruto Next Generations - S03E001 … E293  [AniDB Anime=12661]
Black Clover (2017)/   Season 01   98 links  Black Clover - S01E001 … S01E170                  [AniDB Anime=12665]
                       Season 02    9 links  Black Clover Season 2 - S02E01 … S02E09           [AniDB Anime=19433]
InuYasha (2000)/       Season 01   28 links  InuYasha - S01E027 … S01E054                      [AniDB Anime=144]
```

The three Naruto series are joined by AniList's own `SEQUEL`/`PREQUEL` edges (20 to 1735 to 97938), not by a walk through films. The library holds no special, so no `Season 00` was written in this run.

What is not done, or doubtful:

- **Nothing was tested against a running Silo.** The check against Silo's code (silo-integration.md, "Checked against Silo's own code") calls its real parser and NFO provider on a Kura tree; it does not run its scanner, its match worker or its image cache. Whether the deployed library picks the new files up on a scan, or needs `refresh-metadata`, is open.
- **What Silo does when every path moves** (the conversion of the deployed presentation) is untested: items, episode rows and watch state may be recreated.
- ani.zip has no published terms (question M10). AniList's terms were not re-read during the session (M6). The image hosts' terms were not examined.
- The default relation set rests on a recollection of Shoko's default exclusions (M11).
- Episode stills are loaded into memory for every plan (about 100 KB each): a library of tens of thousands of episodes needs the publisher to take a file reference instead of bytes. `metadata.episode_thumbnails` switches them off.
- A show published before its metadata arrived keeps dataset names (romanised title, no year) until a person renames it. `kura presentation convert` prints a note when library anime have no fresh metadata.
- Relations that arrive after two anime were published as separate shows do not join them; that is a manual placement. Nothing reports "these two shows are one franchise now".
- No season number is reserved for a franchise member the library does not hold.
- The rating is written under the name `anilist`, which Silo ignores.
- The AniList per-minute limit is in memory: the command line beside a running server counts separately. The SQL caches are shared.
- AniList's `X-RateLimit-Remaining` is not read; a one-to-many AniDB-to-AniList link takes the earliest record for the show's facts, which is a rule of thumb.
- The web settings screen shows the relation list as raw text, like the language list.
- The conversion route runs in the request, not as a job.
- `web/e2e/flow.spec.ts` creates a presentation named "anidb" through the form, which is now a franchise presentation; the Playwright flow was not run after the change.
- Migration `0009` rebuilds `presentations` with foreign-key enforcement off; it was exercised on fresh databases and on the test databases only, not on a copy of the deployed one.

### AniDB integration added on 2026-11-30

Read [anidb.md](anidb.md) for what an operator does, [ADR 0014](adr/0014-anidb-politeness-in-code.md) for the rules, and `internal/anidb/README.md` for what is second-hand. The API rule was the same as before: routes and optional fields were added, nothing existing was renamed or changed in meaning. `web/` was not touched; the additions the interface needs are listed in `internal/api/README.md`, "AniDB routes".

| Area | What exists | Tests |
|---|---|---|
| HTTP API client | `request=anime` with `client`, `clientver`, `protover=1`; gzip; titles by language and type, type, episode count, dates, description, picture name, ratings, relations, tags with weights, the episode list (ID, kind and number from the prefixed episode number, length, air date, titles by language, summary) | `internal/anidb` `TestHTTPAnimeParse`, `TestParseAnimeLeavesOutWhatItCannotRead`, `TestHTTPGzipWithoutHeaderAndBadBodies`, `FuzzParseAnime` |
| HTTP politeness | SQL cache (`anidb_http_cache`); 7 days for a finished anime, 1 day for an airing one, never under 24 h whatever the caller or the setting; 4 s between requests; daily budget (100); a ban reply or HTTP 500 stops the channel for 24 h, persisted; one switch for everything | `TestHTTPCacheAges`, `TestHTTPSpacingAndBudget`, `TestHTTPBanStopsAllTraffic`, `TestHTTPNotFoundAndRefusal`, `TestHTTPDisabledUntilConfigured` |
| UDP API client | One socket and local port, one session, tags on every packet, `enc=UTF8`, no compression; `FILE` by size and ED2K with explicit masks; `EPISODE`; `ANIME` minimal; every documented 5xx and 6xx code | `TestUDPFileLookup`, `TestUDPSessionRules`, `TestUDPBanStopsAllTraffic`, `TestUDPServerErrorsBackOffExponentially`, `TestUDPSilenceAndStaleReplies`, `TestUDPRefusalsAreNotRetried`, `TestUDPKeepAliveIsOffByDefault`, `TestUDPBlockedAddress`, `TestUDPDailyBudget`, `TestUDPInputIsValidatedBeforeAnythingIsSent`, `TestUDPDisabledUntilConfigured` |
| Protocol encoding | Request escaping, reply unescaping, reply parsing, mask building and decoding, the file record with its state bits and "other episodes", the episode record, episode numbers | `TestEncodeValue`, `TestDecodeField`, `TestBuildCommand`, `TestParseReply`, `TestMasks`, `TestDecodeFile`, `TestDecodeEpisode`, `TestParseEpNo`, `FuzzParseReply` |
| Limiter | Spacing, budget per UTC day, back-off kinds, a ban that nothing lifts but time, state persisted and re-read, refusal when the state cannot be stored | `TestLimiterSpacing`, `TestLimiterDailyBudget`, `TestLimiterBan`, `TestLimiterFailureBackoffDoubles`, `TestLimiterSurvivesRestart`, `TestLimiterRefusesWhenStateCannotBeStored` |
| Verified tier | `anidb_file_lookups`; the job `anidb_file_lookups`; episode IDs to coordinates; `anidb_file` evidence; "hash from index" in summary, evidence and `tier_label`; percentages into `asset_episodes`; deprecated noted; `anidb_disagrees`; a manual decision never asked about and never replaced; misses on a schedule that ends | `internal/app` `TestVerifiedTier`, `TestAniDBDisagreesWithAutoClaim`, `TestManualDecisionIsNeverReplaced`, `TestRecordReplacesAGuessAndMapsOtherEpisodes`, `TestNotFoundBackoffEnds`, `TestBanStopsLookups`; `internal/identify` `TestAniDBFileRecord` |
| Metadata store | `anidb_anime`, `anidb_titles`, `anidb_relations`, `anidb_episodes`, `anidb_episode_titles`, with `source` and `fetched_at`; `episodes.anidb_eid` and titles filled; the job `anidb_metadata` (library anime first, oldest fetch first, monitored anime after) | `TestMetadataFlow`, `TestBackfillOrderAndBudget` |
| Titles | `metadata.title_language_order`; AniDB titles in the title index and in the search planner | `internal/identify` `TestRicherTitles`; `internal/indexer` `TestPlanWithRicherTitles`; `TestMetadataFlow` |
| Sidecars | `tvshow.nfo` with plot, premiere date, status and tags; `season.nfo`; one `.nfo` per published link whose episode has metadata; `poster.<ext>` behind `metadata.anidb_images` (off) | `internal/library` `TestSidecarsUseTheNamesSiloReads`, `TestMetadataChangesSidecarsOnly`, `TestStatusFollowsTheDates`, `TestPreferredTitle`, `TestCleanDescription`; `internal/app` `TestMetadataReplanIsWriteOnly`, `TestPosterIsOffByDefault` |
| Refresh | A changed refresh rewrites sidecars with `write_file` operations only, inside show folders already published, and queues a media-server scan of the show directory | `TestMetadataFlow`, `TestMetadataReplanIsWriteOnly` |
| Franchise | Relations stored; franchise ID as the lowest AniDB ID of the connected component; `franchise_overrides` | `TestFranchise` |
| Settings and API | `GET`/`PUT /settings/anidb`, `POST /settings/anidb/test`, `GET /anidb/status`, `POST /anime/{id}/refresh-metadata`, `GET /anime/{id}/related`, `PUT`/`DELETE /anime/{id}/franchise`; optional fields on anime, episodes, identifications and health; metrics | `internal/api` `TestAniDBThroughTheAPI`, `TestAniDBRoutesNeedAnAnimeWithAnID`; `internal/app` `TestAniDBSettings`, `TestAniDBDisabledUntilConfigured` |
| Command line | `kura anidb status`, `kura anidb test`, `kura anidb fetch --aid N [--force]` | None of their own; they call the functions above |

What is not done, or doubtful:

- **Never run against AniDB.** Not the HTTP client, not the UDP client, not the image host. Kura has no registered client. The first run of a registered client is where the items below get settled.
- **Protocol details from recollection.** The research document holds the `FILE` forms and masks, the `EPISODE` reply, the rate rules and the HTTP episode list. It does not hold the `AUTH`, `LOGOUT` and `PING` replies, the `tag` parameter, the escaping, the "other episodes" syntax, the session timeout, the `ANIME` mask, the server addresses, or any element of the HTTP document outside the episode list. Those were written from recollection of the documentation; `internal/anidb/README.md` lists each one, and `docs/research.md` has it as question I13.
- The fakes were written by the same hand from the same sources as the clients, apart from the mask tables, which the UDP fake holds in its own copy. A shared misreading passes every test.
- AniDB's answer to "may a client look up files with a hash it did not compute?" has not been asked for (I1).
- The ED2K variant question (I8) is open: for a size that is a multiple of 9,728,000 bytes the index's hash and AniDB's may differ, and such a file would then never verify.
- The UDP password goes over the network in clear; `ENCRYPT` is not implemented. `comp=1` and `nat=1` are not implemented either.
- The session is not persisted: each process that uses the UDP API logs in. The command line beside a running server logs in a second time. Two processes share the persisted limiter state but are not serialised against each other.
- The worker has no priorities. The AniDB jobs are "low priority" only in that each does a small batch and ends; a lookup batch can still hold one of the two worker slots for about a minute.
- Image download from AniDB's host is off by default and its terms are unknown (I12). No cast. (Backdrops, season posters, episode stills, genres and studios come from AniList and ani.zip since the franchise session.)
- Episode `.nfo` files exist only for episodes some source says something about. (Superseded in part: since the franchise session AniList and ani.zip supply metadata without AniDB, so this no longer needs an AniDB client.)
- A metadata refresh writes sidecars only into show folders that are already published; anything else waits for the next full publish.
- The reference library's `ambiguous_anime` file was not re-run with fetched titles.
- A `verified` claim is never re-checked, and a lookup whose files were all decided by a person stays `pending`.
- Tier `matched` is not started. The title dump is not used.
- AniDB relations are read in one direction per record, so a franchise is complete only once every member's metadata was fetched. (AniList relations are read since the franchise session, and used wherever AniDB has no record of both anime.)
- `kura.db` and its `-wal` and `-shm` files are set to mode 0600 at every start. This is new behaviour for an existing deployment: another user that read the database file before (a backup job, for example) no longer can.

### Acquisition engine added on 2026-11-30

Read [acquisition.md](acquisition.md) and [quality.md](quality.md) for what it does, ADRs 0012 and 0013 for the two decisions, and the package READMEs for the limits. The rule for this session was the same as before for the API: routes and optional fields were added, nothing existing was renamed or changed in meaning. `web/` was not touched.

| Area | What exists | Tests |
|---|---|---|
| Release model | `internal/release`: attributes with provenance, filled from the parser (`parsed`) and indexer fields (`declared`); three named inferences | `TestNormalize`, `TestInfoHashForms`, `TestDeclareOutranksParse` |
| Indexers | Prowlarr (`/api/v1/indexer`, `/api/v1/search`, per-indexer feed for RSS), Torznab and Newznab (`t=caps`, `t=search`, `t=tvsearch`); rate limit, cache, retries, body cap; the address rule factored out of `mediaserver` into `netguard` | `internal/indexer` `TestProwlarrSearch`, `TestRetryAfterAndErrorsHideTheKey`, `TestTorznabAndRSS`; `internal/netguard` |
| Search planning and resolution | Titles, AniDB-relative number, absolute number and `SxxEyy` through `mapping.Index.ToProvider`, batch forms, a cap; every result resolved with `identify` plus the search context; `off_target` flag | `TestPlan`, `TestSearchResolvesAndFlags` |
| Identification | Evidence kinds `search_context` and `manifest_match`: they name an anime, break ties between anime, raise a one-name claim to 0.80 or 0.90, never pick an episode, never change the tier | `internal/identify` `TestHints`, `TestManifestEvidenceRecordsTheHash`; the reference-library test is unchanged |
| Quality | Profile document (schema version 1), rejections, bands, cutoff, `Compare`, `Optimise` | `internal/quality`: 15 rejection cases, bands, SeaDex modes, the batch-against-single cases, determinism |
| SeaDex | Entries by AniList ID through `mapping.Index.Links`; redacted hashes matched by file list; cache and spacing | `internal/seadex` |
| Backends | Five kinds behind one interface with capabilities as data; deletes as the research describes them; `get_config` never called | `internal/acquire` `TestDecypharrTorrent`, `TestDecypharrUsenet`, `TestManualAndValidation`, `TestStateMachine` |
| Lifecycle | 13 states in SQL; compare-and-swap transitions with an append-only history; `not_cached` and the `uncached` backend; blocklist; error bound | `internal/app` `TestAcquisitionEndToEnd`, `TestUncachedBackend`, `TestErrorsAreBounded`, `TestCancelRetryBlocklist` |
| Import and upgrade | Assets with info hash, size, score and hints; the planner prefers the higher score; old acquisition retired only when unreferenced; removal off by default and audited | `TestAcquisitionEndToEnd`, `TestRemoveReplacedIsAudited`; `internal/library` `TestQualityScoreOutranksTheHeuristics` |
| Restart | The engine is stopped at 12 points of the first grab and of the upgrade, the application reopened, the result compared | `TestRestartAtEveryStep` (24 cases), `TestUsenetSubmitIsNotRepeated` |
| Monitoring | Modes, wanted set, scheduled search with jitter and floor, RSS sync, duplicate prevention by job key and by unique index | `internal/monitor`; `TestDuplicateGrabPrevention`, `TestAcquireSchedules` |
| Health | Mount down, missing once, missing twice; a refused credential and its return | `TestHealthStates`, `TestAuthFailureAndReturn` |
| External index | `identify.ExternalIndex` for the file list only; never `verified` | `internal/extindex` `TestManifestEvidenceNeverVerifies` |
| API | 45 routes; secrets write-only; events for transitions | `internal/api` `TestAcquisitionThroughTheAPI`; the route, auth and OpenAPI tests read the route table |

What is not done, or doubtful. Each is also in the README of its package.

- **No live validation.** Every status code, field name and path comes from `docs/research/`. The first thing to do with this code is to compare a real Decypharr's `GET /version` with `v2.7.2` and run one cached and one uncached add by hand.
- The web interface has screens for all of it since later on 2026-11-30; what they were and were not tested against is under "Web interface" at the end.
- A torrent without an info hash cannot be grabbed (Kura does not download a `.torrent` to compute it). NZBs are not hashed.
- Search uses dataset titles only (question I4 again): a release under a title the datasets lack is not found by title and resolves to nothing.
- A batch whose title names no episode is assumed to cover every regular episode of its one candidate anime, at confidence 0.50, and is left to a person.
- The batch optimiser is greedy set cover: deterministic and explained, not always the optimum.
- Nothing produces provenance `confirmed`. With a strict profile nearly every release is rejected, because release names seldom state audio or subtitle languages.
- A library file imported by a scan is scored from a stored name parse that no longer tells WEBRip from WEB-DL.
- `Forget` is never called: backend queue entries are kept (ADR 0013 says why; it supersedes one sentence of ADR 0010).
- No backend health adapter, no completion callback, no file selection, no check of Decypharr's own library before an add.
- No revert of an upgrade and no recycle period. Roadmap Phase 4 asks for a one-step revert.
- An acquisition that waits for its backend is looked at about once a minute (the scheduler's tick is 30 s).
- The interactive search result is in memory and is lost at a restart.
- Altmount and NZBDav have no dialect and no fake; only the plain SABnzbd dialect would reach them.
- The Phase 4 items AniList sync, franchise monitoring and storage fallback are not started. The AniDB UDP lookup was added later the same day (see above), on fakes only.
- ADR 0010 said Phase 3 would not start before Phase 1 was complete, and this file said so too. Phase 1's open items (CI, sidecars, the performance run) are still open.

### Second session of 2026-12-01

Read [notifications.md](notifications.md), [anilist.md](anilist.md) and [testing.md](testing.md#store-size-and-route-timings) for what an operator sees and what was measured; ADRs [0019](adr/0019-webhooks-from-the-event-log.md), [0020](adr/0020-anilist-lists-never-delete.md) and [0021](adr/0021-compact-stored-parses-evidence-and-capped-events.md) for the decisions. The API rule held: routes and optional fields were added, nothing was renamed or changed in meaning. One behaviour changed on purpose: a bulk scan writes at most 500 events of a per-file kind (`import.events_per_run`).

| Item | What exists | Tests | Not validated, or weak |
|---|---|---|---|
| 1. Interface and API gaps | `GET /episodes/{id}/still` and `GET /presentations/{id}/shows/{show_id}/seasons/{season}/poster` from the image cache (authenticated, `ETag` and `304`, `Cache-Control: private`, type from the stored file, never fetching); `still_url` on episodes; `POST /metadata/refresh` (jobs of 40 anime with a follow-up job for what the budget did not reach); `dry_run` on renumber, rename and place plus `POST …/shows/{show_id}/place`, answering a `LayoutPreview` computed by the planner; `GET /events/kinds` from a registry a test compares with the source; `POST /settings/anidb/test` with a draft body. Interface: stills, season posters, one-request refresh, server previews in the Shows dialogs, kinds in the Events filter, the draft test, `GET /anime/by-aid/{aid}` instead of the first 500 anime, the franchise override control, conversion with its dry run first. `docs/anidb.md` describes the screen. | `internal/api` `TestUIGaps3`, `TestAniDBDraftTest`; `internal/app` `TestEventKindsAreRegistered`; web `metadata.test.tsx`, `library.test.tsx`, `EventList.test.tsx`, `AnimeDetail.test.tsx`, `shows.test.tsx`, `presentations.test.tsx`, `anidb.test.tsx`; the Playwright journey (rename preview, conversion dry run) | The follow-up job of a library refresh has no test of its own (the budget is three minutes). A draft test logs the stored UDP session out and can fail a job that was using it. The image index is up to 15 s stale after a change that is neither a refresh nor a download. A season poster of an anime page outside a presentation is not served; the interface builds the related poster URL from the anime row. |
| 2. Webhooks | `internal/notify`; tables `webhooks` and `webhook_deliveries`; job `webhooks` (every 15 s while one is on); events `anime.added`, `library.entry_changed`, `library.entry_removed`, `webhook.changed`; eight routes; Settings → Notifications. Messages are built from named fields, coalesced over 30 s per kind and subject, signed for `generic`, an embed for `discord`; eight attempts with back-off; URL and secret sealed and write-only. | `internal/notify` (mapping, redaction, merge, signature, Discord, URL check, back-off, sender); `internal/app` `TestWebhookDelivery` (signature, idempotency key, burst of three as one message, sealed storage, redaction), `TestWebhookRetry` (500, 429 with `Retry-After`, same body and key on retry, 410 final, eight attempts), `TestWebhookSettings`; `internal/api` `TestWebhooksThroughTheAPI`; web `webhooks.test.tsx`; the Playwright journey (a Discord webhook to a closed port) | **No message reached Discord or any real receiver.** Discord's limits are from recollection. One slow receiver delays the others of a run. `media.unavailable` for a single missing file names no anime. The list has no "last delivery" column. |
| 3. AniList account | `internal/anilist/account.go` (code exchange, viewer, lists in chunks, the progress mutation); `internal/app/anilist.go`; tables `anilist_entries` and `anilist_rule_monitors`; job `anilist_sync`; eight routes; settings `anilist.sync_interval_hours` and `anilist.auto_monitor_sequels`; Settings → AniList (connect, lists and rules, last sync, dry run, unmapped entries, the disabled outbound switch with the server's reason, related anime with one-click monitor). | `internal/anilist` `TestOAuthExchange`, `TestAccountQueries`; `internal/app` `TestAniListConnect` (forged, reused and expired state; sealed token), `TestAniListSync` (dry run equals sync; stop only a rule-made monitor nothing was grabbed for; resume; kept; empty answer; a person's monitor untouched; nothing sent), `TestAniListOwnedElsewhere`, `TestAniListSuggestions`, `TestAniListAutoSequel`; `internal/api` `TestAniListThroughTheAPI`, `TestAniListNeedsBaseURL`; web `anilist.test.tsx`; the Playwright journey (the not-connected state) | **Never run against AniList.** The OAuth addresses, the echo of `state`, the token request body and the list query are from recollection; the fake was written by the same hand. A rule never changes a monitor that exists. `add_unmonitored` is a monitor in mode `none`. The mapping through a stored ani.zip answer has no test. The real OAuth round trip was not driven from a browser. |
| 4. Store pass | Compact stored parses (`parse.Result.Compact`), evidence origins stored once (`identifications.origins`), the per-run event cap, the index `(status, reason, tier)` on current identifications, `published_links (target)`, three rewritten queries, a route benchmark. 269.3 MB to 154.0 MB (5.4 KB to 3.1 KB a file); import 21.0 s to 18.7 s; a no-op scan 2.03 s to 0.68 s. | `internal/parse` `TestCompactRoundTrip` (the whole corpus); `internal/importer` `TestCompactProvenance`, `TestStoredFormsAreCompactAndComplete`, `TestEventCap`, `TestPerformanceSynthetic`; `internal/api` `TestRoutePerformance` (24 routes, the five heaviest marked; skipped under `-short` and `-race`) | One machine, one run each, a synthetic library. **An existing database does not shrink by upgrading**: old rows are read as before and nothing rewrites them. `GET /identifications?status=auto` went from 64 ms to about 93 ms between the first and the later measurements and the cause was not found (not the index). The anime list and the dashboard still compute totals for every anime per request (about 55 ms). `io_counters` was never pruned then; retention folds it since 2026-12-14. |

Decisions of this session, each with its ADR: webhooks read the event log and are sent 30 s late by design (0019); an AniList list never deletes and a rule never changes an existing monitor (0020); bulk runs cap per-file events at 500 by default (0021). Made without an ADR, small and reversible: a new AniList account starts with `CURRENT` and `PLANNING` as `add_unmonitored`; a generic webhook without a secret gets a generated one.

Found on the way: the lint that forbids content reads matches any `.Create` selector, so a struct field of that name trips it (`AniListSyncReport.ToCreate` is named around it); `GET /monitors/{id}/wanted` scanned every published link once per file (195 ms on the synthetic library, 14 ms with the index).

### Backend improvements added on 2026-12-01

| Item | What exists | Tests | Not validated, or weak |
|---|---|---|---|
| 1. Reference libraries and the ownership guard | Storage-root kind `reference`, listed with `ReadDir` only (`importer.ScanReference`, job `scan_reference`, scheduled with the scans); AniDB IDs read from names (`[AniDB Anime=N]` added to the parser); `reference_entries`; the pure check `library.OwnedElsewhere` over the franchise membership the franchise presentation uses; `ownership_conflicts` with events `ownership.conflict` and `ownership.resolved`; `GET /ownership`, `GET /ownership/conflicts`, `owned_elsewhere` on anime objects, `ownership_conflicts` on the dashboard, `kura report`, `kura ownership list|check|scan`, `kura import --reference-path`; setting `acquire.owned_elsewhere` (`refuse` by default) enforced in `Engine.Grab`, the monitor search, RSS and the interactive grab (`override_owned_elsewhere`). | `internal/library` `TestOwnedElsewhere`; `internal/importer` `TestReferenceAID`, `TestScanReference`; `internal/app` `TestOwnershipCheck`, `TestOwnedElsewhereRefuse`, `TestOwnedElsewhereWarnAndAllow`; `internal/api` `TestOwnershipThroughTheAPI`, `TestGrabOwnedElsewhere`; `cmd/kura` `TestSmoke` | Not run against the owner's second library. The franchise of an anime Kura has no metadata for is known only through another anime's stored relations or an override. An emptied reference root keeps its entries until the root is deleted. A confirm through the API does not refresh the conflicts; the next scan does. Manifest mode has no reference root. |
| 2. Titles and the release-folder consensus | The title index holds every stored title (AniDB, AniList, ani.zip: English, romanised, native, synonyms) and AniList's start year; a title match on exactly one candidate breaks a tie between anime, recorded as `title_match` evidence with stage `tie_break`; a year counts only beside it. Candidates of `ambiguous_anime` reviews without metadata go through `metadata_refresh` once and the files are identified again (`kura metadata refresh --ties`). `identify.FolderConsensus`: status `auto`, tier `inferred`, 0.85, reason `folder_consensus`, a `wrong_link` finding, evidence `folder_consensus`; settings `identify.folder_consensus_min_files` and `_min_agreement`. | `internal/identify` `TestTitleTieBreak`, `TestFolderConsensus` (220 files, 4 with only a wrong link), `TestFolderConsensusDoesNotFire`, `TestFolderConsensusOffset`, `TestRealLibrary`; `internal/importer` `TestFolderConsensusThroughImport`, `TestFolderConsensusIsWithdrawn`; `internal/app` `TestTitleIndexUsesEveryStoredTitle`, `TestMetadataForTieCandidates`, `TestTieCandidatesAfterAFailure`; `cmd/kura` `TestRealManifest` | The tie of the reference library is still a review in every test: no test has a metadata source for it, and the live AniList was not asked. No test drives a tie through fetch and tie-break in one run. A neighbour a person decided is not an input of the consensus. |
| 3. `kura settings` | `list`, `get`, `set`, `unset` over `app.SetSettings` and the setters of the media-server, AniDB and SeaDex configurations; secrets write-only; a new setting type `enum`. | `cmd/kura` `TestSettingsCLI` | Indexers and backends have no command. |
| 4. Backup, restore, rebuild | `internal/backup` (tar with a trailing manifest of sizes and SHA-256); `kura backup` (online, `VACUUM INTO`), `kura restore`, `kura library rebuild`; job `backup` with `backup.schedule_hours` (24) and `backup.keep` (7); `GET/POST /backups`, `GET /backups/{name}`. | `internal/backup` `TestWriteAndExtract`, `TestExtractRefuses`; `internal/app` `TestBackupRestoreRebuild` (identical state tables after wipe and restore; identical links and sidecar bytes after rebuild), `TestScheduledBackupRetention`; `internal/api` `TestBackupsThroughTheAPI` | Temporary directories only: no real deployment, no large database, not in the container image. Nothing stops a restore while a server holds the directory. Files moved aside by `--force` are never cleaned up. `<data>/backups` is on the database's volume. |
| 5. Secrets at rest | `internal/secretbox`: AES-256-GCM, a data key wrapped by the key file `<data>/secret.key` (0600, `KURA_SECRET_KEY_FILE`); indexer keys, backend secrets, the media-server key, the AniDB password and candidates' magnet and download URL are sealed; existing rows are sealed at start, idempotently; a key file that does not fit leaves the secrets locked, never stored in clear; `kura secrets status|reset`. | `internal/secretbox` `TestKeyFile`, `TestSealAndOpen`; `internal/app` `TestSecretsAtRest`, `TestSecretKeyFileElsewhere`, and the locked and reset cases of `TestBackupRestoreRebuild` | By default the key sits beside the database, so this protects copies and backups, not a compromised host. No key rotation command. A candidate's `guid` and `info_url` are not sealed. |
| 6. Decypharr repair awareness | Capability `repair_health`; `BrokenReporter` on the Decypharr torrent adapter (`GET /api/repair/health?status=broken`, read-only); `Reconcile` maps broken info hashes to acquisitions and assets: `temporarily_unavailable` with cause `backend_reports_broken`, back to `available` when cleared and present. | `internal/app` `TestBackendReportsBroken` | **Written from the research text alone; never run against Decypharr.** The envelope of the reply is a guess (two shapes are read). Usenet entries are not covered. |
| 7. API gaps | `GET /anime/by-aid/{aid}`; dashboard `acquisitions` and `pending_upgrades`; candidate `outcome`; `release_folder`, `root_id` and `cursor` on `/identifications`; `POST /identifications/{id}/reopen`; `PATCH /mapping/overrides/{id}`; `DELETE /presentations/{id}`; `clear_api_key`; plain `message` copies and `job.state` on the event stream; `api/openapi.yaml` valid for a strict YAML parser, `required` lists on six schemas. | `internal/api` `TestUIGaps`, `TestJobStateOnTheStream`, `TestEventStream`, `TestAcquisitionThroughTheAPI`, `TestOpenAPIMatchesRoutes` (129 routes) | The interface does not use any of it yet. Strict YAML validity was checked by hand, not by a test (since then: `api` `TestDocumentIsStrictYAML` and `scripts/check-openapi.py`). `pending_upgrades` counts upgrades under way only. A `job.state` message is not replayed. |

Found and fixed on the way: an event stream opened without `Last-Event-ID` could replay the event written just before it connected, because "the present" was the hub's view, up to one poll old; it is now the head of the table at connect time (seen under the race detector in `TestEventStream`).

Three decisions of that session were made without an ADR and have one since 2026-12-01: the ownership guard's default is `refuse` ([ADR 0016](adr/0016-owned-elsewhere-refuses-by-default.md)); scheduled backups are on by default ([ADR 0017](adr/0017-scheduled-backups-on-by-default.md)); the folder consensus has a fixed confidence of 0.85 ([ADR 0018](adr/0018-folder-consensus-at-0.85.md)). Still without one, small and reversible: a restore moves the old database aside instead of deleting it.

### Housekeeping on 2026-12-01

- **Lint.** `golangci-lint run ./...` is clean. Five findings were dead code, none hid a defect: the first assignment to `ordered` in `indexer.Plan` (both branches of the `if` that follows assign it; the order the doc comment and `TestPlan` describe was already what ran), the never-read field `bad` in `importer.syncFindings`, a discarded `plan = plan[1:]` in `app` `TestSchedules`, the unused `apiKey` of the API test harness and an unused type alias in `monitor` `TestWanted`. Two more were reported by the linter version in nixpkgs: `ST1023` in `app.OpenSecret` (rewritten) and gosec `G703` on the backup download, excluded in `.golangci.yml` with its reason (the name is matched by `app.ValidBackupName` before it is joined).
- **Build identity.** `main.commit` and `main.date` beside `main.version`; `kura version` and `--version`; `commit` and `build_date` on `/health` and in the start-up log line. Passed by the `Makefile`, the `Dockerfile` (`COMMIT`, `DATE`) and the release and nightly workflows, which use the commit time. Test: `internal/api` `TestRequestHandling`. The image was not rebuilt with the new arguments, and the workflows were not run.
- **Event stream.** `?format=named|message|both` on `GET /events/stream`; the default is both. Test: `internal/api` `TestEventStreamFormat`. The web interface still opens the stream without it.
- **Strict YAML.** `api` `TestDocumentIsStrictYAML` is a line check of the YAML subset the document uses, not a parser: it refuses a plain scalar with `: ` or ` #`, a line it does not recognise, a tab and a repeated key (`TestLintYAML` shows each). `scripts/check-openapi.py` does the real parse with PyYAML, also refusing repeated keys; `scripts/check.sh` runs it (and skips with a notice without PyYAML), CI runs it with `--require`. Run locally with PyYAML 6.0.3: 103 paths, 129 operations.
- **Records.** ADRs 0016 to 0018 for three defaults of the session above. `CHANGELOG.md` has a `0.1.0` section dated 2026-12-01; no tag exists and nothing was published.
- `web/src/api/schema.d.ts` was not regenerated here (`pnpm gen:api`) after the two additions to `api/openapi.yaml`: `web/` was being edited by another session.

### Show IDs, episode resolution and key scopes, added on 2026-12-01

Why: Silo calls marker providers for a file only when its show has a TMDB, TVDB or IMDb ID, Kura's shows had none by design, and so the owner's marker plugin (`silo-kura-plugin`, a private repository) was never asked. ADR 0022 amends the rule.

| Item | What exists | Tests | State |
|---|---|---|---|
| 1 | **Show ID mode.** `presentations.show_id_mode` (`none`, `synthetic_imdb`, `tmdb`) and a per-show override (`presentation_shows.show_id_mode`), migration `0016`. `library.Plan` writes the `<uniqueid>` into a franchise show's `tvshow.nfo` (`internal/library/showid.go`); `app.SetShowIDMode`, `SetShowIDModeOfShow`, `assignShowIDs`. `PATCH /presentations/{id}`, `PUT /presentations/{id}/shows/{show_id}/show-id`, `kura presentation show-id`, and the Shows view of the interface | `library` `TestShowIDModes`, `TestSyntheticIMDb`; `api` `TestShowIDModeThroughTheAPI`, `TestNewShowCarriesItsSyntheticID`, `TestTMDBShowIDRefusedForAnOwnedFranchise`; `web` `shows.test.tsx` | **Never published to a running Silo** |
| 2 | **Synthetic ID.** `tt9`, the salt (`publish.show_id_salt`, drawn with `crypto/rand` at first use) and the show's row ID. Stored in `presentation_shows.synthetic_imdb`, unique, written once | The API test changes the salt and the mode and reads the same ID back | |
| 3 | **`GET /episodes/resolve`.** `mapping.Index.ResolveEpisode`, pure, over the index | `mapping` `TestResolveEpisode` (16 cases); `api` `TestResolveEpisodeRoute` against the fixtures | |
| 4 | **`GET /presentations/resolve-episode`.** `app.ResolvePublishedEpisode`; `library.DecodeSeasonZero` is the inverse of `SeasonZeroNumber` | `library` `TestDecodeSeasonZero` (every number of four blocks round-trips); the API test | |
| 5 | **API key scopes.** `api_keys.scopes`; `Route.Scopes`; scope `read:mapping`; a selector in Settings → API keys | `api` `TestScopedKeyRouteTable` walks all 153 routes; `web` `Settings.test.tsx` | |

| 6 | **API keys from the command line (2026-12-01).** `kura apikey create\|list\|revoke`; migration `0017` (`api_keys.user_id` may be NULL: a system key); key creation, listing and revocation moved from `internal/api` into `internal/store/apikeys.go`, which both callers use; `system` on the API key object | `cmd/kura` `TestAPIKeyCLI` (against a running `kura serve` with no account: works at once, scope enforced, revoked at once, key in no log and not in the database); `api` `TestSystemAPIKey` | The web interface does not mark a system key as such. |

What was read in Silo's source for this, and where, is in `docs/silo-integration.md`, "Markers and the show ID".

Weaknesses found or accepted:

- **Nothing here ran against Silo.** That an already-scanned show is renamed in place and keeps its watch state when its `tvshow.nfo` gains an ID is a reading of `internal/metadata/canonicalize.go` and `local_reapply.go` at commit `a78b690`, for the Postgres user store. Try it on one show first.
- `tmdb` under a presentation-wide mode does not fail the plan for a show it is refused for: the show is listed under `show_id_errors` and gets no ID, and the rest of the plan applies. Failing the whole plan would stop auto-publish for every show the day a reference library gains one franchise. The per-show action does fail (`409 show_id_refused`).
- "First member" is the lowest published season in the planner and the lowest stored season in `GET /presentations/{id}/shows`. They differ only for a show whose first season has no published file.
- SQLite can give a new show the row ID of a deleted one, and with it the same synthetic ID (ADR 0022).
- A presentation in mode `anidb` has no show ID mode: it has no stored shows. A presentation converted to `anidb` keeps its stored option, unused.
- `GET /presentations/resolve-episode` answers from the stored layout. It does not check that a file of the episode is published.
- `ResolveEpisode` reads the aired order only. An episode placed only in an absolute numbering gets a state and no placement.
- The scope check also refuses public routes to a scoped key. A plugin's connection test must use a route inside its scope.
- No scope other than `read:mapping`; a key's scopes cannot be changed after creation.
- Of the plugin's `KURA_API_REQUESTS.md`: item 1 (the ID), item 2 (`/episodes/resolve`) and item 4 (the scope, as `read:mapping` and without `/auth/me`) are built; item 3 is built in another shape (`/presentations/resolve-episode`, by show ID instead of by file size); item 5 (a mapping revision on `/health`, `ETag`) and item 6 (episode runtime) are not. `dataset_version` in both mapping answers already changes with a dataset update and with an override.

### Vanished files behind replaced links, fixed on 2026-12-01

Seen on a live library: two content files disappeared from the mount and the external manager pointed the two episodes at other releases. After many scans Kura still reported every asset `available`, the plan listed two alternates and no operation, and Kura's two links pointed at the vanished files.

- **Cause 1, `internal/importer`.** A scan statted only the targets of the library's present links. The source row of a retargeted link moves to the new asset, so the old asset had no row left, was never looked at again and stayed `available`. Reproduced on `MemFS` before the change (`TestReplacedEpisodes`, case "old files vanished").
- **Cause 2, `internal/library`.** Both assets being `available`, the preference fell through to the release heuristics and the lower asset ID, where the older file can win; and a `missing` asset kept its link for the whole grace period even when a replacement was there.
- **Fix.** After a complete walk, one `Stat` per asset on a healthy mount that has no library link left (not for acquisitions, which keep their two-observation rule): gone is `missing` on that single observation, as for a link target; present stays `available`; both are marked `media_assets.unreferenced` (migration `0010`). The preference is now manual pin, `available`, referenced, then the old criteria. A `missing` asset whose episodes an `available` asset covers is not published (`missing_replaced`). The rules are in [remote-storage.md](remote-storage.md), "Assets of an imported library".
- **Tests.** `internal/importer` `TestReplacedEpisodes` (import, publish, two targets vanish, links retargeted, scan: two `retarget_link` for the same paths, no removal, old assets `missing`; the same with the old files still there; the same with the mount down, where nothing changes until it is back; a second scan writes nothing and makes the same counted calls), `TestUnreferencedAssetComesBack`; `internal/library` `TestReferenceAndReplacement`, `TestMissingMultiEpisodeIsKeptForWhatOnlyItCovers`. `cmd/kura` `TestRealManifest` gives the same counts as before. `go test ./... -race`, `go vet ./...` and `gofmt -l` are clean.
- **Not validated live.** The fix was tested on `MemFS` only; the live library has not been scanned with it.
- **Weaknesses left.** A deleted regular file inside a library root keeps its `available` state. An unreferenced asset is statted on every scan for as long as its row exists. The order change means an `available` asset now beats a `mount_unavailable` one for the same episode, so an outage of one mount retargets links to a copy on another.

### ani.zip first, added on 2026-12-01

[ADR 0023](adr/0023-anizip-first-anidb-gap-filler.md). The operator's page is [anidb.md](anidb.md#anizip-comes-first).

| Part | What exists | Tests |
|---|---|---|
| Source order | Setting `metadata.source_order` (type `source_list`: a list or a comma-separated string of `anizip`, `anilist`, `anidb`; a source left out is read last). `library.MergeOrdered` reads the sources ahead of AniDB, then AniDB's stored metadata, then the ones behind it, then the dataset title; per field the first value wins. `library.Merge` is the same with nothing ahead of AniDB. Used by the planner's inputs, `MergedMeta`, the image queue and the content hash of a refresh. AniDB's cached poster stands in until the poster of a source ahead of it is downloaded | `internal/library` `TestMergeOrderedDefault`, `TestMergeOrderedCustom`; `internal/app` `TestSourceOrderSetting`, `TestMetadataFollowsSourceOrder`; `internal/api` `TestFranchiseThroughTheAPI` (title from ani.zip, plot from AniList) |
| Backfill order | `metadataCandidates` puts the anime ani.zip covers (`anizipCovers`: a show title, a regular episode, a title for every aired regular episode) after the others while `anizip` is ahead of `anidb` and ani.zip is on. `metadata.due_covered` in the status | `internal/app` `TestBackfillTakesAniZipGapsFirst`, `TestAniZipCovers`; `TestBackfillOrderAndBudget` unchanged |
| File client | `internal/anizip/files.go`: `Files.ByED2K`, `ParseFile`; `User-Agent` `Kura/<version>`; 1 s spacing; daily budget; a stop after any status but 200 and 404, honouring `Retry-After`; 256 KiB cap; no retry; state persisted through `FilesState` (row `anizip_files` of `anidb_state`) | `internal/anizip` `TestParseFile`, `FuzzParseFile` (10 s, no failure), `TestFilesByED2K`, `TestFilesSpacingAndBudget`, `TestFilesBackoff`, `TestFilesBodyCapAndUnreachable` |
| Lookup job | `anidb_file_lookups` asks ani.zip about up to 20 due hashes, then AniDB about up to 10 of those ani.zip has no record for. Outcomes per row in `anizip_state`. Episode IDs are translated from local data, else from ani.zip's mapping fetched on demand, never guessed. The job is scheduled for the ani.zip channel alone when AniDB is off | `internal/app` `TestAniZipFileRecordVerifies`, `TestAniZipFileRecordWithRelations`, `TestAniZipSizeMismatchIsNotAMatch`, `TestAniZip404FallsToAniDB`, `TestAniZip404BackoffEnds`, `TestAniZipUnknownEpisodeIsKeptAndResolvedLater`, `TestAniZipFilesBudget`, `TestAniZipFilesBackoff`, `TestAniZipFilesSwitches` |
| Label | `identify.ExternalMatch.Label`; "hash from index, file record from ani.zip"; provenance `anizip-files` | the app tests above |
| Settings, API, CLI, web | `metadata.anizip.file_lookups` (on), `metadata.anizip.files_url`, `metadata.anizip.files_daily_budget` (500); `anizip_files`, `file_lookups_found_by` and `metadata.due_covered` in `GET /anidb/status`; `source_order` in `GET /metadata/status`; `kura anidb status`, `kura metadata status`; Settings → Metadata lists the four settings (the order with the ordered-list editor), Settings → AniDB shows the channel's state | `pnpm exec tsc`, `pnpm lint`, `pnpm test` (20 files, 186 tests) |

- **Existing tests changed on purpose.** `internal/app`'s metadata rig (`newMetaRig`) now sets `metadata.source_order` to `anilist,anizip,anidb`, the order its expectations were written for; the default has its own tests. `internal/api` `TestFranchiseThroughTheAPI` expects the title from ani.zip. `TestAniDBThroughTheAPI` looks for the key `"anidb":` in `GET /settings` instead of the word, which is now a value of `metadata.source_order`.
- **Not validated live.** No request was sent to `files.ani.zip` by Kura's client, and none to AniDB. The fake's record has the shape of a real reply and synthetic values. The names of the fields of a `relations` entry are the ones a Shoko plugin reads; no reply with one was seen.
- **What changes on a deployed instance.** Migration `0018` adds columns; nothing is rewritten. With the default order the title in `tvshow.nfo` and the poster come from ani.zip where it has them (before: AniList, or AniDB when configured) at the next publish or metadata refresh (images: since 2026-12-02, queued at once, with the cached poster of another source shown meanwhile); stored folders, season numbers and file names do not change. `kura settings set metadata.source_order anilist,anizip,anidb` keeps AniList's titles and covers with AniDB still last.
- **Weaknesses left.**
  - The file channel has nothing to ask about until `index.animetosho.enabled` is on: only the index supplies an ED2K, and only for torrents Kura acquired. An imported library has none.
  - A lookup ani.zip has not answered (back-off, budget) is not passed to AniDB meanwhile.
  - A record whose episode IDs never translate stays `unresolved` and keeps its file from AniDB. Nothing reports it beyond the status counter and the stored note.
  - `GET /health` says nothing about the ani.zip file channel.
  - "Covered" is decided from ani.zip alone. An anime ani.zip covers still lacks AniDB's title list until the backfill reaches it, so a release under a title only AniDB lists is found later than before.
  - The UDP path does not use ani.zip's mapping to translate an episode ID; it still spends an `EPISODE` packet.
  - The show title now follows ani.zip, whose titles are not the ones AniList shows. Whether the owner prefers them was not asked; the setting turns it.

### Scoring from a Sonarr profile, added on 2026-12-01

[ADR 0024](adr/0024-sonarr-profile-as-scoring-source.md), [quality.md](quality.md#scoring-from-a-sonarr-profile), [acquisition.md](acquisition.md#taking-the-scoring-from-sonarr).

| Part | Where | Tests |
|---|---|---|
| The `arr` section, Sonarr's match rule, quality mapping, rejections, score bands, cutoff and upgrade, optimiser thresholds | `internal/quality/arr.go`; `evaluate.go`, `profile.go`, `optimise.go` | `internal/quality` `TestArrFormatMatching`, `TestArrRegexTimeout`, `TestArrUncompilablePattern`, `TestArrQualityOf`, `TestArrScoreOrder`, `TestArrCutoffAndUpgrade`, `TestArrOptimiserMargins` |
| Sonarr client, building the section, hash and difference | `internal/arr` | `TestAnimeRemuxProfile` (real profile, real titles), `TestJudasInAnimeLQ`, `TestLocalCorpus` (skipped without the files under `local/`) |
| Sources, links, sync, job `arr_sync`, setting `arr.sync_interval_hours`, events, health | `internal/app/arr.go`; migration `0019` | `internal/api` `TestArrSyncFlow` |
| Routes | `internal/api/arr.go`; `api/openapi.yaml` | the same; `TestOpenAPIMatchesRoutes` |
| Commands `kura arr`, `kura profile` | `cmd/kura/arr.go` | `TestArrCLI` |
| A second title for title conditions: the file name of a SeaDex record; file and folder name of a library file | `release.Release.FileName`; `internal/acquire` | covered by the table tests of `internal/quality` |
| Profile page panel with "Sync now", list badge, matching formats in a decision | `web/src/features/quality` | `ArrPanel.test.tsx` |
| Fake | `internal/testfakes/sonarr.go`, `testdata/sonarr/` | |

**Checked offline against the 1,096 saved results of the first live search** (995 distinct titles; `TestLocalCorpus`, files not committed) with the owner's real profile: 55 formats, 747 conditions, none skipped, 15 allowed qualities, minimum 100, cutoff 32000. Profile rules only, without coverage, size or SeaDex marks: 140 accepted, 855 rejected. Codes (a release can have several): `format_score_too_low` 681, `quality_not_allowed` 236, `format_rejected` 167, `audio_language_missing` 119, `subtitle_language_missing` 60, `foreign_release` 24. Formats that rejected by name: Anime LQ 46, Bad Source 32, Anime Raws 28, Bad Dual Groups 16, VOSTFR 14, Dubs Only 11, Russian Dub 11, AV1 4, Dumpstarr LQ Title 4, Accessibility 1. 199 titles have no quality Sonarr would know.

**A finding the owner should know.** In that profile the group Judas is **not** in "Anime LQ". Its only patterns are in "Anime BD Tier 08" (+900) and "Remux (vetted)" (+600). A faithful copy therefore accepts `[Judas] ... [BD 1080p][HEVC x265 10bit][Dual-Audio][Multi-Subs]` with a format score of 1001, and Sonarr would too. `TestAnimeRemuxProfile` pins that; `TestJudasInAnimeLQ` shows the rejection naming "Anime LQ" once a Judas pattern is added to that format. To block the group, add it to "Anime LQ" in Profilarr (or give Tier 08 a score below the minimum); the next sync brings it over.

**Not done, and weak.**

- Never run against a live Sonarr. The API shapes are from two saved replies of Sonarr 4.
- No screen registers an Arr instance; command line and API only. Custom formats are not shown one by one, only counted, and are not edited in Kura.
- Kura's parser is not Sonarr's. The known differences are in [quality.md](quality.md#where-kura-differs-from-sonarr); nobody has compared decisions of the two on the same releases.
- Indexer-flag conditions never match. Formats with a condition type Kura does not know (size, release type) are skipped whole and listed.
- `regexp2` backtracks. The 250 ms timeout bounds one match; nothing measures what a search over a thousand titles with 55 formats costs in production.
- The SeaDex mapping is by format name, with defaults for the TRaSH names; a profile that names them differently needs `arr.seadex` edited through the API (`PUT /quality-profiles/{id}` with the section), which no command does.
- A profile's `arr` section is large (the owner's is 747 conditions) and is sent with every profile read.
- Radarr is refused.

### First live search, 2026-12-01

The first interactive search against real services: AniDB anime 23 (Cowboy Bebop, 26 regular episodes, AniList 1) through a real Prowlarr whose indexers are debrid scraper Torznab feeds (Comet, StremThru, AIOStreams). The pipeline ran end to end and returned 1,085 candidates. The plan was 18 releases from mixed groups, most of them single episodes. Nothing was grabbed. A sample of the titles, sizes and hashes is the fixture `internal/testfakes/live.go`.

| Found | Change |
|---|---|
| These indexers file everything under 5000 and a custom category; `categories=5070` returned nothing | An indexer with no categories configured is asked for 5000 and 5070 (`indexer.DefaultCategories`). A configured list is sent as it is |
| `files` is 0 for every result. A complete batch whose title names no episode was `no_episode_number` without a batch word, and 0.50 (`low_confidence`) with one | `indexer.Resolve`: a number-less title is a batch when a marker says so or when its size is 80 MB to 15 GB per regular episode; 0.75 when the size fits and a marker or a size of 45 GB or more supports it, else 0.50. A title that names a volume is not one |
| SeaDex's best pick was returned under its info hash with the name and size of one stray file (`[ZeroCool] Jolly rancher.mkv.mkv`, 2.9 MB), flagged `seadex_best` and rejected `no_coverage` | `acquire.Judge` describes a result that is a SeaDex record by info hash from the record's file list: size, file count, coverage at confidence 0.95, attributes, and `display_title` |
| Site junk in titles: `www.UIndex.org - …` became part of the title (`unknown_anime`), trailing `[rartv]` and `[eztv re]` became the release group | `internal/parse` blanks leading site banners and trailing tracker tags before tokenizing and records them as `info` tokens |
| The 2021 live-action series of the same name matches by title | A number-less title whose year is more than 1 away from the anime's is not assumed to be a batch (`year_mismatch`) |
| With complete batches resolvable, two remux singles still kept every complete encode batch out of their episodes | `quality.Optimise` takes one complete release instead of a patchwork unless every release of the patchwork is a source rung above it ([quality.md](quality.md#one-release-instead-of-a-patchwork)) |

- **Tests.** `internal/parse` `TestSiteJunk`; `internal/indexer` `TestDefaultCategories`, `TestBatchWithoutNumbers`; `internal/acquire` `TestSeaDexOverlay`, `TestLivePlanIsOneRelease`; `internal/quality` five new cases in `TestOptimise` and `TestBatchAvoidKeepsThePatchwork`. One pinned expectation changed: in `internal/indexer` `TestSearchResolvesAndFlags` the marked batch of 1 GiB an episode is now 0.75, was 0.50.
- **Checked offline against all 1,096 saved results** (not committed): with SeaDex preferred the plan is the SeaDex pick alone; with SeaDex ignored it is one Blu-ray remux season pack.
- **API.** Added, nothing removed: `display_title` on a search candidate and on an acquisition's candidates; reasons `year_mismatch`, `seadex_file_list`, `seadex_file_count` in `resolution.reason`. An acquisition's `title` is the display title when there is one. The web interface does not show `display_title` on search results yet.
- **Not validated live.** None of the changes has been run against the live services; the SeaDex record in the tests has the real hash, file count and byte total and invented file names apart from the episode pattern.
- **Weaknesses left.**
  - The year guard needs a year. The datasets give none for anime 23; it works there only once metadata for the anime is stored. Of the saved results one title carries 2021.
  - Live-action season packs that state no year (`Cowboy.Bebop.S01.1080p.NF.WEB-DL…`) are now read as batches of the anime at 0.75 and are accepted as web releases. They lose to any Blu-ray batch, and would be grabbed if none existed.
  - An assumed batch is grabbed on its size and one more sign; its real content is first seen at import.
  - `SxxEyy` titles of this anime resolve at 0.65 (`low_confidence`) because the real TVDB mapping of anime 23 is not linear. Not changed.
  - A release such as `[Anime Time] Cowboy Bebop [S1+Movie]` resolves to one episode. Not changed.
  - Lenticular blocks are removed only when they contain a host name; other banners in `【】` stay in the title.

### After the first grabs: languages, other works, removal (2026-12-01)

The first automatic grabs on a real installation took releases a person would not have: foreign-language releases, and web season packs of another work of the same name. Three changes, all validated on fakes and offline against the saved search only.

| Problem | Change |
|---|---|
| A stated language was not known as audio or subtitles: `VOSTFR`, `FRENCH`, `ITA`, `Napisy PL`, `中字` passed a profile that requires Japanese audio and English subtitles | `internal/parse/langs.go` decides the role of every language tag; `internal/release` turns them into parsed audio and subtitle languages; the existing rules reject ([quality.md](quality.md#languages-a-name-states)) |
| A name written in Cyrillic says the release is for Russian speakers, but an inferred language cannot reject | Attribute `name_script`, rejection `foreign_release`, profile field `foreign_release` (`reject` by default) |
| The year guard had a year only from AniList or the datasets | The title index also takes the year of the AniDB record and of ani.zip's first regular episode; `Engine.Judge` reads the year from stored metadata (`App.AnimeFacts`) and applies the guards again (`indexer.Recheck`) |
| Live-action season packs without a year were batches of the anime at 0.75 | `episode_count_mismatch`, `likely_other_work`, `batch_unvouched` ([acquisition.md](acquisition.md#batches-without-numbers)); candidate flag `likely_other_work` |
| A wrong, failed or hanging acquisition could not be taken out | `POST /acquisitions/{id}/remove`, `kura acquisition list` and `remove`, a "Remove" button ([acquisition.md](acquisition.md#removal-by-a-person)) |
| A job that never progressed stayed `processing` for ever | `acquire.stall_timeout_hours` (6): cause `stalled`, cancel at the backend, next candidate |

- **Offline, all 1,096 saved results of the search for AniDB anime 23, default profile** (not committed). Accepted: 531 before, 394 after; 138 newly rejected (93 with `audio_language_missing`, 42 with `subtitle_language_missing`, 4 with `foreign_release`, 3 disc-range titles that no longer resolve); one disc image became accepted only because the test index gained its Chinese title. Releases that carry a new language code, counting those rejected before for another reason: `audio_language_missing` 126, `subtitle_language_missing` 66, `foreign_release` 28. Accepted and at or above `acquire.min_confidence`: 444 before, 258 after; of the accepted ones that fell below, 45 are `batch_unvouched` and 17 `likely_other_work`. The 44 distinct assumed batches still grabbed without a person are disc releases, apart from two with an anime-style name and no stated source (`[philosophy-raws][Cowboy Bebop]`, `[Animelliure] Cowboy Bebop [Dragster]`).
- **Pinned behaviour that changed on purpose.** A title that names a volume or a disc range (`Disc 1-2`) is not a batch and its range is not an episode range. `MULTi` with named languages gives inferred audio (it was parsed). `Dual` with two or more named languages that are not Japanese is those languages. No existing test had to change; the live test index gained two alternate titles.
- **Tests.** `internal/parse` `TestLanguageRoles`, `TestLanguageWordsStayInTitles`, `TestScript`, `TestStatedEpisodesAndStyle`; `internal/release` `TestLanguageAttributes`; `internal/quality` `TestLanguageRejections`; `internal/indexer` `TestOtherWorkOfTheSameName`; `internal/acquire` `TestOtherWorksAreNotGrabbed`; `internal/app` `TestAnimeYearFromEveryStoredSource`, `TestRemoveAvailableAcquisition`, `TestRemoveKeepsWhatIsStillUsed`, `TestRemoveInFlightAndFailed`, `TestStalledAcquisition`; `cmd/kura` `TestAcquisitionCLI`; the removal route in `internal/api` `TestAcquisitionThroughTheAPI`. The titles in them are real titles from the saved search.
- **Not validated live.** Nothing here ran against a real indexer, backend or media server. The removal's backend calls are the ones the fake Decypharr implements.
- **Weaknesses left.**
  - A lone foreign tag is read as the audio language even where the uploader meant the subtitles (`[Arabic]`, `[PT-BR]`). Such a release is rejected either way under the default profile, with the wrong one of the two codes.
  - A release that states no language is still assumed to be Japanese with unknown subtitles.
  - `batch_unvouched` also holds back genuine anime web batches under scene-style names from groups the profile does not list, such as `Cowboy Bebop (1998) S01 (1080p NF WEB-DL H264 SDR DDP 5.1 Dual - HONE)`. A person can grab them.
  - Single episodes and episode ranges of another work at 1080p or below, without HDR or Atmos, resolve like episodes of the anime.
  - `likely_other_work` and the year guard need the anime's year; with no stored metadata they do nothing, and the first search of an anime only queues the refresh.
  - The stall timeout sees only a progress of 0. A download that stops at 40 %, and a job that is reported complete while its folder never appears, wait until a person removes them.
  - A removed acquisition is `retired`, the state of a replaced one; only the history's cause tells them apart. A state of its own needs a rebuild of the `acquisitions` table.
  - The "Remove" button has no component test; the web suite covers what it shares with the other actions.

### Adding anime and hand-off, added on 2026-12-02

The library had no way to add a show except an AniDB ID typed into the Wanted page, and nothing a person found by hand could reach Decypharr through Kura.

| Problem | Change |
|---|---|
| Adding an anime needed its AniDB ID | `identify.TitleIndex.Search` ranks every title Kura knows (exact, without year or season words, whole-word prefix, every word a word prefix, substring); `App.SearchCatalog` also takes an AniDB ID or address and an AniList address, and with `online=true` asks AniList's search, maps its answers through the datasets and lists what no dataset maps; `GET /catalog/search`, `GET /catalog/{aid}/poster` |
| A new monitor had no metadata or poster until a search ran | `POST /monitors` queues a metadata refresh of the anime when AniList or ani.zip is on |
| The interface had no place to add an anime | `/add`: a search box, results with cover, type, year, episode count and what is already monitored, held or owned elsewhere; "Add" opens the monitor form and can start a search. The Library has an "Add anime" button and a "Waiting" row of monitored anime not yet in the library |
| A release found elsewhere could not be grabbed through Kura | `Engine.Handoff` and `POST /acquisitions/handoff`: one of a magnet, a `.torrent` (base64), an NZB link or an `.nzb` (base64), for a named AniDB anime. The `.torrent` is read for its v1 info hash, name, files and trackers (`acquire.ParseTorrent`); the `.nzb` for its name and files (`acquire.ParseNZB`). The episodes come from the name or from the person; a dry run shows what Kura read, the profile's advisory decision, the backends and warnings. The acquisition is `manual`, and import identifies its files with the anime as context, like any grab |
| A backend received only magnets and URLs | An uploaded file is stored under `<data>/uploads/<sha256>.torrent|.nzb` and sent as the file: a multipart `torrents` field to the qBittorrent API, `mode=addfile` to the SABnzbd API |
| No interface | "Hand over a release" on an anime's page and on the Search page: paste or choose a file, see the dry run, correct the episodes, hand over, land on the acquisition |
| Many anime showed no poster: a poster was shown only when the preferred source's image was cached, and images were queued only by a refresh (monthly for a finished anime). The change of `metadata.source_order` to ani.zip first left ani.zip's posters unqueued while AniList's covers sat in the cache | `library.Meta.PosterURLs` keeps every source's poster in order; `PosterOf`, the anime list and the published `poster` file take the first one cached. `QueueMissingImages` queues, from stored replies only, what the current settings want and nobody queued; the scheduler runs it once per process and after a change of the image settings. A poster refused or failed for good gives way to the next source's. Still one poster download per anime |

- **Tests.** `internal/identify` `TestTitleSearch`; `internal/anilist` `TestSearchCachesEveryRecord`; `internal/api` `TestCatalogSearch`, `TestHandoffThroughTheAPI` (a magnet, a `.torrent` batch and an `.nzb` followed to the library; a renamed release given its episodes; refusals); `internal/library` `TestMergeOrderedDefault` (poster URLs); `internal/app` `TestPosterFallsBackAndFollowsTheOrder`, `TestPosterGivesWayWhenItCannotBeHad`; `internal/acquire` `TestParseTorrent`, `TestParseNZB`, `FuzzParseTorrent` and `FuzzParseNZB` (20 s each, no failure); web `Add.test.tsx` (3) and `features/handoff.test.tsx` (5).
- **Searching the real datasets** (Anime-Lists and Animap, about 17,000 anime) takes about 3 ms a query. The datasets hold one romaji title per anime, so an English title such as "attack on titan" finds nothing until AniList is asked or the anime's metadata is stored.
- **Not validated live.** AniList's `Page.media(search:)` query was written from AniList's schema and tested against the fake only. The hand-off's uploads were tested against the Decypharr fake only; whether Decypharr accepts a multipart `torrents` field and `mode=addfile` as qBittorrent and SABnzbd do is not verified.
- **Weaknesses left.**
  - Uploaded files under `<data>/uploads` are never deleted, and a backup does not hold them: an acquisition restored from a backup that has to be sent again cannot be.
  - What AniList's search answered is remembered in memory for 10 minutes (at most 200 searches); the records themselves go to the SQL cache. A restart forgets the searches.
  - A v2-only torrent is refused: Kura reads only v1 info hashes.
  - An NZB's file names come from the quoted part of each subject; a subject without quotes gives no file name.
  - A hand-off is judged like a search result, but the decision is advisory only: a person's release is never refused by the profile. It is refused when the library already holds the episodes, when no backend takes its protocol, when an acquisition for an episode is under way, and when a reference library owns the anime unless overridden.
  - The nightly image workflow builds linux/amd64 only on a run by request (an input asks for both), and keeps the Go and pnpm cache mounts between runs through `reproducible-containers/buildkit-cache-dance@v3` and `actions/cache`: a deployment took about 11 minutes, about 4 of them the two-platform image with every package compiled from nothing. The speed-up is not measured yet. A run by request replaces the `nightly` tag, so an arm64 host has none until the Monday run.
  - The pass that queues missed images merges the metadata of every anime with stored replies once per server start. Not timed on a large library.
  - ~~The Playwright suite contacts AniList and ani.zip.~~ Fixed on 2026-12-03: `cmd/kura` starts with no metadata services when `KURA_OFFLINE=1` (`TestOfflineSwitch`), `web/e2e/harness.ts` sets it, and the assertion that commit `3953846` loosened is strict again. Playwright run: 9 passed, 5 skipped by the specs' own conditions (as before).

### Air dates and the wanted sweep, added on 2026-12-03

| Problem | Change |
|---|---|
| Unaired episodes were searched again and again; an unknown or stale count wanted nothing | An episode is wanted once it has aired plus `monitor.air_delay_hours` (3). Dates come from stored metadata in `metadata.source_order` (ani.zip `airDateUtc`, AniList `nextAiringEpisode`). The highest episode is the larger of the dataset count and the metadata count. `future` goes by air date. With no dates, behaviour is as before. RSS matches an episode from its air time, without the delay. `App.AiringSchedule`, `monitor.Input` with `Now`, `AirDelay`, `Created` |
| Airing anime refreshed weekly | Daily, or 2 h after the next known episode if sooner, never within 12 h. Only the anime's own records are fetched again. Monitored anime not in the library are included. AniDB's rules are unchanged |
| Searches ran on a timer only | Air-time searches at air plus delay, then 1, 3, 8 and 24 h later, queued by the sweep under the existing `monitor_search:<id>` key |
| No bounded backlog search | `wanted_sweep` every 15 min: 5 monitors, oldest-searched first, 24 h cooldown, per-indexer cap of 60 requests an hour. `App.SearchWanted`, `POST /wanted/search {"kind"}` answers `202 {"job_id", "created"}`. `search.interval_hours` default 6 → 0 |
| Packs were missed for single episodes | A finished anime with 3 or more missing regular episodes gets batch queries first (`indexer.PlanOptions.Only`), then singles for the rest. A pack search that found nothing is not repeated for 168 h |

- **Settings.** `monitor.air_delay_hours` 3, `search.air_search` true, `search.sweep_interval_minutes` 15, `search.sweep_batch` 5, `search.sweep_cooldown_hours` 24, `search.indexer_hourly_cap` 60, `search.pack_min_missing` 3, `search.pack_retry_hours` 168, `search.interval_hours` 0 (was 6).
- **Tests.**
  - `internal/monitor`: `TestWantedByAirDate`, `TestAirSearchAt`.
  - `internal/anilist`: `TestMediaParseAndCache`.
  - `internal/anizip`: `TestParse`.
  - `internal/indexer`: `TestPlan`.
  - `internal/app`: `TestAiringSchedule`, `TestWantedFollowsAirDates`, `TestAiringRefreshCadence`, `TestAiringRefreshAt`, `TestWantedSweep`, `TestAirSearch`, `TestPackFirst`, `TestAcquireSchedules`.
  - `internal/api`: `TestAcquisitionThroughTheAPI`, `TestOpenAPIMatchesRoutes`.
- **Not validated live.** ani.zip's `airDateUtc` was seen once by hand. AniList's `nextAiringEpisode` was written from the schema. Every sweep, air-time search and pack-first behaviour was tested against fakes only.
- **Weaknesses left.**
  - A date-only air date counts from the end of its UTC day, so it can be up to about a day late.
  - AniList's episode numbering is assumed to match AniDB's when there is exactly one link.
  - Undated episodes wait while an earlier dated one has not aired.
  - The per-indexer request count is kept in memory and lost at a restart, and only the sweep holds back for it.
  - An air-time search can be up to one sweep interval late and is not capped.
  - A sweep limited to one kind still updates `last_search_at`, which starts the cooldown for both kinds.
  - Sweep state lives in `last_search_at` and `last_search.pack_search`, not in a table of its own.
  - A manual sweep can overlap a continuation that is still queued; the floor protects each monitor.
  - "Pack found" means the plan chose a release that covers more than one episode.

### Season order by release date, added on 2026-12-03

| Problem | Change |
|---|---|
| Seasons out of release order in Silo, which orders seasons by number only | A plan renumbers a stored show in season order `release` that is out of order, moving links and Season 00 numbers. It does so only while every mount the show's links point at is healthy; it journals the moves, emits `presentation.seasons_reordered` and notifies the show folder (ADR 0026, migration `0020`) |
| A show published before its dates arrived stayed in AniDB ID order | `library.ReleaseDate`: the merged start date (in `metadata.source_order`), refined by the earliest regular episode's air date (a film's release), then the dataset year |
| No way to choose an order | Per-show `manual` order: `PUT/DELETE /presentations/{id}/shows/{show_id}/season-order` (with `dry_run`), `kura presentation season-order`, and the Shows view with drag and drop and arrow buttons, a preview of the link moves, and "Back to release order". Presentation setting `season_order: release\|frozen` (`PATCH /presentations/{id}`) |
| Shows without `<year>` or a full `<premiered>` | `tvshow.nfo` and `season.nfo` dates come from `ReleaseDate`; a show stored without a year gets one from its earliest member |
| A metadata refresh could write sidecars for season numbers not yet stored | It plans against the stored order and queues a publish when `publish.auto` is on |

- **Answers.** Plans carry `reordered_shows` and `order_held`. Shows carry `season_order`, `automatic_order`, `reordered_at` and a `start_date_source` per season. New event `presentation.season_order_changed`. 155 API operations.
- **Tests.**
  - `internal/library`: `TestReleaseDate`, `TestReleaseOrder*` (4), `TestNFODatesForSilosSorts`.
  - `internal/app`: `TestReleaseOrderEndToEnd`, `TestDatesThatArriveLaterReorderAtThePublish`. `TestLayoutActions` and `TestSeasonNumbersAreStable` now run under `frozen`.
  - `internal/api`: `TestFranchiseThroughTheAPI`.
  - `cmd/kura`: `main_test`.
  - web: `shows.test.tsx` (+3), `presentations.test.tsx` (+1).
- **Merge note.** The branch numbered its migration `0024` with placeholders for `0020` to `0023`; at the merge into `review-fixes` it became `0020` and the placeholders were removed.
- **Not validated live.**
  - Silo's season and show ordering and its NFO reading were read in its source at commit `cf67b46d5`.
  - Silo's handling of moved season paths and of their watch state is untested.
  - Whether an NFO `<year>` replaces a year of 0 taken from a folder that has none is not known.
- **Weaknesses left.**
  - Dates that change at a source can reorder a show again.
  - Seasons a person placed by hand before this change are not marked manual, so the first publish after the upgrade puts them in release order.
  - `POST …/renumber` now sets the show back to release order, and placing a season by number makes the show manual.
  - With `publish.auto` off, a renumber waits for the next publish someone runs.
  - A layout preview's show card shows the stored numbers, while the publish plan in the same preview may already include an automatic renumber.

### Sonarr-compatible API, notification services and Sonarr import, added on 2026-12-03

| Problem | Change |
|---|---|
| Request managers (Seerr and the like) speak only Sonarr | `/api/v3` subset of 18 operations (ADR 0027, [sonarr-compat.md](sonarr-compat.md)). A series is a TVDB series, mapped to AniDB anime by the datasets. A request creates one monitor per anime, with origin `sonarr_compat`, mode `sonarr_compat.mode` and the profile named by `qualityProfileId`. Ambiguous or unmapped seasons are reported, never guessed. The ownership guard is respected. Only keys with the new scope `sonarr_compat` are taken (header or `apikey` query); sessions are refused. The API switches off and deletes only the monitors it made |
| Webhooks reached only generic receivers and Discord | Formats for ntfy, Gotify, Pushover, Telegram and Apprise: plain text from named fields, the token and recipient sealed and write-only, one attempt per send under the existing retries and coalescing. Settings → Notifications shows only the chosen service's fields (migration `0021`) |
| Moving from Sonarr meant typing every series again | `kura arr import`, `POST /arr-sources/{id}/import/preview` and `/import`, and Settings → Arr sources. A dry run proposes one row per AniDB anime with a mode, a profile and a status (`new`, `already_monitored`, `owned_elsewhere`, `no_profile`, `unmapped`, `ambiguous`). Apply creates monitors of origin `sonarr_import` for the ticked rows. Sonarr is only read |

- **Tests.**
  - `internal/api`: `TestSonarrCompatAuth`, `TestSonarrCompatRequestFlow`, `TestEpisodeIDRoundTrip`, `TestNotificationServicesThroughTheAPI`, `TestSonarrImport`.
  - `internal/notify`: `TestServicesAgainstFakes`, `TestServiceRefusals`, `TestCheckTarget`, `TestPlain`.
  - `internal/mapping`: `TestSeriesPlacements`.
  - `cmd/kura`: `TestArrImportCLI`.
  - web: `webhooks.test.tsx`, `arr.test.tsx`.
- **Merge note.** The branch numbered its migration `0022`, with placeholders for `0020` and `0021`; at the merge into `review-fixes` it became `0021`.
- **Not validated live.**
  - No Seerr, Overseerr, Jellyseerr, Sonarr, ntfy, Gotify, Pushover, Telegram or Apprise instance was used; every shape was tested against `internal/testfakes`.
  - The `/api/v3` field names come from reading Seerr's public Sonarr client; no code was copied.
- **Weaknesses left.**
  - The facade has no episode titles or air dates, and its queue has no progress.
  - It reports `appName` "Kura", so a client that checks for "Sonarr" refuses it.
  - An API key sent in the query string can reach a proxy's access log.
  - Arr sources cannot be added from the web interface.
  - The import reads Sonarr again on apply, so a row that changed in between is skipped.
  - The facade and the import are only as good as the datasets' TVDB placements.

### Obfuscated usenet releases, added on 2026-12-03

[ADR 0028](adr/0028-obfuscated-usenet-releases.md); rules in [identification.md](identification.md#obfuscated-usenet-releases). Only acquired files (`importer.ImportAcquired`) are affected.

| Change | Tests |
|---|---|
| `grab_coverage`: an acquisition of exactly one video file (by container extension), grabbed for exactly one episode, gives that episode to the file when no name of it gives one; tier `inferred`, `ConfGrab` 0.70; recorded as neutral with `not_applied` when the names give none and a condition fails | `identify` `TestGrabCoverage` (claim, a name without a number, two files, two episodes, nothing grabbed, a conflicting own number, an unmapped own number, not acquired, another anime by title, a match rule, a stricter threshold) |
| The number of video files is stored in `ident_hints` (`grab_files`), so a re-identification reaches the same claim | `importer` `TestImportAcquiredObfuscatedSingleFile` |
| End to end through `stepImport` with a usenet backend | `app` `TestObfuscatedUsenetEpisode` |
| Size match: for an obfuscated file with no name-and-size match, every catalogue file of the anime with its exact byte length (`seadex.Listing.BySize`, regardless of info hash; `extindex.Torrent.BySize` when the acquisition has an info hash), accepted only when no other file of the acquisition has that length and the catalogue's files of that length carry one base name; stored in `ident_hints` with `matched_by: size` | `seadex` `TestEntryAndMarks`, `extindex` `TestManifestEvidenceNeverVerifies`, `importer` `TestImportAcquiredObfuscatedPackBySize` (unique, duplicate size, one-to-many, readable name, readable file of the same size, re-identification) |
| The identifier reads the accepted catalogue name in place of an obfuscated release name (provenance `manifest_name:`); claim `inferred` at `ConfManifestSize` 0.80; an ED2K is recorded as `ed2k_from_index` for the AniDB file lookup | `identify` `TestCatalogueNameBySize`, `TestSizeMatchRecordsTheHash`; `app` `TestObfuscatedUsenetPackBySize` (SeaDex batch, end to end) |

- **Not validated live.** Decypharr's usenet folder and file names were taken from the task description; no obfuscated release was downloaded.
- **Weaknesses.**
  - A release with a sample or an extra beside the episode has two video files and still goes to review; with obfuscated names Kura cannot tell a sample from the episode, and it does not guess by size.
  - Assets imported before this change have no `grab_files` hint and keep their review until a person decides or the acquisition is imported again.
  - The claim rests on the indexer's release title as the search read it. A mislabelled upload is claimed as the episode it says it is, at 0.70, as a file named that way would be.
  - A size match assumes the upload is byte-identical to a listed file. An exact byte length is a strong fingerprint for a video file but not a hash; it is not a content check and gives no more than `inferred`.
  - SeaDex lists no hashes, and the external index is asked only by info hash, which a usenet acquisition does not have. So an obfuscated usenet file matched by size never carries an ED2K and cannot reach `verified` through `anidb_file_lookups`.
  - SeaDex lists only its picks for an anime; a re-upload of any other release finds no size match.
  - A rejected size match (two files or two names of one length) is not recorded anywhere a person can see; the file shows only `no_episode_number`.
  - `extindex.Torrent.BySize` lists the acquisition's own torrent, so a size match there is the same torrent's file under another name; that case (a torrent with obfuscated names) has not been seen.

### Remote storage reliability, added on 2026-12-03

| Problem | Change | Tests |
|---|---|---|
| The mass-removal gate froze the whole plan | It holds back removals only (and the operations that depend on them); the rest is applied, and `publish.removals_refused` is emitted. Converting a presentation still refuses the whole plan | `TestRemoveFractionGate*`, `TestPublishGateHoldsRemovalsOnly` |
| A link could not leave a dead mount | A retarget is gated on its new target only | `TestRetargetOffAnUnhealthyMount` |
| A root that overlapped a presentation was skipped silently | Refused at publish time; creating or changing one through the API answers 422 | `TestPublishRefusesOverlap`, `TestEndToEnd` |
| One `OSFS` was shared by every root, so one hung mount saturated all of them | `fsmeta.Router`: one `OSFS` per storage root (longest prefix wins), rebuilt when roots change | `TestRouterIsolatesAHungMount`, `TestEachRootHasItsOwnFS` |
| A Decypharr link was stat'ed in Kura's namespace before `import.path_map`; a completed job could wait forever | The target is translated before the Stat; `acquire.resolve_timeout_hours` (6) gives up a job that stays unresolvable, with cause `unresolvable` | `TestResolveFolderMapsTargets`, `TestAcquisitionAcrossNamespaces`, `TestResolveDeadline` |
| Stall detection saw only a progress of 0 | Progress unchanged for `acquire.stall_timeout_hours`, at any value; `progress`, `progress_at`, `complete_at` stored | `TestStalledAcquisition` |
| A missing asset blocked its own release from being grabbed again | The same hash is tried first; Decypharr's stale queue entry is forgotten first (audited) | `TestSameReleaseAgain`, `TestSameReleaseFirst` |
| `permanently_removed` was terminal | Checked again every `acquire.removed_recheck_hours` (24): back to `available` when the files return on a healthy mount, to `retired` when other files hold its episodes | `TestPermanentlyRemovedComesBack`, `TestPermanentlyRemovedRetiredWhenReplaced` |
| A partial listing looked like a mass deletion | A brake per root: more than `acquire.missing_brake_percent` (50, and at least 3) missing in one pass re-probes the root, and if it is healthy moves none toward removal (`acquisition.reconcile_braked`) | `TestReconcileBrake` |
| One Stat per file in every health pass, and the wrong signal on rclone | One job list per backend (recorded as evidence only) and one `ReadDir` per acquisition folder; a Stat per file only as the fallback | `TestHealthObservation` |
| Decypharr's broken report led nowhere | After `acquire.broken_grace_hours` (24): ask Decypharr to check the entry, then add the same hash again, then want a replacement that takes over the link once imported. Only `broken` acts (`acquisition.broken_step`) | `TestBrokenReacquire`, `TestEntryHealth` |
| Silo drops a missing item after 24 h, Kura keeps the link 72 h | A confirmed loss queues a search at once; [remote-storage.md](remote-storage.md) advises setting Silo's grace to at least 72 h | `TestPermanentlyRemovedComesBack`, `TestBrokenReacquire` |

- **Merge note.** The branch numbered its migration `0020`; at the merge into `review-fixes` it became `0022`.
- **Not validated live.**
  - Everything in the table.
  - Decypharr's per-entry health routes and reply shapes follow its documentation as cited in the task (v2.7.2, `guides/repair.mdx`); the fake's reply bodies are guesses.
  - Whether a Forget followed by a re-add of the same hash makes Decypharr ask the provider again, and whether its folder names survive that, is not known.
- **Weaknesses left.**
  - The path where the brake's second probe fails is not tested.
  - A loss that persists keeps tripping the brake until a person acts.
  - The broken grace is global, not per backend.
  - The re-add step can repeat a check every grace period while Decypharr reports `repairing` or `unknown`.
  - Kura does not read Silo's `scanner.file_removal_grace`.

### Obfuscated usenet packs, added on 2026-12-03

What, and the rules: [acquisition.md](acquisition.md#usenet-grabs-and-obfuscated-packs). The decision is [ADR 0028](adr/0028-obfuscated-usenet-releases.md).

| Change | Tests |
|---|---|
| `indexer.Client.Download`: the file behind a download link, through the indexer's polite client (rate limit, outbound rule, 16 MiB cap, request counter); no redirect; errors are `*indexer.Error` with no link | `internal/indexer` `TestDownload` |
| `ParseNZB` keeps the files in the NZB's order (`NZBMeta.Posted`, `NZBFile{name, size, index}`) | `internal/acquire` `TestParseNZB`, `TestParseNZBKeepsPostOrder`, `FuzzParseNZB` |
| Obfuscated pack: at least two video files by extension, at least two of them flagged `Obfuscated` by the parser; RAR, 7z and zip sets, par2 and nfo are not | `TestObfuscatedPack` (12 cases) |
| The candidate's indexer row comes from `indexer_id` (`7`, `7:12`); a hand-over has none and goes by link | `TestIndexerRow` |
| The SABnzbd adapter uploads fetched bytes with `addfile` | `TestDecypharrUsenetUpload` |
| A usenet grab fetches the NZB, uploads it, counts one request against `search.indexer_hourly_cap`, stores `nzb_files` in order, records `nzb_uploaded` on the `submitted` transition | `internal/app` `TestUsenetGrabUploadsTheNZB` |
| A failed fetch (here a 404) writes `acquisition.nzb_fetch_failed` and hands the backend the link | `TestUsenetFetchFailureFallsBack` |
| `search.obfuscated_packs` `avoid`, `allow`, `reject`; the last resort with nothing else and after the other candidate's job failed; a person's grab counts as `allow`; one scrambled file is not a pack | `TestObfuscatedPacks` (8 cases) |
| A retry clears `last_resort` | `TestRetryClearsLastResort` |
| No indexer key or download link in any event, log line, `nzb_files` or `last_error` | `assertNoLink` in each of the `internal/app` tests above |

- New outcome state `obfuscated_pack`, causes `obfuscated_pack` and `obfuscated_last_resort`, events `acquisition.nzb_fetch_failed` and `acquisition.last_resort`, columns `acquisitions.nzb_files`, `nzb_obfuscated`, `last_resort` (migration `0023`).
- **Interface.** Settings → General → Searching offers `search.obfuscated_packs` ("Usenet packs with scrambled file names"). `web/src/lib/reasons.ts` has a family `outcome` with `obfuscated_pack` and `obfuscated_last_resort`. On an acquisition's page a candidate passed over shows "scrambled names" with the sentence on focus; a last resort has a "last resort" badge and a sentence under the title; the Facts list how many files the NZB names and whether their video names are scrambled. The file list is shown since the pack assignment change (below). Tests: `reasons.test.ts` (the `outcome` inventory), `acquisitions.test.tsx` ("marks a usenet pack passed over…", "NZB marks"), `Settings.test.tsx` ("offers the obfuscated usenet pack policy…"). Not checked in a browser.
- **Not validated live.** No NZB was fetched from a live indexer or Prowlarr, and no NZB was uploaded to a live Decypharr. Whether Decypharr names an uploaded job as it names one it fetched (Kura adopts a job after a restart by that name) is not known.
- **Weaknesses left.**
  - A Prowlarr indexer set to redirect its downloads, or any link that answers with a redirect, falls back to the link: such releases are never checked.
  - Detection reads names only: an NZB whose subjects quote no file name, or whose scrambled names are shorter than 16 characters or have separators, passes as not obfuscated.
  - A pass-over costs the indexer request, and a last resort fetches the same NZB again; a restart between the fetch and the record fetches again too.
  - The last resort goes back to the best passed-over pack only, once.
  - The uncached backend path fetches the NZB but does not apply the policy (the candidate passed it on the way there).

### Assigning an acquisition's files, added on 2026-12-03

What, and the rules: [identification.md](identification.md#assigning-a-downloads-files-together). The decision about obfuscated packs is [ADR 0028](adr/0028-obfuscated-usenet-releases.md). No migration.

| Change | Tests |
|---|---|
| `GET /acquisitions/{id}/assignment`: the acquisition's video files (current identification, episodes, decided by a person, identified automatically), the covered episodes with stored titles, the anime's other regular and special episodes, and a suggested pairing that the server never applies | `internal/api` `TestAssignmentSuggestion` |
| Suggestion order: files found in `nzb_files` by base name and an exact or encoded size (yEnc: up to 5 per cent and 64 KiB more), in the NZB's order, then the others by name; a same-named entry of an impossible size does not match; a par2 entry is skipped | `TestAssignmentSuggestion` (exact, encoded, impossible size, `nzb_partial`) |
| Files decided by a person or placed automatically leave the suggestion with their episodes unless `include_identified`; unequal counts give no suggestion (`counts_differ`) | `TestAssignmentSuggestion` |
| `POST /acquisitions/{id}/assignment`: refuses a file of another acquisition, a file listed twice, an episode the datasets do not know, one episode for two files; a dry run writes nothing; the submission confirms each file as a manual `confirmed` claim, asks for one auto-publish, survives a re-identification, is `unchanged` when repeated, and reports `replace_decision` | `TestAssignmentSubmit` |
| All the confirms in one transaction: an unknown asset leaves every asset as it was | `internal/importer` `TestConfirmManyIsAllOrNothing` |
| Review list items carry `asset.acquisition_id` and `asset.acquisition_review_files` | `TestReviewItemsNameTheirAcquisition` |
| Interface: "Assign files" dialog (episode select per file, "Fill in suggested order", move up and down swapping episodes, duplicate check, summary, preview then confirm, refusals shown on the file); the button on an acquisition's page (two or more files) and in Review (two or more of the acquisition's files in review); the NZB file list on an acquisition's page; reason family `assignment` | web `assignfiles.test.tsx` (helpers, fill/edit/submit body, re-preview after a move and a refusal on its file, no suggestion), `acquisitions.test.tsx` (`NZBFileList`), `reasons.test.ts`; vitest 308 tests |

- **Not validated live.** No obfuscated pack was downloaded. That an NZB's segment sizes exceed the file by the yEnc overhead and by no more than 5 per cent plus 64 KiB is from the encoding's design (escapes and line breaks), not measured on real NZBs. Whether Decypharr's usenet files keep the names the NZB's subjects quote is not known; when it renames them, nothing matches and the order falls back to names. Nothing was checked in a browser or on a phone; Playwright was not extended.
- **Weaknesses left.**
  - The suggestion assumes a pack is posted in episode order. That is common, not guaranteed; the dialog says to check every pair, and nothing in Kura can check it.
  - Pairing is one file to one regular episode. A pack with a double-length episode, a special among the regular files, or an extra or sample file has unequal counts and gets no suggestion; the person pairs by hand.
  - An acquisition grabbed for episodes of several anime is paired in AniDB ID then number order, which is not likely to be right.
  - A file with no identification row at all counts as in review; this has not been seen.
  - The dialog lists at most 500 other episodes of the anime and only regular and special ones.
  - The publish counter that proves one publish per submission (`Server.assignPublishes`) is a test seam; the job itself is deduplicated by key, so the jobs table cannot show it.

### Folder title and stated season, fixed on 2026-12-05

A second split pack on the owner's installation (25 + 8 episodes and credits of two AniDB anime, files named `[Group] S1 - 01 - Name [...]` in a folder `[Group] Title (Complete) [...]`) had failed as `unresolvable` before the split fix. Retried after the fix, its 39 files imported, and 37 went to review as `unknown_anime` "Group": the file names carry no title, so the parser took the leading bracket for one, and `ParsePath` let the file's "title" win over the folder's.

| Change | Tests |
|---|---|
| `ParsePath`: when the file's title is its leading bracket (`title_leading_bracket`) and a parent folder names the same bracket as its release group, the bracket is the group and the folder's title fills the title (`from_folder` `title`) | `internal/parse` corpus: three path cases, two of them the nearest things it must not read (a folder with another group, a folder named after the bracket) |
| `identify`: with the title found, `S2 - 02` was claimed for the anime the title names (relative reading) over the provider's season 2 reading, which places it in the sequel; the title broke the tie, and so would the search context. `seasonSplit` now stops every tie-breaker when the sets left differ in whether they follow a stated season; the file goes to review (`ambiguous_anime`) | `internal/identify` `TestStatedSeasonAgainstTitle` (five cases; the two review cases fail without the change) |

- Checked with the private datasets: the first season's files identify as episodes of the first anime, its credits as its credits; the second season's episodes go to review (before: unknown anime; with the title fix alone: wrongly the first season's episodes 1 to 8).
- **Weakness left.** A credit with a stated season (`S2 - OP`) is read with the episode kind only, inside the anime the title names, so the second season's opening is claimed as the first anime's `C1`. SeaDex's file list for the first anime, which holds the whole pack, says the same.

### Absolute number before `SxxEyy`, fixed on 2026-12-05

The 112 files of the split pack above were imported and all went to review as `unknown_anime`: their names (`[Group] Title - 049 - S02E24 [...]`) put the absolute number before `SxxEyy`, and the parser read the title as "Title - 049". It already read the opposite order (`S01E03 - 003 - Title`) as an alternate numbering.

| Change | Tests |
|---|---|
| `ruleEpisodeDash`: with an `SxxEyy` primary outside brackets and set off by a dash, a dashed number (or range) of two or more digits directly before it is an alternate episode (`AltEpisodes`), not the end of the title; a one-digit number stays in the title | `internal/parse` corpus: five new cases, among them `Title - 2 - S01E05` (title kept) and `Title - 049 S02E24` (no dash before `SxxEyy`, title kept) |

- Checked with the private datasets and the AniDB title the owner's installation holds (fr official "Yu Yu Hakusho"): the six sample names from S01E01 to S04E18 identify as the right AniDB episodes, `auto`/`inferred` at 0.80 with the search context. The release identification still reads only the `SxxEyy`; the alternate absolute number is not used as a second reading of a release name (it is for a library link).

### Split multi-season packs, fixed on 2026-12-05

A 112-file pack grabbed on the owner's installation stayed "Waiting for files" for over an hour although Decypharr reported it complete. Decypharr runs there without `skip_multi_season` (the setup guide recommends it), so it split the pack into four per-season entries, each with its own symlink folder, and gave the pack's own `content_path` no folder. Kura looked only for that folder, and would have given the release up as `unresolvable` after `acquire.resolve_timeout_hours` (6) and tried the next candidate. The queue only said "Waiting for files" because the reason was kept nowhere until the give-up.

| Change | Tests |
|---|---|
| `qbit.Status` on Decypharr: when the pack is complete, the season parts (IDs `md5("<hash>-<season>")`, seasons 0 to 99) are read with one `torrents/info` and returned as `Status.Parts`; complete only when every part is, failed when one is, progress weighted by size | `internal/acquire` `TestSeasonPartID`; `internal/app` `TestSeasonSplitPack` |
| `stepPoll` resolves the pack's folder, or else every part's folder (`locateAll`, `resolveFolders`); several folders are stored in `acquisitions.content_dirs` (migration `0025`) and the import reads them all | `TestSeasonSplitPack` (fails without the change with the symptom seen live) |
| While a completed job does not resolve, the reason is kept in `last_error` (`SetAcquisitionWaitReason`) and shown by the queue; it is not counted as an error and is cleared by the next transition | `TestSeasonSplitPack` (names the first part's folder, then the second's, `errors` stays 0) |
| `Cancel`, `Forget` and `Remove` on Decypharr also delete the parts' queue entries and folders | `TestSeasonSplitPack` (a forget leaves no entry and no part folder) |
| The Decypharr fake splits a pack given `SplitSeasons` the way the running Decypharr did | — |

- **Seen live, not validated live.** The ID formula comes from Decypharr's source (`generateSeasonHash`, MIT) and matched the four part IDs on the running Decypharr; the parts' `content_path`, `save_path` and states were read from its `torrents/info`. The fixed engine was tested against the fake only; the stuck acquisition on the owner's installation resolves after the next nightly image is deployed, if it is not given up first.
- **Weaknesses left.**
  - Each poll of a completed Decypharr torrent sends a second `torrents/info` with 100 IDs in its query string (about 4 KB). Only the polls between "complete" and "available" do, usually one or two per torrent; a split pack's folders took 20 seconds to appear on the running Decypharr.
  - A part Decypharr has not created yet is not known: if the parts appeared one by one and the first were complete before the rest existed, the pack would resolve with only some of its files (the missing episodes would be wanted again). Decypharr's source makes the parts in one pass (`convertToMultiSeason`), unverified; on the running Decypharr the four parts' sizes added up to the pack's exactly.
  - `CheckManifest` compares the files of all parts with the pack's own manifest; whether Decypharr's `torrents/files` for a split pack lists every file was not checked.
  - ~~The repair-health path keys on the pack's info hash~~: fixed the same day. `brokenIndex.entriesOf` reads the report's entries under the pack's hash and under every season-part ID, so a broken file Decypharr reports under a part's ID makes the acquisition `temporarily_unavailable`, and the entry check asks about the part (`TestSeasonSplitPack`, which fails without it). Whether Decypharr's report names a part by its own ID was not seen live; the fake assumes it, as it stores the part as an entry of its own.

### Requests from Silo, added on 2026-12-05

Silo's requests did not reach Kura: the owner's Silo had one request integration, Seerr, and its "Anime" route pointed at it. Kura's own `request_router.v1` plugin is Phase 3. Silo's official Sonarr plugin (`silo.requests.arr` v0.1.13, installed there) can reach Kura's Sonarr-compatible API instead, once Kura answers what it asks (ADR 0030).

| Change | Tests |
|---|---|
| `system/status` says `appName: "Sonarr"`, `instanceName: "Kura"`; the plugin refuses any other app name | `internal/api` `TestSonarrCompatAuth` |
| `/api/v5/` answers 404 (it served the web interface with 200); the plugin reads `/api/v5/settings/metadata` to tell v4 from v5 | `TestSonarrCompatAuth` |
| `GET /api/v3/queue/details?seriesId=`; `GET /api/v3/config/downloadclient` (`autoRedownloadFailed: true`) | `TestSonarrCompatRequestFlow`, `TestSonarrCompatAuth` |
| `SeasonSearch` | `TestSonarrCompatRequestFlow` |

- **Not validated against a running Silo.** The shapes are from the plugin's source. The queue of one series is tested only empty.
- **Seen live on 2026-12-06** (below): requests reach Kura and are fulfilled, but Silo never marks a season request complete while the show's NFO carries no TMDB ID (ID mode `none`, the default): it accepts the plugin's completion only when its own library holds the series under the request's TMDB ID. On the owner's choice the four requested shows were set to ID mode `tmdb` (`PUT /presentations/{id}/shows/{show_id}/show-id`) and published; Silo's targeted scan re-read the NFO but kept the old identity (a scan merges an NFO's text, not its IDs, while the stored ID stands), and its manual metadata refresh (`POST /api/v2/admin/items/{content_id}/refresh-metadata`) moved each item to `series-tmdb-N`. Silo's next request reconcile marked all four completed. Shows set to `tmdb` are matched by TMDB in Silo.
- **Weaknesses.** A request is "completed" when Kura's per-season `statistics` count a file for every episode; the count is every regular episode the datasets place in the season, aired or not, so for an airing anime the request stays "downloading" until the season ends. A request for a TVDB season the datasets do not place fails with `400` (`unmapped`), which Silo shows as a failed request.

### Decypharr integration hardened, 2026-12-05

A review of the Decypharr integration after the split-pack fix, against Decypharr v2.7.2's source and what the running Decypharr on the owner's installation did, found eleven weaknesses. Eight are fixed; three are recorded below. The Decypharr fake now does what the running one did where the first fake was kinder.

| Weakness | Change | Tests |
|---|---|---|
| An add of a hash another manager (Sonarr, Radarr, a person) holds in its own category is answered "already there"; Kura recorded the job as its own, so a stall, a removal or a re-grab could cancel or delete it | `heldElsewhere` asks for the hash before a torrent add; an entry in another category is read, never added, and the acquisition is `external`; `locate` looks under that category | `internal/app` `TestHeldInAnotherCategory` |
| The error count ran over an acquisition's life and counted backend outages: a Decypharr restart or a long outage failed every acquisition it held with `too_many_errors` | A transition that is not a failure and a new candidate reset `errors`; `ErrUnavailable` and `ErrBusy` are not counted while the backend holds the job, and are shown as the reason | `TestOutageWaits`; `TestErrorsAreBounded` (the count still bounds errors of one step) |
| A `502 provider_error` (and a SABnzbd add that added nothing, HTTP 500 with `status: false` on Decypharr) was retried until `too_many_errors` failed the acquisition with candidates untried | `ErrRefused`; after `RefusedAttempts` (3) the release is blocklisted for `acquire.not_cached_block_hours` and the next candidate tried | `TestRefusedMovesOn`; `internal/acquire` `TestDecypharrTorrent`, `TestDecypharrUsenet` |
| A failed entry stayed in Kura's category; a retry or a later grab of the same hash was answered "already there" and failed at once. The reason (`last_error`, only in the REST listing) was never read | `forgetStale` forgets a failed entry of the hash in Kura's category, audited; `qbit.Status` reads `last_error` through `cleanBackendText` | `TestFailedEntryIsForgotten`; `TestBackendText` |
| One "job not found" gave the job up: Decypharr lists nothing just after a start, and `sab.Status` asked the history before the queue, so a job moving between them looked gone | `gone_at` (migration `0026`); `job_gone` only after 10 minutes of such answers; `sab.Status` asks the queue first | `TestGoneNeedsConfirmation`; `TestDecypharrUsenet` (a download in the queue, then in the history) |
| Any 404 on an add was a cache miss on Decypharr, and a 2xx other than 200 or a redirect gave an empty job ID | Only the code `torrent_not_cached` is a cache miss; any status but 200 is an error | `TestDecypharrTorrent` (404, 502, 202 and 302 without a code) |
| Files that stopped resolving between the poll and the import waited for ever with no reason | `importWait`: the reason is shown; `unresolvable` after the resolve deadline, without a blocklist entry | `TestImportWaitsWithReason` |
| A removal after a cancel answered 500 and left the content (seen live on acquisition 8): the cancel deleted the queue entry, and the queue delete route fails without one | `Remove` uses `DELETE /api/browse/torrents/{hash}` when the queue entry is gone; a person's removal of an unfinished job no longer cancels it first when the removal will delete the content | `TestRemoveWithoutQueueEntry`; `TestRemoveInFlightAndFailed` (now without a cancel) |

- **Not validated live.** Every change was tested against the fake only. The 500 of the queue delete route was seen live; the library route, the `last_error` field and the SABnzbd add's 500 were read in v2.7.2's source and not called on a running Decypharr. Whether `DELETE /api/browse/torrents/{hash}` removes the provider torrent of a job that never finished is unknown; Kura no longer relies on it for that case.
- **Weaknesses left.**
  - `folder_naming` (`original_no_ext` on the owner's installation) names Decypharr's mount folder after the torrent's original name. Two torrents with the same name share a folder, and a Kura symlink can end up pointing at the other torrent's file of the same name. Not detected. Decypharr's own symlink folder name has the same collision (`<category>/<name>`).
  - A backend marked `uncached` that answers "not cached" or refuses the release fails the acquisition (`uncached_backend_refused`) instead of trying the next candidate. Kept, because it means the instance is misconfigured, and a person should see it.
  - A SABnzbd `addurl` sends the indexer's download URL, key and all, in the query string of the request to Decypharr, and Kura's own API key for it is in every query string (`apikey=`). Decypharr may log both. Kura uploads the NZB it fetched instead whenever it can (`addfile`), which leaves only the backend key.
  - A release another manager has only in Decypharr's library (its queue entry deleted, its links kept by that manager) is not seen by `heldElsewhere`: Kura adds it, Decypharr asks the provider, and the entry is Kura's from then on. A removal by Kura would then delete content the other manager's links use. Decypharr's library listing (`/api/browse/__all__`) could tell, but its names are not hashes; not done.
  - A stalled job is still cancelled with `torrents/delete`, which leaves the provider torrent on the account (ADR 0013: removal is off by default). With `acquire.remove_replaced` off this is deliberate; on a debrid account that counts active torrents it uses a slot until the provider drops it.
  - `heldElsewhere` costs one more `torrents/info` (and, for a completed entry, the season-part query) per torrent add.
  - The grace for a job the backend does not list (10 minutes) and the number of refusals (3) are not settings.

### First Silo requests, and sequels named "Season 2", 2026-12-06

The owner requested Vinland Saga (seasons 1 and 2), Dororo, Grimgar and Berserk (1997) in Silo. Each request reached Kura through the "Anime" route and became a monitor (`origin` `sonarr_compat`) within a second; season 1 of Vinland Saga was grabbed (the SeaDex best), cached at Decypharr, imported with all 28 files identified, and published within 45 seconds. Season 2 (aid 16426) found 2 candidates and none acceptable.

| Cause | Change | Tests |
|---|---|---|
| The planner searched only the AniDB title, "Vinland Saga Season 2"; releases are named "Vinland Saga S2" or "S02", and the index matches every word. SeaDex's best, `[Foxtrot] Vinland Saga S2 [BD 1080p FLAC]`, was never returned | `indexer.SeasonStem`; a main title ending in its season is also searched as `Stem S2` and `Stem S02` after the titles | `internal/indexer` `TestPlanSeasonTitle`, `TestSeasonStem` |
| `S2 - 01` under the title "Vinland Saga" resolved to `ambiguous_anime` even in a search for season 2's anime (755 results of the season 1 search), and a grabbed SeaDex pack would have sent every file to review: `seasonSplit` (2026-12-05) stopped the search context and the catalogue as well as the titles | `seasonFollowers`: on a split, a hint (manifest, search context) may keep only the readings that follow the stated season | `internal/identify` `TestStatedSeasonHints` (six cases; the two that settle fail without the change), `TestStatedSeasonAgainstTitle` unchanged |

| A credit with a stated season (`S2 - NCOP 01`) was read with the episode kind only, inside the anime the title names; SeaDex's own file list for the second anime did not change it. The weakness recorded on 2026-12-05 | The kind reading records `season` and `season_anime` (the anime holding the season's first episode, `seasonAnime`), adds that anime as a candidate, and follows the season there; every tie-breaker, the title ones included, may only keep followers on a split | `TestStatedSeasonCredits` (the two season 2 cases fail without the change); private `TestRealLibrary` and `TestRealManifest` counts unchanged |

- **Run live** on the deployed build (`321509d`): an interactive batch search for aid 16426 sent `Vinland Saga Season 2`, `Vinland Saga S2`, `Vinland Saga S02`, …; 1,513 of 2,462 results resolved to 16426, and the plan chose `[Foxtrot] Vinland Saga S2 [BD 1080p FLAC] [Dual Audio]` (SeaDex best), grabbed as acquisition 26. Its 24 episodes were identified through the SeaDex file list (0.90); `06.5` and `18.5` went to review (`unmapped_numbering`) and were confirmed by hand as specials S1 and S2 (AniDB air dates); the four `S2 - NCOP/NCED` files were claimed as aid 13945's credits, which the credit change above corrects.
- The monitor's own pack search (before the deploy) found nothing, so the monitor would have searched single episodes only for `acquire.pack_retry`; the batch was grabbed from an interactive search instead.
- **Weaknesses left.** A sequel whose AniDB title names it otherwise ("Arslan Senki (2015): Fuujin Ranbu") is searched only by that title. A release named "Title S2 - 01" grabbed for the first season's anime (a franchise batch) still goes to review, as before.

### Match rules keep to a stated season, fixed on 2026-12-06

On the owner's installation, confirming the first season 2 file of the WBDP Arslan pack with "Remember for this release folder" stored an `assign_anime` rule for the whole folder. The pack names its files `[WBDP] S1 - 01 …` and `[WBDP] S2 - 01 …` side by side, so the rerun put season 1 episodes 1–8 and both OP/ED pairs into *Fuujin Ranbu*, and episodes 9–25 into review (`unmapped_numbering`). Deleting the rule restored them; the season 2 files went back to review.

| Change | Tests |
|---|---|
| `match_rules.season` (migration `0027`, -1 for every file; part of the unique key). A rule remembered by `POST /identifications/{id}/confirm` takes the one season the file's release name states; the folder assignment (`POST /identifications/bulk`) stays unscoped | `internal/api` `TestRememberedRuleKeepsToItsSeason` (fails without the change); `TestRememberedRuleTakesEffectAtOnce` (no season stated: `season` null) |
| `identify.Rule.HasSeason`/`Season`: a rule with a season skips a file whose name states another season; a file that states none, or a range that holds it, is covered | `internal/identify` `TestRuleKeepsToItsSeason` |
| `GET /match-rules` returns `season`; the rules list shows "season N only"; the hints of "Remember for this release folder" say so | `TestRememberedRuleKeepsToItsSeason`; the rules list has no web test (typecheck and the existing vitest suite pass) |

- **Deployed and repaired on the owner's installation.** After the fix, the season 2 rule was made again by confirming `S2 - 02` with remember: season 1 stayed *Arslan Senki*, and season 2 with its OP and ED went to *Fuujin Ranbu*. The episodes 3–8 the rerun matched were not linked: the confirm's own publish was running when the rerun asked for one, and the request was merged into it (below).
- **A publish request merged into a running publish was lost.** `Store.EnqueueWith` returned the active job of a key, queued or running. A running publish had already planned, so the change behind the request waited for the next publish. `EnqueueOptions.FollowRunning` (used by `EnqueuePublish` only) queues one follow-up job, `publish:<id>:follow-up`, instead; `pubLocks` keeps the two apart. Test: `internal/store` `TestEnqueueFollowRunning`. Other kinds keep merging into a running job; a scan or rerun asked for while one runs may miss a change the same way, not seen so far.
- **Weaknesses left.** A rule made before the change covers every file of its folder. A pack folder whose file names state no season but whose subfolders do (`Season 1/01.mkv`) is not affected: there each season is its own release folder. A rule remembered from a file that states season 2 still covers a file in the folder that states no season at all, which in a pack of named seasons is usually an extra.

### Verifying candidates in Review, added on 2026-12-10

The owner could not tell from the Review page which candidate was right, and asked for AniDB links and for more than two choices. The number of candidates was never limited: a candidate is a distinct reading some evidence gives, and `anidb_disagrees` has two by its nature.

- `GET /identifications/{id}/candidates` without `q` also answers with `refs` (title, air date, length, AniDB episode ID, `in_library`, `title_in_name`), `anime` (type, year, episode count, cached poster) and `suggestions` (`internal/api/reviewhelp.go`). All of it is read from what is stored; nothing is sent.
- A suggestion is an episode of the same franchise (stored relations, or one TVDB series in the datasets) no evidence names: one whose title is in the file's name, the written number in another anime, or an anime's only episode. At most six. It is not evidence, is never applied by the server, and has no number key in the interface. None is made for an anime whose episode counts the datasets do not know.
- The anime a title match or an ID tag names are now among the anime offered for assignment: the endpoint read the wrong key of the evidence.
- `metadataForTies` now asks the metadata sources about the candidates of every review (still at most 20 a run, each once), not only of ties, except library anime, which refresh anyway. Only the files of ties are identified again.
- Interface: the candidate cards, "Other possibilities", the episode titles in "Assign manually", and the links to AniDB (`web/src/lib/anidb.ts`), which only a person's browser follows.

Tests: api `TestSuggestEpisodes`, `TestTitleInName`, `TestEvidenceAnime`, `TestReviewHelpThroughTheAPI`; app `TestMetadataForReviewCandidates`; web `ReviewWorkspace.test.tsx`. Looked at in Chromium with made-up candidates, not on a running installation.

### Animap as the primary mapping source, added on 2026-12-08

[ADR 0033](adr/0033-animap-primary-mapping-source.md), amending 0003.

| Change | Tests |
|---|---|
| `mapping.DefaultAuthority`: Animap first on `anidb-tvdb-ep`, `anidb-movie` and `anidb-entry`; Anime-Lists keeps `anidb-tmdb-ep` and `absolute`. Within a range a stated placement or absence beats a default-only placement, which beats a yielding absence (Anime-Lists `-0`, an Animap list absence past `last`); then rank | `internal/mapping` `TestMergeAuthority` (default table, stated beats default either way round, a table with Anime-Lists first), `TestMergeConfidence` and the resolver tests updated to the new winners |
| A disagreeing source whose every row repeats a winning row (Anime-Lists naming one of the movies Animap lists) gets a conflict per winning row it lacks; before, the range was marked `conflict` with no conflict row | `TestMergeConfidence` (Kizumonogatari) |
| `ParseAnimap` applies Animap's reading rule: an unnamed episode within the kind's `last` is absent; past `last` on a row with `episodes_listed` it is absent with `NoteAnimapUnlisted` (open-ended at the end), and gives way to any placement without a conflict; a run without `tvdb` on a row without `tvdb_id` is absent. Before, all of these were unknown | `TestParseAnimapReadingRule` (written first and failing on the old parser), `TestMergeAnimapAbsences`, `TestToProvider` |
| `datasets.Source.SHA256Sidecar` (Animap): `<URL>.sha256` is fetched after a `200`; a mismatching download is recorded as rejected and not stored; an unusable sidecar is `ErrSidecar` and imports nothing | `internal/datasets` `TestUpdateChecksumSidecar` (match, mismatch, 404, garbage, short, oversized, new release, 304 without sidecar, import from a file) |
| Animap first in `datasets.Sources` (merge order); `datasets_update` and `kura datasets update` try every source before failing | Existing job and command tests; run by hand against the live sources (below) |
| Interface text: Mapping → Conflicts, Settings → Mapping datasets, the dataset status card; OpenAPI descriptions of `/mapping/conflicts` and `/datasets/update` | `web` typecheck and unit tests |

- **Scheduled updates already existed** and were checked: `datasets.update_interval_hours`, default 24, 0 disables; the scheduler evaluates it at start-up and every 30 seconds, and starts an update when the newest `datasets_update` job is at least that old. Each update sends `If-None-Match`, and a failure keeps the last good import. Nothing was added.
- **On the real files** (Animap v2026.12.07, Anime-Lists of the same day): 2,148 conflicts (2,020 TVDB, 128 TMDB movies); Animap wins 1,937 TVDB and all 128 movie ranges, Anime-Lists 83 (its stated row against an Animap default). The old table gave Anime-Lists 1,784 TVDB and all 128 movie ranges. Per AniDB episode, against the old code: 688 TVDB ranges (9,536 episodes) now land elsewhere, 150 ranges (426 episodes) now land nowhere, 42 movie ranges (83 episodes) name Animap's list of movies, and 8,689 ranges within the compared numbers changed from unknown to absent. Examples: One Piece (69) regular 590 was S16E12, now S00E39; Kimi ga Nozomu Eien: Next Season (5470) regular 1-2 were S02E01-02, now S00E11-12; The Animatrix (517) regular 1 was S01E01, now S01E09; Koyomimonogatari (11827) is unchanged (both say S00E21-32), now with Animap as the first source.
- **Live run** (2026-12-08, by hand, temporary data directory): `kura datasets update` activated Animap (sidecar matched) and Anime-Lists; a second run answered `not_modified` for both.
- **Weaknesses.** The merged index holds 184,000 segments instead of 87,000 and about 95 MB of heap instead of 62 MB, nearly all of it open-ended "AniDB lists no such episode" absences per kind. A film TMDB lists in parts now resolves as ambiguous at TMDB (Kizumonogatari and 41 other ranges). A stepped Anime-Lists row (`3:1`, `1:4`) is still never split, so where Animap wins part of it the whole row stays beside Animap's (Lupin Sansei: Goodbye Partner, regular 1, is listed twice at S00E46). The release behind Animap's `latest` can change between the file and its sidecar; that update is then rejected and the next one fetches both again. The sigstore signature is not checked. An installation that upgrades keeps its identifications until the next activated import queues the identify rerun.

### New shows wait for relations, added on 2026-12-07

On 2026-12-06 the Yu Yu Hakusho film (AniDB 753) was imported and published before any source had read its relations, so it became a show of its own; the refresh that tied it to the series came later, and a stored show is never moved. It was moved by hand on the owner's installation (`PUT /presentations/{id}/seasons/{anime_id}` into the series' show as season 2); Silo kept its old item for the film with the file missing. [ADR 0032](adr/0032-new-shows-wait-for-relations.md).

| Change | Tests |
|---|---|
| `library.Anime.Pending`, `AddedAt`; the planner starts no show for a group whose anime are all pending and lists them in `Report.Deferred` (`deferred_new_shows` in a plan, listed by the publish preview) | `internal/library` `TestPendingAnimeWaitsForAShow` (all pending, one known, a stored show, an anime alone) |
| `app.markPending` (no `metadata_state` row, or no `anidb_anime` row when only AniDB is asked; within `publish.new_show_wait_minutes`, default 60); `followDeferred`: event `publish.new_show_deferred`, a metadata refresh that publishes the presentation when it ends, a publish at the end of the wait | `internal/app` `TestNewShowWaitsForRelations` (Shiro and Zoku arrive together: nothing published, the refresh and its publish make one show of two seasons; the capped publish is queued an hour out), `TestWaitEndsAndTheShowIsFlagged`, `TestNoWait` |
| `SeasonView.franchise_show_id`, `franchise_show`: a season, not placed by a person, in a show that does not hold the first-released anime of its franchise; the Shows page shows it with "Move to <show>…", the place dialog preset to that show | `TestWaitEndsAndTheShowIsFlagged` (after the wait two shows, the refresh flags Zoku's, `PlaceSeason` clears it); web `shows.test.tsx` "flags a season whose franchise is in another show…", `presentations.test.tsx` "lists the new anime that wait for their relations" |

- Season numbers, folders and file names of stored shows are unchanged; an anime that joins a stored show is published at once.
- **Weaknesses.** A new franchise appears up to the wait later when its sources are slow or down. When the refresh job itself fails (not a source: a source's failure still writes the state row), the refresh and the publish it queues can follow each other until the wait ends. The flag compares with the show holding the first-released anime, so a franchise a person split on purpose without placing the seasons by hand is flagged.

### TMDB layout guard and TMDB season numbers in requests, added on 2026-12-06

Read in Silo's source after the change above: a TMDB-matched show is numbered by TMDB, and each file goes to the episode of TMDB's season and number in its name (`internal/catalog/episode_file_link.go`); a number TMDB lacks becomes a placeholder episode (`SynthesizeFallbackEpisodes`). A Kura show is one season per AniDB anime, so a split cour, one anime over several TMDB seasons, or a film at a season number TMDB uses would show files as the wrong episodes. Silo's request plugin passes Silo's TMDB season numbers to Kura as Sonarr's, untranslated (`silo-plugins-requests-arr` `internal/arr/sonarr.go`). [ADR 0031](adr/0031-requested-shows-carry-tmdb.md) points 3, 6 and 7.

| Change | Tests |
|---|---|
| `mapping.Index.TMDBSeasonExact` (every regular episode in one TMDB season under its own number, alone) and `TMDBSeriesSeasons`; `library.Anime.TMDBSeason`, `TMDBPlaced`, `TMDBSeasons`, filled by `libraryInputsFor`; `library.TMDBLayoutProblem` | `internal/mapping` `TestTMDBSeasonExact`, `TestTMDBSeriesSeasons`; `internal/library` `TestTMDBLayoutProblem` (ten cases) |
| `requestedShowIDModes` sets `tmdb` only when `TMDBLayoutProblem` is empty; `ShowView.tmdb_layout_problem` (API, shown on the Shows page); `tmdbLayoutWarnings` emits `presentation.show_tmdb_layout_mismatch` when a new season joins a show in mode `tmdb` out of TMDB's layout, and changes nothing | `internal/api` `TestRequestedShowTakesTMDB` (four cases: Bakemonogatari takes `tmdb` 46195; Naruto, absolute at TMDB, does not and reports the problem). The warning has no end-to-end test: the fixtures have no franchise that gains a season out of TMDB's layout; its check is `TMDBLayoutProblem` |
| `app.SeriesOfRequest` adds the layout of the series' one TMDB series; `Resolve` reads each number in both (agree or TMDB lacks it: TVDB's; TVDB lacks it: TMDB's, `tmdb_season`; different anime: none, `ambiguous`); `Holders` keeps both readings' anime on a change of seasons; `TMDBOnlySeasons` are listed by the facade with statistics from TMDB placements (`compatEpisode.statsOnly`, not in `/api/v3/episode`). The Sonarr import keeps `SeriesOfTVDB` | `internal/app` `TestResolveReadsTMDBNumbers` (eight cases and the TMDB-only seasons); `TestSonarrCompatRequestFlow` and `TestSonarrImport` unchanged. The facade's listing of TMDB-only seasons has no end-to-end test: the fixtures have no series whose layouts differ |

- Nothing changes folders, season numbers, file names or episode numbering: the guard decides only the ID in `tvshow.nfo`, and the reading only which anime are monitored.
- **Run on the owner's installation** after deploy (`ba59e2a`), over its 13 shows. No problem for the four shows set to `tmdb` by hand (Vinland Saga, Dororo, Grimgar, Berserk), Arslan, Cowboy Bebop, Kill la Kill, Failure Frame and the Yu Yu Hakusho film. Reported: InuYasha, Naruto and Yu Yu Hakusho (one AniDB anime over several TMDB seasons), and Black Clover (its season 2, a film, is not TMDB's season 2). None of those is in mode `tmdb`.
- **Weaknesses.** Season 00 is not compared: Kura numbers it its own way (`SeasonZeroNumber`), so in a show in mode `tmdb` Silo may show Kura's `S00E01` as TMDB's special 1, a different episode. A season the two layouts read differently is no longer requested automatically; Silo shows such a request as failed when every season is ambiguous. TMDB's episode counts are the datasets' placements, not TMDB's own records.

### Requested shows carry their TMDB series, added on 2026-12-06

Silo marks a season request complete only when its library holds the series under the request's TMDB ID, and a scan keeps an identity Silo already holds when the NFO names another; the four shows of 2026-12-06 needed the mode set by hand and Silo's manual metadata refresh (above, and [ADR 0031](adr/0031-requested-shows-carry-tmdb.md)).

| Change | Tests |
|---|---|
| `requestedShowIDModes`: the publish that stores a new show gives it show ID mode `tmdb` when one of its anime has a monitor of origin `sonarr_compat`, before the re-plan that writes its first `tvshow.nfo` and before synthetic IDs are assigned. `TMDBShowID`'s refusals leave it following the presentation (logged). Setting `sonarr_compat.show_id_mode` (`tmdb` default, `inherit`) | `internal/api` `TestRequestedShowTakesTMDB` (three cases; "requested" fails without the change) |

- **Not seen live** for a show created this way; the deployed shows of 2026-12-06 were changed by hand.
- **Weaknesses.** A requested anime that joins a show already published (a new season) leaves the show's mode alone, and Silo keeps such a request "queued" unless the show is `tmdb` already. A monitor made by a person that a request later finds (`exists`) keeps its empty origin, so its new show follows the presentation.

### Artwork, added on 2026-12-05

| Change | Tests |
|---|---|
| A publish that creates or retargets episode links queues the images of those anime from stored replies (`queueLinkedImages`) and starts `metadata_images`; before, a still was queued only for episodes the library held at the last refresh, and the refresh is not due when a file of an anime with fresh metadata arrives | `internal/app` `TestLaterEpisodeGetsItsStill` (fails without the change) |
| ani.zip's `Clearlogo` is merged as `Meta.LogoURL` (per field, in `metadata.source_order`), queued as kind `logo`, and published as `clearlogo.<ext>` beside `tvshow.nfo` in both modes | `TestLaterEpisodeGetsItsStill`; `TestMetadataEndToEnd` (a logo on an `http` URL is refused and not published) |
| `internal/tmdb`: `GET /3/tv/{id}` with a bearer read access token or an `api_key`; 30-day cache, 12-hour floor, 404 cached, 401 not cached, the old reply with the error when TMDB is down; tolerant parser that keeps only one-segment `.jpg`/`.jpeg`/`.png` image paths | `internal/tmdb` `TestParse`, `TestImageURL`, `TestGetCachesAndAuthenticates`, `TestGetNotFoundUnauthorizedDisabled`, `FuzzParse` (10 s, no failure) |
| `mapping.Index.TMDBSeason`: the TMDB series and season of an anime's first regular episode in aired order, whether another anime's regular episodes share it; nothing for season 0, two placements, a film or an absolute numbering | `internal/mapping` `TestTMDBSeason` |
| The `tmdb` setting (`enabled`, sealed `api_key`), `GET`/`PUT /settings/tmdb` (`api_key_set`, `clear_api_key`), `kura settings set/unset tmdb.api_key`; sealed by the start-up pass and cleared by `ResetSecrets`; a key that starts to apply queues a library metadata refresh | `internal/api` `TestTMDBSettings`; `internal/app` `TestTMDBSeasonPosters` (stored sealed, listed as a secret, unset; the posters arrive with nothing due) |
| The refresh asks TMDB after AniList (`SourceRefresh.TMDB`); TMDB's facts are merged after every other source; the image job downloads the `w780` posters; mode `franchise` publishes the anime's TMDB season poster in `Season NN` and the specials poster in `Season 00`, falling back to the covers; mode `anidb` writes season posters from TMDB only; `SeasonPosterOf` follows the same rule; `prune` deletes replies older than 180 days (migration `0024`) | `TestTMDBSeasonPosters` (nothing sent without a key; a season without a TMDB poster keeps its cover); `internal/library` `TestSeasonPostersFromTMDB` (both modes, `Season 00`) |
| Settings → Metadata: "Season posters from TMDB" card (switch, write-only key, clear, attribution) | web `metadata.test.tsx` "TMDBSettingsCard"; vitest 309 tests |

- **Silo, from its source** (`silo-server` commit `cf67b46d5`, read, not run): a scan re-reads an episode's `-thumb` and `.nfo` when their name, size or modification time change, without the media file changing (`internal/metadata/local_sidecar.go`), as long as the series is matched, the NFO provider is in the library's chain, and `metadata.cache_images` is on; a new `-thumb` also triggers a realtime folder scan. An episode without a still is shown with the series backdrop. `logo` and `clearlogo` in the series folder are the series logo (`internal/metadata/nfo/images.go`). So the missing stills were Kura's; whether the owner's Silo then shows them was not observed.
- **Not validated live.** The TMDB client was never run against TMDB; its fake was written from TMDB's API reference (`research.md`, "TMDB"). Whether TMDB's records of anime series carry season posters as often as hoped was not checked. Nothing was published to a running Silo, and the settings card was not checked in a browser.
- **Weaknesses left.**
  - Only ani.zip supplies a logo; a show it has none for gets none.
  - A franchise whose members the datasets do not place at TMDB, or place in one shared TMDB season (two cours in one season), keeps the covers.
  - Season 00 takes the specials poster of the first member's series only.
  - The synthetic datasets map no special, so the app test checks Season 00 through `SeasonPosterOf`; the folder itself is checked by the planner's test.
  - TMDB's terms ask for the TMDB logo with the attribution; only the sentence is shown. The six-month rule is applied to the stored replies, not to posters already downloaded.

### Calendar, queue, history and bulk actions, added on 2026-12-03

| Problem | Change |
|---|---|
| Activity showed every acquisition, with no queue view or bulk actions | Activity opens on a queue (in flight and stuck) with live progress, size, ETA, time in state, the current candidate and a reason when stuck; `POST /acquisitions/bulk` retries, cancels, blocklists or removes many at once |
| Wanted made one request per monitor | `GET /wanted` is one paged list with counts per monitor. "Search all" calls `POST /wanted/search` (air-date session) |
| No view of upcoming episodes | `/calendar` with agenda, week and month views; `GET /calendar`, and `GET /calendar.ics` for a calendar application, which takes a key with the new scope `read:calendar` in `?api_key=` |
| An anime's page had no history and no quality information | History tab (`GET /anime/{id}/history`: acquisition history and events); per file the group, source, score, whether it meets the cutoff, and an "upgrade wanted" badge |
| The library could not be filtered by monitor, profile, type or airing, nor changed in bulk | Filters on `GET /anime`; select mode with `POST /monitors/bulk` |
| A wrong automatic identification could only be fixed from Review | "Re-identify" on each file and in the Why drawer; the evidence to be recorded is shown before the confirm; a confirm queues a publish when `publish.auto` is on (Review's confirm too) |
| A folder Kura did not acquire could not be imported | Import page: `GET /storage/roots/{id}/browse`, `POST …/import/preview`, `POST …/import`. It browses without following links (`Lstat`, or only `ReadDir` on a reference root), previews, lets a person correct the anime and episode per file, leaves ambiguous files out until a person decides, imports with manual identifications, then publishes. Reference roots are listed only (409) |

- **Tests.**
  - `internal/api`: `TestQueueThroughTheAPI`, `TestStuckOf`, `TestWantedThroughTheAPI`, `TestCalendarThroughTheAPI`, `TestFoldICS`, `TestScopedKeyRouteTable`, `TestAnimeHistoryAndQuality`, `TestLibraryFiltersAndBulkMonitors`, `TestReidentifyFromTheAnimePage`, `TestManualImport`, `TestManualImportThroughTheAPI`.
  - `internal/app`: `TestAcquisitionProgress`.
  - web: vitest, 243 tests after the merge.
- **Merge notes.**
  - The calendar's query key (`?api_key=`, `Route.QueryKey`) and the Sonarr-compatible API's (`?apikey=`, `Route.SonarrCompat`) are both read by `authenticate`. OpenAPI has two query-key schemes, `apiKeyQuery` and `calendarKeyQuery`.
  - The manual import resolves links through `import.path_map` (`App.TargetMapper`), like the acquisition engine since the remote-storage session.
  - The queue falls back to the progress the engine stores for its stall clock (migration `0022`) when the acquisition was not polled since start-up; that fallback has no test of its own.
  - "Search all" now calls the real route instead of a cast path.
- **Not verified.** Nothing was checked in a browser or against a live service, and Playwright was not run on these screens.
- **Weaknesses left.**
  - Size and ETA in the queue are in memory and lost at a restart; only the fraction is stored.
  - `air_time` is always null, because no stored source gives a time of day.
  - A file imported by hand from a mount is marked `unreferenced` by the next library scan. The manual decision still wins when one file per episode is published.
  - The import preview applies the release-folder consensus only among the files of the previewed folder.
  - The manual import publishes every presentation even when `publish.auto` is off, unless "Publish afterwards" is unticked.
  - Quality for an unmonitored anime is scored against the default profile without SeaDex.

### Interface polish B, added on 2026-12-03

| Problem | Change |
|---|---|
| About 3 of the reason codes had a sentence; the rest showed as humanised codes | `web/src/lib/reasons.ts`: a label and a sentence for every identification, search-resolution, rejection, flag, indexer-failure, stuck and blocklist code; used by Review, the Why drawer, search, the queue and the blocklist |
| Tier, confidence and provenance were raw in the Why drawer | "Inferred from names and mappings — 87 % sure" first; raw status, tier and confidence as secondary detail; evidence kind, origin and reading method in words (`lib/identification.ts`) |
| Terms were never defined | `lib/glossary.ts` (15 terms) and `ui/Term` |
| Meaning sat in `title=` | `Tooltip` reachable by hover, focus and tap, with `aria-describedby` and Escape, rendered in a portal; `Badge help`; converted in Review, why, search, acquisitions, queue, AnimeDetail, Library, Wanted, Import, Ownership |
| Search showed rejection codes and could not hide them; it had no resolution or source, one spinner and one scope | Rejections in words on each row, "Hide rejected", Resolution and Source columns, a progress card naming the indexers asked, a scope select (`POST /search` `only`: `batch` or `episodes`), "Already have", "In flight" (`in_flight` flag), "SeaDex best" |
| Blocklist Remove ran on one click | A confirmation dialog |
| The anime page showed raw scores and bare states | "good enough" or "below cutoff" with the score in the explanation; states and badges explained |

- **Tests.**
  - `internal/acquire`: `TestInFlightFlag`.
  - `internal/api`: `TestAcquisitionThroughTheAPI` (batch-only search, unknown scope refused).
  - web: 272 vitest tests after the merge, including `ui/Tooltip.test.tsx`, `lib/reasons.test.ts`, `features/why.test.tsx`, `routes/Search.test.tsx`.
- **Checked in a browser.** Playwright passed 4 of 4 journeys on the synthetic seed and 3 of 3 screenshot specs; the search, review and anime-page screenshots were looked at. Not checked: the real seed, a screen reader, a touch device, a tooltip opened by hand.
- **Weaknesses left.**
  - The search scope is not kept in the URL.
  - There is no progress per indexer from the API.
  - Server verdict and summary strings still contain codes.
  - Date and truncation `title=`s, and the settings screens, are unchanged.
  - Library-card badges cannot be tapped, because a card is one link.
  - Transition causes are only humanised codes.
  - Bulk Cancel in the queue has no confirmation.

### Interface polish A, added on 2026-12-03

| Problem | Change |
|---|---|
| Eight top-level pages, eight on the phone bar, no search, no shortcuts | Top level: Dashboard, Library, Calendar, Wanted, Activity, Review, Settings. Add anime, Import, Mapping, Ownership and System are under "More". On a phone: four pages and a More sheet. A search box covers the library, then the catalogue for adding. Shortcuts `/`, `g` + d/l/c/w/a/r/s and `?`; nothing fires in a field or a dialog, and `?` yields to a page that answers it |
| Setup asked for the indexer, backend and monitor last, as optional; the dashboard prompted only for storage | Steps: datasets, storage, indexer, backend, presentation, scan, monitor, media server, each marked required, for automatic downloads, or optional. "Only manage the library I have" drops the three download steps. The dashboard prompts while one is missing (`GET /dashboard` `setup`); "Use library only" hides the prompt (stored in the browser) |
| The dashboard showed remote I/O, a proof rather than something to act on | Moved to the System page. The dashboard shows Needs attention, review, the queue, wanted counts (`GET /wanted`), what airs this week (`GET /calendar`) and library counts |
| Seventeen settings tabs in one strip; General listed dotted keys; SeaDex was inside Quality profiles; Arr sources could not be added in the web | Five groups (a sidebar on desktop, a list on phones), every old address kept. `/settings/seadex`. General is grouped by area with plain names and the key as secondary text. "Add Sonarr instance" uses `POST /arr-sources` |
| No view of scheduled work | `/system`: tasks with last and next run and Run now (`GET /system/tasks`, `POST /system/tasks/{key}/run`, built from `App.Schedules` and the newest job per dedupe key, nothing stored), health of every connection with Test buttons, remote I/O, version |
| Job Cancel acted on one click | A confirmation dialog |

- **Tests.**
  - `internal/api`: `TestSystemTasksThroughTheAPI`, `TestDashboardSetupCounts`.
  - web: `AppShell.test.tsx`, `System.test.tsx`, `Dashboard.test.tsx`, `Welcome.test.tsx`, `Activity.jobs.test.tsx`, additions to `Settings.test.tsx` and `arr.test.tsx`. 296 vitest tests on the merged branch.
- **Checked in a browser.** Headless Chromium only. On the merged `review-fixes` branch Playwright passed 9 and skipped 5 by the specs' own conditions, as before. The branch's screenshots of the dashboard, System, Settings (sidebar and phone list), General, search and the More sheet were looked at. No screen reader or other browser was used, and Run now and the health tests were not pressed against a running server.
- **Weaknesses left.**
  - On Review, `?` shows Review's own help; the global list is then only on the sidebar's `?` button.
  - Backends keep no running health, so the System page shows enabled or disabled until Test is pressed.
  - Run now on a task that is switched off is allowed only for the dataset update, backup, library scan and reference listing.
  - The task catalogue (`internal/app/systemtasks.go`) and the setting names (`web/src/features/settingsCatalog.ts`) are written by hand; an unknown kind or key appears under its raw name.
  - The library-only choice is per browser.
  - The entry chunk is 433 kB (135 kB gzip), up from 123 kB on 2026-11-30.

### Back-end gaps closed on 2026-11-30

A second session on 2026-11-30 worked through a list of known gaps. The API contract rule for it was: routes and optional response fields may be added, nothing existing is renamed, removed or changed in meaning, because the web interface was being written against the document at the same time. One reason code did change meaning by design, see the first row.

| Area | What changed | Tests |
|---|---|---|
| Identification: wrong link against wrong identity | Evidence is grouped by origin (each library link, the release name). When the release name and at least one link agree and only library links dissent, the claim is applied at 0.90 with reason `source_link_conflict` and each dissenting link is a source finding (`asset_source_findings`, kind `wrong_link`). A lone wrong link is still a `positional_conflict` review. `no_anime_candidate` is now split: a name with a title that nothing knows is `unknown_anime`. | `internal/identify` `TestIdentify`, `TestWrongLinkFindingNamesTheLink`, `TestRealLibrary`; `internal/importer` `TestImportIdentifiesAndIsIdempotent`, `TestDanglingLinkAndRemovedLink`; `internal/api` `TestSourceFindings` |
| Identification: candidate-title tie-breaker | A tie between anime can be broken by a dataset title of one candidate that equals the release title or its subtitle. It does not break the reference library's one tie: the datasets do not hold the title needed (see [identification.md](identification.md#title-tie-breakers)). | `TestIdentify` (two cases) |
| Identification: implausible ranges | `size_plausibility`: more than three regular episodes claimed at under `identify.min_bytes_per_episode` (default 15,000,000) each goes to review as `implausible_range`. | `TestIdentify` (five cases); `cmd/kura` `TestRealManifest` |
| Match rules and re-identification | `GET /match-rules`, `DELETE /match-rules/{id}`, `POST /identifications/rerun`. A confirm or bulk confirm with `remember` queues a rerun of the release folder. A manual decision is re-checked inside the write transaction and never replaced. | `internal/api` `TestRememberedRuleTakesEffectAtOnce`, `TestRerunDedupeKey`; `internal/importer` `TestScopedRerun`, `TestStaleSessionNeverReplacesAManualDecision` |
| Accounts | `POST /auth/password`; password rules (length, username deny-list); a one-time setup token for first-run setup from anywhere but loopback; a `Host` allow-list (`--allowed-host`, 421). | `internal/api` `TestChangePassword`, `TestPasswordRules`, `TestSetupToken`, `TestHostPolicy`, `TestHostAllowList`; `cmd/kura` `TestServe`, `TestSetupTokenFile`, `TestAllowedHosts` |
| Housekeeping | A daily `prune` job on `retention.jobs_days` (30) and `retention.events_days` (90); events are deleted only through a retention mark that the append-only trigger honours. The command line's `import` and the server's scans are one job kind with one dedupe key per root. The media-server notifier's pending batch is a job row created at publish time. | `internal/store` `TestEventRetention`, `TestPruneJobs`, `TestEnqueueMerge`; `internal/api` `TestRetention`, `TestPendingNotificationSurvivesRestart`; `internal/importer` `TestRunsAsDedupedJob`; `internal/app` `TestSchedules` |
| Provisional identity | Confirm a file as episodes of an anime the datasets do not know; publish it; promote it to an AniDB anime later without the tree moving. | `internal/importer` `TestProvisionalAnime`; `internal/library` `TestProvisionalAnime`; `internal/api` `TestProvisionalAnimeFlow` |

Not done from that list, or done with a limit:

- The reference library's `ambiguous_anime` file is still in review in the tests. Since 2026-12-01 the title index uses stored AniList, ani.zip and AniDB titles and Kura fetches metadata for the candidates of such a tie; no test has that metadata for this file, and the live service was not asked.
- With sizes, the reference library has 1,108 applied and 6 in review, not the 1,109 and 5 that item 1 alone gives: the sixth is the 294 MB, 26-episode file that item 2 exists for.
- Notification persistence has a residual window: the job row is written when the publish returns, not inside the publisher's transactions.
- ~~A retried notify job still remembers accepted directories only in memory.~~ Fixed on 2026-12-14: they are recorded in the job's row.
- ~~`io_counters` rows are not pruned.~~ Fixed on 2026-12-14: retention folds them.
- `remember` and bulk confirm have no provisional form. Merging a provisional anime into an existing row is not implemented.
- Two tests assumed that `web/dist` holds no build (`internal/api` `TestRequestHandling`, `cmd/kura` `TestServe`). They now accept either the placeholder or a built entry page, because the tree they run in may hold a build.

The schema in `internal/store/migrations/` is described in [data-model.md](data-model.md). The constants of the decision rule are quoted in [identification.md](identification.md). Both documents were written from code that was still changing: re-check them.

## Outstanding tasks, in order

### To finish Phase 1

Statuses below marked "not re-checked" were not examined in the 2026-11-30 server session; read the package tests before relying on them.

1. Vertical slice from the command line (`datasets update` → `import` → `publish --dry-run` → `publish`): **done**, covered by `cmd/kura` `TestSmoke`.
2. An `AssertNoContentReads` test in every package that touches the filesystem: **done** for every package, including `app`, `api`, `worker`, `mediaserver`, `mediaserver/silo`, `cmd/kura`, `api` (the OpenAPI embed) and `web`.
3. End-to-end test on `MemFS` with zero content reads: **done** twice, from the command line (`TestSmoke`) and through HTTP (`internal/api` `TestEndToEnd`).
4. A committed synthetic fixture for the library-versus-release disagreement: **done** (the `S01E03` link to file 103 in the importer, command-line and API tests).
5. Restart-recovery test on the SQLite-backed journal: **done** for one crash point (`internal/api` `TestRestartRecovery`: a crash between a link's journal begin and its commit, then a restart). Not done: a crash at every step boundary on the SQLite journal, and any crash during an import.
6. A mapping override and a manual identification survive a dataset refresh: **done**. Manual identifications survive a re-identification (tested), and since 2026-12-14 `internal/datasets` `TestImportFileActivateRejectLoad` activates a newer file after an override is stored and finds the override still applied.
7. Reject a bad dataset import and keep the last good one: **done**, re-checked on 2026-12-08 (`TestImportFileActivateRejectLoad`, `TestUpdateOverHTTPS`, `TestUpdateChecksumSidecar`), and run once against the live sources.
8. Review queue: list by reason, show evidence, confirm, reject, ignore, bulk confirm and save a match rule are **done through the API**, and so are listing and deleting match rules and re-running identification for a scope. The command line has list and confirm only.
9. Sidecar writing beyond `tvshow.nfo`, and a source for the metadata: **done on fakes** since 2026-11-30 (`season.nfo`, episode `.nfo`, an optional poster, from AniDB's HTTP API). It needs an operator-registered AniDB client and has not been run against AniDB or checked in a running Silo.
10. CI: build, vet, test, race, the content-read lint. **Done**: `.github/workflows/ci.yml` runs on pull requests and, called in full, before every nightly and release build; both of those publish images (v0.2.1 by a dispatched release run after two failed tag runs; see "Release workflow" at the top). The same steps run locally in `scripts/check.sh`.
11. REST API with OpenAPI, SSE from the `events` table, authentication: **done**. Request bodies are validated by hand in each handler, not against the OpenAPI schema.
12. Web interface: **a first version exists** since 2026-11-30 under `web/`; see "Web interface" at the end of this document for what it covers, what was verified and what the API does not yet give it. The API it needs exists; the routes and fields added on 2026-11-30 are listed in `internal/api/README.md`.
13. Performance run at 1,000 anime and 50,000 assets, recorded in [testing.md](testing.md#store-size-and-route-timings): **done** on a synthetic library, for the import, the plan, the database size and 24 API routes. A real library of that size, a real mount and a real disk for the published tree are not measured.

Smaller follow-ups from the server work, in rough order of value:

- Run the server against a real library, read-only, and against a disposable Silo. The Host allow-list, the setup token and the CSRF rule have met no browser and no real reverse proxy yet.
- More than one user, API-key scopes (the Silo plugin key must be separate from an administrator's).
- Run the AniDB clients once with a registered client, and correct what differs (question I13). Until then every AniDB feature is tested on fakes only.
- Edit and disable match rules; a provisional form of `remember` and of bulk confirm; merge of a provisional anime into an existing row.

### Phase 2 onward

See [ROADMAP.md](../ROADMAP.md). The first Phase 2 task is to run the test plan in [silo-integration.md](silo-integration.md#test-plan-against-a-real-silo) against a disposable Silo, because several design choices rest on unverified Silo behaviour.

## Known bugs and weaknesses

No bug tracker exists yet. These are the limitations documented in the package READMEs.

### `internal/parse`

The README lists no open defects. Structural limits:

- It reports numbers as written. Whether a number is absolute or seasonal is decided later; a parse alone identifies nothing.
- Weak keywords are context-dependent, so a word that can be both a title word and a tag can still be misread in an unusual position. Each such case found becomes a corpus entry.
- Episodes, version, CRC and flags never come from a folder name, by design. A batch whose files carry no numbers yields none.
- The corpus is 346 cases. Naming styles not represented in it are untested.

### `internal/mapping`

- No default is emitted for AniDB specials without a row. They appear only when Animap is merged.
- TMDB TV placements are mostly copies of the TVDB ones, marked `default`. Nothing checks them against TMDB.
- Reading several `tmdbid` or `imdbid` values by position is a convention, not something the file states. It conflicts with Animap.
- `<before>` (where a special sits in watch order), `<supplemental-info>` and names beyond the main title are not read.
- Anime-Lists has no episode counts, so its defaults are open ended. The tail rule needs `Last` from Animap.
- Derived absolute numbers count provider episodes per season from mapped segments only. A season with unmapped episodes, a gap in season numbers, or a series spread over several AniDB entries of unknown length yields no answer.
- Franchise-wide absolute numbering across separate series (Boruto 1 as 721) is not attempted.
- `FromProvider` reports each matching segment separately. Two rows of one anime that reach the same provider episode from different AniDB kinds are two matches.
- Stepped rows (other than `1:1`) are not split by `Merge` or by overrides; they take the worst confidence of their episodes.
- MAL entry segments are copied from the AniList entry only when it has exactly one MAL ID.
- The offline database, Fribb, AniBridge and ani.zip have no parser. `Merge` already ranks them by name.
- `pin` overrides, shadow hashes and override review states are not modelled.
- `TgtEnd = 0` means open, so a closed run that ends at provider episode 0 cannot be told from an open one.
- The two datasets disagree on 2,051 ranges in the 2026-11-30 files and on 2,148 in the 2026-12-07 files. Each is a place where identification is penalised or sent to review. Since 2026-12-08 Animap wins all but 83 of them (ADR 0033).
- The parse allocates about 938 MB in total for about 15 MB of files, and leaves 192 MB reachable while both parsed datasets, the merge and the index are held (`TestRealDatasets`, private files only, which bounds that at 300 MB after a collection since 2026-12-14; before, it read the heap in use and failed once in a full parallel run at 314 MB).

### `internal/fsmeta`

- The source lint is syntactic and per package. It does not follow calls into other packages, does not see `cgo`, `mmap`, raw `syscall.Syscall` or third-party file APIs, and treats a shadowed package name as the package.
- `Stat` follows symlinks, so a `Stat` on a link into a hung mount blocks until the timeout.
- A timed-out call leaves a goroutine and an OS thread blocked until the kernel answers. `MaxInFlight` caps them; it does not free them.
- `MountProbe` lists the root and a sentinel directory in full: one large `getdents` sequence on a mount with a very large root.
- The mountpoint test compares device IDs. A root that is a plain subdirectory of a mount reports `empty` unless `AllowSameDevice` is set.
- `PathMap` is lexical. It does not resolve symlinks.

### `internal/publish`

- It does not check whether a target exists or is readable. That is the caller's job, with `MountProbe`.
- Sidecar content on disk is not re-read. A file edited to the same size is not noticed.
- One process may run `Apply` or `Recover` on a root at a time. Nothing enforces it.
- Between the pre-check and the `rename` of a move or a sidecar, another process could create the destination; `rename` would replace it.
- `Apply` commits before the directory fsync, so a power loss can leave the manifest ahead of the disk. Such entries appear as drifted and need `RepairDrift`.
- `Recover` neither redoes nor undoes. A failed operation reappears in the next plan.
- After a crash, up to two journal batches less one operation can be pending (511 at the default of 256), not one. `Recover` judges each by what is on disk.
- A link op begun ahead whose mount turns out not to be healthy is skipped by `Apply`; if the process dies before the discard, `Recover` commits it when the link is already as wanted, which `Apply` would also have done once the mount was healthy.
- The benchmark figure is from tmpfs.

### `internal/app`, `internal/worker`

- The pending batch of media-server notifications is a job row, written when the publish returns. A crash between the publisher's last commit and that insert loses the batch (a re-run publish then finds nothing to report).
- When a running server's worker leases a scan the command line just queued, `kura import` reports the job ID and exits with an error instead of printing the report.
- `kura publish` and `kura presentation convert` queue the media-server scan and send nothing: with no `kura serve` running on the data directory the request waits for the next start. `kura library rebuild` queues none.
- A notify job whose save of an accepted directory fails (for another reason than a lost lease) goes on, and its next attempt may send that directory a second time.
- An automatic publish (`publish.auto`) publishes every presentation, not only those a change affects.
- `io_counters` rows are folded into one row per root by the `prune` job once they are older than `retention.jobs_days` and their job is gone. With that setting at 0 nothing is folded: a scheduled scan every 15 minutes then adds 96 rows per root per day for good.
- Retention keeps the newest job of each recurring key (one row per schedule) whatever its age.
- An event-stream client that reconnects with a `Last-Event-ID` older than the retained log is told so (`stream.gap`, since 2026-12-14) but cannot get the events back: it has to read its state again.
- An asset first seen while its mount was down has no size, so the size check cannot judge it until a scan with the mount up reads the size; that scan identifies it again.
- A handler that ignores its context cannot be stopped; at the shutdown deadline it is abandoned and the process exits around it.
- A cancelled running job is noticed within about two seconds, not at once.

### Acquisition (`internal/acquire`, `indexer`, `quality`, `seadex`, `extindex`, `monitor`)

The list under "Acquisition engine added on 2026-11-30" is the list. The ones most likely to bite first:

- **One live search (2026-12-01), no live grab.** See "First live search, 2026-12-01" for what it showed and what is left.
- `acquisitions.candidates` held download URLs in clear; since 2026-12-01 the magnet and the download URL of every candidate are sealed. `guid` and `info_url` are not.
- A search that finds only releases the cache does not hold ends in a `failed` acquisition and a blocklist entry per release for 6 hours; the next scheduled search plans without them.
- The health pass stats every file of every imported acquisition once an hour on the mount.
- `acquisition_sweep` writes one job row a minute while an acquisition is active; retention removes them after `retention.jobs_days`.
- Usenet grabs fetch their NZB first (since 2026-12-03); an indexer that redirects its downloads is never checked for obfuscated packs. See "Obfuscated usenet packs, added on 2026-12-03".
- The Decypharr weaknesses left after the review of 2026-12-05 (folder-name collisions, keys in query strings, a release another manager has only in Decypharr's library) are listed under "Decypharr integration hardened, 2026-12-05".

### `internal/mediaserver`

- **Not validated against a live Silo.** The request shape comes from reading Silo's source.
- Kura retries a scan request although Silo documents the operation as non-retryable. The reasoning is in the package README and is not measured.
- A removed show folder is reported as its parent, which for a show is the whole library root: Silo then runs a full library scan. Whether a subtree scan of the vanished folder would be accepted instead has not been tried.
- No TLS options. A Silo behind a private CA needs that CA in the system trust store, and the distroless image has none to add to.
- `network.allow_private=false` also blocks a media server on the same host or LAN. It exists for setups where the media server is reached by a public name.

### `internal/api`

- The web interface exercises it from headless Chromium in the Playwright suite, including the CSRF rule with the browser's own `Sec-Fetch-Site` header. No other browser has been tried.
- The OpenAPI document is checked for routes and, since 2026-12-01, for the `required` fields of six schemas (`Anime`, `EpisodeAvailability`, `Identification`, `Acquisition`, `Candidate`, `Plan`). Types and every other schema can still drift from the answers without a test failing.
- One administrator, created by first-run setup. Until setup is done, anyone on the machine itself, or anyone with the setup token, can create that account.
- The Host check is off unless `--allowed-host` is given (ADR 0025); with it, every IP address literal is accepted when the server listens on a wildcard address, and names must be configured.
- A password change does not revoke API keys. Any non-empty password is accepted (ADR 0025).
- Login rate limits are in memory and reset at restart.
- The anime list and the dashboard compute episode totals in memory from every anime row on each request: about 55 ms and 83 ms at 1,000 anime and 50,000 files. The anime detail reads the one anime since 2026-12-01 (about 10 ms).
- The dashboard and the storage-root health endpoints probe mounts on each request; a hung mount delays them by the filesystem timeout.
- `episodes_expected` is the datasets' count. For an anime whose count the datasets have not caught up with, an episode above it is in `episodes_have` and, since 2026-12-14, no longer lowers `episodes_missing`; nothing says that the count is stale.
- Confirm writes the decision, the percent ranges and the remembered rule in one transaction since 2026-12-14, and then queues the folder's re-identification as a job. A provisional confirm still writes its percent ranges in a second transaction.
- Deleting a match rule answers `204` without the ID of the re-identification job it queued.

### Project-wide

- The ED2K-from-index path that the `verified` tier depends on exists since 2026-11-30 and is untested against any live service: not the index, not AniDB.
- The season 0 number ranges for non-regular AniDB kinds are a proposal, not validated in Silo.
- A provisional anime that turns out to be an existing entry cannot be merged yet: promotion refuses an AniDB ID that another row has.
- Publishing a provisional anime is an exception to "one show folder per AniDB anime" that [data-model.md](data-model.md#provisional-identities) already described ("a provisional identity never blocks import or publishing"); ADR 0006 does not mention it. If that rule is read strictly, this needs a line there or an ADR.
- The one `ambiguous_anime` file of the reference library cannot be decided from dataset titles (checked 2026-11-30). The path that fetches the candidates' own titles exists since 2026-12-01 and has not met the live service.
- Stored secrets are encrypted with a key that, by default, is in the same directory as the database.
- Decypharr's repair report is read as the research describes it; its real shape is unverified.

## Unresolved architectural questions

The full list, with owners, is in [research.md](research.md#unresolved-questions). The ones that can change the design:

| Question | Why it matters |
|---|---|
| Where do AniDB titles, episode titles and air dates come from for sidecars? (I4, I5) Since 2026-11-30: AniDB's HTTP API, per anime, with a client the operator registers. The questions about the title dump and the licence stand. | The title dump may not be downloadable automatically, AniDB needs a registered client, and the unofficial mirrors have no terms. Phase 1 can publish with dataset titles only. |
| Does an NFO-only show with no provider ID reach a stable state in Silo? (S1) | The whole metadata plan assumes it does. |
| Should the one AniDB entry that matches TVDB season 1 carry a TVDB tag? (S4) | It would give deterministic Silo IDs and request presence for those shows, at the risk of merges. Since 2026-12-01 a show can carry a synthetic IMDb ID or its first member's TMDB series by an explicit mode (ADR 0022); a TVDB ID is still never written. |
| What does Silo do with an already-scanned show whose `tvshow.nfo` gains an ID? | Read in the source: renamed in place, episodes and watch state kept (`docs/silo-integration.md`, "Markers and the show ID"). Not tried. It decides whether `synthetic_imdb` can be switched on for a library that has watch state. |
| How does Silo present a film as a one-episode show, multi-episode files and large season 0 numbers? (S9, S11) | Decides the naming contract. |
| Will upstream accept a "defer probe" flag, and do unprobed rows display correctly? (S8) | Without it, Silo reads part of every new file. |
| Will AniDB register a hashless client? (I1) | Without it, the `verified` tier needs an unofficial mirror or does not exist. The client is built; the question has not been asked. |
| A source for franchise-wide absolute numbering (M4) | Needed to place releases numbered across sequels. |
| Release identity on usenet (A10) | Needed for deduplication, blocklisting and reference counting. |
| Reference-counting schema and crash safety | Decision made (ADR 0010); design not written. |
| What the audit trail must keep | Retention exists (`0005_events_retention.sql`) and deletes every kind of event alike after `retention.events_days`. Whether some kinds (manual decisions, account events) must outlive the rest is undecided. |

## External limitations

Things Kura cannot fix from its side.

| Limitation | Source |
|---|---|
| Silo hashes and probes every new or changed file; no switch or plugin hook avoids it. | `research/silo.md`, section 2 |
| Silo has no AniDB identity. Deterministic IDs, requests and watch sync use TMDB, TVDB and IMDb only. | sections 4 and 7 |
| Silo takes episode numbers from file names and offers alternative orders only for TVDB and TMDB. | section 6 |
| Silo's image cache refuses private addresses for plugin artwork. | section 6 |
| Silo's walk has no timeout; a hung mount may stall a scan (unverified). | section 3 |
| Silo will not support `.strm` or URL media. | section 8 |
| AniDB has no lookup by size, CRC, MD5 or SHA-1; it needs a registered client, a user account and slow request rates. | `research/anidb-identification.md`, section 1 |
| The original AnimeTosho is frozen; its successor has no terms and one operator. | section 2 |
| `files.ani.zip` and `api.ani.zip` are unofficial, with no terms. | sections 2.6 and 7 |
| Anime-Lists has no licence. Animap and the offline-database continuation are young, single-maintainer projects. Courmap was offline. | `research/mappings-and-parsing.md`, section 2 |
| No trustworthy source for AniDB↔TMDB TV episodes. | section 1 |
| Decypharr has no HTTP cache check, no reference counting and no file selection; its manifest has basenames only; `rmdir` in its mount deletes provider content. | `research/acquisition-and-storage.md`, sections 1 to 5 |
| Real-Debrid and AllDebrid document no instant-availability check. | section 7 |
| NZBDav is unmaintained. | section 6 |
| SeaDex is keyed by AniList ID and publishes no terms. | `research/mappings-and-parsing.md`, section 4 |

## Test results known so far

| Test | Result | How known |
|---|---|---|
| `go test` on `parse`, `mapping`, `fsmeta`, `publish` | Pass | Run on 2026-11-30 while writing these documents |
| Parser golden corpus | 346 cases, all passing | Counted in `corpus.json`; test run |
| Mapping round trip over the real datasets | 33,399 episodes | Reported by the lead |
| Mapping parse, merge and index of the real files | About 0.8 s, about 150 MB live heap | `internal/mapping/README.md` |
| Publisher crash injection | Recovery at every step boundary | Reported by the lead |
| Publisher benchmark | 50,000 links in 1.6 s on tmpfs | Reported by the lead |
| First real-library import (about 1,100 files, Sonarr-managed) | 17 library-versus-release disagreements, each a Sonarr mis-import | Reported by the lead; reproducible only with the private files under `local/` |
| Reference library, identification only (`internal/identify` `TestRealLibrary`) | 1,114 files: 1,109 applied (1,096 at 0.95, 13 at 0.90), 5 in review (4 `positional_conflict`, 1 `ambiguous_anime`), 13 `wrong_link` findings | Run on 2026-11-30 with the private files; skipped without them |
| Reference library, full flow with sizes (`cmd/kura` `TestRealManifest`) | 1,108 applied (1,095 at 0.95, 13 at 0.90), 6 in review (the 5 above and 1 `implausible_range`), 13 open findings, 1,108 links in 6 shows, zero content opens, second run a no-op | Run on 2026-11-30 with the private files; skipped without them |
| `gofmt -l`, `go vet ./...` | Clean | Run on 2026-11-30 after the acquisition session |
| `go test ./...` | Pass, 23 packages with tests | Run on 2026-11-30 after the acquisition session |
| `go test ./... -race` | Pass; the long importer performance test is skipped under the race detector | Run on 2026-11-30 after the acquisition session |
| Acquisition end to end on fakes (`internal/app` `TestAcquisitionEndToEnd`) | Monitor, wanted (4 episodes), search (4 candidates: 2 accepted, a Russian dub pack rejected, another season off target), the v2 release tried first and not cached, fallback to the next candidate, available, imported with info hash and exact size, identified at 0.80, published, the media server told; then a Blu-ray batch that SeaDex lists as best: 4 links, episode 3 retargeted at the same path, the old acquisition retired, no destructive backend call, the mount tree equal to what the backend put there, zero content opens | Run on 2026-11-30 |
| The same over HTTP with the worker (`internal/api` `TestAcquisitionThroughTheAPI`) | All 45 routes exercised; no secret in any response, in the log or in the event log | Run on 2026-11-30 |
| Restart at every step (`TestRestartAtEveryStep`) | 24 cases (12 points, first grab and upgrade): each converges on the uninterrupted result, with no transition recorded twice and one asset per file | Run on 2026-11-30 |
| Duplicate grabs (`TestDuplicateGrabPrevention`) | Four concurrent searches of one monitor, an RSS sync and a direct grab create nothing while an acquisition is in flight | Run on 2026-11-30 |
| Reference library after the identify change (`TestRealLibrary`, `TestRealManifest`) | Unchanged counts | Run on 2026-11-30 with the private files |
| API end to end (`internal/api` `TestEndToEnd`) | Setup, login, CSRF, roots, scan, dashboard, review with both candidates, confirm with a remembered rule, rule applied on the next scan, plan, publish, links on disk, Silo fake called with exactly the changed directories, second publish a no-op with no notification, zero content access on `MemFS` | Run on 2026-11-30 |
| Auth (`TestEveryRouteNeedsAuth`, `TestLoginRateLimit`, `TestSessionExpiryAndLogout`, `TestAPIKeys`) | 108 non-public routes (100 before the AniDB session, 55 before the acquisition session) refuse a missing, bad or forged credential; rate limit, idle and absolute expiry, key revocation behave as documented | Run on 2026-11-30 |
| SSE (`TestEventStream`, `TestSlowStreamIsDropped`) | Delivery, heartbeat, resume after `Last-Event-ID`, an unread stream is dropped | Run on 2026-11-30 |
| Worker (`internal/worker`) | Lease expiry and takeover, stale completion rejected, backoff, permanent failure, cancel, graceful and overdue shutdown, scheduler dedupe | Run on 2026-11-30 |
| Restart recovery (`TestRestartRecovery`) | Crash between journal begin and commit, restart, journal settled, next publish converges with no operation left. Since 2026-12-14 the crash leaves a batch pending, and recovery records exactly the pending links that are on disk | Run on 2026-11-30; again on 2026-12-14 |
| OpenAPI parity (`TestOpenAPIMatchesRoutes`) | 113 routes, 113 documented operations (105 before the AniDB session, 60 before the acquisition session), every `$ref` resolves | Run on 2026-11-30 after the AniDB session |
| AniDB on fakes (`internal/anidb`, and `internal/app`, `internal/api`, `internal/identify`, `internal/library`, `internal/indexer` as listed under "AniDB integration added on 2026-11-30") | Pass. The limiter tests run on a fake clock: six requests take exactly 20 fake seconds; a ban stops a channel for 24 fake hours across a restart of the clients | Run on 2026-11-30 |
| `gofmt -l`, `go vet ./...`, `go test ./...`, `go test ./... -race` after the AniDB session | Clean; pass, 24 packages with tests | Run on 2026-11-30 |
| Source findings, rules and rerun, accounts, retention, durable notifications, provisional anime | See the table under "Back-end gaps closed on 2026-11-30" | Run on 2026-11-30 |
| Docker image | Builds; container reports healthy; answers `/api/v1/health`; exits 0 on `SIGTERM`; 26.5 MB; `linux/amd64` only | Built and run once on 2026-11-30 |
| CLI against a real FUSE mount, read-only (static binary, state in a scratch directory, nothing published) | 2,284 links walked (the reference anime library plus about 1,160 non-anime links under the same parent), 2,271 files, 1.32 s. Anime results equal the manifest run: 1,108 applied, 6 in review, 13 `wrong_link` findings. Every non-anime file was refused as `unknown_anime`. 244 `readdir`, 2,284 `readlink`, 2,274 `stat`; zero content opens, zero bytes read; no errors or timeouts; mount probe healthy | Run by the lead on 2026-12-01 UTC |
| `kura serve` deployed beside a real stack (container, read-only view of the mount, its own library folder) | Running; import and publish as in the row above: 1,108 links in 6 shows, 6 `tvshow.nfo` files | Deployed by the lead on 2026-12-01 UTC |
| Live Silo scan of the published tree (series library, provider chain `nfo` only at all three levels, trickplay, intro detection and chapter thumbnails off) | Full scan of 1,108 links in 5 min 58 s. 1,108 file rows, all probed (`probe_source=local`), all attached to episodes, none missing. Six shows with `local-` (path-hash) IDs, each in this library only: no merge with the TVDB-tagged library that holds the same files. Three-digit episode names parsed (1–500). `PATCH` of the library's `paths` starts a full scan by itself. Creating a library starts a scan at once, so the chain was set while the library pointed at an empty folder | Run by the lead on 2026-12-01 UTC with an admin API key from the host; Kura's own Silo client was not used |
| Franchise and metadata on fakes (`internal/library`, `anilist`, `anizip`, `artwork`, `app`, `api`, `cmd/kura` as listed under "Franchise presentation and metadata added on 2026-11-30") | Pass | Run on 2026-11-30 |
| Kura tree against Silo's own parser and NFO provider (throwaway test in a clone of `silo-server` at `a78b690f137e`, input from `internal/library` `TestWriteTreeForSilo`) | Pass: titles, plots, dates, genres, studio, status, season titles and posters, episode titles, air dates, runtimes, plots and stills, show poster, backdrop and banner all read; the rating and `anidb` IDs ignored | Run on 2026-11-30; not a test against a running Silo |
| Reference library in mode `franchise` with the live AniList and ani.zip (by hand, manifest mode, temporary directories) | 3 shows, 1,108 links, 1,144 sidecars, 0 failed; second publish plans nothing; dry-run conversion back to `anidb` plans 1,108 `move_link` and no `remove_link` | Run once on 2026-11-30 |
| Reference library converted `anidb` to `franchise` without metadata (`cmd/kura` `TestRealManifest`) | 1,108 `move_link`, no `remove_link`, 0 failed, second conversion plans nothing | Run on 2026-11-30 with the private files |
| OpenAPI parity after the franchise session | 120 routes, 120 documented operations | Run on 2026-11-30 |
| `gofmt -l`, `go vet ./...`, `go test ./...`, `go test ./... -race` after the franchise session | Clean; pass, 27 packages with tests | Run on 2026-11-30 |
| Web: `pnpm typecheck`, `pnpm lint`, `pnpm test`, `pnpm build` after the franchise session | Pass; 11 test files, 90 tests | Run on 2026-11-30 |
| Reference library, identification only, after the 2026-12-01 session (`internal/identify` `TestRealLibrary`) | Per file as before (1,109 applied, 5 in review); with the release-folder consensus 1,113 applied (1,096 at 0.95, 13 at 0.90, 4 at 0.85), 1 in review (`ambiguous_anime`) | Run on 2026-12-01 with the private files |
| Reference library, full flow with sizes, after the 2026-12-01 session (`cmd/kura` `TestRealManifest`) | 1,112 applied (1,095 at 0.95, 13 at 0.90 `source_link_conflict`, 4 at 0.85 `folder_consensus`), 2 in review (`ambiguous_anime`, `implausible_range`), 17 open `wrong_link` findings, 1,109 links in 6 shows (3 of the 4 newly identified files are alternates), zero content opens, second import and forced re-identification a no-op, conversion to `franchise` 1,109 `move_link` | Run on 2026-12-01 with the private files |
| Ownership guard, backup and restore, secrets at rest, repair awareness, API gaps (tests listed under "Backend improvements added on 2026-12-01") | Pass | Run on 2026-12-01 |
| OpenAPI parity after the 2026-12-01 session | 129 routes, 129 documented operations; the document parses with a strict YAML parser (PyYAML, by hand) | Run on 2026-12-01 |
| `gofmt -l`, `go vet ./...`, `go test ./...`, `go test ./... -race` after the 2026-12-01 session | Clean; pass, 29 packages with tests | Run on 2026-12-01 |
| Second session of 2026-12-01: `gofmt -l`, `go vet ./...`, `go test ./... -race`, `golangci-lint run ./...`, `scripts/check-openapi.py` | Clean; pass, 31 packages with tests; 0 issues; 120 paths, 150 operations | Run on 2026-12-01 |
| Web after the second session: `pnpm typecheck`, `pnpm lint`, `pnpm test`, `pnpm build`, Playwright synthetic journey | Pass; 19 test files, 183 tests; 4 of 4 journeys under the Content-Security-Policy; about 263 kB of JavaScript and CSS after gzip, 128 kB of it the entry chunk | Run on 2026-12-01 |
| Webhooks on a fake receiver (`internal/notify`, `internal/app` `TestWebhook*`, `internal/api` `TestWebhooksThroughTheAPI`) | Pass: every generic message verifies under its secret; three events for one anime within 30 s are one message with count 3; a 500 and a 429 with `Retry-After: 300` are retried with the same body and key; a 410 is final; eight attempts at a dead receiver; no path outside the library, URL, key or magnet in any message | Run on 2026-12-01 |
| AniList account on a fake (`internal/anilist`, `internal/app` `TestAniList*`, `internal/api` `TestAniList*`) | Pass: a forged, reused or expired state reaches no token endpoint; the dry run equals the sync; removal stops one rule-made monitor and deletes nothing; a grab keeps the monitor; an empty answer stops nothing; nothing is sent to AniList | Run on 2026-12-01 |
| Synthetic library, 1,000 anime, 25,000 episodes, 50,000 files (`internal/importer` `TestPerformanceSynthetic`) | Before the store pass: import 21.0 s, no-op scan 2.03 s, 269.3 MB. After: 18.7 s, 0.68 s, 154.0 MB. Zero content opens | Run on 2026-12-01 |
| API routes on that library (`internal/api` `TestRoutePerformance`) | Scan 20.0 s, publish of 25,000 links 5.4 s; heaviest: plan 489 ms, identifications at offset 40,000 182 ms, identifications `auto` 93 ms, dashboard 83 ms, anime list of 500 61 ms; anime detail 10 ms, wanted 14 ms | Run on 2026-12-01 |
| The same after the batched publish journal | Publish of 25,000 links 2.2 s (twice; 5.4 s and 5.6 s on the same machine before); scan 21.6 s and plan 476 to 500 ms, unchanged | Run on 2026-12-14 |
| Publisher crash injection with batched journal calls (`internal/publish` `TestCrashAtEveryStep`) | Batches of 1, 3 and 256: 56, 41 and 35 crash points (fresh publish), 62, 43 and 34 (update); each recovers and converges | Run on 2026-12-14 |
| Weakness pass of 2026-12-14: `gofmt -l`, `go vet ./...`, `go test ./...`, `go test -race` on the seven touched packages, `golangci-lint run ./...`; web `pnpm typecheck`, `pnpm lint`, `pnpm test` | Clean; pass, 34 packages with tests; race pass on the seven; 0 issues; 315 web tests. The tests named under "Weakness pass, 2026-12-14" are among them | Run on 2026-12-14 |
| Mapping parse, merge and index of the real files after the measurement change (`internal/mapping` `TestRealDatasets`) | About 1.0 s; 938 MB allocated; 192 MB live after a collection with everything reachable, the same in three runs | Run on 2026-12-14 with the private files |
| Notify retry on the Silo fake (`internal/api` `TestNotifyRetrySendsOnlyWhatIsLeft`) | Three directories, one refused: the retry sends that one, also after a restart; a directory changed again during the wait is sent again; four answers in the result | Run on 2026-12-14 |
| Show ID session of 2026-12-01: `gofmt -l`, `go vet ./...`, `go test ./... -race`, `golangci-lint run ./...` | Clean; pass, 31 packages with tests; 0 issues; 153 routes, 153 documented operations | Run on 2026-12-01 |
| Web after the show ID session: `pnpm gen:api`, `pnpm typecheck`, `pnpm lint`, `pnpm test`, `pnpm build` | Pass; 20 test files, 186 tests | Run on 2026-12-01. The Playwright journeys were not run |
| Show ID modes on fakes (`internal/library` `TestShowIDModes`, `internal/api` `TestShowIDModeThroughTheAPI`, `TestNewShowCarriesItsSyntheticID`, `TestTMDBShowIDRefusedForAnOwnedFranchise`) | Pass: every mode change plans exactly one `write_file` and no removal; the synthetic ID survives a mode change and a changed salt; a new show's first `tvshow.nfo` carries its ID; `tmdb` is refused for a franchise a reference root holds | Run on 2026-12-01 |
| A scoped key against every route (`internal/api` `TestScopedKeyRouteTable`) | Pass: 5 routes answer, 148 answer `403 insufficient_scope`, public routes included | Run on 2026-12-01 |
| A `tvshow.nfo` with a synthetic IMDb ID or a TMDB ID read by a running Silo; an already-scanned show gaining an ID; the marker plugin asked by Silo | Not run | — |
| A webhook to a real receiver or to Discord, an AniList account connected to the live service, an upgrade of the deployed instance to migrations `0012` to `0015` | Not run | — |
| Decypharr's repair route, AniList for tie candidates, a backup or restore of the deployed instance, the owner's second library as a reference root | Not run | — |
| Playback, watch state across a retarget, mount-down behaviour, bytes read per probe in Silo | Not run | — |
| Silo's handling of the new sidecars on the deployed library, and of a converted (moved) tree | Not run | — |
| Anything against a live Decypharr, Prowlarr, indexer, SeaDex, AniDB (HTTP, UDP or image host) or index | Not run | — |

## Next steps for a cold start

Do these in order. Do not skip step 1.

1. **Find out what exists.**
   ```sh
   git status && git log --oneline -15
   ls internal cmd/kura
   make vet && make test
   ```
   If Go is not on `PATH`, the Makefile wraps commands in `nix shell`; or run `nix develop` first. Compare the result with "Current work" above and correct this file before doing anything else.
2. **Read the invariants**: the numbered list and the "Never" list in [invariants.md](invariants.md).
2a. **Check the review-fix sessions of 2026-12-03 live before building on them.** Everything they added was tested against fakes, plus Playwright on the synthetic seed. In this order:
    1. Open the interface from a phone as `http://<name>` and sign in with a short password (ADR 0025).
    2. Run one grab through a real Decypharr. Then take its files away and watch `Reconcile`, the brake and the same-hash re-add, and read Decypharr's real `GET /api/repair/health` and `torrents/info` replies.
    3. Publish a franchise whose seasons are out of release order to a disposable Silo, and record what happens to watch state when the links move (ADR 0026).
    4. Add Kura to a Seerr as a Sonarr server with a `sonarr_compat` key, and check that Seerr accepts `appName` "Kura" (ADR 0027).
    5. Send one message to each new notification service.
    6. Watch an airing anime's episode become wanted at air time plus `monitor.air_delay_hours`.
3. **Run the server once.** `bin/kura --data-dir /tmp/k serve`, then `curl 127.0.0.1:8484/api/v1/health`. The wiring is in `internal/app`; the route table is `internal/api/server.go`, `table()`; the API description is `api/openapi.yaml`.
4. **Check the open items in "Outstanding tasks"** that are marked "not re-checked", and fix this file where it is wrong.
4a. **Settle the live Silo questions of the franchise session first**, if a Silo is at hand: publish a franchise presentation with metadata into a test library whose provider chain is `nfo` only, scan it, and record in [silo-integration.md](silo-integration.md) whether show, season and episode titles, plots, posters, season posters and stills appear; whether a later scan picks up a changed `.nfo`; and what happens to items and watch state when a show is renumbered or a presentation is converted. Use the playback test account, never the admin account, for anything that plays.
4c. **Settle what the second session of 2026-12-01 left unverified**, in this order: (a) copy the deployed database, start the new binary on the copy and check that migrations `0012` to `0015` apply and that the review queue and an anime page read as before; (b) create a `generic` webhook to a receiver you control, verify one signature by hand with the snippet in [notifications.md](notifications.md), then a Discord webhook, and correct `internal/notify` where Discord refuses the embed; (c) register an API client at AniList, start with `--base-url`, connect, and record in [anilist.md](anilist.md) and `internal/anilist/README.md` what differed (the addresses, `state`, the token request, the list query), fixing the fake with the client; run a dry run before the first sync; (d) decide whether an existing database should be rewritten in the compact form, and write that command if so.
4b. **Settle what the 2026-12-01 session left unverified**, in this order: (a) point a reference root at the owner's second library, read-only, and read `kura ownership list`; (b) `kura metadata refresh --ties` once against the live services and record whether the reference library's tie breaks; (c) `GET /api/repair/health?status=broken` on the deployed Decypharr by hand, compare its shape with `internal/acquire/broken.go` and the fake, and correct both; (d) one `kura backup` and a `kura restore` into a scratch directory from the deployed instance, with and without the key file. Then have the web interface use the routes under "Gaps the web interface reported" in `internal/api/README.md`.
5. **Continue with CI** (task 10), or check on the web interface (task 12), which is being built under `web/`. It builds into `web/dist` and is embedded by `web/embed.go`; the Dockerfile needs a Node stage for it.
6. **Check the documents against the code**: [data-model.md](data-model.md) against `internal/store/migrations/`, [identification.md](identification.md) against `internal/identify`, and the naming contract in [silo-integration.md](silo-integration.md) against `internal/library`. Fix the document or the code, in the same commit.
7. **Try a real import, read-only**, if a library and the dataset files are available locally: `kura datasets update`, `kura import`, `kura publish --dry-run`. Put private inputs under `local/`. Record counts here, with no paths, hostnames or names.
8. **Update this file, `CHANGELOG.md` and the boxes in `ROADMAP.md`** in the same commit as the change.

The Silo scan client is Phase 2 work that was built early, at the owner's request. It does not make Phase 2 started in the sense of the roadmap: nothing in it is validated live.

For a cold start on AniDB: read [anidb.md](anidb.md), ADR 0014 and `internal/anidb/README.md`; run `go test ./internal/anidb ./internal/app -run 'AniDB|Verified|Metadata|Limiter|UDP|HTTP' -v`; and before changing a client, find out what a registered client actually sees. Do not point a test at AniDB.

The acquisition engine is Phase 3 work, with the scoring core of Phase 4, also built early at the owner's request. The same holds: nothing in it is validated live, and Phase 1 is not complete. For a cold start on acquisition:

1. Read [acquisition.md](acquisition.md), [quality.md](quality.md), ADRs 0012 and 0013, then `internal/acquire/README.md`.
2. Run `go test ./internal/app -run 'Acquisition|Restart|Duplicate' -v` and read `internal/app/acquire_test.go`: the rig in it is a whole installation on fakes.
3. Validate against a real Decypharr and a real Prowlarr before changing an adapter: start with `POST /backends/{id}/test` and `POST /indexers/{id}/test`, then one interactive search, then one grab with `acquire.remove_replaced` left off. Record what differs from the fakes in `docs/research.md` and fix the fake with the adapter.
4. The web interface has screens for the routes in `internal/api/README.md`, "Acquisition routes". They have been driven against a stand-in indexer only; see "Web interface", "Acquisition screens".

## Web interface

Checked on 2026-11-30 against the API as it was that evening (the route table was still growing).

**What exists.** `web/` is a single-page application: React 19, TypeScript (strict), Vite, TanStack Query and Router, Tailwind CSS v4, no component kit. It builds into `web/dist` (`make web`), which `web/embed.go` embeds; the build writes `web/dist/.placeholder` back so a checkout without a build still compiles. Types come from `api/openapi.yaml` through `pnpm gen:api` into `web/src/api/schema.d.ts`; `web/src/api/types.ts` holds the response shapes the handlers actually write, because the document leaves many bodies as a bare object. One `EventSource` on `/events/stream` invalidates query families by event kind (`web/src/api/events.ts`).

Screens: first-run setup (with the setup token when the server asks for it) and an eight-step wizard whose progress is read from the server (the last three steps, a first indexer, backend and monitor, are optional); sign-in and sign-out; dashboard; library (grid and table); anime detail with a "why" drawer per file and binding of a provisional anime; review queue with keyboard actions, manual and provisional assignment, bulk confirm behind a dry run, link findings and match rules; mapping lookup, conflicts and overrides; jobs and events; settings (storage roots, presentations with plan preview and forced publish, datasets, media server, typed general settings, API keys, password, theme).

**Verified.** `pnpm typecheck`, `pnpm lint`, 79 unit and component tests, and the Playwright journeys against the real binary under its Content-Security-Policy with no violation reported: the first journey on the synthetic seed and on the private real-library manifest, the acquisition journey on the synthetic seed only. Bundle: about 219 kB of JavaScript and CSS after gzip (9 kB of it CSS), of which 123 kB is the entry chunk.

### Acquisition screens (added 2026-11-30)

- **Settings → Indexers, Download backends, Quality profiles.** Indexers and backends: list, create, edit, delete, a form per kind, a connection test with its result, capabilities (a matrix for backends) and the read-only backend audit log. Keys and secrets are write-only: the forms show "set" or "not set" from `api_key_set` and `secret_set` and never a value. Quality profiles: a list, a new profile from `GET /quality-profiles/default`, and a structured editor of the whole document (`web/src/features/quality/ProfileEditor.tsx`). Ordered lists (source tiers, group tiers) are reordered with buttons or Alt and an arrow key. The interface validates nothing itself: every change is sent to `POST /quality-profiles/validate` and the answer is shown field by field. "Explain a release" shows each attribute with its provenance, the rejections with their codes and the score by contribution. SeaDex settings with a test are on the same page. The `url` setting type has its own control under General.
- **Monitoring.** A monitor card on the anime page (mode, profile, wanted episodes, "search now"), a search link per episode, and a top-level Wanted page across monitored anime, which can also monitor an anime that is not in the library by its AniDB ID.
- **Interactive search** (`/search/<aid>`, optionally one episode): the query plan, indexer failures, what an automatic search would take, and a sortable table of candidates with flags, coverage in AniDB numbers, verdict, score breakdown and rejections. Grabbing a rejected or off-target release asks first.
- **Activity → Acquisitions, Blocklist, RSS**, and an acquisition page with the transition history as a timeline, the candidates, the imported files (each opens the "why" drawer) and cancel, retry and blocklist.
- **Dashboard.** (Replaced on 2026-12-01 by the server's own counts; see the next section.) `GET /dashboard` reported nothing about acquisitions, so the card derived its numbers and said so: states from `by_state` of `GET /acquisitions`, cache misses of the last 24 hours from the newest 500 `acquisition.transition` events (shown as a lower bound when the page is full), and "upgrades under way" as the count of `replacement_pending`.

**What these screens were tested against.** `internal/testfakes` is a Go test package with no command to run it, so the browser tests cannot use it. The Playwright journey uses a small Torznab stand-in written in `web/e2e/torznab-fake.ts` from the same research section, and a `manual` backend, which needs no service. It creates the indexer and the backend through the forms (including the server's validation errors), creates a profile, explains a release, creates a monitor, opens Wanted, runs an interactive search and grabs one release, which ends in `failed` with cause `no_backend` because nothing takes torrents. **Not driven from a browser:** a Prowlarr or Newznab indexer; any Decypharr, qBittorrent or SABnzbd backend past form validation; a download that completes; `not_cached`, upgrades, imported files on the acquisition page; cancel, retry and blocklist; a blocklist with entries; an RSS sync with results; the SeaDex test; the backend audit log with rows. Those states are covered by component tests on hand-written data where listed in [testing.md](testing.md), and by nothing else. Nothing was run against a live service.

**What the acquisition API does not give the interface.**

- (Closed in the API on 2026-12-01 by `GET /anime/by-aid/{aid}`; the interface does not use it yet.) Monitors, searches and acquisitions name an anime by AniDB ID; anime pages use Kura's own ID and `GET /anime` has no `aid` filter. The interface reads the first 500 anime to build the map, so links from Wanted and from an acquisition to an anime page are missing beyond that. An anime that is not in the library has no page at all.
- (Closed in the API on 2026-12-01: `acquisitions {in_flight, failed, not_cached_24h}` and `pending_upgrades`, which counts upgrades under way, not wanted ones.) `GET /dashboard` has no acquisition counts and no count of wanted upgrades (see above).
- (Closed in the API on 2026-12-01: each candidate carries `outcome`.) A candidate of `GET /acquisitions/{id}` carries no outcome. The interface reads "not cached" and "passed over" from the history, matching `detail.candidate` by title; a candidate skipped while the state was already `searching` is only an `acquisition.candidate_skipped` event and is not in the history.
- `GET /quality-profiles/{id}/explain` judges the stored profile only; an unsaved draft cannot be explained. Its `parsed` object comes without tokens, so the title is not highlighted as it is in the "why" drawer.
- `POST /search` answers only when every indexer has; there is no progress, and the result is lost at a restart or after 15 minutes (`410 search_expired` on a grab).
- `api/openapi.yaml` is thinner than the handlers: the items of `plan.chosen` are a bare object; a candidate lacks `leechers` and `indexer_id`; the SeaDex test answers with the generic `TestResult`, which has none of `base_url`, `anilist_id`, `found` and `torrents`; most acquisition schemas mark nothing as required. `web/src/api/types.ts` holds the shapes as written.
- (Corrected in part on 2026-12-01.) `internal/api/README.md` still says that nothing in `web/` uses the acquisition routes and that no web interface exists.

### Screens for the back end of 2026-12-01 (added 2026-12-01)

`web/src/api/schema.d.ts` was regenerated; the interface now uses the routes and fields listed under "Gaps the web interface reported", "Ownership", "Backups", "AniDB routes" and "Franchise presentation and metadata routes" in `internal/api/README.md`.

- **Event stream.** One `onmessage` listener; the kind is read from the payload, so a kind the interface has never heard of still arrives and the hard-coded list of kinds is gone (`web/src/api/events.ts`). A row with an ID at or below the last one handled on the connection is dropped. `job.state` messages move the job in the cached lists at once and invalidate the job families; what a job produced (backups, metadata, ownership, shows) is read again when it settles. Job lists are no longer polled. A fallback remains: while the stream is not connected and a shown job is queued or running, the list is read every 5 seconds (`fallbackPoll` in `queries.ts`).
- **Ownership.** A badge and an explanation on an anime a reference library holds (library grid and table, anime page, interactive search); `/ownership`, the conflict list with a relation filter and the `acquire.owned_elsewhere` policy as one select, linked from a dashboard card; storage roots of kind `reference` with a sentence on what one is, a scan button and the number of entries listed; in interactive search the `owned_elsewhere` flag and, under `refuse` and `warn`, a confirmation whose button stays disabled until the override is ticked, after which the grab carries `override_owned_elsewhere`.
- **Review.** The queue is read by cursor, 100 at a time, with "Load more" and a read of the next page when the selection reaches the end; a release-folder filter (in the address as `folder` and `root`); `tier_label`; a sentence for the reasons `folder_consensus`, `anidb_disagrees` and `reopened`; `folder_consensus` and `anidb_file` evidence rendered from their detail ("hash from index", content not verified by Kura, deprecated, version, group, coverage); the `unreferenced` flag in the "why" drawer and the review detail. **Undo**: the notification of a confirm, reject or ignore has an Undo button, and a new "Decided" tab lists confirmed, rejected and ignored identifications with an undo each (`POST /identifications/{id}/reopen`).
- **Presentations.** A "Shows" view per franchise presentation (`/settings/presentations?shows=<id>`): stored shows and seasons, the frozen folder name, what the metadata gives now, seasons whose number differs from their airing order flagged. Renumber, rename from metadata, rename to a given title and year, and place an anime (another show, a show of its own, a season number, the title in file names) each open a dialog that shows what will be stored before it is stored; afterwards the view offers the plan preview. Delete a presentation: the first request carries no `unpublish`; when the server answers `presentation_in_use` the counts are shown and `unpublish` is sent only after a tick and the typed name.
- **Settings → Metadata.** The status of `GET /metadata/status`, the AniList and ani.zip switches under the server's own description of each service, an ordered editor for the title languages (buttons, or Alt and an arrow key), the relation list, the three image options. The typed settings form is now shared (`web/src/features/settingsForm.tsx`) and has controls for `enum`, `lang_list` and `word_list`; General leaves out the `metadata.` and `backup.` keys, which have their own tabs. "Refresh now" queues one refresh per library anime, one request after another, at most 500, because the API has no route for the whole library. The anime page has "Refresh metadata", a panel of where each field came from, the related anime and franchise panel, air dates, and per episode the preferred title, air date, length and summary.
- **Settings → AniDB.** Three sentences of operator guidance with a link to `docs/anidb.md` in the repository, the limiter status (state, budget used per channel, spacing, queue length, session, cache; a back-off or a ban in a warning above everything else), the configuration (client names and versions, user name, write-only password with a remove control, channel switches, budgets, port, keep-alive, the two schedules) and the test with its three steps.
- **Settings → Backups.** The archives with a download link, "Create backup now" (optionally with the image cache), schedule and retention, and a plain statement that the secret key is not in a backup made here.
- **Dashboard.** `acquisitions`, `pending_upgrades`, `ownership_conflicts` and `secrets` come from `GET /dashboard`; the counts derived in the browser and the query over the event log are gone. A warning is shown when the secrets are locked.
- **Acquisitions.** The candidate's `outcome` is shown as the API stores it (the inference from the history is gone), a form adopts a directory of a manual backend (`POST /acquisitions`), the media-server form can remove the stored key (`clear_api_key`, which also disables the notifications), and a mapping override can be edited and switched off and on.

**Verified on 2026-12-01.** `pnpm typecheck`, `pnpm lint`, `pnpm test` (13 files, 128 tests) and `pnpm build` pass. New component tests: the stream client (one listener, unknown kinds, a row delivered twice, `job.state`, reconnect), undo from the notification, the cursor and the folder filter, the ownership override confirmation, the Shows view actions and the delete dialog, the states of the AniDB status panel, the candidate outcome. The Playwright journey passes on the synthetic seed with a third part: metadata settings (a language moved, saved and reset), the AniDB screen in its disabled state, the ownership list in its empty state, a backup created, listed and downloaded, an undo from the notification and one from the Decided tab, a publish that stores a show followed by a rename in the Shows view, and both delete answers. Screenshots of the new screens, dark, desktop and phone, are in `local/screenshots/`; the test that takes them also asserts that no page scrolls sideways and that no Content-Security-Policy violation was reported.

**Not driven from a browser, and covered by component tests on hand-written data or by nothing:** an anime that is owned elsewhere (no reference root exists in either seed, so the badge, the note, a conflict row and the override dialog were never rendered from a real answer); a reference root created or scanned; any AniDB state but `disabled`, the AniDB test, and saving AniDB settings; "Refresh now" and "Refresh metadata", which would ask AniList and ani.zip; real posters, descriptions, episode titles and air dates, because no metadata was fetched; `anidb_file` and `folder_consensus` evidence; a show with several seasons (renumber and place were driven in component tests only); `unpublish`; locked secrets; a manual-directory acquisition; the media-server key removal; an override edit.

**What the API did not give these screens.** (The first four, the by-AID lookup, the draft test and the kinds were closed in the second session of 2026-12-01; see the next section.)

- (Closed: `POST /metadata/refresh`.) No route refreshes the metadata of the whole library; "Refresh now" sends one request per anime.
- (Closed for stills and season posters; a backdrop and a banner are still not served.) No route serves an episode still, a backdrop or a banner: only `GET /anime/{id}/poster` exists, so stills are published for the media server and never shown here.
- (Closed: `dry_run` answers a `LayoutPreview`.) `GET /presentations/{id}/shows` gives no preview of a renumber or a rename; the dialogs compute the new season numbers from `chronological_position` and show `current_folder_name` and `current_title`, which is what the server documents it will store, not an answer from it.
- (The control exists since the second session; the first half stands.) `GET /anime/{id}/related` cannot be asked for an anime that is not in the library, and the interface has no control for the manual franchise override (`PUT` and `DELETE /anime/{id}/franchise`).
- `GET /identifications?status=confirmed` lists decisions without saying which a rule or a bulk confirm made; the Decided tab offers undo on `manual` ones only and leaves the refusal `not_a_decision` to the server.
- (Closed.) The interface still maps AniDB IDs to library pages by reading the first 500 anime (`useLibraryByAid`); it does not use `GET /anime/by-aid/{aid}` yet.
- (Closed.) `POST /settings/anidb/test` tests the stored settings only; a draft cannot be tested before it is saved.
- (Closed: `GET /events/kinds`.) The event log's kinds are not listed by any route; the Events filter offers the kinds seen so far and takes any other typed in.

### Screens of the second session of 2026-12-01

- **Anime page.** Episode stills (lazy, a fixed 16:9 box, nothing when there is none); a small poster beside each related library anime; the franchise override control (join another franchise by AniDB ID, a franchise of its own, remove the override), with the sentence that it matters only until the anime is placed.
- **Presentations.** The renumber, rename and place dialogs ask the server for a dry run when they open and when their inputs change (300 ms after typing stops) and show its answer: the show before and after, shows left empty, operation counts, removals and the first moves. Confirm is disabled until the server has previewed exactly the current inputs, and a validation answer (`folder_taken`, `season_taken`) is shown in the dialog. Placing into a show uses `POST …/shows/{show_id}/place`; "a show of its own" still uses the `PUT`. Season posters in the Shows view. "Convert to …" runs the dry run first and offers the conversion only then; `force` appears only after `too_many_removals`, with the typed confirmation the server asks for.
- **Settings → Metadata.** "Refresh now" is one `POST /metadata/refresh` and shows what was queued.
- **Settings → AniDB.** "Test these values (not saved)" when the form differs from what is stored.
- **Activity → Events.** The kind filter lists every kind with its count; free text is kept.
- **Wanted, search, acquisition page.** An anime is looked up by `GET /anime/by-aid/{aid}` per ID; the map of the first 500 anime is gone.
- **Settings → Notifications.** Webhooks: list (host only), form (the URL and the secret are write-only; a generated secret is shown once with a copy button), kinds, test with its result, the delivery log with a status filter and the data of each message.
- **Settings → AniList.** Connection (the redirect URI to register, client ID and secret, connect and disconnect, a refused token), lists and rules, last sync, dry run with every section of the report, unmapped entries, the outbound switch rendered disabled with the server's sentence, and related anime with a one-click "Monitor" (profile and mode of the anime it was reached from) and "Options…".

**Verified on 2026-12-01.** `pnpm typecheck`, `pnpm lint`, `pnpm test` (19 files, 183 tests) and `pnpm build` pass; the Playwright journey passes 4 of 4 on the synthetic seed, with the rename preview, the conversion dry run, a Discord webhook to a closed port (created, listed by host, a failed test, deleted) and the AniList screen in its not-connected state.

**Not driven from a browser:** the OAuth round trip; a connected account, a sync, a dry-run report and a suggestion from a real answer; a webhook that delivers; a still or a season poster from a real cache; a show with several seasons in the preview dialogs; `e2e/screenshots.spec.ts` was not run after these screens.

**What the API does not give these screens:** `GET /webhooks` has no last-delivery state; the `convert` answer has counts and no sample of moves; `GET /anime/{id}/related` rows carry no `poster_url`; `GET /anime/by-aid/{aid}` returns the whole anime for what is an ID lookup; a `pending` suggestion has no title; `kept[].reason` is a code without a sentence.

**Not verified.** Any browser other than headless Chromium; a screen reader; the Dockerfile's Node stage; the setup-token path, password change, provisional confirm, promote, manual and bulk assignment, overrides, media-server test and forced publish from a browser (they are built against the handlers and covered by no end-to-end test).

**What the API does not give the interface.** Each is shown as "not available yet" or worked around as stated, never filled with invented data.

- No artwork. Covers are initials on a colour derived from the AniDB ID; `web/src/ui/Cover.tsx` takes an image URL when one exists.
- Episode lists (`/anime/{id}`) carry no release group or source per asset, and episode titles were null in the data seen. Group and source are shown in the "why" drawer from the parsed release name.
- `year` was null for every anime seen, and candidates carry `year: 0`.
- (Closed in the API on 2026-12-01: `job.state` messages, not replayed after a reconnect.) No job-state events on the event stream, so job lists are polled while a job is queued or running.
- (Closed in the API on 2026-12-01: every event is also sent as a plain `message`.) The stream names each message by its kind and `EventSource` cannot subscribe to all names, so the interface lists the kinds it knows (`EVENT_KINDS`); a new kind is invisible until it is added there. An unnamed copy of each message, or a kinds endpoint, would remove the list.
- (Closed in the API on 2026-12-01: `POST /identifications/{id}/reopen`.) No endpoint undoes a decision, so the one-key review actions have no undo.
- (Closed in the API on 2026-12-01: `release_folder`, `root_id`, and `cursor` with `next_cursor`.) `/identifications` has no filter by release folder and pages at 500; the queue shows the first 500.
- (Closed in the API on 2026-12-01: `DELETE /presentations/{id}` and `clear_api_key`.) `/presentations` has no delete, and `/settings/media-server` no way to clear the stored key.
- (Closed in the API on 2026-12-01: `PATCH /mapping/overrides/{id}`.) `/mapping/overrides` has no update or enable/disable, only create and delete.
- (Closed on 2026-12-01: the document parses strictly, and six schemas list their required fields; `web/scripts/gen-api.mjs` still carries its workaround.) `api/openapi.yaml` is not valid for a strict YAML parser (a plain scalar containing `: ` in the `Error.details` description); `web/scripts/gen-api.mjs` quotes such lines in a temporary copy. Most schemas mark nothing as required.
