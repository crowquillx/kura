# internal/datasets

Fetches, validates, activates and loads the mapping datasets. Mapping rows are never stored in SQL.

- Files: `<data dir>/datasets/<source>/<sha256>`. Records: `dataset_imports` (source, upstream ref, ETag, sha256, size, fetched_at, row counts, status, reject reason).
- Sources: `animap` and `anime-lists` (`datasets.Sources`), in merge order: Animap is the primary source (ADR 0033).
- `Manager.Update(ctx, source)`: HTTPS only (a redirect to `http` is refused), `If-None-Match` with the active import's ETag, 60 s timeout, 200 MB cap. `304` only refreshes `fetched_at`.
- Checksum sidecar (`Source.SHA256Sidecar`, Animap): after a `200`, `<URL>.sha256` is fetched (4 KiB cap) and its first field read as the SHA-256. A download with another checksum is recorded as `rejected` ("checksum … does not match the published …"), its bytes are not kept, and the active import stays. A sidecar that cannot be fetched or holds no SHA-256 is an error matching `ErrSidecar`: nothing is recorded or imported. A `304` fetches no sidecar. The release behind `latest` can change between the two requests; the mismatch is then a rejection and the next update fetches both again.
- `Manager.ImportFile(ctx, source, path)`: the same import from a local file, with no sidecar check.
- Validation: the file must parse, and none of the row counts `anime`, `episodes`, `links`, `segments` may fall below 90% of the active import's. A failing file is recorded as `rejected` with the reason and the active import stays. Identical bytes are reported as `unchanged`. Activation and superseding happen in one transaction.
- `Manager.Load(ctx)`: parses the active files (checking each against its recorded checksum), applies `mapping_overrides`, and returns the `mapping.Index`, the `Effective` data, a version string and the AniDB episode IDs (`EIDIndex`, a sorted list; `Effective.Episodes` is dropped once it is built). The files are parsed side by side; when several cannot be loaded, the first source's error is returned.
- `Manager.LoadFrom(ctx, prev)`: the same result. When `prev` was built from the files that are active now, only the overrides are read and applied, to `prev`'s data (`mapping.Effective.WithOverrides`): nothing is read from disk or parsed, so a stored file that went bad since shows at the next full load. `prev` does not change.

The three content-I/O exceptions in this package read or write dataset files only.
