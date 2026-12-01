# 0006. Kura-owned symlink library with stable link names

Date: 2026-11-30. Status: Accepted.

## Context

The media server needs ordinary POSIX paths: Silo lists `.strm` files and URL media as a permanent non-goal. Silo stores the symlink path, not the target, and keys the file row on it; replacing the target behind a stable path keeps the file row, the episode and the watch state. Silo takes episode numbers from the file name. It builds deterministic IDs only from TVDB, TMDB and IMDb anchors, and it merges shows that claim the same such ID, across libraries. (`research/silo.md`, sections 3, 4, 6 and 8)

A human-readable title in an identifying path makes identity depend on something mutable, and repairing it afterwards means rewriting user data (`research/prior-art.md`, Shokofin, "Stable identity"). On the backend's mount, `rmdir` and `unlink` delete content at the provider (`research/acquisition-and-storage.md`, section 4).

## Decision

- Kura owns the published library: a symlink tree on local disk, rebuildable from the database.
- One show folder per AniDB anime. The folder name is assigned once, stored, and never changed automatically.
- One leaf symlink per episode, named with AniDB numbering and **no release details**. It points straight into the backend mount, written in the media server's path namespace.
- An upgrade retargets the same path atomically: a temporary symlink is created beside it and renamed over it.
- Sidecar `.nfo` and image files are regular files.
- No `{tvdb-N}`-style tags in paths. No TVDB, TMDB or IMDb IDs in show NFOs.
- Kura changes only entries recorded in its own manifest, and re-checks identity before each removal.
- Nothing under a mount root is ever opened, unlinked or removed.
- Destructive reconciliation is refused when a mount probe is not healthy.
- Every change is journalled: begin, one atomic filesystem change, commit. Recovery at start-up settles a pending operation.

## Consequences

- Release upgrades and storage migrations do not change what the media server sees as the item.
- A title change in the metadata does not rename a folder. Renaming is an explicit user action with known cost.
- Without provider IDs, Silo gives shows a path-derived ID and random episode IDs that last as long as the item does. Kura must protect the item (never remove a show's last link before its replacement; leave dead links dangling in an outage) and should mirror watch state.
- Silo features that need TVDB, TMDB or IMDb IDs on the item (request "in library" status, stock marker lookups) will not work for these shows.
- If an upgrade changes the container, the extension and so the path change. The episode link survives by number; this is a known edge.
- Other presentation modes are further projections of the same state and need their own trees.
- The media server still opens each new target once to probe it.
