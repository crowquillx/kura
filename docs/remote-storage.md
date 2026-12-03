# Remote storage

Kura's media lives on remote mounts: FUSE filesystems backed by debrid services or usenet. On such a mount, reading a file downloads it, and removing a file can delete it at the provider. This page states what Kura does and does not do there.

**State.** The enforcement layer (`internal/fsmeta`) and the publisher's safety rules (`internal/publish`) exist and are tested. Lifecycle states, grace periods and reconciliation are partly in the schema and otherwise planned. Bounded and full analysis are not implemented.

## Analysis modes

| Mode | Default | What it allows | State |
|---|---|---|---|
| Metadata-only | Yes | Directory listing, `lstat`, `stat`, `readlink`, file-name parsing, backend API calls, manifests, external metadata queries, creating symlinks and local sidecars. | Implemented; the only mode |
| Bounded analysis | No | Strictly limited inspection of selected files: a byte budget, a time budget, a concurrency limit, a retry limit, a per-backend policy and a cache lifetime. | Planned, explicit opt-in |
| Full analysis | No | Conventional hashing and media inspection for local media or individually selected files. Never enabled implicitly for a remote mount. | Planned, explicit opt-in |

Notes for when bounded analysis is built (specification section 8):

- Limiting `ffprobe`'s probe size does not bound total I/O. The byte budget has to be enforced at the read boundary, or Kura has to say that it cannot enforce it.
- Some containers keep metadata at the end of the file or need non-contiguous reads.
- An analysis result is cached against the asset and never repeated on a scan.

## What "zero content reads" covers

In metadata-only mode Kura does not:

- open a media file;
- read any byte of one;
- compute a hash of one;
- run `ffprobe` or any other program against one;
- generate thumbnails, or analyse intros or credits;
- copy or download remote media.

This holds for import, identification, publishing, reconciliation and mount probing.

## What it does not cover

