# Deployment

**State.** Kura is a command-line program and, since 2026-11-30, a server (`kura serve`) with the web interface embedded. The repository holds a `Dockerfile`, a reference Compose file and an Unraid template ([`deploy/`](../deploy/README.md)), and workflows that build and publish a multi-architecture image and release binaries. **No release has been made and no image has been published** (2026-12-01): the workflows have been linted, not run. The image was built locally for `linux/amd64` and `linux/arm64` and started on `linux/amd64` only. All paths in this document are placeholders.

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
| `--allowed-host` | `KURA_ALLOWED_HOSTS` | none: every host | A host name or address the server answers to, without a port. Repeatable; the flag and the variable also take a comma-separated list. Without it the server answers to every `Host`; with it, only to the names in "Host names" below. `*` accepts every host. |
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
     -d '{"username":"admin","password":"<any password>"}'
# 2. Sign in, then create an API key for scripts.
curl -sS -c jar -X POST localhost:8484/api/v1/auth/login -H 'Content-Type: application/json' \
     -d '{"username":"admin","password":"<the password>"}'
curl -sS -b jar -X POST localhost:8484/api/v1/auth/api-keys -H 'Content-Type: application/json' \
     -H 'Origin: http://localhost:8484' -d '{"name":"scripts"}'
# 3. From here on: -H 'X-Api-Key: <the key>'
```

An API key can also be made on the command line, before any account exists, by whoever can write the data directory:

```sh
kura --data-dir /data apikey create --name scripts                        # full access
kura --data-dir /data apikey create --name silo-plugin --scope read:mapping
kura --data-dir /data apikey list
kura --data-dir /data apikey revoke --id 2
```

`create` prints the key once, alone on standard output (`KEY=$(kura ... apikey create --name scripts)`), and a line about it on standard error; the key is not logged and only its SHA-256 is stored. Such a key is a "system" key, owned by no user. A running server on the same data directory accepts it at once and refuses it at once after `revoke`; no restart is needed. In a container: `docker exec <container> kura --data-dir /data apikey create --name scripts`. The administrator sees and can revoke system keys under Settings → API keys.

Then add the storage roots (`POST /storage/roots`: the library to import as `library`, the remote mount as `mount` with its sentinel), test the mount (`POST /storage/roots/{id}/test`), scan (`POST /storage/roots/{id}/scan`), work through the review queue (`GET /identifications?status=review`), add a presentation (`POST /presentations`), look at the plan (`POST /presentations/{id}/plan`) and publish (`POST /presentations/{id}/publish`).

Behaviour to know:

- **Do first-run setup first.** Until an administrator exists, the account can be created from the machine itself or the local network, or from elsewhere with the setup token.
- **The server answers to any name by default.** See "Host names" below; `--allowed-host` restricts it.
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
| Another machine on the local network (a private, link-local or Tailscale address) | Not needed |
| A machine outside the local network | Needed |
| Through a reverse proxy | Not needed when the client address is local: the one a trusted proxy reports, or, for a proxy that is not trusted, the first address of `X-Forwarded-For` |
| The host of a container, through a published port | Not needed: the request arrives from the bridge address, which is private |

Send it as `"setup_token"` in the body or as the header `X-Setup-Token`. `GET /api/v1/setup/status` answers `token_required` for the caller. The token stops working and the file is removed as soon as the administrator exists; a restart before that makes a new one.

```sh
cat /srv/kura/data/setup-token          # or: docker compose logs kura | grep setup_code
```

### Host names

By default the server answers to every `Host`, so `http://kura`, an address or a Tailscale name works with no setting ([ADR 0025](adr/0025-home-network-security-defaults.md)). To restrict it (the defence against DNS rebinding, [security.md](security.md#dns-rebinding)), give `--allowed-host`; then a request is answered only when its `Host` names the server, and any other name gets `421 Misdirected Request`. With `--allowed-host` set:

| Reached as | Needed |
|---|---|
| `http://localhost:8484`, `http://127.0.0.1:8484` | Nothing |
| `http://<IP address>:8484` | Nothing when `--listen` is a wildcard address such as `0.0.0.0:8484` (the container default). With a specific `--listen` address, only that address. |
| `http://nas.home.example:8484`, or any other name | `--allowed-host nas.home.example` |
| `https://kura.example` through a reverse proxy that passes `Host` on | `--base-url https://kura.example` (which also serves the CSRF check), or `--allowed-host kura.example` |
| `http://kura:8484` from another container | `--allowed-host kura` |

Several names: repeat the flag, or separate them with commas (`KURA_ALLOWED_HOSTS=nas.home.example,kura`). `kura healthcheck` uses loopback and needs nothing.

