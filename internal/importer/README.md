# internal/importer

Walks a `library` storage root, turns every video link and file into an asset, identifies it and stores the result. The `Engine` is built from an `fsmeta.FS`, which cannot open a file; `TestNoContentReads` checks the source as well.

Per video entry (`mkv mp4 avi m4v webm ts mov ogm wmv flv`):

1. symlink: one `Readlink`; the target is made absolute, passed through the path map (setting `import.path_map`) and assigned to the storage root that contains it. A target under no root is counted as `unmapped_targets` and skipped.
2. one `Stat` per distinct target, for size and mtime, only when the mount's probe is healthy.
3. regular file: an asset in the library root itself (local media), one `Lstat`.
4. the asset and its source link are inserted or updated only when something differs.
5. a new asset, one whose set of links changed, or one whose size changed is identified (`internal/identify`); the identification, its evidence and, for `auto`, its `asset_episodes` are stored. `anime` and `episodes` rows are created on demand from the dataset records.
6. the source findings of the result are stored in `asset_source_findings` (see below).

7. after a walk without errors, every asset on a healthy mount that the walk did not reach and that no library link points at any more gets one `Stat` (`sweepUnreferenced`): gone → `missing`, present → `available`, and `media_assets.unreferenced` is set in both cases. An asset of an acquisition, a retired one, and one whose only recorded links belong to another library root are left alone. The mark is cleared when a link to the asset is seen again or an acquisition takes it. `Report.Unreferenced` and `Report.UnreferencedMissing` count them. Without this step an asset whose link was pointed at another file stayed `available` for ever (`TestReplacedEpisodes`).

States: target present → `available`; mount healthy and target gone → `missing` with `missing_since` set once; mount not healthy → an available asset becomes `mount_unavailable`, a missing one stays missing, sizes and identifications are untouched. Rows are never deleted. A link that disappears is marked `present = 0`, and only when the walk had no errors. An empty library root while links are on record counts as a walk error: that is what a library on a mount that is down looks like. An asset a link moved away from is identified again in the transaction that moves the link, also when the walk had errors; links the walk did not reach still count for their asset.

A manual identification (`Engine.Confirm`, `Engine.ConfirmProvisional`, or `Engine.SetStatus` for `rejected` and `ignored`) is never replaced. `Engine.ConfirmWith` is `Confirm` with a function that runs in the same transaction after the decision is stored; the API writes the percent ranges and a remembered rule there, so a failure of either leaves the file in review. This is checked where the row is written: `persist` reads the asset's current identification again inside its write transaction, so a run that loaded its view before a person decided still leaves that decision alone. `ReleaseFolder` gives the scope value of a `release_folder` match rule for an asset. `Engine.Reidentify` (`kura identify --rerun`) recomputes every asset and writes only results that differ; the old row is kept with `superseded_by` set. `Engine.ReidentifyScope` does the same for a `Scope`: a list of asset IDs, or one release folder.

## Release-folder consensus

A first-pass result that is a `positional_conflict` review of a file in a release folder is not written by a scan or a re-identification at once. It is deferred to `consensusPass`, which ends both: by then every file of the folder is recorded. Only an asset whose current identification is of another kind is judged at once, by the folder as recorded, and again by the pass: a run that stops before the pass must not leave that identification in place, because the next scan sees its links as unchanged. The pass identifies the folder's other files in memory, from their recorded names and present links (nothing is read from any file, nothing about the siblings is written), applies `identify.FolderConsensus` and writes the result once. It also looks again at the positional conflicts on record and at every claim with reason `folder_consensus`, because both depend on the rest of the folder: a claim is withdrawn when the folder stops carrying it (`TestFolderConsensusIsWithdrawn`). A result equal to the current one writes nothing, so a second run is still a no-op (`TestFolderConsensusThroughImport`). `ImportAcquired` judges the folder inline, as it is recorded at that moment.

The consensus is a function of the first-pass results of the whole folder, so a run evaluates it once per folder and reads every file's answer from that (`folderMemo`), not once per conflicting file. The answer holds only for a file whose recorded names, size, hints and links are the ones it was judged by (`sameInput`); any other file, and one the folder index does not hold, gets an evaluation of its own. The memo lives as long as the folder index and is dropped with it before `consensusPass`. `TestFolderMemoEqualsPerFile` compares it with the per-file rule on random folders; `TestFolderEvaluatedOnce` counts the evaluations.

Weak: files `ImportAcquired` adds in one call after the folder index was read are not in it, so conflicting ones among them are still evaluated one by one.

Settings: `identify.folder_consensus_min_files` (default 8, 0 switches the rule off) and `identify.folder_consensus_min_agreement` (default 0.95). A claim made this way carries a `wrong_link` finding like a `source_link_conflict` does.

## Source findings

