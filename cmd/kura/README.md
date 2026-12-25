# cmd/kura

```
kura [--data-dir DIR] [--log-format text|json] [--manifest links.tsv --sizes sizes.tsv] <command>

kura datasets update [--json] [SOURCE...]
kura datasets import-file [--json] SOURCE PATH
kura datasets status [--json]
kura import --root NAME [--library-path P] [--library-media-path P]
            [--mount-name N] [--mount-path P] [--mount-media-path P]
            [--mount-sentinel S] [--mount-not-mountpoint] [--map from=to]... [--json]
kura identify --rerun [--json]
kura review list [--json]
kura review confirm --asset N --episode AID:LABEL[,AID:LABEL...] [--note TEXT] [--json]
kura publish --presentation NAME [--root PATH] [--mode franchise|anidb] [--dry-run] [--force] [--json]
kura presentation list [--json]
kura presentation shows    --presentation NAME [--json]
kura presentation convert  --presentation NAME --mode franchise|anidb [--dry-run] [--force] [--json]
kura presentation renumber --presentation NAME --show ID
kura presentation season-order --presentation NAME --mode release|frozen
kura presentation season-order --presentation NAME --show ID (--order ROW_ID,ROW_ID,... | --mode release) [--dry-run] [--json]
kura presentation rename   --presentation NAME --show ID [--title T] [--year N] [--season-title ANIME_ROW_ID=TITLE]...
kura presentation place    --presentation NAME (--aid N | --anime ROW_ID) [--show ID | --own-show] [--season N] [--title T]
kura metadata refresh [--aid N] [--force] [--thumbs N] [--json]
kura metadata status [--json]
kura report [--json] [--state-hash]
kura serve [--listen ADDR] [--trusted-proxy CIDR,...] [--base-url URL]
           [--allowed-host HOST]... [--shutdown-timeout D] [--no-scheduler]
kura healthcheck [--addr ADDR]
```

The wiring (store, datasets, index, import engine, publisher) is in `internal/app`; this package parses flags and prints.

The database is `<data dir>/kura.db`; dataset files are under `<data dir>/datasets/`.

`import` defines or updates storage roots from its flags, queues a `scan_root` job for the library root and runs that job itself. The job has the same kind and dedupe key as a scan queued by `kura serve`, so the two cannot overlap on one root: when a scan of the root is already queued or running, `import` says so and does nothing, and when a running server's worker takes the job first, `import` reports the job ID and leaves the result to the server. `--map` stores the translation from the namespace the links were written in to Kura's own.

`publish --root` creates the presentation on first use, in mode `franchise` unless `--mode anidb` is given. It runs `Recover`, stores new folder names (mode `anidb`) or new shows and seasons (mode `franchise`), plans and applies. `--dry-run` changes nothing on disk or in the database: with `--root` for a new presentation it plans into an empty library and creates neither the directory nor the presentation, so the publish that follows needs `--root` again. When a media server is enabled and the publish changed something, the directories to scan are queued as a `notify_media_server` job and the output says how many (`notified` with `--json`); this command sends nothing, a running `kura serve` on the same data directory does, or the next one to start. `presentation convert` does the same. `--mode` on an existing presentation of another mode is refused with a pointer to `presentation convert`.

## settings

`kura settings list [--modified] [--json]`, `get KEY`, `set KEY VALUE`, `set KEY --value-file PATH` (`-` reads standard input) and `unset KEY` (the last three also take `--json`) read and write the settings in the data directory's database through the same typed validation the API uses (`app.SetSettings`), so a deployment can be configured before a web account exists. Keys are the typed settings of `GET /api/v1/settings`, plus the fields of the three configuration objects the API has separate routes for: `media_server.FIELD`, `anidb.FIELD`, `seadex.FIELD`, which go through `SetMediaServer`, `SetAniDBSettings` and `SetSeaDexConfig`. A value is JSON, or plain text where the setting holds a string (an enum, a URL, a comma-separated list). `media_server.api_key` and `anidb.password` are write-only: `get` and `list` print `(set)` or `(not set)`, never the value; give them with `--value-file` to keep them out of the shell history. `unset` returns a typed setting to its default, or clears a secret; clearing the media-server key also disables the media server. Indexers and download backends are rows, not settings, and have no command yet. `TestSettingsCLI`.

