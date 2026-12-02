# internal/quality

Kura's release-preference model for anime. The user-facing description is [docs/quality.md](../../docs/quality.md); the decision behind it is [ADR 0012](../../docs/adr/0012-anime-native-quality-model.md).

It is not a port of Sonarr's quality ladder and custom formats. There is no regular expression over a title anywhere in it: a release is a set of typed attributes with provenance (`internal/release`), and a profile is a set of typed rules.

Everything is a pure function: no clock, no randomness, no I/O.

| Function | What it does |
|---|---|
| `Evaluate(profile, candidate)` | `Decision{Accepted, Rejections, Score, Contributions, MeetsCutoff}`. Typed rejections, and a score in which every point belongs to a rule. |
| `EvaluateExisting` | Scores an asset the library already has under the same profile. |
| `Compare` | `grab`, `upgrade` or `skip` for a candidate against the library, per covered episode, with the reason. |
| `Optimise` | Chooses which releases to take for a set of wanted episodes, with alternatives and an explanation. |
| `Default`, `DefaultGroups`, `Validate`, `ParseProfile` | The default profile document and its checks. |

## Provenance and requirements

`eval.requirement` is the one place a "required" rule is applied:

| Attribute value | Satisfies the rule | Does not |
|---|---|---|
| confirmed, declared or parsed | full points | rejection with the rule's own code (`audio_language_missing`, `subtitle_format_not_ass`, …) |
| inferred | under a strict rule: rejection `unconfirmed_<attr>`. Otherwise half points, and the contribution says it was inferred | same, with no points |
| unknown | under a strict rule: rejection `unconfirmed_<attr>`. Otherwise no points, and the contribution says it is unknown | |

So an inferred or unknown value never satisfies a requirement.

One rule stands beside it because an inferred value cannot reject: `foreign_release`. When the profile's `foreign_release` is `reject` (the default, also for a stored document without the field), some language is required, and the release has a `name_script`, it is rejected unless known values satisfy both the required audio and the required subtitle languages. It reads the attribute; no rule reads a title.

## Bands

A band's step is larger than everything below it can add up to.

| Band | Points |
|---|---|
| curated | SeaDex best 10,000,000; alternative 5,000,000 |
| source | 1,000,000 per rung of the profile's ladder |
| resolution | 100,000 for the preferred height, 50,000 for another allowed one |
| group | 10,000 per group tier, looked up per source class |
| preference | 1,000 per satisfied preference (500 when inferred; 100 less per rank for codecs) |
| tie-break | 100 per release version, 50 for the batch preference, up to 30 for a preferred indexer |

## Group tiers

`DefaultGroups` is data written for Kura. The idea of ranking a group per source class comes from the TRaSH Guides anime custom formats (MIT) and from SeaDex's picks; the table is neither a copy of TRaSH's JSON nor of SeaDex, and claims nothing about any group. It is a starting point to edit.

## The optimiser

Greedy weighted set cover. Cost: 10 per release, plus 4 per covered episode the library already has as good or better, minus 1 for a batch when the profile prefers batches (plus 5 when it avoids them). A release may cover an episode only when its score is within `comparable_margin` (default 10,000, one group tier) of the best release for that episode; the best is taken among releases with no needless episode when there is one. Ties: higher score, a group already chosen or in the library, wider coverage, smaller size, candidate key. A last pass drops a chosen release that the others cover.

Greedy set cover is not always the optimum. It is deterministic, and `Plan.Explanation` says why each release was or was not chosen.

## Not done

- Per-anime overrides (a pinned group or release).
- A minimum provenance per requirement beyond strict or not strict.
- Group consistency as a preference of its own; it is a tie-break only.
- Runtime is never known (the datasets carry none), so the per-minute size bounds are tested and unused.
- Hardsub, upscale and lossless-audio attributes.