## Docker

The install, upgrade and rollback procedure is in [deploy/README.md](../deploy/README.md). This section describes the image.

```sh
make image                    # docker build, tagged kura:local, for this machine
make smoke                    # build, start, wait for health, check / and its headers, stop
make image-multiarch          # linux/amd64 and linux/arm64, nothing pushed
```

| Property | Value |
|---|---|
| Base | `gcr.io/distroless/static-debian12:nonroot`: no shell, no package manager |
| User | UID and GID 65532 by default. Any other pair works when `/data` is a mount that user can write: `user:` in Compose, `--user` with `docker run` |
| Volume | `/data` |
| Port | 8484 (`KURA_LISTEN=0.0.0.0:8484` inside the image) |
| Health check | `kura healthcheck`, which requests `/api/v1/health` over loopback |
| First-run setup | No token from the local network; from elsewhere the setup token, from `docker logs` or `<data directory>/setup-token` |
| Host names | Every name works; set `KURA_ALLOWED_HOSTS` to restrict them |
| Web interface | Embedded: a Node stage builds `web/` and the Go build embeds the result |
| Architectures | `linux/amd64`, `linux/arm64` |
| Size | 30.5 MB unpacked, 7.8 MB compressed (`linux/amd64`, measured 2026-12-01); 7.2 MB compressed for `linux/arm64` |
| Labels | The OCI set: title, description, source, licences, version; a release adds revision and created |

### How the image is built

Three stages. The interface is built on the build platform (it is static files). The Go stage also runs on the build platform and cross-compiles from `TARGETOS` and `TARGETARCH`, and the runtime stage has no `RUN` instruction, so a build for both architectures needs no emulation.

The binary is built with `CGO_ENABLED=0 -trimpath -buildvcs=false -ldflags "-s -w -buildid= -X main.version=<VERSION> -X main.commit=<COMMIT> -X main.date=<DATE>"`: static, stripped, with no local path, no checkout state and no build ID in it, so the same sources, the same compiler and the same three build arguments give the same binary. The base images are named by tag, not by digest; a rebuild after a base image moved gives a different image around the same binary.

| Build argument | Meaning |
|---|---|
| `VERSION` | What `/api/v1/health` and the start-up log line report. Default `dev`. A release passes the tag without its `v` |
| `COMMIT` | The short commit hash the binary reports. Default `unknown` (the build context has no `.git`) |
| `DATE` | The build time the binary reports, UTC, RFC 3339. Default `unknown`. A release passes the time of the tagged commit |
| `SOURCE_DATE_EPOCH` | BuildKit takes image timestamps from it. A release passes the time of the tagged commit |

**The binary reports its version, commit and build date.** `cmd/kura/serve.go` has three variables for the linker to set: `main.version`, `main.commit` (the short commit hash) and `main.date` (UTC, RFC 3339). `kura version`, `kura --version`, the start-up log line and `/api/v1/health` (`version`, `commit`, `build_date`) report them; a build that was not told the last two reports `unknown`. `make build`, `make release-build` and `make image` pass `git rev-parse --short HEAD` and the current UTC time; the release and nightly workflows pass the commit time instead of the clock, so a rebuild of the same commit gives the same binary. The image labels `org.opencontainers.image.revision` and `.created` are still set by the release workflow.

The stage `binary` holds only the executable. `docker buildx build --target binary --platform linux/amd64,linux/arm64 --output type=local,dest=out .` writes `out/linux_amd64/kura` and `out/linux_arm64/kura`; the release workflow takes its binaries this way, so a released binary is the one inside the released image.

Checked on 2026-12-01, on `linux/amd64` with Docker 29:

- `docker buildx build --platform linux/amd64,linux/arm64` succeeds without QEMU or binfmt on the machine, and gives a statically linked binary for each architecture. **The `linux/arm64` image was built, never started.**
- `scripts/smoke.sh` passes as the calling user and as `--user 99:100`, with a bind-mounted `/data`, a read-only root filesystem, all capabilities dropped and a 512 MB limit: healthy, `/api/v1/health` answers with the built version, `/` serves the interface with the Content-Security-Policy header, a request for `Host: kura` is answered (no `--allowed-host`), `setup-token` has mode 0600, exit 0 on `SIGTERM`.
- Not checked: a real remote mount, a real library, `rslave` with a mount that appears later.

The image contains CA certificates from the base image and nothing to add more with. A media server behind a private certificate authority is not reachable over HTTPS from this image.

## Releases and published images

Check the Release workflow for the tag before deploying. A pushed tag can exist while CI or packaging is still running.

