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
```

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
