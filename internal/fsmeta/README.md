# fsmeta

Metadata-only filesystem access. Kura's media sits on remote FUSE mounts where reading a file downloads it, so "zero video-content reads" is enforced here rather than promised.

## Guarantees

- `FS` has four methods: `ReadDir`, `Lstat`, `Stat`, `Readlink`. There is no method that opens or reads content. Code that holds only an `FS` cannot read a file.
- `OSFS` calls `os.ReadDir`, `os.Lstat`, `os.Stat` and `os.Readlink` and nothing else. Every call honours its context and a per-call timeout (default 10 s) and returns `ErrTimeout` when a mount does not answer. With `OSOptions.Root` set it refuses paths outside that root.
- `Counting` counts calls, errors, not-found results, timeouts and total latency per operation. `ContentOpens` and `ContentBytesRead` are always 0, because no code path can increment them; they exist so the metrics endpoint reports the guarantee as a number.
- `AssertNoContentReads(t, dirs...)` parses a package's non-test source and fails the test on `os.Open`, `os.OpenFile`, `os.ReadFile`, `os.Create`, `os.CreateTemp`, `os.OpenRoot`, `os.OpenInRoot`, `os.DirFS`, `os.CopyFS`, `os.NewFile`, `io.ReadAll`, `ioutil.ReadFile`/`ReadAll`/`TempFile`, `fs.ReadFile`, `syscall`/`unix` `Open`/`Openat`/`Read`/`Pread`, `exec.Command`/`CommandContext`, and on any method named `Open`, `OpenFile`, `ReadFile`, `Create` or `OpenRoot` called on something that is not an imported package. Call it from a test in every package that touches the filesystem.

A deliberate exception needs a directive with a reason on the same line:

```go
f, err := root.OpenFile(tmp, flags, 0o644) //kura:allow-content-io writes Kura's own sidecar
```

A directive without a reason, or one that excuses nothing, is itself a failure.

## Hung mounts

A system call on a hung FUSE mount cannot be interrupted from Go. `OSFS` runs each call in a goroutine and gives up on it after the timeout. That goroutine and its OS thread stay blocked until the kernel answers. `OSOptions.MaxInFlight` (default 16) caps how many such calls exist per `OSFS`; once the cap is full, new calls wait one timeout and fail with `ErrSaturated` (which matches `ErrTimeout`) without starting a system call. Create one `OSFS` per mount root so one dead mount cannot starve another: `Router` does that, sending each call to the FS of the longest registered prefix that contains its path and every other call to a fallback. It routes by the path the caller names; `Stat` of a link follows it in the FS of the link's own prefix, so a caller that knows the target should `Readlink` and `Stat` the target.

## Other pieces

- `PathMap` translates absolute paths between namespaces (media-server container paths and Kura's paths), longest prefix first, in both directions. It is lexical. It rejects relative paths, any path with a `..` component, and paths under no mapping.
- `MountProbe.Check(ctx, root, sentinel)` returns `healthy`, `empty`, `missing`, `timeout` or `error`. `empty` covers the three ways an unmounted path looks: the root has the same device ID as its parent, it lists nothing, or the sentinel is missing (a sentinel directory must be non-empty). The zero `Health` is not healthy.
- `MemFS` is an in-memory `FS` for tests: sized files with no content, directories, symlinks, mountpoints with their own device ID, per-path and per-subtree errors, latency, and a "mount down" switch that makes a subtree vanish or hang. `MemFS.Open` is not part of `FS`; it records a violation and fails, and `Violations()` lists them.

## What is not checked

- The source check is syntactic and per package. It does not follow calls into other packages, does not see `cgo`, `mmap`, raw `syscall.Syscall`, or third-party file APIs, and it treats a shadowed package name as the package.
- `Stat` follows symlinks, so a `Stat` on a link into a hung mount blocks until the timeout. Use `Lstat` and `Readlink` to inspect a link without touching its target.
- `MountProbe` lists the root and a sentinel directory in full. On a mount with a very large root this is one large `getdents` sequence.
- The mountpoint test compares device IDs. A root that is a plain subdirectory of a mount (not a mountpoint itself) reports `empty` unless `AllowSameDevice` is set.
