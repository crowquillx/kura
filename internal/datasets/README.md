# internal/datasets

Fetches, validates, activates and loads the mapping datasets. Mapping rows are never stored in SQL.

- Files: `<data dir>/datasets/<source>/<sha256>`. Records: `dataset_imports` (source, upstream ref, ETag, sha256, size, fetched_at, row counts, status, reject reason).
- Sources: `anime-lists` and `animap` (`datasets.Sources`).
- `Manager.Update(ctx, source)`: HTTPS only (a redirect to `http` is refused), `If-None-Match` with the active import's ETag, 60 s timeout, 200 MB cap. `304` only refreshes `fetched_at`.
- `Manager.ImportFile(ctx, source, path)`: the same import from a local file.
- Validation: the file must parse, and none of the row counts `anime`, `episodes`, `links`, `segments` may fall below 90% of the active import's. A failing file is recorded as `rejected` with the reason and the active import stays. Identical bytes are reported as `unchanged`. Activation and superseding happen in one transaction.
- `Manager.Load(ctx)`: parses the active files (checking each against its recorded checksum), applies `mapping_overrides`, and returns the `mapping.Index`, the `Effective` data, a version string and the AniDB episode IDs.

The three content-I/O exceptions in this package read or write dataset files only.
