# 0002. AniDB coordinates as canonical identity

Date: 2026-11-30. Status: Accepted.

## Context

TVDB-shaped tools key a file to (series, season, episode). When TVDB renumbers, episode rows are deleted and re-created and file links are lost (`research/prior-art.md`, Sonarr, "Renumbering churn"). Anime is released per AniDB or AniList entry, not per TVDB season, and AniDB has episode types that TVDB cannot express. An AniList-first tool still ends up keying files by AniDB episode (same report, Seanime, "Identity").

AniDB's episode ID is the most stable handle, but it is often unknown when a file is first seen: datasets supply it for some anime only, and a new episode may not have one in any dataset yet.

## Decision

- The canonical identity of an episode is the AniDB coordinate `(aid, kind, number)`: `domain.EpisodeRef`. `kind` is one of `R`, `S`, `C`, `T`, `P`, `O`.
- The AniDB eid is an attribute of an episode. It is nullable and may arrive later.
- Every anime and episode also has a stable internal ID. Associations are keyed on internal IDs.
- Seasons exist only in presentations. No table keys a file by season and episode number.
- Anime films are AniDB entries. There is no separate "movies" application, model or code path.
- An anime not yet tied to AniDB is a provisional row with no `aid`.

## Consequences

- Provider renumbering cannot orphan a file. It changes a mapping, which is derived data.
- Specials, credits and trailers are first-class items.
- Everything that speaks another numbering (an imported Sonarr tree, an indexer, Silo requests by TMDB ID) goes through the mapping index.
- AniDB itself can renumber or merge entries. That is rare. It would need an explicit migration of coordinates with the internal IDs kept; none is implemented.
- Silo has no AniDB identity namespace, so stable identity on the Silo side has to come from stable paths (ADR 0006).
- A provisional anime that later turns out to be an existing entry needs a merge. Not implemented yet.
