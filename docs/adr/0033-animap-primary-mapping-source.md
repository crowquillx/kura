# 0033. Animap is the primary mapping source

Date: 2026-12-08. Status: Accepted. Amends [0003](0003-datasets-at-run-time-in-memory-index.md) in one point: the authority for AniDB↔TVDB episodes.

## Context

ADR 0003 ranked Anime-Lists first and Animap second for AniDB↔TVDB episodes, and the `mapping` package did the same for movies, with the offline database first for AniList entries. That followed the research table (`research/mappings-and-parsing.md`, section 6.4), written when Animap was a join of Anime-Lists and the offline database.

Animap is now built weekly from a database its maintainer keeps and checks against AniDB's episode lists, TheTVDB's official episode order and TMDB. A release is published only when it passes those checks, and each release carries a SHA-256 sidecar and a signature (Animap's `README.md`, "How often it changes"). It states, per AniDB episode, where it lands on TheTVDB, that it lands nowhere, or nothing, and it flags a placement that rests only on Anime-Lists' default. Anime-Lists is a hand-edited XML file with open-ended defaults and no episode counts. On the 2026-12-07 files the two disagree on about 2,000 ranges, and Kura showed Anime-Lists' answer for nearly all of them.

Animap has no TMDB TV placements and no absolute numbering, and has carried no IMDb IDs since its release of 2026-10-21.

## Decision

1. Animap ranks first on every edge it covers: AniDB↔TVDB episodes, AniDB↔movies and AniDB↔AniList entries. The other sources keep their order behind it. TMDB TV episodes and absolute numbering keep Anime-Lists first. A user override still outranks every dataset. Conflicts are still recorded, with the winner beside each losing row.
2. Strength comes before rank within one range: a stated placement or a stated absence beats a placement that rests only on an inherited default (Animap's `default: true`, Anime-Lists' `defaulttvdbseason`), which beats an absence that yields. An Anime-Lists `-0` yields, as before. Animap's own absences do not, except one read from AniDB's episode list past the kind's `last`, which may be older than an episode AniDB lists now.
3. Kura applies Animap's reading rule (`docs/schema.md`, "Reading an episode"): an episode no run names lands nowhere on the row's series when its number is from 1 to the kind's `last`, or when the row has `episodes_listed`; past `last` without the list the file places nothing. On a row with no `tvdb_id`, a run with no `tvdb` member is not on TheTVDB.
4. An Animap download must match the SHA-256 in `animap.json.sha256`, fetched beside it. A mismatching file is rejected and not kept; a sidecar that cannot be fetched or read imports nothing. Either way the last good import stays. A file imported from disk is not checked against a sidecar.
5. Animap is first in the merge order, so its anime type and episode IDs are read first. A dataset update tries every source even when one fails.

## Consequences

- On the 2026-12-07 files the answer for TVDB changes on 688 ranges (9,536 AniDB episodes) where both place an episode differently, and on 150 ranges (426 episodes) that Animap says land nowhere. TMDB movies change on 42 ranges, where Animap lists every TMDB record of a work and Anime-Lists names one per part by position: those episodes now resolve as `ambiguous`.
- Where Animap's placement rests on a default and Anime-Lists states another, Anime-Lists wins (83 conflicts).
- The reading rule adds about 100,000 absent segments, mostly one open-ended segment per kind of a listed anime. The merged index grows from 87,000 to 184,000 segments and from about 62 MB to about 95 MB of heap.
- A file identified through a range whose winner changed is read again by the identify rerun that follows an activated import.
- The signature (`animap.json.sigstore.json`) is not checked; it needs cosign or a Sigstore client, which is a dependency this does not justify.
