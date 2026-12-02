# 0024. A quality profile may take its scoring from a Sonarr profile

Date: 2026-12-01. Status: Accepted. Amends [0012](0012-anime-native-quality-model.md): the typed model stays the default and stays in force for what Sonarr has no notion of, and a profile may now carry a copy of a Sonarr quality profile that replaces the typed ranking. Adds the dependency `github.com/dlclark/regexp2` (MIT).

## Context

ADR 0012 chose typed rules over "a regular expression over a title". The owner's taste, however, already exists in exactly that form: a Sonarr quality profile ("Anime Remux") maintained through Profilarr, with 55 custom formats from the TRaSH Guides and Dumpstarr, 747 conditions, a minimum format score of 100 and a list of allowed qualities. Kura's own default table of groups is a second, smaller copy of that knowledge and it drifts. In the first live searches Kura grabbed releases the Sonarr profile refuses (1080i sources, dub-only groups, groups the profile lists as low quality), because nothing in Kura's typed rules says so.

Maintaining two copies by hand is the wrong answer. The profile in Sonarr is the one the owner edits.

## Decision

1. **A profile document may have an `arr` section**: the Sonarr profile's allowed qualities with their order and grouping, its custom formats with their conditions and scores, `minFormatScore`, `cutoffFormatScore`, `minUpgradeFormatScore`, `upgradeAllowed` and the cutoff, and where it came from (instance name, URL without the key, profile ID and name, time, content hash). A profile without it behaves as before.
2. **With the section, Sonarr's rules decide what is allowed and what ranks higher.** A release is rejected when its quality is not allowed (`quality_not_allowed`) or its format score is below the minimum (`format_score_too_low`, or `format_rejected` naming each matching format of -10000 or lower). Ranking is the quality item first, then the format score, then Kura's tie-breakers. Kura's `sources`, `resolution`, `video`, `groups`, `cutoff` and `upgrades.min_increment` are not read.
3. **Kura's typed rejections still apply on top**: the blocklist, coverage and confidence, off-target, languages, `foreign_release`, sizes, `signs_only`, ASS, dual audio, and the SeaDex modes `require` and `upgrade_target`. A release must pass both.
4. **The match rule is Sonarr's**, read from Sonarr's source and reimplemented, not copied: conditions are grouped by type; a format matches when in every group no required condition fails and at least one condition holds; `negate` inverts one condition. Patterns are .NET regular expressions, case-insensitive. Kura copies no Sonarr code (ADR 0009); the rule is cited by class name in `internal/quality/arr.go` and in [quality.md](../quality.md#scoring-from-a-sonarr-profile).
5. **`regexp2` runs the patterns.** The TRaSH patterns use look-behind, look-ahead with alternation and other constructs Go's `regexp` (RE2) refuses; rewriting 747 patterns is not an option, and a pattern that silently means something else is worse than none. `github.com/dlclark/regexp2` is a port of the .NET engine, MIT, without dependencies. It backtracks, so every pattern runs under a match timeout (250 ms); a timeout rejects the release (`format_timeout`) rather than guess. A pattern is compiled once.
6. **SeaDex marks become formats.** Kura knows a SeaDex pick by info hash; Sonarr knows it, at best, by a tag in the title. A release Kura marks gets the profile's "SeaDex (best)" / "SeaDex (alt)" format added once if its patterns did not match already. The names are configurable in the section.
7. **The copy is synced.** An Arr source (name, kind `sonarr`, URL, API key, profile) is registered once; a job refreshes every linked profile every `arr.sync_interval_hours` (24; 0 disables). A failed sync keeps the last good copy. A format Kura cannot evaluate (a pattern that does not compile, a condition type it does not know) is left out, named and listed, and never guessed.
8. **Custom formats are not edited in Kura.** They are edited where they live.
9. **Radarr is refused.** Kura holds no movies as a kind of their own, and Radarr's qualities and conditions differ.

## Consequences

- One source of truth for release taste, and it is the one the owner already maintains.
- The typed model is no longer the only one, and the claim of 0012 that no regular expression runs over a title is now false for these profiles. A decision still names every format that matched and every rule that rejected.
- Kura is not Sonarr. Its parser reads the group, the source, the height and the languages, and those differ from Sonarr's in known places; they are listed in [quality.md](../quality.md#where-kura-differs-from-sonarr). The same profile can therefore accept in Kura what Sonarr refuses and the reverse.
- One more secret (the Sonarr API key) and one more outbound target, read-only: three `GET` routes.
- A backtracking regular-expression engine runs patterns from a service the operator configured over titles from indexers. The timeout bounds it; the patterns are as trusted as the Sonarr instance.
- Kura's default groups table stays, for profiles without the section.