| What | Where | Made by |
|---|---|---|
| Image `ghcr.io/crowquillx/kura:<version>` and `:latest`, `linux/amd64` and `linux/arm64`, with an SBOM and a provenance attestation | GitHub Container Registry | `.github/workflows/release.yml`, on a tag `v*` |
| `kura_<version>_linux_amd64.tar.gz`, `kura_<version>_linux_arm64.tar.gz`, `SHA256SUMS` | The GitHub release of the tag | The same workflow |
| Image `ghcr.io/crowquillx/kura:nightly` from `main` | GitHub Container Registry | `.github/workflows/nightly.yml`: on every push to `main` that changes more than documents (amd64), Mondays (amd64 and arm64) and on request (amd64 only unless the run asks for both). Each run replaces the tag; runs queue and are never cancelled |

To release version `X.Y.Z`:

1. In `CHANGELOG.md`, rename `## [Unreleased]` to `## [X.Y.Z] - <date>` and start a new empty `## [Unreleased]` above it. The workflow takes the release notes from that section (`scripts/changelog.sh X.Y.Z`) and stops before building anything when it is missing or empty.
2. Commit, then `git tag vX.Y.Z` and `git push origin vX.Y.Z`.
3. The workflow runs the whole of CI on the tag, then publishes the image and the binaries, then creates the release. A tag with a hyphen (`v0.3.0-rc.1`) gives a pre-release and leaves `latest` alone.

A release that failed part-way can be repeated from the Actions page (Release → Run workflow → the tag); every step can run twice.

Verifying a download and looking at what is attached to an image:

```sh
sha256sum -c SHA256SUMS --ignore-missing
docker buildx imagetools inspect ghcr.io/crowquillx/kura:X.Y.Z                                  # platforms, attestations
docker buildx imagetools inspect ghcr.io/crowquillx/kura:X.Y.Z --format '{{ json .SBOM }}'
docker buildx imagetools inspect ghcr.io/crowquillx/kura:X.Y.Z --format '{{ json .Provenance }}'
```

The SBOM and the provenance are BuildKit attestations stored in the registry beside the image. They are not signed GitHub artifact attestations (`gh attestation verify` finds nothing): GitHub offers those to private repositories only on its Enterprise plan, so the workflow does not ask for them.

### Pulling the image

**The package is private.** A container package published from a workflow is linked to its repository and inherits the repository's visibility, and `crowquillx/kura` is private. An anonymous `docker pull` is refused. A host logs in once:

1. Create a personal access token **(classic)** with the scope `read:packages`, on a GitHub account that can read the repository. The registry does not accept fine-grained tokens.
2. On the host, as the user that runs Docker:

   ```sh
   docker login ghcr.io -u <github user name>      # the token is the password
   docker pull ghcr.io/crowquillx/kura:<version>
   ```

The login is kept in that user's `~/.docker/config.json`; treat the file as a credential and keep the token out of Compose files and templates. If the repository is made public later, the package stays private until its own visibility is changed under the package's settings. Not exercised: there is no package yet.

## Target deployment

Two supported forms:

| Form | Contents | State |
|---|---|---|
| Single binary | One static Go binary with the web interface embedded. SQLite through `modernc.org/sqlite`, so no C library is needed. | Exists; release archives are built by the release workflow, which has not run |
| Docker Compose | The same binary in an image, running as a non-root user. | Exists; the image builds for `amd64` and `arm64` and has run on `amd64`. Not published yet |

No PostgreSQL, Redis, message broker or orchestrator is required.

### Directories

| Directory | Access | Contents |
|---|---|---|
| Data | Read-write | SQLite database, raw dataset files, logs. Back this up. |
| Library root | Read-write | The published symlink tree and sidecars. Local disk. Rebuildable. |
| Remote mount | Read-only | The backend's FUSE mount. Kura makes metadata calls only. |
| Existing library (optional) | Read-only | A tree managed by another program, for import. |

### Compose file

[`deploy/compose/compose.yaml`](../deploy/compose/compose.yaml) is the reference, with a comment on every setting; its paths come from an `.env` file beside it ([`.env.example`](../deploy/compose/.env.example)). The `compose.yaml` in the repository root only includes it. [`deploy/unraid/kura.xml`](../deploy/unraid/kura.xml) is the same deployment as an Unraid template. In outline:

