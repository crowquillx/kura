# publish

Materialises Kura's virtual library: leaf symlinks into remote mounts plus small regular sidecar files (`.nfo`, images), under a library root on local disk that Kura owns.

```go
pub, _ := publish.New(publish.Config{Root: "/srv/kura/library", AllowedTargets: []string{"/mnt/remote"}})
_, _ = pub.Recover(ctx, journal)                 // at startup, before planning
plan, _ := pub.Plan(ctx, desired, owned)         // reads the tree, changes nothing
res, err := pub.Apply(ctx, plan, journal, publish.Options{})
```

## Guarantees

- **Only owned entries change.** The caller supplies the `Owned` manifest (links, files and directories Kura created). Anything else on disk is foreign: it is listed in `Plan.Foreign`, a desired path it blocks is listed in `Plan.Conflicts`, and it is never modified or removed. A foreign link identical to a desired one is still foreign.
- **Targets are never touched.** The publisher does not stat, open or delete a target. Its default filesystem view is an `fsmeta.OSFS` confined to the root. Targets need not exist.
- **Every mutation stays inside the root.** All changes go through one type (`mutator`) whose `guard` checks that the path is a clean relative path, lies strictly inside the root and outside every allowed target prefix, and has only real directories as parents (`Lstat`; a symlinked parent is refused even if it points inside the root). The changes are then made through an `os.Root` handle, so the kernel also refuses a path that resolves outside the root.
- **Removals come only from the desired set.** Whether a target exists is not judged. `Config.TargetHealthy` can only withhold work: a link operation whose target is on a mount that is not healthy goes to `Plan.Held` and is skipped again at apply time if the mount drops in between. A retarget is judged by its new target only: it replaces a link in Kura's own tree and touches nothing under the old target's mount, so a link can move off a mount that is down. A removal, a move and a create still wait for the mount of the target they leave in place: removing a link to a mount that is down would make the media server drop an item Kura cannot yet show to be gone, and a moved or created link is the next thing the media server looks at.
- **Retargeting is atomic.** A new link is created under a unique `.kura-tmp-` name in the same directory and renamed over the old one. A reader sees the old target or the new one.
- **Moves keep the link present.** The same key at a new path becomes a `rename`, followed by a retarget if the target changed too.
- **New before old.** Order: removals that free a path another op needs, `mkdir`, `move_link`, `retarget_link`, `create_link`, `write_file`, `remove_file`, `remove_link`, `rmdir_empty`.
- **Identity-checked removal.** Immediately before an unlink the link must still point at the recorded target (a file must still be a regular file of the recorded size). Otherwise the op is reported `drifted` and the entry stays.
- **Mass-removal gate.** When a plan removes more than `MaxRemoveFraction` (default 0.2) of the owned links, `Apply` refuses the removals, unless `Force` is set. Since 2026-12-03 the gate is scoped to removals: every `remove_link` is skipped with the detail `remove-fraction gate`, and so is any op on a path one of them would have freed; creates, retargets, moves and sidecars are applied, and `Result.RemovalsRefused` counts what was held back. `WholePlanGate` restores the old behaviour, refusing the whole plan before any change with `ErrTooManyRemovals`; a presentation conversion uses it, since half a conversion is worse than none.
- **Sidecars** are written to a temporary file, fsynced and renamed. A sidecar is given by its bytes, or by checksum, size and a loader (`Sidecar.Load`): `Plan` compares the checksum and never loads, `Apply` loads just before `Journal.Begin`, checks the bytes against the plan's checksum and size, and writes those same bytes. When they do not match or cannot be read, nothing is journaled or written, the op is `skipped`, `Result.Warnings` says so, and the file it would have replaced stays, also one of the same key and directory under another extension. `Sidecar.Keep` marks content already known to be unreadable: the published copy stays, and `Else` is used only where there is none. Changed directories are fsynced at the end of `Apply` (`NoDirSync` turns that off).

## What is and is not checked

Checked: relative paths (clean, no `..`, not absolute, no reserved prefix), targets (clean, absolute, under an allowed prefix), duplicate paths and keys, a path used both as entry and as directory, the plan again before it runs, link targets by `readlink` after creation, and link or file identity before removal.

Not checked:

- Whether a target exists or is readable. That is the caller's job, with `fsmeta.MountProbe`.
- Sidecar content on disk. Plan compares the file size and the checksum stored in the manifest; it never reads the file. A file edited to the same size is not noticed.
- Concurrent writers. One process may run `Apply` or `Recover` on a root at a time.
- Between the pre-check and the `rename` of a move or a sidecar there is a short window in which another process could create the destination; `rename` would replace it.

## Recovery model

Each operation is: `Journal.Begin` → one atomic filesystem change → `Journal.Commit`. The journal's `Commit` must update the owned manifest in the same transaction (`Owned.Record` is the reference; `MemJournal` does it in memory).

The journal calls take batches, so a database journal pays a few transactions per batch instead of two per operation (`Options.JournalBatch`, default 256):

- Link operations and removals (`create_link`, `retarget_link`, `move_link`, `remove_link`, `remove_file`, `rmdir_empty`) are begun ahead, up to a batch at a time, before their turn. An operation begun ahead that `Apply` then skips (a mount that is not healthy, drift, the removal gate, a cancelled context) is discarded with `Journal.Discard`. For these kinds `Recover` decides about an operation that was begun and never attempted exactly as `Apply` would have: its effect absent, it fails; its effect present, `Apply` would have committed it as "already present" (or current, moved, absent). The one difference is a link on a mount that is not healthy, which `Apply` skips and `Recover` may commit when it is already as wanted.
- `mkdir` and `write_file` are begun on their own, just before their change: `Apply` skips a directory that already exists without owning it, which `Recover` would adopt, and a write records the identity of the file it replaces just before `Begin`.
- Finished operations are committed together, a batch at a time and at the end of `Apply`. The changes are made before their commit, as before; a crash in between leaves them pending, as before.

After a crash, at most two batches less one operation are pending (one with `JournalBatch: 1`). `Recover` inspects the tree with metadata calls and decides:

| Pending op | Committed when | Otherwise |
|---|---|---|
| `mkdir` | the directory exists | failed |
| `create_link`, `retarget_link` | the link points at the new target | failed |
| `move_link` | the new path holds the link and the old path is gone | failed |
| `remove_link`, `remove_file`, `rmdir_empty` | the path is gone | failed |
| `write_file` | a regular file of the new size is there, and its inode is not the one recorded before the write | failed |

It then deletes leftover `.kura-tmp-` entries in the directories those operations touched. Recover does not redo or undo a change; a failed operation simply appears again in the next `Plan`. Recover is idempotent, and `Apply` refuses to run while the journal has pending operations. `CleanTemps` sweeps the whole root for a periodic repair.

`Apply` commits before the directory fsync, so a power loss during an apply can leave the manifest ahead of the disk. Such entries show up in `Plan.Drifted`. `Config.RepairDrift` lets the planner act on them when they still look like Kura's own (a symlink whose target is under an allowed prefix, a regular file of another size).

## Result

`Result.Ops` has one outcome per operation (`done`, `skipped`, `drifted`, `failed` with the error), `Result.Counts` the totals, and `Result.ChangedDirs` the smallest set of directories (relative and absolute) that covers every change, for targeted scan requests: the parent of each changed link or file, each created or removed directory itself, minus any directory whose ancestor is already listed.
