# cmd/kura

```
kura [--data-dir DIR] [--log-format text|json] [--manifest links.tsv --sizes sizes.tsv] <command>

kura datasets update [SOURCE...]
kura datasets import-file SOURCE PATH
kura datasets status [--json]
kura import --root NAME [--library-path P] [--library-media-path P]
            [--mount-name N] [--mount-path P] [--mount-media-path P]
            [--mount-sentinel S] [--mount-not-mountpoint] [--map from=to]... [--json]
kura identify --rerun [--json]
kura review list [--json]
kura review confirm --asset N --episode AID:LABEL[,AID:LABEL...] [--note TEXT]
kura publish --presentation NAME [--root PATH] [--dry-run] [--force] [--json]
kura report [--json] [--state-hash]
kura serve [--listen ADDR] [--trusted-proxy CIDR,...] [--base-url URL]
           [--shutdown-timeout D] [--no-scheduler]
kura healthcheck [--addr ADDR]
```

The wiring (store, datasets, index, import engine, publisher) is in `internal/app`; this package parses flags and prints.

The database is `<data dir>/kura.db`; dataset files are under `<data dir>/datasets/`.

`import` defines or updates storage roots from its flags, queues an import job for the library root and runs it. `--map` stores the translation from the namespace the links were written in to Kura's own.

`publish --root` creates the presentation on first use. It runs `Recover`, stores new folder names, plans and applies. `--dry-run` changes nothing on disk or in the database.

`report --state-hash` adds a SHA-256 over every state table and the event log; two equal hashes prove that a run in between changed nothing.

## Manifest mode

`--manifest` and `--sizes` replace the real filesystem with an in-memory one, to validate against a library Kura cannot reach. `links.tsv` holds `link path<TAB>link target` with link paths relative to the library root; `sizes.tsv` holds `size<TAB>target path`. Every mount storage root becomes a mountpoint, and a link whose target is not in `sizes.tsv` is a dangling link. The presentation root is still a real directory.

```
kura --data-dir /tmp/k datasets import-file anime-lists local/anime-list-master.xml
kura --data-dir /tmp/k datasets import-file animap local/animap.json
kura --data-dir /tmp/k --manifest local/tanime-debrid-links.tsv --sizes local/tanime-debrid-sizes.tsv \
     import --root tanime --library-path /library --mount-path /mnt/remote/decypharr --mount-sentinel __all__
kura --data-dir /tmp/k --manifest … --sizes … publish --presentation anidb --root /tmp/k-library
```

## serve

Runs the HTTP server (`internal/api`), the job worker and the scheduler in one process.

| Flag | Environment | Default | Meaning |
|---|---|---|---|
| `--data-dir` (global) | `KURA_DATA_DIR` | `./data` | Database and dataset files |
| `--listen` | `KURA_LISTEN` | `127.0.0.1:8484` | Listen address |
| `--trusted-proxy` | `KURA_TRUSTED_PROXY` | none | Networks whose `X-Forwarded-For` and `X-Forwarded-Proto` are believed |
| `--base-url` | `KURA_BASE_URL` | none | Public origin, accepted by the CSRF check |
| `--shutdown-timeout` | | `30s` | How long running jobs may finish at shutdown |
| `--no-scheduler` | | off | Do not schedule dataset updates and scans |

Start-up: load the datasets, recover the publish journal of every presentation, queue jobs whose leases expired, then listen. On `SIGINT` or `SIGTERM`: stop scheduling, end the event streams, stop accepting requests (10 s), wait for running jobs (`--shutdown-timeout`), close the database. A job still running at the deadline keeps its lease and runs again after the next start.

The request log has one line per request: request ID, method, route pattern, path, status, duration, client address and user ID. It never holds a header, a cookie, a query string or a body, and the logger blanks any attribute whose key names a credential. A passing `/health` request is logged at debug level only.

There is no TLS listener. Put a reverse proxy in front for anything beyond loopback.

## healthcheck

`kura healthcheck` requests `/api/v1/health` from the address in `--addr` or `KURA_LISTEN` (a wildcard address is reached through loopback) and exits 0 on `200`. It does not open the database. The container image uses it because the image has no shell.
