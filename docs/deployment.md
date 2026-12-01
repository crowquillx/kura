# Deployment

**State.** There is no Docker image, no release and no server process yet. Today Kura is a command-line program built from source. Everything under "Target deployment" is the plan, and the Compose file is illustrative. All paths in this document are placeholders.

## Today: build from source

```sh
nix develop          # or: nix shell nixpkgs#go
make build           # bin/kura
bin/kura --help
```

Run it on a host that can see the library tree and the remote mount. It needs read access to both (metadata calls only) and write access to its data directory and to the library root it publishes.

## Target deployment

Two supported forms, both planned:

| Form | Contents |
|---|---|
| Single binary | One static Go binary with the web interface embedded. SQLite through `modernc.org/sqlite`, so no C library is needed. |
| Docker Compose | The same binary in an image for `amd64` and `arm64`, running as a non-root user. |

No PostgreSQL, Redis, message broker or orchestrator is required.

### Directories

| Directory | Access | Contents |
|---|---|---|
| Data | Read-write | SQLite database, raw dataset files, logs. Back this up. |
| Library root | Read-write | The published symlink tree and sidecars. Local disk. Rebuildable. |
| Remote mount | Read-only | The backend's FUSE mount. Kura makes metadata calls only. |
| Existing library (optional) | Read-only | A tree managed by another program, for import. |

### Illustrative Compose file

Not runnable: no image is published. It shows the mounts and their options.

```yaml
services:
  kura:
    image: kura:example            # placeholder; no image exists yet
    user: "1000:1000"              # not root
    volumes:
      - /srv/kura/data:/data
      - /srv/kura/library:/library
      - type: bind
        source: /mnt/remote
        target: /mnt/remote
        read_only: true
        bind:
          propagation: rslave
      - /srv/media/anime:/import/anime:ro
    # no privileged mode, no added capabilities, no /dev/fuse
```

The media server needs the same two trees: the library root, and the remote mount with `rslave`.

## Mount propagation

### The requirement

The bind mount of the remote filesystem into the Kura container must use **`rslave`** propagation (or `rshared`). The same applies to the media server's container.

### Why

A container's bind mount is a snapshot of the host's mount tree at the moment the container starts. With the default `private` propagation, mounts that appear later under that path on the host do not appear inside the container.

A FUSE mount is created by a process, often in another container, and it comes and goes: the backend restarts, the mount is re-established, or it is created after Kura has started. With private propagation the container keeps seeing whatever was there at start: usually an empty directory on the host's disk.

That failure is dangerous in a specific way. Every symlink target looks missing at once, which is indistinguishable from a mass deletion. Kura's mount probe exists to catch it (an unmounted root has the same device ID as its parent, lists nothing, or lacks its sentinel), and `rslave` exists to stop it happening in the first place.

`rslave` means mount events propagate from the host into the container and not back. Kura never mounts anything, so it does not need `rshared`.

### What the backend needs

For `rslave` to work, the host path must itself be a shared mount, and the container that creates the FUSE mount must bind it with `rshared` so the mount reaches the host. That container also needs `/dev/fuse` and the capability to mount. Kura needs neither.

On Unraid, paths under the user-share filesystem have their own propagation behaviour; follow the backend's own guidance for where to place the mount. Not verified by this project.

### Read-only

Mount the remote filesystem read-only into Kura. Kura only ever calls `readdir`, `lstat`, `stat` and `readlink` there, and a read-only mount is a second barrier against the one mistake that costs data: on Decypharr's mount, `rmdir` and `unlink` delete content at the provider.

Whether the read-only flag applies to mounts that propagate in after the container starts depends on the Docker and kernel versions (recursive read-only binds). **Unverified.** Treat it as defence in depth, not as the control. The control is in Kura: the publisher refuses to change anything under a mount root.

### Checking it

After the backend's mount is up and after a backend restart, the sentinel should be visible from inside the Kura container. For Decypharr that is `version.txt` at the mount root and a non-empty `__all__` directory. If the directory is empty inside the container but populated on the host, propagation is wrong.

## Path namespaces

A symlink stores a path as text. Whoever follows the link resolves that text in **its own** filesystem view. The reader of Kura's links is the media server, so:

> **A link target must be a path that is valid inside the media server's container.**

