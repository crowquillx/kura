# 0005. Metadata-only filesystem interface

Date: 2026-11-30. Status: Accepted.

## Context

Kura's media is on remote FUSE mounts. Reading a file there downloads it; hashing a library downloads the library. The reference deployment's existing identification tool cannot be used on debrid files for exactly this reason. "We do not read files" as a convention would not survive the first convenient `os.Open`.

Some of the research assumes Kura would probe each release once before linking it (`research/silo.md`, "No scan-time probing of remote files"; `research/prior-art.md`, "Recommendations for Kura"). The specification makes zero content reads the default.

## Decision

- All access to anything that may be media goes through `fsmeta.FS`, which has exactly `ReadDir`, `Lstat`, `Stat` and `Readlink`. There is no open or read method.
- `fsmeta.AssertNoContentReads` lints package source for content I/O and process execution. Every package that touches the filesystem calls it from a test. An exception needs a same-line directive with a reason.
- `fsmeta.Counting` exposes call counters, including content opens and bytes read, which are structurally always zero. They are reported as metrics.
- Kura does not hash, probe or sample media in the default mode. Bounded and full analysis are later, explicit opt-ins, never implied for a remote mount.

## Consequences

- The zero-read claim is checkable: by the type system, by a lint and by a counter.
- Kura cannot confirm a release's technical attributes itself. In the default mode they stay `declared` or `parsed`.
- Identification cannot use content hashes Kura computed. Its strongest tier relies on a hash supplied by an external index and is labelled accordingly (ADR 0007).
- The guarantee covers Kura only. A backend's own network activity and the media server's probing are outside it and are documented as such.
- The lint is syntactic and per package. A dependency that performs file I/O needs manual review.
- Writing Kura's own sidecars needs explicit, reviewed exemptions.