| Activity | Who does it | Why Kura cannot prevent it |
|---|---|---|
| Network calls a backend makes to serve metadata | The backend | Decypharr serves `lookup`, `getattr` and `readdir` from its local store with no provider call (`research/acquisition-and-storage.md`, section 4). Other backends may differ. Kura's metadata calls can still cause backend activity it does not see. |
| Reads a backend makes on its own behalf | The backend | On completion Decypharr reads the first and last 2 MB of up to five files to warm its cache unless `skip_pre_cache` is set. For usenet it reads the first 512 bytes of each media file and sends `STAT` for sampled segments. (same report, sections 1 and 3) |
| Scan-time probing by the media server | Silo | For each new or changed file Silo reads the first and last 64 KiB and runs `ffprobe`. See [silo-integration.md](silo-integration.md#the-probing-gap). |
| Playback | Silo and its clients | Playing a file reads it. That is the point. |
| Sidecar files | Kura | Kura writes and replaces its own `.nfo` and image files on local disk. These are not media, and each such call site carries an explicit lint exemption with a reason. |

Kura's claim is therefore precise: **Kura reads zero bytes of media content.** It is not a claim that no bytes move anywhere in the system.

## Enforcement

The guarantee is structural, not a convention.

1. **The interface has no way to read.** `fsmeta.FS` has four methods: `ReadDir`, `Lstat`, `Stat`, `Readlink`. Code that holds only an `FS` cannot open a file.
2. **The implementation calls nothing else.** `OSFS` calls `os.ReadDir`, `os.Lstat`, `os.Stat` and `os.Readlink`. With a root set, it refuses paths outside it.
3. **A source lint.** `fsmeta.AssertNoContentReads(t, dirs...)` parses a package's non-test source and fails on `os.Open`, `os.ReadFile`, `io.ReadAll`, `exec.Command`, raw `syscall` opens and reads, and similar calls. Every package that touches the filesystem calls it from a test. A deliberate exception needs `//kura:allow-content-io <reason>` on the same line; a directive with no reason, or one that excuses nothing, fails.
4. **Counters.** `fsmeta.Counting` counts calls, errors, not-found results, timeouts and latency per operation. `ContentOpens` and `ContentBytesRead` exist and are always 0, because no code path can increment them. They are there so that the guarantee is reported as a number. The `io_counters` table stores snapshots per storage root and job.
5. **A test double that objects.** `MemFS` holds files with sizes and no content. Its `Open` is not part of `FS`; calling it records a violation and fails.

Limits of the lint, from the `fsmeta` README: it is syntactic and per package, it does not follow calls into other packages, and it does not see `cgo`, `mmap`, raw `syscall.Syscall` or third-party file APIs.

The metrics endpoint that will expose the counters does not exist yet. Until it does, the counters are visible through tests and the `io_counters` table.

## Mount health

`fsmeta.MountProbe.Check(ctx, root, sentinel)` returns one of five verdicts. Only `healthy` permits anything destructive. The zero value is not healthy.

| Verdict | Meaning |
|---|---|
| `healthy` | The root is a mountpoint, lists entries, and the sentinel is present. |
| `empty` | The root looks unmounted: same device ID as its parent, or it lists nothing, or the sentinel is missing or an empty directory. |
| `missing` | The root does not exist. |
| `timeout` | The mount did not answer in time. |
| `error` | Any other failure. |

For Decypharr the natural sentinels are `version.txt` at the mount root and a non-empty `__all__` directory (`research/acquisition-and-storage.md`, section 2).

An unmounted FUSE path looks exactly like a mass deletion: every target is gone at once. So:

- A missing target is never interpreted while its mount is not `healthy`.
- A publish operation whose target is on an unhealthy mount is held, and held again at apply time if the mount drops in between. A retarget is judged by its **new** target only (since 2026-12-03): it replaces a Kura-owned link on local disk and touches nothing under the old target's mount, so a link can move off a mount that is down to a file on a healthy one. A removal still waits for the mount of the target it removes: the media server would drop the item at once, on the strength of a database state Kura cannot check while the mount is down, and an outage often comes with other wrong observations. A move and a create wait for the mount of the target they leave in place, because the media server probes that target next.
- When a plan removes more than a fifth of the owned links, the publisher refuses the removals unless forced. Since 2026-12-03 only the removals: creates, retargets, moves and sidecars are still applied, so one wrong observation no longer freezes every replacement too. The job result counts the refused removals (`removals_refused`) and a `publish.removals_refused` event says so. A presentation conversion keeps the old all-or-nothing gate.
- Scan requests are not sent to the media server for paths whose mount is unhealthy.

### Hung mounts

A system call on a hung FUSE mount cannot be interrupted from Go. `OSFS` runs each call in a goroutine and gives up after a timeout (default 10 s), returning `ErrTimeout`. The goroutine stays blocked until the kernel answers. `MaxInFlight` (default 16) caps such calls per `OSFS`. Since 2026-12-03 the application gives every storage root its own `OSFS` (`fsmeta.Router`, keyed by the root's path as Kura sees it; registered at start-up and whenever a root is created, changed or deleted), so one dead mount cannot starve another root's probes, listings or imports. Paths under no storage root (a backend's download folder, for one) share a separate fallback instance, and presentation roots use their own. Before, one instance served every root.

`Stat` follows symlinks, so a `Stat` on a link into a hung mount blocks until the timeout. Use `Lstat` and `Readlink` to inspect a link without touching its target.

### Grace periods

Planned, except where noted.

| Setting | Purpose |
|---|---|
| Missing-file confirmation | A target is treated as lost only after two consecutive failed observations with a `healthy` probe. **Exists** for acquisitions (`internal/acquire`, `Reconcile`, every `acquire.health_interval_minutes`). An observation is one `ReadDir` per acquisition folder, with one job list per backend recorded as evidence; one Stat per file only for a manual backend or a backend whose list could not be read (since 2026-12-03). |
| Mass-miss brake | When more than `acquire.missing_brake_percent` (50) of a root's acquisitions, and at least three, miss files in one pass on a healthy probe, the root is probed again; still healthy, the pass moves none of them toward removal and emits `acquisition.reconcile_braked`. A backend restart or a partial listing is not a deletion. **Exists** since 2026-12-03; not validated against a running backend. |
| Availability grace period | How long an asset may stay "temporarily unavailable" before Kura considers a replacement. Configurable per backend. For an entry the backend reports broken, `acquire.broken_grace_hours` (24, global, not per backend) **exists** since 2026-12-03. |
| Mount grace period | How long a mount may stay unhealthy before Kura raises it as a problem. A mount outage never starts a replacement by itself. |
| Media-server grace | Silo keeps a missing file's item, metadata and progress for `scanner.file_removal_grace` (default 24 h). Kura's guidance is to raise it to at least `library.missing_grace_hours` (72 h). See "Kura's grace and the media server's" below and [silo-integration.md](silo-integration.md). |

### Kura's grace and the media server's (decided 2026-12-03)

Two clocks run when a file goes away, and they are not the same.

- **Silo** hides an item whose file is missing at once and keeps the item, its metadata and its watch state for `scanner.file_removal_grace`, 24 h by default ([silo-integration.md](silo-integration.md), from `docs/research/silo.md`, section 3). A file back at the same path within that time keeps everything; after it, the item comes back as a new one. Silo learns of a missing file from its own scans and realtime monitoring, not only from Kura's scan requests, so this clock also runs during a mount outage.
- **Kura** keeps a link to a `mount_unavailable` asset for as long as the outage lasts, and a link to a `missing` asset for `library.missing_grace_hours` (72 h), unless an available asset covers the episode, in which case the link is retargeted at once. A link path is assigned once and a replacement retargets the same path.

What follows from that:

| Case | Kura | Silo with the default 24 h | Outcome |
|---|---|---|---|
| Mount outage, any length | `mount_unavailable`; link kept; nothing searched | hidden at once; dropped after 24 h if Silo scans meanwhile | Watch state lost after 24 h unless Silo's grace is longer than the outage |
| File lost on a healthy mount, a cached replacement exists | missing after two passes (`acquire.health_interval_minutes`, so up to about 2 h); a search of the monitor is queued at once (since 2026-12-03; before, it waited up to `search.interval_hours`, 6 h); the import retargets the same path | hidden from the first missing observation until the retarget | Usually within the 24 h: the item and its watch state stay |
| File lost, no replacement | link kept 72 h, then removed; the file coming back re-creates it at the same path | dropped after 24 h | Watch state lost after 24 h |
| Backend reports the entry broken, file still on the mount | link kept; recheck after `acquire.broken_grace_hours` (24 h), re-add, then a replacement (about 48 h and more) | the file stats, so Silo keeps the item; whether playback works is another matter | Nothing dropped; the replacement is slower by design, because only `broken` acts |

The decision:

- Kura's own grace stays at 72 h. Lowering it to Silo's 24 h would save nothing: Silo hides the item at once and drops it on its own clock whatever Kura's link does, and a link Kura removes is re-created at the same path when the file returns.
- What Kura changes is the speed of a replacement: a confirmed loss (`permanently_removed`, or a broken entry that reaches the `replace` step) queues a search of its monitor at once, keeping `search.floor_minutes`. Together with a retarget that may leave an unhealthy mount (only the new target is probed), a same-release re-grab and the recovery of `permanently_removed`, most replacements land at the same path within Silo's default grace.
- The operator setting that matters is Silo's: set `scanner.file_removal_grace` to at least `library.missing_grace_hours` (72 h), and to longer than the longest mount outage you want to ride out without losing watch state; `docs/research/silo.md`, "Protect the item", suggests 30 days. Silo deletes the rows older than the grace after a scan (`scanner.empty_trash_after_scan`, on by default) and needs a restart for the setting (same file, "Missing rows"). Kura cannot read Silo's setting and does not check it.

None of this is validated against a running Silo; the Silo behaviour is as `docs/research/silo.md` describes it.

The schema already separates the cases: `media_assets.state` is `available`, `missing`, `mount_unavailable` or `retired`, and `missing_since` is set exactly when the state is `missing`.

### Assets of an imported library (exists since 2026-12-01)

A scan of a library root reaches a content file through the library's links: one `Stat` per distinct link target, and a target that is gone on a `healthy` mount is `missing` on that one observation. That alone misses a file whose link was removed or pointed at another file, which is what an external manager does when it replaces an episode. So after a complete walk the scan also looks at every asset that

- lies in a mount root whose probe was `healthy` in this run,
- was not reached through a link in this run and has no present link in any library root,
- is not retired and does not belong to an acquisition (those follow the two-observation rule above),
- and has no recorded link that belongs only to another library root (that root's scan looks at it; the row of a link that was pointed elsewhere moves with the link, so an asset left with no row at all is looked at by every library scan).

Each gets one `Stat` through `fsmeta`, counted in `io_counters` like every other call. Gone: `missing` with `missing_since`, on that single observation. The reason for one observation and not two: it is the rule the walk already applies to a link target, the probe is healthy, and with no link left nothing else would look again. Present: it stays `available`. In both cases `media_assets.unreferenced` is set to 1; it goes back to 0 when a link to the asset is seen again or an acquisition takes it. A row that already says what was seen is not written, so an unchanged tree still produces no event. With walk errors, or a mount that is not `healthy`, none of this runs.

What the planner does with it (`internal/library`): for an episode several assets cover, the order is manual pin, `available` before any other state, referenced before unreferenced (only for a storage root with `managed = 0`), then quality score, resolution, version, size, asset ID. The missing-link grace period (`library.missing_grace_hours`, default 72) holds a link to a `missing` asset only while no `available` asset covers every episode of that file; when one does, the link is retargeted at once and the plan counts it in `missing_replaced`.

Not covered: a regular file inside a library root (local media) that is deleted keeps its `available` state; its source row is marked gone, nothing else.

## Lifecycle states

Specification section 10 lists eleven states. Since 2026-11-30 they are implemented as the lifecycle of an **acquisition** (`acquisitions.state`), with two more: `not_cached` and `failed`. The asset keeps its own, smaller state (`media_assets.state`: `available`, `missing`, `mount_unavailable`, `retired`). The full description, with the transitions and what causes them, is in [acquisition.md](acquisition.md#lifecycle). Everything here is tested against fakes and nothing against a live backend.

| State | Meaning | Entered when |
|---|---|---|
| `pending` | Recorded; nothing sent. | A search or a person grabbed a release. |
| `searching` | Choosing the next candidate release and a backend. | The acquisition's job starts, or a candidate could not be used. |
| `submitted` | A backend accepted it. | `Submit` returned a job ID, or a job the backend already had was adopted. |
| `processing` | The backend is downloading or post-processing. | The backend's status is not yet complete. |
| `not_cached` | The debrid cache does not hold the candidate. | The backend answered the add with `torrent_not_cached`. |
| `available` | Complete, its folder is there, sizes match the backend's manifest. | The backend reports complete and the folder resolves. |
| `temporarily_unavailable` | A file was missing once on a healthy mount. | One failed observation in a reconciliation pass. |
| `mount_unavailable` | Nothing can be said about the files: their mount is not healthy. | The mount probe is not `healthy`, or a stat timed out. |
| `auth_failure` | The backend refused Kura's credential. | A typed error from the adapter. It returns to the state it interrupted when the backend answers again. |
| `permanently_removed` | A file was missing in two consecutive passes on a healthy mount. Not terminal: looked at again every `acquire.removed_recheck_hours` (24). | The second failed observation. The assets become `missing`. It goes back to `available` when the files are seen again on a healthy mount, and to `retired` when other files hold its episodes. |
| `replacement_pending` | A better release for one of its episodes is on its way. | An upgrade acquisition was created. |
| `retired` | Replaced, and nothing references it. | The replacement settled and the reference count is zero. Its assets become `retired`. |
| `failed` | Gave up; a person can retry. | No candidate or backend left, a cancel, a configuration problem, or 30 runs that ended in an error. |

Rules:

- A missing individual file and an unavailable mount are different states with different consequences.
- A mount disappearing never deletes a library entry, an episode or metadata.
- The published link for a temporarily unavailable asset is left in place. A dangling link that fails fast is what lets Silo's walk protection keep the item (`research/silo.md`, section 3).
- A transition is a compare-and-swap on the state with a history row in the same transaction, so a repeated step moves an acquisition once. The steps run in jobs; retries use exponential backoff and end in a visible state (`failed`).
- A mount that is down moves an acquisition to `mount_unavailable` and changes no asset. Only a healthy probe followed by a missing file counts as an observation, and it takes two in a row.

## Ownership and deletion

### What Kura owns

| Thing | Owner | Kura may |
|---|---|---|
| Entries in the published library that are in Kura's manifest (`published_links`, `published_files`, `published_dirs`) | Kura | Create, retarget, move, remove. |
| Anything else in the published library root | Someone else | Nothing. It is listed as foreign and never modified, even if it is identical to a link Kura wants. |
| An existing library tree imported from another manager (`storage_roots.managed = 0`) | The other manager | Read with metadata calls. |
| Everything under a mount root | The backend | Read with metadata calls. Nothing else, ever. |
| Backend content that Kura acquired (`acquisitions.ownership = 'managed'`) | Kura, by reference count | Ask the backend's API to remove it, only when nothing references it and only with `acquire.remove_replaced` on (off by default). Every such call is in `backend_audit`. |
| A manual directory, or anything else recorded as `external` | Someone else | Read with metadata calls. Kura never asks for it to be removed. |
| Backend content that Kura did not acquire | Someone else | Nothing. |

### Rules

1. **Nothing under a mount root is opened, unlinked or removed.** On Decypharr's mount, `rmdir` on an entry folder or `unlink` of the last file deletes the torrent from the debrid account (`research/acquisition-and-storage.md`, section 4). The publisher refuses any mutation whose path lies under an allowed target prefix, and performs every change through an `os.Root` handle on the library root, so the kernel also refuses a path that resolves outside it.
   A storage root and a presentation root must not overlap. The check compares within one namespace: the presentation root against the storage root's path as Kura sees it (where Kura must never write), and against its media path (where links point, so no link points into the published tree). Since 2026-12-03 it is made when a storage root is created or changed as well as when a presentation is, and the publisher refuses an overlap with a configuration error naming the root; before, it compared the media path alone and silently left such a root out.
2. **Cleanup never follows a symlink.** Every parent of a path Kura changes must be a real directory. A symlinked parent is refused even if it points inside the root.
3. **Removals come only from the desired state.** Kura removes a link because the database no longer wants it, never because its target looks absent.
4. **Identity is re-checked before removal.** Immediately before an unlink, the link must still point at the recorded target. Otherwise the operation is reported as drifted and the entry stays.
5. **Destructive reconciliation is refused when a mount probe is not `healthy`.**
6. **Externally managed media is read-only** unless the user explicitly enables management of it. Destructive operations are off by default, configurable and recorded in the event log.
7. **No backend counts references.** Decypharr keys its queue and library by info hash alone; deleting an entry removes it for every user of that hash (same report, section 5). Kura keeps its own reference counts and removes backend content only at zero: no published link, no episode that depends on it, no other acquisition with the same hash ([acquisition.md](acquisition.md#ownership-references-and-removal)).
8. **No fallback to downloading.** A missing target is an error to report, not a reason to copy data.
9. **New before old.** A replacement link is in place before anything it replaces is removed. A show's last link is not removed until a replacement exists.

### Rebuilding

Since 2026-12-01 `kura library rebuild --presentation NAME` does this on an empty root: it drops the records of what was published (they describe a tree that is not there) and publishes again. It refuses a root that holds anything.

The published library can be rebuilt from the database: `publish.Plan` computes the difference between the desired state and the tree, and `Apply` makes it so. A lost library root is therefore recoverable, and a restored database reproduces the same paths because folder names are stored (`anime.folder_name`), not recomputed.

## Observability

| Metric (specification section 8) | Source | State |
|---|---|---|
| Bytes read from media files by the application | `Counting.ContentBytesRead`, always 0 | Counter exists; endpoint planned |
| Number of file-open operations | `Counting.ContentOpens`, always 0 | Counter exists; endpoint planned |
| Storage backend latency | `Counting` per-operation latency; `io_counters.latency_ns` | Counter exists |
| Metadata calls, errors, timeouts | `Counting`; `io_counters` | Counter exists |
| Probe attempts, analysis failures, cache hits | Not applicable until an analysis mode exists | Planned |
| Provider API requests | Backend adapters | Phase 3 |