```yaml
services:
  kura:
    image: ghcr.io/crowquillx/kura:latest   # or kura:local, built with `make image`
    user: "1000:1000"                       # not root; any UID that owns the two directories
    ports:
      - "127.0.0.1:8484:8484"               # loopback only
    volumes:
      - /srv/kura/data:/data                # read-write: the state
      - /srv/kura/library:/library          # read-write: the only media-side path Kura writes
      - type: bind
        source: /mnt/remote
        target: /mnt/remote                 # the same path as in the media server
        read_only: true
        bind:
          propagation: rslave
    mem_limit: 1g
    read_only: true                         # with tmpfs /tmp, cap_drop ALL, no-new-privileges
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
| `skip_multi_season` | `true` | Otherwise a multi-season pack is split into one entry and folder per season. Kura imports a split pack too (since 2026-12-05), but one folder is simpler. |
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
| The dataset sources (`github.com` release downloads for Animap and its `.sha256` sidecar, `raw.githubusercontent.com` for Anime-Lists) | Mapping datasets, daily, with `If-None-Match` | On | `datasets.update_interval_hours` = 0 |
| `graphql.anilist.co` | Show metadata and franchise relations. AniList's official public GraphQL API; no account. At most 20 requests a minute, up to 50 anime per request, everything cached in SQL | **On** | `metadata.anilist.enabled` |
| `api.ani.zip` | Episode titles, air dates, overviews, stills. **An unofficial, undocumented community service with no published terms**; it can change or stop without notice. At most one request a second; a reply is cached for a week (a day for an airing anime) and never asked for twice within twelve hours | **On** | `metadata.anizip.enabled` |
| `files.ani.zip` | AniDB file records by ED2K hash, asked before AniDB's UDP API ([anidb.md](anidb.md#anizip-comes-first)). **Unofficial; its one known client calls it "semi-private"; no published terms; never run against by Kura's client.** Sends the ED2K hash of a release. At most one request a second and `metadata.anizip.files_daily_budget` (500) a day. Nothing is sent until a file has an ED2K, which needs the external index | **On** | `metadata.anizip.file_lookups`, or `metadata.anizip.enabled` for both ani.zip hosts |
| `api.themoviedb.org` | Season and specials posters only ([ADR 0029](adr/0029-tmdb-season-posters.md)): one `GET /3/tv/{id}` per TMDB series the datasets tie a library anime to, used for 30 days, never twice within twelve hours, at most four a second. Sends the series ID and **the operator's own key**; Kura ships none. **Never run against TMDB.** This product uses the TMDB API but is not endorsed or certified by TMDB | Off until a key is entered (Settings → Metadata, `PUT /settings/tmdb`, `kura settings set tmdb.api_key …`) | `tmdb.enabled`, or clear the key |
| `s4.anilist.co`, `artworks.thetvdb.com`, `image.tmdb.org` | Images named by the services above: covers, banners, backdrops, logos, season posters, one still per library episode. `https` only, this allow-list only, 10 MiB a file, at most two a second, each file once | **On** | `metadata.images`; `metadata.episode_thumbnails` for the stills alone |
| `api.anidb.net` (HTTP and UDP), `cdn.anidb.net` | AniDB metadata, file lookups, posters | Off until a client is registered ([anidb.md](anidb.md)) | `PUT /settings/anidb`; `metadata.anidb_images` |
| `anilist.co` (`/api/v2/oauth/token`) and `graphql.anilist.co` with a token | The connected AniList account: the token exchange once per connection, then the account's lists every `anilist.sync_interval_hours` (one request per 500 entries, inside the same 20 requests a minute). The browser, not Kura, visits `anilist.co/api/v2/oauth/authorize`. Needs `--base-url` ([anilist.md](anilist.md)). **Never run against the live service** | Off until an account is connected | Disconnect, or `inbound_enabled` false under Settings → AniList |
| Webhook receivers (any address an administrator enters; `discord.com` for a Discord webhook) | Notifications: one `POST` per message, at most 50 a run, 15 s timeout, no redirect followed ([notifications.md](notifications.md)). May be a private address while `network.allow_private` is on | Off until a webhook is created | Switch the webhook off, or delete it |
| The media server | Scan requests after a publish | Off until configured | `PUT /settings/media-server` |
| A registered Sonarr instance | Its quality profiles and custom formats, read every `arr.sync_interval_hours` (24) for the Kura profiles linked to it: `GET /api/v3/qualityprofile` and `/api/v3/customformat` ([acquisition.md](acquisition.md#taking-the-scoring-from-sonarr)). **Not run against a live instance** | Off until one is registered and a profile linked | `kura profile unlink-arr`, `kura arr remove`, or `arr.sync_interval_hours` 0 |
| Indexers, download backends, SeaDex, the external index | Acquisition | Off until configured | Their own settings ([acquisition.md](acquisition.md)) |

Switching a metadata source off stops the requests; what is already stored stays in use, and the published sidecars stay. With both off and no AniDB client, a new anime is published with the dataset title and its numbers only, and in a franchise presentation as a show of its own.

What leaves the machine in a webhook message: the fields listed in [notifications.md](notifications.md#what-a-message-never-holds): AniDB IDs, titles, release titles, names of storage roots and presentations, counts, states, and paths relative to the published library. With an AniList account connected, AniList also receives the client ID and secret (in the token exchange) and the account's token; Kura sends it no list changes and no progress.

What leaves the machine in a metadata request: AniList receives AniList IDs (of library anime and of the anime related to them); ani.zip receives AniDB anime IDs; TMDB, with a key entered, receives TMDB series IDs and that key; the image hosts receive image URLs those services returned. No file name or path is sent, and the `User-Agent` is `kura (anime library manager)`.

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

## Configuring without a web account

`kura settings` reads and writes the same typed, validated settings as `GET` and `PATCH /api/v1/settings`, straight in the data directory's database, so a deployment can be configured before the administrator exists:

```sh
kura --data-dir /data settings list --modified
kura --data-dir /data settings set scan.interval_minutes 30
kura --data-dir /data settings set acquire.owned_elsewhere warn
kura --data-dir /data settings set media_server.base_url http://silo.example:8096
kura --data-dir /data settings set media_server.api_key --value-file /run/secrets/silo_key   # write-only; never printed
kura --data-dir /data settings set media_server.enabled true
kura --data-dir /data settings unset acquire.owned_elsewhere                                  # back to the default
```

The fields of the media-server, AniDB and SeaDex configurations are `media_server.FIELD`, `anidb.FIELD` and `seadex.FIELD`. A running server reads settings when it uses them, so a change takes effect without a restart. Indexers and download backends are rows, not settings, and are still created through the API.

## A second library that another tool owns

If another tool keeps its own anime library on the same media server (a Shoko-driven symlink tree, for example), tell Kura where it is, so that Kura warns before it holds an anime whose franchise is already there:

```sh
kura --data-dir /data import --reference-name shoko --reference-path /library/shoko-anime
kura --data-dir /data ownership list
```

Mount that directory **read-only** into Kura's container; Kura only lists it. It does not need the mount the links point into. It is listed again every `scan.interval_minutes`. What acquisition then does is the setting `acquire.owned_elsewhere` (`refuse` by default; see [acquisition.md](acquisition.md#anime-another-library-already-holds)).

## The secret key

Kura encrypts the secrets it stores (indexer keys, backend secrets, the media-server key, the AniDB password, download links) with a key file: `secret.key` in the data directory, created at the first start, mode 0600. To keep it apart from the database, set `KURA_SECRET_KEY_FILE` to a path on another volume or in a secret mount. **Keep a copy of this file somewhere a backup of the data directory is not.** Without it, a restored database starts with its secrets locked; `kura secrets status` says so, and `kura secrets reset --yes` clears them for re-entry. Details and limits: [security.md](security.md#secrets-at-rest).

## Backup and restore

```sh
kura --data-dir /data backup --out /backups/kura.tar               # online; the server may be running
kura --data-dir /data backup --out /backups/kura-full.tar --with-images --with-key
kura --data-dir /data restore --from /backups/kura.tar             # the server must be stopped; the directory must be empty
kura --data-dir /data restore --from /backups/kura.tar --force     # moves the old database aside first
kura --data-dir /data library rebuild --presentation anime         # on a machine where the published tree does not exist
```

- An archive is a tar of a consistent database snapshot (`VACUUM INTO`), the dataset files, optionally the image cache, and a manifest with a SHA-256 per file. The key file is in it only with `--with-key`.
- The server writes one into `<data>/backups` every `backup.schedule_hours` (24; 0 switches it off) and keeps the newest `backup.keep` (7). `POST /api/v1/backups` makes one now, `GET /api/v1/backups` lists them, `GET /api/v1/backups/{name}` downloads one. **`<data>/backups` is on the same volume as the database: copy the archives somewhere else.**
- A restore verifies every file against the manifest before it puts anything in place, refuses a backup from a newer schema, and runs the migrations forward for an older one.
- The published tree is not in a backup. `kura library rebuild` re-creates it from the database on an empty root; stored folder names, season numbers and file-name titles make it identical. Artwork needs the image cache: back it up with `--with-images`, or let the image job download it again.
- Not tested: a restore over a data directory a running server holds open (do not), archives larger than a few megabytes, and any of this in the container image.

The procedure around an upgrade (stop, copy the data directory, pull, recreate) and the rollback are in [deploy/README.md](../deploy/README.md#upgrade).
