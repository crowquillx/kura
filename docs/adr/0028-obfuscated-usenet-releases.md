# 0028. Obfuscated usenet releases

Date: 2026-12-03. Status: Accepted. Extends ADR 0007 (identification), ADR 0010 (acquisition) and ADR 0012 (quality); ADR 0005 (zero content reads) stands unchanged.

## Context

Many usenet uploads scramble their file names (`5f4dcc3b5aa765d61d8327deb882cf99.mkv`). The release title on the indexer is readable, and Decypharr names the job folder after it, but the file inside says nothing. The parser flags such a name `Obfuscated`, it never takes an episode number from a folder (a folder's numbers describe a batch), and the search context names an anime, never an episode. So every obfuscated file went to the review queue: a single episode as much as a season pack.

SABnzbd restores real names from the release's PAR2 files. Kura cannot: it reads no file content (ADR 0005), and whether Decypharr even lists PAR2 files on its mount is unverified. Kura did not see the NZB either: it handed Decypharr the indexer's link.

## Decision

Four measures, none of which reads content.

1. **A single file takes the grab's episode** (`grab_coverage`). When an acquisition has exactly one video file, no name of it gives an episode, and the grab covered exactly one episode, the file is claimed as that episode: tier `inferred`, confidence 0.70 (`ConfGrab`), the same as one readable name, because the grab's episode is the release title as the search read it. A name that gives an episode always wins; two video files (a sample counts: its name is scrambled too) or two covered episodes give no claim. The number of video files is stored in `ident_hints`, so a re-identification reaches the same result. One file and one episode leave nothing to choose between.
2. **The NZB is fetched before the grab.** For an indexer's usenet candidate Kura downloads the NZB through that indexer's polite client (counted once against the hourly cap, as the request that replaces Decypharr's own fetch) and uploads it (`mode=addfile`). On any failure it falls back to the link. The link and its key never reach a log, event, error or column. The file list is stored on the acquisition in post order (`nzb_files`, migration 0023). An NZB naming two or more video files, at least two of them scrambled, is an **obfuscated pack**; RAR, 7z and zip sets are not (Decypharr exposes their members under their real names). Setting `search.obfuscated_packs`: `avoid` (default) passes the candidate over with outcome `obfuscated_pack` and returns to it once, as a marked last resort, only when every other candidate failed; `reject` never submits it; `allow` submits it. A person's grab from interactive search is always submitted. This reads the NZB's names, a typed property of the release with provenance, not its title (ADR 0012).
3. **Exact size against a catalogue.** An obfuscated pack is usually a byte-identical re-upload of a known torrent. When a file's name is scrambled, it may borrow the name of the one catalogue file of exactly its byte length (SeaDex's file lists for the anime; the external index's for a torrent with an info hash). Accepted only when no other file of the acquisition has that length and the catalogue entries of that length carry one base name; otherwise nothing is borrowed and nothing is stored. The borrowed name is parsed for the episode; confidence 0.80 (`ConfManifestSize`), below a name-and-size match (0.90), tier at most `inferred`. A catalogue ED2K is kept for the AniDB file lookup as for any manifest match. It is not a content check.
4. **A pack is assigned in one step by a person.** Review offers the files of one acquisition with an episode each, pre-filled on request in the NZB's post order against the covered episodes in number order when the counts are equal. The server never applies the suggestion: the person's submission confirms each file as a decision, like a confirm in review.

Rejected: reading PAR2 files from the mount (would be Kura's first content read; reopen only with a new record if 1–4 prove insufficient); guessing episode order from scrambled names or sizes automatically (invariant: never choose between two real episodes).

## Consequences

- An obfuscated single episode, the common airing case, is identified without review. A mislabelled upload is believed exactly as a mislabelled file name would be.
- A season pack is avoided while a cleanly named alternative exists; when it is taken anyway, the size match or one review dialog resolves it.
- Every usenet grab now costs Kura one NZB download instead of Decypharr; a passed-over pack costs one, and the last resort fetches it again. A redirecting download link is never checked and falls back to the link.
- A size match only works for releases a catalogue lists; SeaDex lists no hashes, so an obfuscated usenet file matched by size does not reach `verified`.
- Assets imported before this change carry no file-count hint and stay in review.
- Nothing here was run against a live indexer, Decypharr or SeaDex.
- Tests: `internal/identify` `TestGrabCoverage`, `TestCatalogueNameBySize`; `internal/importer` `TestImportAcquiredObfuscatedSingleFile`, `TestImportAcquiredObfuscatedPackBySize`; `internal/acquire` `TestObfuscatedPack`; `internal/indexer` `TestDownload`; `internal/app` `TestObfuscatedUsenetEpisode`, `TestObfuscatedUsenetPackBySize`, `TestUsenetGrabUploadsTheNZB`, `TestUsenetFetchFailureFallsBack`, `TestObfuscatedPacks`, `TestRetryClearsLastResort`; the pack assignment's tests are listed in [development-status.md](../development-status.md).
