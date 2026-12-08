# 0003. Mapping datasets at run time, with an in-memory index

Date: 2026-11-30. Status: Accepted; the authority for AniDB↔TVDB episodes amended by [0033](0033-animap-primary-mapping-source.md): Animap ranks first.

## Context

Kura needs community mapping data between AniDB and TVDB, TMDB, AniList and others. The datasets have awkward licences: Anime-Lists publishes none; Animap's data and the offline database are ODbL-1.0, which is share-alike (`research/mappings-and-parsing.md`, section 2.1). They change weekly. The application reads them as a whole to build lookups, and parsing, merging and indexing the two main files takes about 0.8 s and 150 MB (`internal/mapping/README.md`).

The research proposed storing segments, cross-references and an effective table in SQL (same report, section 6.2).

## Decision

- Datasets are downloaded by the user's instance at run time. They are never vendored, committed or redistributed.
- Each downloaded file is stored raw under its SHA-256 and recorded in `dataset_imports` with source, upstream reference, size, fetch time, row counts and status. One import per source is active.
- At start-up the active files are parsed and merged into an in-memory index. Mapping rows are not stored in SQL.
- SQL stores only import metadata and user overrides (`mapping_overrides`), keyed by AniDB coordinates.
- Authority for AniDB↔TVDB episodes: Anime-Lists rank 1, Animap rank 2. The full table is in the `mapping` package. *Amended by 0033: Animap rank 1, Anime-Lists rank 2.*
- Conflicts between sources are kept and surfaced. They are never hidden behind the winner.

This replaces the SQL tables proposed in the research.

## Consequences

- No redistribution question arises from Kura's repository or releases.
- Rollback is trivial: activate a previous import and rebuild the index.
- Overrides survive every refresh, because they are applied last on each rebuild and refer to coordinates, not to rows.
- Start-up costs about a second and about 150 MB of memory. Acceptable for a server; to be re-measured as sources are added.
- SQL cannot join against mapping data. Lookups go through the index in Go.
- Kura depends on upstream availability for updates only. With no network it runs on the last good import. A first start with no import has no mappings.
- A bad upstream release must be caught on import (schema check, large drop in row counts) so the last good import stays active.
