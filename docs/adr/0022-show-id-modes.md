# 0022. A show may carry a provider ID, by an explicit mode

Date: 2026-12-01. Status: Accepted. Amends [0006](0006-kura-owned-symlink-library.md) and [0015](0015-franchise-presentation-and-frozen-names.md) in one point: "no TVDB, TMDB or IMDb ID in any NFO" becomes the default of an option instead of a rule without exception.

## Context

ADRs 0006 and 0015 keep every provider ID out of Kura's NFO files, for two reasons that still hold: several AniDB anime map to one TVDB or TMDB series, and Silo's items are global, so two shows that claim the same ID merge across libraries.

The rule has a cost that was not known when it was written. Silo asks its marker providers (intro, credits, recap) about a file only when the file's show has a TMDB, TVDB or IMDb ID: `internal/markers/population.go` returns before any provider is called when `ExternalIDs.HasAnyID()` is false (`internal/markers/resolver.go`), and those IDs are the series item's. A show without an ID is therefore invisible to every marker provider, the owner's Kura marker plugin included. Nothing a plugin does can change that: the gate is in the host.

Silo's source was read for what an ID in `tvshow.nfo` does (`docs/silo-integration.md`, "Markers and the show ID"):

- `<uniqueid type="imdb">` is honoured on a series, and an IMDb ID is valid when it is `tt` and 7 to 10 digits. IMDb numbers its titles upwards and has not reached nine digits.
- An ID in the NFO changes the series' identity: a `local-…` series is renamed in place to `series-imdb-…` (or `series-tmdb-…`), its episodes keep their IDs, and watch state follows.
- Two series with the same provider ID become one item, in any libraries.

## Decision

- A franchise presentation has a **show ID mode**, and a show may override it:
  - `none`, the default, is ADR 0015 unchanged: no provider ID.
  - `synthetic_imdb` writes `<uniqueid type="imdb">` with an ID no real title has: `tt9`, a three-digit salt of the installation, and the show's row ID in six digits (`tt9417000012`). Ten digits starting with 9 is at least 9,000,000,000; real IDs are below 100,000,000.
  - `tmdb` writes `<uniqueid type="tmdb">` with the TMDB series of the show's first member, from the datasets' links.
- **The synthetic ID is assigned once and stored** (`presentation_shows.synthetic_imdb`), like every other part of a show's identity in ADR 0015. It is never built again: not when the mode changes, not when the salt changes. The salt is drawn at first use and stored in the setting `publish.show_id_salt`.
- **Mode `tmdb` is refused for a show whose franchise a reference library holds.** That is the case in which the merge is certain: the other library has the same TMDB show. The plan reports the show under `show_id_errors` and writes it no ID; the per-show action answers `409 show_id_refused`. A show whose first member has no TMDB series link is reported the same way.
- **Changing a mode is a change of sidecar content only.** The folder, the season numbers and the file names are untouched, so the plan holds `write_file` operations and nothing else.
- The mode exists for mode `franchise` only. A presentation in mode `anidb` has no stored shows to carry an assigned ID.
- Everything else stays: no ID-bearing tag in any path, no TVDB ID, no ID on an episode beyond AniDB's.

## Consequences

- With `synthetic_imdb`, Silo asks marker providers about Kura's shows, and a plugin can recognise a Kura show from the request alone (`^tt9\d{9}$`) and ask Kura which AniDB episode a season and episode number mean (`GET /presentations/resolve-episode`).
- The synthetic ID is visible in Silo's interface and is sent to every ID-keyed integration: other marker providers, watch-sync providers and metadata plugins. They will find nothing for it, or should; what a given metadata plugin does with an unknown IMDb ID is that plugin's behaviour and was not read.
- Switching a show that Silo already scanned changes its series ID in Silo once. From the source, the item is renamed in place and keeps its episodes and watch state on the default (Postgres) user store. **Not tested on a running Silo.**
- Two Kura installations that feed one Silo collide only if they drew the same salt (one in a thousand) and have a show with the same row ID. Then Silo would merge the two shows. The salt can be set by hand before the first use.
- SQLite may give a new show the row ID of a show that was deleted, and with it the same synthetic ID. Silo would then see the new show as the old one. Deleting a show is an explicit action and rare; it is a known weakness, not a guarded case.
- A show ID holds at most 999,999 shows per installation.
- With `tmdb`, stock integrations work and act on Kura's show with TMDB's numbering, which a franchise show does not have: season 3 of a Kura show is not season 3 at TMDB. Markers, watch sync and metadata from stock providers can therefore be wrong for it. Silo also merges the show with the same TMDB show in any library Kura does not know as a reference root. This mode is for a person who knows both and wants it anyway.
- The invariant "no provider ID in any NFO" is now "none unless a show ID mode asks for one"; `AGENTS.md` says so.
