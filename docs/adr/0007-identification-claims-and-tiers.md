# 0007. Identification as claims with provenance, in four tiers

Date: 2026-11-30. Status: Accepted.

## Context

The established anime identifier keys a file by `(ED2K, size)` computed from the file. Kura cannot compute a hash (ADR 0005). Research showed that an ED2K can be obtained from an external index by torrent info hash and that such a hash resolved to real AniDB file records in the samples tried; it also showed that this chain rests on an assumption Kura never checks, and on services with no published terms (`research/anidb-identification.md`, sections 2.6, 2.7 and 4.1). Tools that match without hashes refuse to auto-apply ambiguous mappings (same report, section 3.7).

The specification requires that external and filename-derived checksums are never presented as verified content, and that an ambiguous file is never assigned silently.

## Decision

- An identification is a **claim**: candidates, evidence with provenance, a tier, a confidence, conflicts, a manual flag and a `content_verified` flag. History is kept.
- Four tiers: `verified`, `matched`, `inferred`, `weak`. A tier is never raised by confidence alone; only a new kind of evidence raises it.
- `verified` means an AniDB file record matched the file's exact size and an ED2K supplied by an external index by info hash. Kura never hashes content. The label is "hash from index" and `content_verified` is false.
- Planned external evidence, in order: the AnimeTosho successor's JSON API by info hash (optional, off by default, enabled by the user; it has no published terms); AniDB UDP `FILE` by `size+ed2k` (needs a registered Kura client and the user's AniDB account, with strict rate limiting); then heuristics.
- Decision rule for automatic claims: two or more independent positional evidence kinds that agree give `inferred` at 0.95; a single source gives 0.70; any positional disagreement goes to review; dataset `conflict` and `default` placements carry penalties.
- Ambiguity always goes to a review queue. Kura never silently picks between two real episodes.
- A disagreement between a library's existing numbering and the release's own numbering is a first-class signal.
- `weak` claims are never applied automatically. User decisions override automatic ones and are remembered as match rules when the user asks.

## Consequences

- Phase 1 works with no external service: every automatic claim is `inferred`.
- The interface must show evidence and tier labels precisely. A label may claim no more than its tier.
- Import of an existing library doubles as an audit of it. The first real run found 17 mis-imported files this way.
- Some files will wait for a person. That is the intended cost of not guessing.
- The top tier depends on third parties that may disappear or refuse. It is optional by design.
- Thresholds and penalties are configuration and code, and need tests that pin them.