Kura may see the same mount at a different path. Each storage root therefore has two paths (`storage_roots.path` and `storage_roots.media_path`), and `fsmeta.PathMap` translates between the namespaces, longest prefix first, in both directions. It is lexical, and it rejects relative paths, any `..` component and paths under no mapping.

| | Kura's view | Media server's view |
|---|---|---|
| Remote mount | `/mnt/remote` | `/mnt/remote` (simplest) or another path |
| Library root | `/library` | `/media/anime` (example) |

Three things must line up:

1. **Targets.** Kura writes the target using the media server's path for the mount.
2. **Kura's own checks.** Kura translates that target back to its own view before `Lstat`.
3. **Scan requests.** Kura translates a changed library directory into the media server's path before calling the scan API.

**Recommendation:** mount the remote filesystem at the same absolute path in every container that touches it: the backend, Kura and the media server. Then targets are valid everywhere, links also resolve from the host and from inside Kura, and the mapping is the identity. Use different paths only when you must.

Symptoms of a wrong mapping: links that resolve on the host but not in the media server; a media-server scan that reports every file as a walk failure; scan requests that match no library.

The library root must be on local disk, not on the remote mount and not on a network filesystem. The media server's realtime monitoring watches local folders only, and a library root that stays reachable when the remote mount dies is what keeps the media server from treating an outage as an empty library (`research/silo.md`, section 3).

## Backend settings that matter to Kura

Planned guidance for Phase 3, from `research/acquisition-and-storage.md`. Check the version of the deployed backend first; the research describes Decypharr `v2.7.2`.

| Decypharr setting | Value | Reason |
|---|---|---|
| A category for Kura | One fixed name | Kura submits everything under it. |
| `use_auth` | On | Otherwise every request passes. |
| `folder_naming` | `infohash` | Removes folder-name collisions and makes the mount path computable and stable across a database rebuild. |
| `skip_multi_season` | `true` | Otherwise a multi-season pack is split into synthetic entries. |
| `download_uncached` | A deliberate choice | The add is the cache check; with this off, an uncached add is rejected with a typed error. |
| `skip_pre_cache` | Operator's choice | When off, Decypharr reads the first and last 2 MB of up to five files on completion. |
| Hearsay `publish` and `participate` | Operator's choice | On by default; they publish cache hits and misses to a peer network. |

## Media-server settings

See [silo-integration.md](silo-integration.md#library-settings-on-the-silo-side). Not validated live.

## Reference deployment

The deployment Kura is first being built against, described generically. It is an example of the environment, not a requirement.

| Component | Role |
|---|---|
| An Unraid host | Runs everything in containers. |
| Decypharr | Provides a FUSE mount backed by Real-Debrid, AllDebrid and usenet providers. |
| A Sonarr instance | Currently manages five long-running anime, about 1,100 files. TVDB-ordered. Its library is `Series (Year) [tvdbid-N]/Season NN/…` symlinks into `<mount>/__all__/<release>/<file>`. |
| Silo | The media server. |
| A separate Shoko and hardlink stack | Manages local anime. It cannot be used for the debrid files, because Shoko must hash every byte. |

Phase 1 imports the Sonarr tree read-only and publishes a second, AniDB-ordered tree beside it. Sonarr keeps acquiring until Phase 3.

### The workarounds Kura exists to remove

| Workaround in the reference deployment | What replaces it |
|---|---|
| The TVDB season model, and churn when TVDB renumbers | AniDB coordinates as identity; seasons only in presentations |
| Sonarr mis-imports that nobody notices | Library numbering cross-checked against release numbering; disagreement goes to review |
| Full-file hashing to identify a file | Hashless identification from metadata |
| Separate download-client categories for cached and uncached adds | One Kura category; the add is the cache check, with a typed result |
| A Torznab shim to feed SeaDex picks to Sonarr | SeaDex as a native release-preference source |
| Custom-format regex blocks to reject junk releases | Typed attributes with typed hard rejections |
| A hardlink mirror, a virtual-filesystem plugin and a daily database hygiene job | One symlink library that Kura owns and can rebuild |
| Scan stalls from `ffprobe` on remote libraries | Stable paths so files are probed once; a proposed "defer probe" flag upstream |

The last row is only partly solved today. See [silo-integration.md](silo-integration.md#the-probing-gap).

## Backup and restore

Planned (Phase 5). The database and configuration are the backup. After restoring them, `kura publish` rebuilds the library tree; stored folder names make the rebuilt paths identical. Raw dataset files are fetched again by `kura datasets update`.
