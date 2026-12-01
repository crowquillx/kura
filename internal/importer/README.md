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

States: target present → `available`; mount healthy and target gone → `missing` with `missing_since` set once; mount not healthy → an available asset becomes `mount_unavailable`, a missing one stays missing, sizes and identifications are untouched. Rows are never deleted. A link that disappears is marked `present = 0`, and only when the walk had no errors.

A manual identification (`Engine.Confirm`, `Engine.ConfirmProvisional`, or `Engine.SetStatus` for `rejected` and `ignored`) is never replaced. This is checked where the row is written: `persist` reads the asset's current identification again inside its write transaction, so a run that loaded its view before a person decided still leaves that decision alone. `ReleaseFolder` gives the scope value of a `release_folder` match rule for an asset. `Engine.Reidentify` (`kura identify --rerun`) recomputes every asset and writes only results that differ; the old row is kept with `superseded_by` set. `Engine.ReidentifyScope` does the same for a `Scope`: a list of asset IDs, or one release folder.

## Source findings

An identification with reason `source_link_conflict` carries findings: library links that point at the file under the wrong episode (`identify.SourceFinding`). `syncFindings` makes the open rows of `asset_source_findings` for the asset equal to them: a new finding is inserted with `detected_at`, one that no longer holds gets `resolved_at`, an unchanged one is left alone. Rows are never deleted. A finding is also resolved when its link disappears from the library or moves to another asset, and when the asset gets a decision without findings, a manual one included: the finding was derived from an automatic claim that no longer stands. Events: `source_finding.detected`, `source_finding.resolved`.

## Provisional anime

`Engine.ConfirmProvisional` records a person's decision that an asset is episodes of an anime the datasets do not know (review reason `unknown_anime`). The `anime` row has `anidb_aid` NULL and `provisional = 1`; a provisional anime with the same normalised title is reused, so the files of one show share a row. Episodes are addressed by `(anime row, kind, number)`. `episode_count`, when the person gave one, is stored and bounds the regular episode numbers.

`Engine.PromoteAnime(animeID, aid)` binds the row to an AniDB anime in one transaction: it sets `anidb_aid` and `provisional = 0`, takes type, year and titles from the dataset record (the person's title stays as a title of type `provisional`), fills `anidb_eid` where the datasets know it, and renames the keys of the anime's published links from `ep:p<row>:` to `ep:<aid>:`. Episodes keep their kind and number, which are AniDB coordinates from then on, so each must exist in the dataset record (`ErrEpisodeRange` otherwise). `folder_name` is not touched. It refuses an AniDB ID another row already has (`ErrAIDInUse`): merging two rows is not implemented.

Idempotence: a second run over an unchanged tree writes no state rows and no events; the `Stat` calls of step 7 are made again and counted, and write nothing. It does write the run records: `storage_roots.last_scan_at`, one `io_counters` row per storage root, and its `jobs` row.

Jobs: a scan is a `scan_root` job with the dedupe key `scan_root:<root id>`, whoever queues it. The command line's `import` and the server's scheduled and requested scans therefore share one key per root and cannot overlap. `Enqueue` queues one; `RunJob` leases that job by its ID, heartbeats between batches of 500 assets, and completes with the lease epoch. It returns `ErrJobTaken` when a running server's worker leased the job first.

The release name is parsed from the content path inside its mount without the root's sentinel directory (`__all__`), which belongs to the mount and not to any release.

`TestPerformanceSynthetic` (skipped under `-short` and under the race detector) imports 1,000 anime, 25,000 episodes and 50,000 assets on a `MemFS`.

## Acquired files

`Engine.ImportAcquired` (added 2026-11-30) records the files of one acquisition. The caller has resolved them (`acquire.ResolveFolder`); this function makes no filesystem call.

- Each file's content path is translated with `import.path_map` and must lie under a storage root, or the call fails with `ErrUnmappedTarget`.
- The asset gets `info_hash`, `acquisition_id`, `quality_score` and `ident_hints` (`Hints`: the search context, the manifest entries, the release attributes, the SeaDex mark).
- It is identified in the same transaction, with the hints as extra evidence, by the same `decide` every other asset goes through. A manual decision is never replaced.
- It is idempotent: the same input again writes nothing but the asset's acquisition columns.

`session.input` reads the stored hints, so `Reidentify` and a scan reach the same result for an acquired asset as its import did.
