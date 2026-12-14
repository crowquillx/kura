# internal/backup

Writes and restores an archive of Kura's own state. Standard library only. It touches files of Kura's data directory and nothing else: every content read or write carries `//kura:allow-content-io` with its reason, and `TestNoContentReads` checks that no other exists.

## The archive

A tar stream (PAX headers, fixed modification times, so two archives of the same state are byte-identical). Entries, in order:

| Entry | What |
|---|---|
| `kura.db` | A consistent snapshot of the database, made online with `VACUUM INTO` by the caller. |
| `datasets/<source>/<sha256>` | The raw dataset files. |
| `images/…`, `anidb/images/…` | The image cache, only when asked for. |
| `secret.key` | The key file, only when asked for. |
| `manifest.json` | Last. Format version, creation time, Kura version, schema version, what was included, and every other entry with its size and SHA-256. |

The manifest is last because a writer learns a file's checksum while it streams it. A reader therefore trusts nothing until the end.

## Functions

- `Tree(dir, prefix)` lists the regular files under a directory as sources. Symlinks and special files are skipped.
- `Write(w, manifest, sources)` streams the archive and returns the manifest it ended with.
- `Extract(r, dir)` extracts into a staging directory and verifies: every entry name passes `CheckPath` (the database, the key, the manifest, or a clean relative path under `datasets/`, `images/` or `anidb/images/`), every entry is a regular file, nothing follows the manifest, and every file the manifest lists was extracted with exactly the listed size and checksum, with nothing extra and a database present. Any failure is `ErrInvalid`; the staging directory must then be thrown away.

Putting the staged files in place, moving the old database aside and running the migrations is `internal/app` (`Restore`).

## Tests

`TestWriteAndExtract` (round trip, modes, determinism), `TestExtractRefuses` (twelve damaged or hostile archives: truncated, not a tar, a path that climbs out, an absolute path, a name outside what a backup holds, a symlink entry, an unlisted file, a missing file, a wrong checksum, no database, another format, a duplicate entry; and one flipped byte).

## Limits

- No compression and no encryption of the archive itself. The secrets in the database are ciphertext (see `internal/secretbox`); everything else in it (titles, paths, password hashes, session and API-key hashes) is readable by whoever holds the archive.
- One entry is at most 64 GiB.
- The published tree is not in a backup. It is re-created from the database (`kura library rebuild`).
