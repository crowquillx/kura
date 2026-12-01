# 0008. Silo plugin boundary: metadata only

Date: 2026-11-30. Status: Accepted. Set by the project owner.

## Context

Silo's plugin SDK offers many capability types, including `scan_source.v1`, through which a plugin reports changed paths for the host to scan. A Silo plugin is a native binary that runs as the Silo OS user with no filesystem or network sandbox, and is usually distributed through a public catalog (`research/silo.md`, section 1). The research recommended a Kura plugin with `scan_source.v1` fed from Kura's change journal (same report, "Incremental updates").

The owner's requirement is that nothing distributed as a public Silo plugin from this project handles media files.

## Decision

- Any Silo plugin from this project is limited to **metadata-type capabilities**: `metadata_provider.v1` for AniDB titles, episodes and artwork, `request_router.v1`, and `watch_sync_provider.v1`.
- A plugin must not create, move or serve media files or symlinks. All file handling stays in the Kura application.
- Kura itself calls Silo's `POST /api/v2/scan` for targeted scans. There is no `scan_source.v1` plugin.
- If a future plugin had to handle streaming files, it would live in a private repository and stay out of public plugin catalogs.
- Scan-time probing is addressed upstream, not by a plugin: (a) propose a small per-library "defer probe to first playback" flag that uses the existing `PlaybackProbeEnsurer`, kept as a documented patch until merged; (b) until then, document that Silo reads a bounded amount per new file while Kura reads zero.

This supersedes the research recommendation to ship a `scan_source.v1` plugin.

## Consequences

- Kura needs a Silo admin API key to request scans, and must queue and retry those requests itself. The scan API is not retry-safe, but a repeated scan of unchanged files is cheap.
- Kura loses the replay marker that `scan_source.v1` would have provided. A periodic full scan on the Silo side is the repair path, and realtime monitoring covers most changes.
- Most metadata can be delivered with NFO and image sidecars and no plugin at all. A plugin is needed only for requests, watch sync, and metadata that sidecars cannot carry.
- The plugin, if built, is small and auditable: it forwards host calls to Kura's API and touches no file.
- Zero scan-time reads on the Silo side depend on an upstream change that has not been proposed or accepted yet.
