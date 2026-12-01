# internal/importer

Walks a `library` storage root, turns every video link and file into an asset, identifies it and stores the result. The `Engine` is built from an `fsmeta.FS`, which cannot open a file; `TestNoContentReads` checks the source as well.

Per video entry (`mkv mp4 avi m4v webm ts mov ogm wmv flv`):

1. symlink: one `Readlink`; the target is made absolute, passed through the path map (setting `import.path_map`) and assigned to the storage root that contains it. A target under no root is counted as `unmapped_targets` and skipped.
2. one `Stat` per distinct target, for size and mtime, only when the mount's probe is healthy.
3. regular file: an asset in the library root itself (local media), one `Lstat`.
4. the asset and its source link are inserted or updated only when something differs.
5. a new asset, or one whose set of links changed, is identified (`internal/identify`); the identification, its evidence and, for `auto`, its `asset_episodes` are stored. `anime` and `episodes` rows are created on demand from the dataset records.

States: target present → `available`; mount healthy and target gone → `missing` with `missing_since` set once; mount not healthy → an available asset becomes `mount_unavailable`, a missing one stays missing, sizes and identifications are untouched. Rows are never deleted. A link that disappears is marked `present = 0`, and only when the walk had no errors.

A manual identification (`Engine.Confirm`, or `Engine.SetStatus` for `rejected` and `ignored`) is never replaced. `ReleaseFolder` gives the scope value of a `release_folder` match rule for an asset. `Engine.Reidentify` (`kura identify --rerun`) recomputes every asset and writes only results that differ; the old row is kept with `superseded_by` set.

Idempotence: a second run over an unchanged tree writes no state rows and no events. It does write the run records: `storage_roots.last_scan_at`, one `io_counters` row per storage root, and its `jobs` row.

Jobs: `Enqueue` uses the dedupe key `import:root:<name>`; `RunQueued` leases, heartbeats between batches of 500 assets, and completes with the lease epoch.

The release name is parsed from the content path inside its mount without the root's sentinel directory (`__all__`), which belongs to the mount and not to any release.

`TestPerformanceSynthetic` (skipped under `-short` and under the race detector) imports 1,000 anime, 25,000 episodes and 50,000 assets on a `MemFS`.