An identification with reason `source_link_conflict` carries findings: library links that point at the file under the wrong episode (`identify.SourceFinding`). `syncFindings` makes the open rows of `asset_source_findings` for the asset equal to them: a new finding is inserted with `detected_at`, one that no longer holds gets `resolved_at`, an unchanged one is left alone. Rows are never deleted. A finding is also resolved when its link disappears from the library or moves to another asset, and when the asset gets a decision without findings, a manual one included: the finding was derived from an automatic claim that no longer stands. Events: `source_finding.detected`, `source_finding.resolved`.

## Provisional anime

`Engine.ConfirmProvisional` records a person's decision that an asset is episodes of an anime the datasets do not know (review reason `unknown_anime`). The `anime` row has `anidb_aid` NULL and `provisional = 1`; a provisional anime with the same normalised title is reused, so the files of one show share a row. Episodes are addressed by `(anime row, kind, number)`. `episode_count`, when the person gave one, is stored and bounds the regular episode numbers.

`Engine.PromoteAnime(animeID, aid)` binds the row to an AniDB anime in one transaction: it sets `anidb_aid` and `provisional = 0`, takes type, year and titles from the dataset record (the person's title stays as a title of type `provisional`), fills `anidb_eid` where the datasets know it, and renames the keys of the anime's published links from `ep:p<row>:` to `ep:<aid>:`. Episodes keep their kind and number, which are AniDB coordinates from then on, so each must exist in the dataset record (`ErrEpisodeRange` otherwise). `folder_name` is not touched. It refuses an AniDB ID another row already has (`ErrAIDInUse`): merging two rows is not implemented.

Idempotence: a second run over an unchanged tree writes no state rows and no events; the `Stat` calls of step 7 are made again and counted, and write nothing. It does write the run records: `storage_roots.last_scan_at`, one `io_counters` row per storage root, and its `jobs` row.

Jobs: a scan is a `scan_root` job with the dedupe key `scan_root:<root id>`, whoever queues it. The command line's `import` and the server's scheduled and requested scans therefore share one key per root and cannot overlap. `Enqueue` queues one; `RunJob` leases that job by its ID, heartbeats between batches of 500 assets, and completes with the lease epoch. It returns `ErrJobTaken` when a running server's worker leased the job first.

The release name is parsed from the content path inside its mount without the root's sentinel directory (`__all__`), which belongs to the mount and not to any release.

`TestPerformanceSynthetic` (skipped under `-short` and under the race detector) imports 1,000 anime, 25,000 episodes and 50,000 assets on a `MemFS`.

## What a session reads

Every operation works through a `session`. `newSession` reads the storage roots, the match rules and the settings, nothing of the library.

- `Run` and `ReidentifyScope` call `loadAll`: every current identification, open finding, anime and episode, once, because they look at most of them.
- Everything a person or an acquisition triggers (`Confirm`, `ConfirmMany`, `SetStatus`, `Reopen`, `ConfirmProvisional`, `ImportAcquired`, `ImportManual`, `Preview`) looks its rows up by key instead, inside the transaction that writes them (`Preview` writes nothing and has none), so its cost does not grow with the library. `TestDecisionsDoNotReadTheLibrary` and `TestPointLookupsUseAnIndex` guard that; `TestPointSessionSeesWhatARunSees` compares the lookups with `loadAll`.
- A positional conflict in such a session reads the release folders of the files in `session.judged`, all at the first conflict, as a range over `(storage_root_id, rel_path)`: from `dir/` to `dir0`, because `0` follows `/`. A new operation that identifies files must set `judged` and call `loadLookups`.
- What comes before the transaction is read through the read pool: the writer connection may be busy with a scan's batches, and each statement on it would wait for one.

## Acquired files

`Engine.ImportAcquired` (added 2026-11-30) records the files of one acquisition. The caller has resolved them (`acquire.ResolveFolder`); this function makes no filesystem call.

- Each file's content path is translated with `import.path_map` and must lie under a storage root, or the call fails with `ErrUnmappedTarget`.
- The asset gets `info_hash`, `acquisition_id`, `quality_score` and `ident_hints` (`Hints`: the search context, the manifest entries, the number of video files of the acquisition (`grab_files`, for the `grab_coverage` rule of `internal/identify`), the release attributes, the SeaDex mark).
- It is identified in the same transaction, with the hints as extra evidence, by the same `decide` every other asset goes through. A manual decision is never replaced.
- It is idempotent: the same input again writes nothing but the asset's acquisition columns.

A file whose name the parser flags obfuscated, and for which `AcquiredInput.Manifest` gives nothing, may be matched by exact byte length through `AcquiredInput.BySize` (`acquiredManifests`), only one-to-one: no other file of the acquisition has that length, and the catalogue entries of that length carry one base name. An accepted match is stored in `Hints.Manifest` with `matched_by: size`, and the identifier reads its name in place of the obfuscated one. A rejected one is not stored. See [docs/identification.md](../../docs/identification.md#obfuscated-usenet-releases).

`session.input` reads the stored hints, so `Reidentify` and a scan reach the same result for an acquired asset as its import did. An asset imported before 2026-12-03 has no `grab_files` and never gets a `grab_coverage` claim.

Tests: `TestImportAcquiredObfuscatedSingleFile` (one obfuscated file and one grabbed episode, two files, two episodes, a readable name; a re-identification from the stored hints), `TestImportAcquiredObfuscatedPackBySize` (unique sizes, two files of one size, one size under two catalogue names, a readable name, a readable file of the same size; a stored index hash; re-identification).

## Manual import (added 2026-12-03)

A person can import the video files of any folder of a `library` or `mount` root by hand (`POST /storage/roots/{id}/import/preview` and `/import`). Both functions take files the caller resolved (`acquire.ResolveFolder`) and make no filesystem call.

- `Engine.Preview` maps each content path through `import.path_map` onto a storage root and identifies it from its names with the stored hints and present links of a known asset, as a scan would. Among the previewed files of one release folder the folder consensus is applied in memory. Nothing is written.
- `Engine.ImportManual` records every file in one transaction: the asset (inserted with an `asset.discovered` event carrying `"by": "manual_import"`, or a known one marked available with its size; its acquisition columns and hints are left alone) and a manual identification, the same result `Confirm` writes. Every file needs at least one episode; an undecided file is left out by the caller.
- Both refuse a file under no root (`ErrUnmappedTarget`) and one inside a reference library (`ErrReferenceTarget`).

`ImportAcquired` and `ImportManual` share `recordFile`. `TestManualImport`.

Weak: an asset imported by hand from a mount has no library link and no acquisition, so a scan of a library root marks it `unreferenced` (the manual decision still ranks first when the library picks one asset per episode). The preview does not see the folder's files that are recorded but not in the previewed folder.

## Reference libraries

`ScanReference` (added 2026-12-01) lists a storage root of kind `reference`: a library another tool owns, for example a Shoko-driven symlink tree. It takes a `Lister`, an interface with `ReadDir` and nothing else, so the scanner cannot `Readlink`, `Lstat` or `Stat` anything in that tree, and it writes nothing there. It lists the root, its show folders and their season folders (two levels below the root), descends only into real directories (a symlink is a name), and reads an AniDB ID out of every file and folder name with `ReferenceAID`: `[AniDB Anime=N]`, `[anidb-N]`, `{anidb-N}` and the other spellings `internal/parse` reads as an `anidb` ID tag.

Each find is a row of `reference_entries`: `(root, aid, show folder, season folder)`. The show folder is the first path component; the season folder is the second when the ID was on a season folder or on a file inside one, and empty otherwise. A scan inserts what is new and deletes what is gone; an unchanged tree writes nothing but `storage_roots.last_scan_at` (`TestScanReference`). Nothing is deleted when a directory could not be listed or when the root comes back empty with entries on record, which is what a library on a mount that is down looks like (`ReferenceReport.Held`). An unreadable root fails the scan. Event: `reference.scanned`, only when something changed.

Jobs: `scan_reference` with the dedupe key `scan_reference:<root id>`, scheduled by `internal/app` at the scan interval. It needs no dataset. `Engine.Enqueue` and `Engine.Run` refuse a reference root: it is never imported.

Weak: a root that is really emptied keeps its entries until the root is deleted; IDs deeper than a file inside a season folder are not seen; there is no `io_counters` row for a reference scan (the calls are in the live counters of the root).

## What is stored compactly (since 2026-12-01)

- **Parses.** `media_assets.release` and `asset_sources.parsed` hold `parse.Result.Compact`: no empty field, and no `raw` when it equals the release name or the link path the row already holds. `parse.Expand` reads both the compact form and the full rendering of older rows. A parse is rendered only when a row is written, so a scan that changes nothing renders none. `asset_sources.parsed` is read by nothing (the API parses a link name again when it shows one); it records what the parser read at scan time.
- **Evidence.** The link paths and the release name an identification's evidence refers to are stored once, in `identifications.origins`; an evidence row's `provenance` is then `<scheme>:` followed by 0x1F and the index. `ExpandProvenance` gives the text back, and passes a provenance stored in full through. A provenance shorter than 16 characters after its scheme is stored as it is.
- **Events.** A scan and a re-identification write at most `import.events_per_run` (500) events of each per-file kind (`asset.discovered`; `identification.decided` for a decision Kura made itself) and end with one `scan.events_capped` event holding the number withheld per kind. A person's decision and a file sent to review are always written. `0` writes every event. An import of acquired files and a single decision are not capped.

Measured on the synthetic library of 50,000 files: 269 MB before, 154 MB after (`docs/testing.md`, "Store size and route timings").
