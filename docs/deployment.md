# Deployment

**State.** Kura is a command-line program and, since 2026-11-30, a server (`kura serve`). There is a `Dockerfile` and a `compose.yaml` example in the repository. No image is published and there is no release. The image was built and started once, for `linux/amd64`; it has not been run against a real library or a real remote mount. There is no web interface yet: the server answers `/` with a page that says so, and everything is done through the API or the command line. All paths in this document are placeholders.

## Build from source

```sh
nix develop          # or: nix shell nixpkgs#go
make build           # bin/kura
bin/kura --help
```

Run it on a host that can see the library tree and the remote mount. It needs read access to both (metadata calls only) and write access to its data directory and to the library root it publishes.

## Running the server

```sh
bin/kura --data-dir /srv/kura/data serve
```

| Flag | Environment | Default | Meaning |
|---|---|---|---|
| `--data-dir` | `KURA_DATA_DIR` | `./data` | SQLite database and raw dataset files |
| `--listen` | `KURA_LISTEN` | `127.0.0.1:8484` | Listen address. No TLS. |
| `--trusted-proxy` | `KURA_TRUSTED_PROXY` | none | Comma-separated networks whose `X-Forwarded-For` and `X-Forwarded-Proto` are believed |
| `--base-url` | `KURA_BASE_URL` | none | Public origin, for example `https://kura.example` |
| `--allowed-host` | `KURA_ALLOWED_HOSTS` | none | A host name or address the server answers to, without a port. Repeatable; the flag and the variable also take a comma-separated list. `*` accepts every host. |
| `--shutdown-timeout` | | `30s` | How long running jobs may finish at shutdown |
| `--no-scheduler` | | off | Do not schedule dataset updates and scans |