## apikey

`kura apikey create --name NAME [--scope SCOPE ...] [--json]`, `kura apikey list [--json]` and `kura apikey revoke --id N [--json]` manage API keys in the data directory's database through `store.CreateAPIKey` and its neighbours, which the HTTP API uses too, so a key can exist before a web account does. `create` prints the key alone on standard output, once, and a line about it on standard error; with `--json` the object and its `key` go to standard output. Nothing logs the key. The key is a system key (`api_keys.user_id` NULL). `--scope` may be repeated or hold a comma-separated list; without it the key has full access. `list` shows every key, of users too, by prefix; `revoke` ends any of them. A running `kura serve` on the same data directory needs no restart for either. `TestAPIKeyCLI`.

## ownership

`kura import --reference-name NAME --reference-path PATH` defines a storage root of kind `reference` (a library another tool owns) and lists it; with `--root` it then imports the library root as usual and reports the library anime the reference library already holds. `kura ownership list [--entries]`, `kura ownership check --aid N` and `kura ownership scan [--root NAME]` show the conflicts, answer for one anime and list the reference roots again. In manifest mode the filesystem is the manifest's, which holds no reference root: scan reference roots without `--manifest`.

## backup, restore, library rebuild, secrets

`kura backup --out FILE [--with-images] [--with-key]` writes one archive (see `internal/backup`); it can run beside a running server. `kura restore --from FILE [--force]` runs before the database is opened: stop the server first. It refuses a data directory that is not empty without `--force`, and with it moves the old database aside instead of deleting it. `kura library rebuild --presentation NAME` re-creates the published tree from the database on an empty root. `kura secrets status` says whether the key file fits the database; `kura secrets reset --yes` removes the stored secrets when they cannot be read, so that they can be entered again, and refuses while they can. The key file is `secret.key` in the data directory, or the file `KURA_SECRET_KEY_FILE` names.

## arr, profile

