# 0015. Franchise presentation, and names that are assigned once

Date: 2026-11-30. Status: Accepted; amended by [0027](0027-season-order-follows-release-date.md): season numbers follow release date by default, and only show folders and file-name titles stay assigned once. Revises [0006](0006-kura-owned-symlink-library.md) in one point: "one show folder per AniDB anime" becomes one of two presentation modes and is no longer the default.

## Context

The first deployment published one show folder per AniDB anime, as ADR 0006 decided. The owner's verdict on seeing it in Silo: not usable. Their main anime library is laid out differently, by a Silo plugin of their own that reads Shoko: one show per franchise group, one season per AniDB anime in the group, in the order of first airing, English titles, the specials of every member in `Season 00`. A long-running franchise is one tile with thirteen seasons, not thirteen tiles. That is the layout a person expects from a library that sits beside the main one.

ADR 0006's reasons still hold. Silo keys a file row on the link path and derives a fallback series ID from a path, so a path that moves by itself costs the item its identity and its watch state. A grouped layout has two more ways for a path to move by itself than a flat one:

- A franchise gains a member that aired before one already published (the library acquires the first series after the second). Numbering seasons by first airing would renumber every later season.
- The names come from metadata that arrives after the first publish, or changes: a romanised title becomes an English one; the franchise's first anime turns out to be another.

The plugin being mirrored accepts both: its season numbers follow Shoko's order on every rebuild, and it asks Silo to refresh the show (`internal/library/README.md`, "The plugin's rules"). Kura cannot: it has no channel into Silo's catalog and its invariant is that paths do not move by themselves.

## Decision

- A presentation has a **mode**. `franchise`: one show per franchise, one season per AniDB anime in it, every non-regular episode in the show's `Season 00` under the plugin's numbering scheme. `anidb`: one show folder per AniDB anime, as before. `franchise` is the default for a new presentation; an existing presentation keeps its mode until a person converts it.
- A franchise is a connected component over relations: AniDB's when Kura has them, otherwise AniList's, of a configurable set of relation types, walked through anime the library does not hold. A manual override moves an anime to another franchise or makes it a show of its own. The franchise is derived; nothing is keyed to it.
- **Everything a path is made of is assigned once and stored**: the show's folder, title and year (`presentation_shows`), and each anime's show, season number and file-name title (`presentation_seasons`). The planner reads them and only ever adds rows.
- A member that arrives later takes the season number of its place in the order of first airing **only if that renumbers nothing**; otherwise it is appended, and every plan reports the show under `out_of_order_seasons` until a person runs the one-step renumber action for that show.
- Stored names that the metadata no longer gives are reported under `title_changes`; renaming is a one-step action per show.
- Link keys (`ep:<aid>:<label>`) are the same in both modes. Converting a presentation, renumbering a show and renaming a show therefore **move** links, one rename each, and the mass-removal gate sees no removal.
- A file name in mode `franchise` carries `[AniDB Anime=<aid>] [AniDB Episode=<label>]` after the `SxxEyy` token, so that a metadata plugin can read identity from the path. The label is AniDB's (`7`, `S2`); the AniDB episode ID is not used, because it can arrive after the first publish. Still no release details in a name.
- A franchise show's `tvshow.nfo` carries no `<uniqueid>`. Still no TVDB, TMDB or IMDb ID anywhere.
- Sidecars follow the metadata without any action: they are not paths.

Everything else in ADR 0006 stands: Kura owns the tree, leaf symlinks, atomic retargeting, regular-file sidecars, the manifest, the journal, nothing under a mount root touched.

## Consequences

- The published library looks like the owner's main library, without Shoko and without a plugin that creates files.
- A show's seasons can be out of the order of first airing, visibly and by design, until a person renumbers. The alternative was a library that rearranges itself.
- A show published before its metadata arrived keeps its dataset names (a romanised title, no year) until a person renames it. The server refreshes metadata before the first publish of a new anime when the sources answer within three minutes, which makes this the exception.
- The explicit actions move paths. What Silo does with an item, its episodes and its watch state when its paths move has not been tested; it is the cost the person accepts when running one.
- Kura reserves no season number for a member the library does not hold, where the plugin leaves a gap. A late member is placed by the rule above.
- A `Season 00` number depends on its member's season number: renumbering a show moves that member's specials too.
- The franchise depends on relation data from outside (AniList without an AniDB client). When no source can be asked, every anime is a show of its own; relations that arrive later join only anime that are not placed yet. Joining two published shows is a manual placement.
- Two modes mean two layouts to keep tested. `anidb` stays because it needs no relation data and shows the unit of identity directly.