What happens at start, besides: within a minute the scheduler queues a `metadata_refresh` job for the library anime whose metadata was never fetched or is due (see [Outbound services](#outbound-services)).

What happens at start: the active datasets are parsed; the publish journal of every presentation is recovered; jobs whose leases expired are queued again; then the server listens. With no dataset imported yet, the scheduler downloads them at once (an outbound HTTPS request to the dataset sources) and then daily.

First steps, with `curl` (the API is described at `/api/v1/openapi.yaml`):

```sh
# 1. Create the administrator. Works once. From the machine itself nothing
#    else is needed; from another machine, or into a container, add
#    -H 'X-Setup-Token: <token>' (see "The setup token" below).
curl -sS -X POST localhost:8484/api/v1/setup -H 'Content-Type: application/json' \
     -d '{"username":"admin","password":"<at least 10 characters, not containing the username>"}'
# 2. Sign in, then create an API key for scripts.
curl -sS -c jar -X POST localhost:8484/api/v1/auth/login -H 'Content-Type: application/json' \
     -d '{"username":"admin","password":"<the password>"}'
curl -sS -b jar -X POST localhost:8484/api/v1/auth/api-keys -H 'Content-Type: application/json' \
     -H 'Origin: http://localhost:8484' -d '{"name":"scripts"}'
# 3. From here on: -H 'X-Api-Key: <the key>'
```

Then add the storage roots (`POST /storage/roots`: the library to import as `library`, the remote mount as `mount` with its sentinel), test the mount (`POST /storage/roots/{id}/test`), scan (`POST /storage/roots/{id}/scan`), work through the review queue (`GET /identifications?status=review`), add a presentation (`POST /presentations`), look at the plan (`POST /presentations/{id}/plan`) and publish (`POST /presentations/{id}/publish`).

Behaviour to know:

- **Do first-run setup first.** Until an administrator exists, the account can be created from the machine itself, or from elsewhere with the setup token.
- **The server answers only to the names it knows.** See "Host names" below; a browser that reaches Kura under another name gets `421`.
- **Finished jobs and old events are deleted** once a day: jobs after 30 days (`retention.jobs_days`), events after 90 (`retention.events_days`); 0 keeps everything.
- **Scans are scheduled** every 15 minutes per library root (`scan.interval_minutes`; 0 disables). A scan makes metadata calls only.
- **Publishing is not automatic.** `publish.auto` is false until you set it; a scan alone never changes the published tree.
- **Behind a reverse proxy**, set `--trusted-proxy` to the proxy's address or network and `--base-url` to the public origin. Without the first, the session cookie is not marked `Secure` and the login rate limit sees only the proxy. The proxy must not buffer `/api/v1/events/stream` (the response carries `X-Accel-Buffering: no`).
- **Shutdown** on `SIGINT` or `SIGTERM` waits for running jobs up to `--shutdown-timeout`. A job cut off at the deadline runs again after the next start.

### The setup token

While no user exists, every start of `kura serve` makes a new one-time token. It is in the log, at warning level, as the attribute `setup_code`, and in the file `<data dir>/setup-token`, which only the user Kura runs as can read (mode 0600).

| Where the setup request comes from | Token |
|---|---|
| The machine Kura runs on, straight to the port (`curl localhost:8484/…`) | Not needed |
| Another machine | Needed |
| Through a reverse proxy, also one on the same host | Needed, unless the proxy is in `--trusted-proxy` and the client it reports is on loopback |
| The host of a container, through a published port | Needed: inside the container the request arrives from the bridge address |

Send it as `"setup_token"` in the body or as the header `X-Setup-Token`. `GET /api/v1/setup/status` answers `token_required` for the caller. The token stops working and the file is removed as soon as the administrator exists; a restart before that makes a new one.

```sh
cat /srv/kura/data/setup-token          # or: docker compose logs kura | grep setup_code
```

### Host names

A request is answered only when its `Host` header names the server. This is the defence against DNS rebinding ([security.md](security.md#dns-rebinding)). Any other name gets `421 Misdirected Request`.

| Reached as | Needed |
|---|---|
| `http://localhost:8484`, `http://127.0.0.1:8484` | Nothing |
| `http://<IP address>:8484` | Nothing when `--listen` is a wildcard address such as `0.0.0.0:8484` (the container default). With a specific `--listen` address, only that address. |
| `http://nas.home.example:8484`, or any other name | `--allowed-host nas.home.example` |
| `https://kura.example` through a reverse proxy that passes `Host` on | `--base-url https://kura.example` (which also serves the CSRF check), or `--allowed-host kura.example` |
| `http://kura:8484` from another container | `--allowed-host kura` |

Several names: repeat the flag, or separate them with commas (`KURA_ALLOWED_HOSTS=nas.home.example,kura`). `kura healthcheck` uses loopback and needs nothing.

## Docker

```sh
docker build -t kura:local .
docker compose up -d          # after editing the paths in compose.yaml
```

| Property | Value |
|---|---|
| Base | `gcr.io/distroless/static-debian12:nonroot`: no shell, no package manager |
| User | UID and GID 65532; override with `user:` to match the owner of the mounted directories |
| Volume | `/data` |
| Port | 8484 (`KURA_LISTEN=0.0.0.0:8484` inside the image) |
| Health check | `kura healthcheck`, which requests `/api/v1/health` over loopback |
| First-run setup | Needs the setup token, from `docker compose logs` or `<data volume>/setup-token` |
| Host names | IP addresses and `localhost` work as they are; set `KURA_ALLOWED_HOSTS` for any other name |
| Size | 26.5 MB (`linux/amd64`, measured 2026-11-30) |
| Web interface | Not included: the build has no Node stage because `web/` has no sources yet |

Checked once on 2026-11-30: the image builds, a container with a read-only root filesystem and all capabilities dropped becomes healthy, answers `/api/v1/health`, and exits 0 on `SIGTERM`. Not checked: any bind mount, `rslave` propagation, a real library, `linux/arm64`. The Dockerfile cross-compiles from `TARGETARCH`, so a multi-architecture build with `docker buildx` is expected to work; it has not been run and is a later task, as is publishing an image.

The image contains CA certificates from the base image and nothing to add more with. A media server behind a private certificate authority is not reachable over HTTPS from this image.

## Target deployment

Two supported forms:

| Form | Contents | State |
|---|---|---|
| Single binary | One static Go binary. SQLite through `modernc.org/sqlite`, so no C library is needed. | Exists, without the web interface |
| Docker Compose | The same binary in an image, running as a non-root user. | Exists for `amd64`, built locally; `arm64` and a published image are planned |

No PostgreSQL, Redis, message broker or orchestrator is required.

### Directories

| Directory | Access | Contents |
|---|---|---|
| Data | Read-write | SQLite database, raw dataset files, logs. Back this up. |
| Library root | Read-write | The published symlink tree and sidecars. Local disk. Rebuildable. |
| Remote mount | Read-only | The backend's FUSE mount. Kura makes metadata calls only. |
| Existing library (optional) | Read-only | A tree managed by another program, for import. |

### Compose file

[`compose.yaml`](../compose.yaml) in the repository root is the example, with comments on each mount. Its paths are placeholders. In outline:

```yaml
services:
  kura:
    image: kura:local              # built locally; no image is published
    user: "1000:1000"              # not root
    ports:
      - "127.0.0.1:8484:8484"      # loopback only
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
3. **Scan requests.** Kura translates a changed library directory into the media server's path before calling the scan API. This is the `path_map` of the media-server settings (`PUT /api/v1/settings/media-server`): one entry from the presentation root as Kura sees it to the same directory as the media server sees it. A directory under no entry is sent unchanged.

In the server, the first two are the `path` and `media_path` of each storage root, and the `import.path_map` setting for links that were written in yet another namespace.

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

On the Kura side, the connection is configured with `PUT /api/v1/settings/media-server`: `enabled`, `base_url`, `api_key` (a Silo admin API key; write-only), an optional `library_id` and the `path_map`. `POST /api/v1/settings/media-server/test` calls Silo's scan capability endpoint with the key. A pass shows that Silo accepted the key; it does not show that scans work. Kura refuses to send requests to link-local addresses; private addresses are allowed unless `network.allow_private` is set to false.

## Outbound services

Every outbound request Kura can make, by destination. All go through `internal/netguard` (no redirects, no proxy from the environment, link-local addresses refused, URL-free errors). A deployment that restricts egress needs the hosts of the rows it leaves on.

| Destination | What for | Default | Switch |
|---|---|---|---|
| The dataset sources (`raw.githubusercontent.com` for Anime-Lists, `github.com` release downloads for Animap) | Mapping datasets, daily | On | `datasets.update_interval_hours` = 0 |
| `graphql.anilist.co` | Show metadata and franchise relations. AniList's official public GraphQL API; no account. At most 20 requests a minute, up to 50 anime per request, everything cached in SQL | **On** | `metadata.anilist.enabled` |
| `api.ani.zip` | Episode titles, air dates, overviews, stills. **An unofficial, undocumented community service with no published terms**; it can change or stop without notice. At most one request a second; a reply is cached for a week (a day for an airing anime) and never asked for twice within twelve hours | **On** | `metadata.anizip.enabled` |
| `s4.anilist.co`, `artworks.thetvdb.com`, `image.tmdb.org` | Images named by the two services above: covers, banners, backdrops, one still per library episode. `https` only, this allow-list only, 10 MiB a file, at most two a second, each file once | **On** | `metadata.images`; `metadata.episode_thumbnails` for the stills alone |
| `api.anidb.net` (HTTP and UDP), `cdn.anidb.net` | AniDB metadata, file lookups, posters | Off until a client is registered ([anidb.md](anidb.md)) | `PUT /settings/anidb`; `metadata.anidb_images` |
| The media server | Scan requests after a publish | Off until configured | `PUT /settings/media-server` |
| Indexers, download backends, SeaDex, the external index | Acquisition | Off until configured | Their own settings ([acquisition.md](acquisition.md)) |

Switching a metadata source off stops the requests; what is already stored stays in use, and the published sidecars stay. With both off and no AniDB client, a new anime is published with the dataset title and its numbers only, and in a franchise presentation as a show of its own.

What leaves the machine in a metadata request: AniList receives AniList IDs (of library anime and of the anime related to them); ani.zip receives AniDB anime IDs; the image hosts receive image URLs those services returned. No file name, path, account or token is sent, and the `User-Agent` is `kura (anime library manager)`.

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

Planned (Phase 5). The database and configuration are the backup. The database now also holds the administrator's password hash, session and API-key hashes, and the media-server API key in clear: protect a copy of it accordingly. After restoring them, `kura publish` rebuilds the library tree; stored folder names make the rebuilt paths identical. Raw dataset files are fetched again by `kura datasets update`.
