# 0012. Anime-native quality model: typed attributes with provenance, banded scoring

Date: 2026-11-30. Status: Accepted. Implemented in `internal/release` and `internal/quality`.

## Context

Sonarr scores a release by matching regular expressions against its title and summing custom-format scores (`research/prior-art.md`, "Custom formats and quality profiles"). For anime this has three problems the research names: rejections are written as scores of -10000; a preference of 10 points and a tier of 100 points are arithmetic the user must do; and a title that says nothing about subtitles is treated the same as one that says something else.

ADR 0010 already named the direction: typed attributes carrying provenance, typed hard rejections, stored score contributions. This record fixes the shape.

## Decision

- A release is a set of **typed attributes**, each with a **provenance**: `confirmed`, `declared`, `parsed`, `inferred`, or unknown. No rule reads a title.
- A profile is a **versioned JSON document** stored in SQL (`quality_profiles`, `schema_version` 1). It holds a source ladder, resolution bounds, video, audio and subtitle rules, release-group tiers per source class, a version preference, size bounds, preferred indexers and backends, a batch preference, a SeaDex mode, a cutoff, an upgrade policy and an uncached policy. A document with an unknown field is refused.
- Evaluation is **typed rejections, then a banded additive score**. Every point belongs to a named rule. A band's step exceeds the sum of the bands below it.
- **A requirement is satisfied only by a value that is confirmed, declared or parsed.** An inferred or unknown value yields `unconfirmed_<attr>` when the profile marks the requirement strict; otherwise it scores reduced points and the contribution says so.
- The **cutoff is a predicate** (a source rung and a resolution, or "the SeaDex pick" in mode `upgrade_target`), not a number.
- A release is a **coverage set**. Which releases to take is a weighted set cover over the wanted episodes, where covering an episode the library already has as good or better costs extra.
- The default group tiers are **data written for Kura**. TRaSH Guides (MIT) and SeaDex are the inspiration for ranking a group per source class; neither is copied.
- The same evaluation serves the scheduled search, the RSS sync and the interactive search. A profile is enforced for automation and advisory for a person.

## Consequences

- Most anime release names state neither the audio language nor the subtitle language. Under the default profile those requirements are not strict, so such a release is accepted with reduced points. A strict profile rejects nearly everything until an attribute source better than the name exists.
- Nothing produces `confirmed` today: Kura reads no content. The class exists for a later probe or AniDB match.
- The score of an asset is stored with it and outranks the planner's older heuristics (resolution, version, size) when both assets of an episode have one.
- The set cover is greedy. It is deterministic and explained, and not always the optimum.
- Profiles are not compatible with Sonarr's and cannot be imported from it.
- A change of the document's shape needs a new schema version and a migration of stored documents.