`kura arr add --name NAME --url URL --api-key-file PATH [--profile NAME|ID]` registers a Sonarr instance or changes it; the key comes from a file or, with `-`, standard input, and is never printed. `arr list`, `arr test --name NAME` (who answers, and its quality profiles), `arr remove --name NAME`, `arr status` (the linked profiles and how the last sync went) and `arr sync` (every linked profile now). `kura profile list`, `profile from-arr --source NAME [--arr-profile NAME|ID] [--name NAME] [--dry-run]`, `profile sync-arr --profile NAME|ID [--source NAME] [--arr-profile NAME|ID] [--dry-run]`, `profile unlink-arr --profile NAME|ID [--remove]` and `profile explain --profile NAME|ID --title TITLE [--seadex best|alt]`, which evaluates one release title without a search and prints the Sonarr quality, the matching formats and the rejections. They call the same functions as the API (`app.SyncArrProfile` and its neighbours). See [docs/acquisition.md](../../docs/acquisition.md#taking-the-scoring-from-sonarr). `TestArrCLI`.

## presentation

The stored layout of a franchise presentation and the explicit actions on it (`internal/library/README.md`, "Stability"). `shows` prints each show with its seasons, the title each season's file names carry, and whether its seasons are out of the order of first airing or its names differ from what the metadata gives now.

`renumber`, `rename` and `place` change the stored layout only and say so; the next `publish` moves the links (`--dry-run` shows the moves first). `rename` without `--title`, `--year` or `--season-title` derives every name of the show again from the metadata.

`convert` changes the mode and publishes in one step. Links keep their keys, so each is moved with one rename and the gate that refuses mass removals has nothing to count; the sidecars and the folders of the old layout are removed when they are Kura's own and, for a folder, empty. Names in the new mode are assigned from what is stored at that moment: when library anime have no fresh metadata the command prints a note, and `kura metadata refresh` should run first. When a server is running on the same data directory, prefer `POST /api/v1/presentations/{id}/convert`, which takes the server's publish lock.

## metadata

`refresh` asks ani.zip and AniList, through the same polite clients and SQL caches as the server, about every library anime that is due (never fetched, or past its weekly or monthly date), or about `--aid N`, or with `--force` about every library anime whose stored answer is older than twelve hours. It then downloads the queued images: covers, banners and backdrops always, and at most `--thumbs N` episode stills (all that are waiting by default). It publishes nothing. `status` prints which sources are enabled, how many library anime have metadata, how many are due, and the images per state.

Only this command, `serve` and `anidb` cause outbound requests beyond the datasets. The tests of this package replace the service addresses with "none".

`report` also counts the open source findings by kind (`source_findings` in the JSON form): library links that point at a file under the wrong episode.

`report --state-hash` adds a SHA-256 over every state table and the event log; two equal hashes prove that a run in between changed nothing.

## Manifest mode

`--manifest` and `--sizes` replace the real filesystem with an in-memory one, to validate against a library Kura cannot reach. `links.tsv` holds `link path<TAB>link target` with link paths relative to the library root; `sizes.tsv` holds `size<TAB>target path`. Every mount storage root becomes a mountpoint, and a link whose target is not in `sizes.tsv` is a dangling link. The presentation root is still a real directory.

```
kura --data-dir /tmp/k datasets import-file anime-lists local/anime-list-master.xml
kura --data-dir /tmp/k datasets import-file animap local/animap.json
kura --data-dir /tmp/k --manifest local/library-links.tsv --sizes local/library-sizes.tsv \
     import --root reference --library-path /library --mount-path /mnt/remote/decypharr --mount-sentinel __all__
kura --data-dir /tmp/k --manifest … --sizes … metadata refresh --thumbs 12     # asks AniList and ani.zip
kura --data-dir /tmp/k --manifest … --sizes … publish --presentation anime --root /tmp/k-library
```

## serve

Runs the HTTP server (`internal/api`), the job worker and the scheduler in one process.

| Flag | Environment | Default | Meaning |
|---|---|---|---|
| `--data-dir` (global) | `KURA_DATA_DIR` | `./data` | Database and dataset files |
| `--listen` | `KURA_LISTEN` | `127.0.0.1:8484` | Listen address |
| `--trusted-proxy` | `KURA_TRUSTED_PROXY` | none | Networks whose `X-Forwarded-For` and `X-Forwarded-Proto` are believed |
| `--base-url` | `KURA_BASE_URL` | none | Public origin, accepted by the CSRF check; its host is accepted by the Host check |
| `--allowed-host` | `KURA_ALLOWED_HOSTS` | none | Host name or address the server answers to, without a port. Repeatable; the flag and the variable also take a comma-separated list. `*` accepts every host. |
| `--shutdown-timeout` | | `30s` | How long running jobs may finish at shutdown |
| `--no-scheduler` | | off | Do not schedule dataset updates and scans |

**Host check.** A request is answered only when its `Host` is a loopback name or address, the listen address, the host of `--base-url`, or an `--allowed-host`; any other gets `421`. When `--listen` is a wildcard address (`0.0.0.0`, `[::]`, or no host), "the listen address" is every address of the machine, so a `Host` that is an IP address literal is accepted; a name still has to be listed.

**Setup token.** While no user exists, every start makes a new one-time token, logs it (attribute `setup_code`, at warning level) and writes it to `<data dir>/setup-token` with mode 0600. `POST /api/v1/setup` from another machine must carry it; from loopback it is not needed. The file is removed when the administrator is created, and at the next start if a user exists.

Start-up: load the datasets, take the listen address, write the setup token, recover the publish journal of every presentation, queue jobs whose leases expired, then answer requests. When the address is in use the command fails before it changes anything, so a second server cannot replace the setup token of the first. On `SIGINT` or `SIGTERM`: stop scheduling, end the event streams, stop accepting requests (10 s), wait for running jobs (`--shutdown-timeout`), close the database. A job still running at the deadline keeps its lease and runs again after the next start.

The request log has one line per request: request ID, method, route pattern, path, status, duration, client address and user ID. It never holds a header, a cookie, a query string or a body, and the logger blanks any attribute whose key names a credential. A passing `/health` request is logged at debug level only.

There is no TLS listener. Put a reverse proxy in front for anything beyond loopback.

## healthcheck

`kura healthcheck` requests `/api/v1/health` from the address in `--addr` or `KURA_LISTEN` (a wildcard address is reached through loopback) and exits 0 on `200`. It does not open the database. The container image uses it because the image has no shell.
