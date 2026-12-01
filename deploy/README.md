# Deploying Kura

Two ready-made forms, with the same settings:

| File | For |
|---|---|
| [`compose/compose.yaml`](compose/compose.yaml) with [`compose/.env.example`](compose/.env.example) | Docker Compose. The reference: every setting has a comment. |
| [`unraid/kura.xml`](unraid/kura.xml) | Unraid's Docker page (a dockerMan template). |

The settings themselves (flags, environment, host names, mount propagation, path namespaces) are explained once, in [docs/deployment.md](../docs/deployment.md). This page is the procedure.

**State on 2026-12-01.** No release has been published yet, so `ghcr.io/crowquillx/kura` has no tags. Until the first release, build the image yourself (`make image`, which gives `kura:local`) and set `KURA_IMAGE=kura` and `KURA_TAG=local`. Every path in these files is a placeholder.

## What the container needs

| Mount | Access | Why |
|---|---|---|
| Data directory → `/data` | read-write | Database, datasets, cached images, the setup token. The thing to back up. |
| Library folder → `/library` | read-write | The symlink tree Kura publishes. The only media-side path it writes. Local disk. |
| Remote tree → the same path as on the host | read-only, `rslave` | The backend's FUSE mount. Metadata calls only. |
| An existing library → `/import` (optional) | read-only | To import what another program manages. |

**The path rule.** A symlink stores its target as text and the media server is the one that follows it. So Kura and the media server must see the remote tree at **identical paths**, or Kura must be given the mapping (each storage root's `media_path`, and the `path_map` of the media-server settings). Mounting the remote tree at the same absolute path in the backend, in Kura and in the media server is the simple way and the one both files here use. Details: [Path namespaces](../docs/deployment.md#path-namespaces).

The container runs as the user you name, with a read-only root filesystem, no capabilities, no `/dev/fuse`, and a 1 GB memory limit.

## Pulling the image

The package `ghcr.io/crowquillx/kura` inherits the visibility of the repository, which is private. A host must log in before it can pull:

1. On GitHub, with an account that can read the repository: Settings → Developer settings → Personal access tokens → **Tokens (classic)** → a token with the single scope `read:packages`. (The container registry does not accept fine-grained tokens.)
2. On the host, as the user that runs Docker (on Unraid: `root`, in the web terminal):

   ```sh
   docker login ghcr.io -u <github user name>     # paste the token as the password
   ```

The login is stored in that user's `~/.docker/config.json`. It is a credential: do not put the token in a Compose file, an `.env` file or a template. `docker logout ghcr.io` removes it.

## Install with Compose

```sh
mkdir -p /srv/kura && cd /srv/kura
# copy deploy/compose/compose.yaml and deploy/compose/.env.example here
cp .env.example .env
$EDITOR .env                       # the three paths, and the UID and GID that own them
mkdir -p data library              # owned by that UID and GID
docker compose config --quiet      # the file and .env are well-formed
docker compose up -d
docker compose ps                  # STATUS turns "healthy" within half a minute
```

From a checkout of the repository, `docker compose up -d` in the root does the same with `deploy/compose/.env`.

## Install on Unraid

1. Log in to the registry (above).
2. Copy `unraid/kura.xml` to `/boot/config/plugins/dockerMan/templates-user/kura.xml`.
3. Docker → Add Container → Template: **kura**.
4. Set the three paths. **Library** must be on the array or a pool, not on the remote mount. **Remote tree** keeps the access mode "Read Only - Slave"; give it the same container path as in the backend's and the media server's templates.
5. Apply.

The template runs the container as `99:100` (`nobody:users`); the Data and Library folders must be writable by that user. The image has no shell, so the Console button does nothing.

Unraid's path modes offer `slave`, not `rslave`. `slave` is enough when the backend creates its mount directly at the host path you bind. If the mount sits deeper and does not show up, remove the Remote tree path from the template and add this to Extra Parameters instead:

```
--mount type=bind,source=/mnt/remote,target=/mnt/remote,readonly,bind-propagation=rslave
```

## First run

1. Open `http://<host>:8484/`. From another machine by IP address this works as it is; under a host name, add that name to `KURA_ALLOWED_HOSTS` first, or the answer is `421`.
2. The page asks for the **setup token**. A request that comes through a published port reaches the container from the Docker bridge, not from loopback, so the token is always needed here. Read it from either place:

   ```sh
   cat <data directory>/setup-token
   docker logs kura 2>&1 | grep setup_code
   ```

   The token is renewed at every start and disappears when the administrator exists.
3. Create the administrator (a password of at least 10 characters), sign in.
4. Add the storage roots and test the remote one; a root whose test fails must not be scanned. Check that the remote tree is visible from inside: after a restart of the backend the storage-root test must still pass. If it sees an empty directory, the propagation is wrong ([Mount propagation](../docs/deployment.md#mount-propagation)).

## Upgrade

The data directory is the state. An upgrade may migrate the database, and migrations only go forwards, so the copy made in step 2 is the way back.

```sh
cd /srv/kura
docker compose stop kura                                   # 1. stop: the copy must not catch a write
cp -a data "data.backup-$(date +%Y%m%d-%H%M%S)"            # 2. back up the data directory
docker compose pull                                        # 3. pull (after raising KURA_TAG in .env, if pinned)
docker compose up -d                                       # 4. recreate
docker compose ps                                          # 5. healthy?
docker compose logs --tail 50 kura
```

On Unraid: stop the container, copy the Data folder (`cp -a /mnt/user/appdata/kura /mnt/user/appdata/kura.backup-<date>`), then Docker → Check for Updates → apply update (or edit the tag in Repository and Apply).

Read the [changelog](../CHANGELOG.md) section of the new version before step 3. Keep the backup until the new version has run a scan and a publish without surprises.

The published library needs no backup: `kura publish` rebuilds it from the database, with the same paths.

## Rollback

Going back means the old image **and** the old data directory. An older binary must not be started on a database a newer one has migrated.

```sh
cd /srv/kura
docker compose down
mv data "data.failed-$(date +%Y%m%d-%H%M%S)"               # keep it for the bug report
cp -a data.backup-<stamp> data
# in .env: KURA_TAG=<the version that ran before>
docker compose up -d
```

What was done between the backup and the rollback is lost from Kura's database; links published in that time stay on disk and the next publish plan shows them as differences. This is why pinning `KURA_TAG` to a version is better than `latest`: the version that ran before is then written down.

On Unraid: stop the container, swap the Data folders the same way, set Repository to `ghcr.io/crowquillx/kura:<previous version>`, Apply.

## What was checked

On 2026-12-01, on one `linux/amd64` machine with Docker 29 and Compose v5, with an image built from the working tree:

| Checked | How |
|---|---|
| `compose/compose.yaml` parses and starts; the container turns healthy; `/data` and the library are read-write, the remote tree is read-only with `rslave`; the memory limit, the user and the read-only root filesystem are applied; a request under a name in `KURA_ALLOWED_HOSTS` gets 200 | `docker compose config`, `up -d`, `docker inspect`, with scratch directories for the three paths |
| The root `compose.yaml` resolves through `include` | `docker compose config` |
| The `docker run` line that the Unraid template describes starts and serves `/` as `99:100` | By hand, with Docker, not on Unraid |

Not checked: the template in Unraid's own interface; a pull from `ghcr.io` (nothing is published yet); a real FUSE mount appearing after the container started; any of this on `linux/arm64`.
