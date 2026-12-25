# Quality

Status: 2026-11-30. Implemented in `internal/release` and `internal/quality` as pure functions with table tests. The decision is [ADR 0012](adr/0012-anime-native-quality-model.md).

How Kura decides whether a release is acceptable, how good it is, and which releases to take. By default it is not Sonarr's model: there are no custom formats and no regular expressions over titles. Since 2026-12-01 a profile may instead take its scoring from a Sonarr quality profile and its custom formats ([Scoring from a Sonarr profile](#scoring-from-a-sonarr-profile), [ADR 0024](adr/0024-sonarr-profile-as-scoring-source.md)).

## Attributes and provenance

A release is a set of typed attributes. Each has a value and says where the value came from.

| Provenance | Meaning | Today |
|---|---|---|
| `confirmed` | Measured from the content, or matched by content hash | Never set. Kura reads no content. |
| `declared` | Stated by a structured indexer field or a catalogue for this release | File count above 1 (a batch); Newznab `language` and `subs` attributes |
| `parsed` | Read from the release name | Everything `internal/parse` finds |
| `inferred` | Derived by a rule | Japanese audio when the name states none; Japanese and English for an unnamed dual audio; Japanese plus the named languages under "MULTi"; the language of a name written in Cyrillic, Arabic, Hangul, Thai, Hebrew or Devanagari; English under "Multi-Subs" |
| (empty) | Unknown | Everything else |

The attributes: source (`bd`, `web`, `dvd`, `tv`, `vhs`, `ld`), processing (`remux`, `encode`, `web-dl`, `webrip`), resolution, video codec, bit depth, HDR, audio codec and channels, audio languages, dual audio, dub-only, subtitle languages, subtitle format, signs-only, release group, version, batch, complete, uncensored, name script.

`POST /api/v1/quality-profiles/{id}/explain` with a release title shows all of them with their provenance, and the decision.

## The rule about requirements

> A requirement is satisfied only by a value that is confirmed, declared or parsed. An inferred or unknown value never satisfies it.

What happens to an inferred or unknown value depends on whether the profile marks the requirement **strict**:

| | Not strict (default) | Strict |
|---|---|---|
| Known and satisfied | accepted, full points | accepted, full points |
| Known and violated | rejected with the rule's code | rejected with the rule's code |
| Inferred, agrees | accepted, half points, contribution says "inferred" | rejected `unconfirmed_<attr>` |
| Unknown | accepted, no points, contribution says "unknown" | rejected `unconfirmed_<attr>` |

Most anime release names state neither the audio nor the subtitle language. That is why the default profile is not strict: a strict one rejects nearly everything Kura can see today.

Example. "Require ASS subtitles, strictly" against `[SubsPlease] Show - 03 (1080p)`: the name does not say, the format is unknown, the release is rejected with `unconfirmed_subtitle_format`. Against `[Group] Show - 03 [BD 1080p] [SRT]`: the format is known and wrong, the rejection is `subtitle_format_not_ass`.

## Languages a name states

Since 2026-12-01 the parser reads the language tags of a release name and decides for each whether it is an audio or a subtitle language (`internal/parse/langs.go`). The rule runs last and reads only tokens the other rules classified as language, subtitle or audio tags: a word of the title or of the leading release group is never a language (`French` in a title, `PL` as a group, `ITA` inside `ITADAKI`).

| In the name | Read as |
|---|---|
| `VOSTFR`, `SUBFRENCH`, `VOSTA` | Subtitles French (English for `VOSTA`), original audio |
| `VFF`, `VFQ`, `VFI`, `VF2`, `TRUEFRENCH`, `Lektor PL`, `Dubbing PL`, `Dublado`; `VF`, `LATINO`, `CASTELLANO` as a tag | Audio in that language |
| `Napisy PL`, `Legendado`, `Subtitulado`, `CHS`, `CHT`, `简体`, `繁體`, `中字`, `简繁`, `简繁英字幕` | Subtitles (`英` adds English, `日` Japanese) |
| `粤语`, `国语`, `日语` | Audio: Cantonese, Mandarin, Japanese |
| A subtitle word followed by languages: `Sub Ita Eng`, `[Multiple Subtitle] [ENG][FRE]` | Subtitles, until the next technical token |
| A subtitle word right after a language: `Arabic Subs`, `Gr Subbed` (not `JAP+Sub`) | That language is the subtitles' |
| Any other language tag: `FRENCH`, `ITA`, `GERMAN`, `RUS`, `HUN`, `HINDI`, `Ita Jap`, `ENGLISH-HINDI` | Audio |
| A two-letter code (`EN-DE-JP`, `Sub PL`) | Counts only beside another language or a subtitle or audio word |
| English alone, with no dub, dual or multi tag (`[ENG]`) | Nothing: it is as often the subtitles as the audio |

What the attributes become (`internal/release`):

- **Audio.** Stated languages are `parsed`. Without Japanese among them the default profile rejects with `audio_language_missing`: `Cowboy Bebop Saison 1 FRENCH HDTV`, `...S01.ITA.ENG.1080p...`. An original-audio tag (`VOSTFR`, `VO`) is Japanese, parsed. `Dual Audio` with one other language is Japanese and that language, parsed. `MULTi` with named languages is Japanese plus those, **inferred**: `MULTi` alone never rejects. `Dual` with two or more named languages that are not Japanese is those languages.
- **Subtitles.** Stated languages are `parsed`. Without English among them the default profile rejects with `subtitle_language_missing`: `VOSTFR`, `Napisy PL`, `中字`. "Multi-Subs" that lists no language, or one, stays English `inferred`; one that lists several without English is what it lists.
- **Name script.** A name with a word of three or more letters in Cyrillic, Arabic, Hangul, Thai, Hebrew or Devanagari sets `name_script` and makes the audio that script's language (`ru`, `ar`, `ko`, `th`, `he`, `hi`), `inferred`. Kana and Han are left out on purpose: Chinese fansub Blu-ray rips carry the Japanese audio, and only `粤语`, `国语` or Chinese-only subtitles say otherwise. Greek is left out too.

An inferred value cannot reject under a profile that is not strict. For the name script there is therefore a rule of its own, **`foreign_release`**: with the profile field `foreign_release` at `reject` (the default) a release with a name script is rejected unless parsed or declared values satisfy both the required audio and the required subtitle languages. `Наруто [ТВ-1] / Naruto [01-220] (2002) КПК | P` is rejected; a name in such a script that states Japanese audio and English subtitles is not. `ignore` switches the rule off. It reads the attribute, not the title.

Limits: a lone foreign tag is read as audio even where the uploader meant the subtitles (`[Arabic]`, `[PT-BR]`, `[ESP-ENG]` are rejected with `audio_language_missing`); a release that states nothing is still assumed Japanese with English unknown.

## Rejections

Each has a code, a sentence, and the attribute and provenance that caused it.

| Code | When |
|---|---|
| `blocklisted` | The release is on the blocklist |
| `not_grabbable` | It is in the library already, has no download payload, or its coverage is a guess below `acquire.min_confidence` |
| `off_target` | It resolves to another anime than the one searched |
| `no_coverage` | It resolves to no episode |
| `not_seadex` | SeaDex mode `require`, SeaDex lists the anime, and this is not one of its picks |
| `source_not_allowed`, `unconfirmed_source` | The source is not in the profile's ladder; unknown under `source_strict` |
| `resolution_too_low`, `resolution_too_high`, `unconfirmed_resolution` | Outside the bounds; unknown under a strict rule |
| `group_rejected` | The group is on the profile's rejected list |
| `codec_rejected` | A rejected video codec |
| `audio_language_missing`, `unconfirmed_audio_language` | For example a declared Russian dub when Japanese audio is required |
| `dual_audio_missing`, `unconfirmed_dual_audio`, `dual_audio_unwanted` | The dual-audio rule |
| `subtitle_language_missing`, `unconfirmed_subtitle_language` | For example `VOSTFR` or `中字` when English subtitles are required |
| `foreign_release` | The name is written in another audience's script and the required languages are not stated ([Languages a name states](#languages-a-name-states)) |
| `subtitle_format_not_ass`, `unconfirmed_subtitle_format` | ASS required |
| `signs_only` | Subtitles are signs and songs only |
| `size_too_small`, `size_too_large` | Per episode; per minute instead when the profile sets a per-minute bound and the stored AniDB or ani.zip record knows the length of an episode the release covers (the average, for several) |
| `quality_not_allowed`, `format_rejected`, `format_score_too_low`, `format_timeout` | Only under a profile that takes its scoring from Sonarr ([below](#scoring-from-a-sonarr-profile)) |

## The score

Additive, in bands. A band's step is larger than everything below it can add up to, so a small preference never outvotes a large one. Every contribution names its rule, its attribute, the attribute's provenance and its band.

| Band | Points | What |
|---|---|---|
| curated | 20,000,000 / 10,000,000 | SeaDex best / alternative, when the profile uses SeaDex |
| source | 1,000,000 per rung | Position in the profile's ladder, best first: `bd_remux`, `bd`, `web_dl`, `webrip`, `dvd`, `tv`, `other` |
| resolution | 100,000 / 50,000 | The preferred height / another allowed one. Twice that in a profile with five or more group tiers for a source class, so that a tier never outweighs the height |
| group | 10,000 per tier | The group's tier for the release's source class (`bd`, `web`, `other`) |
| preference | 1,000 each | Preferred codec, 10-bit, HDR, audio codec, satisfied language rules, dual audio wanted, ASS preferred, uncensored |
| tie-break | under 1,000 | 100 per version (`v2` is 200), 50 for the batch preference, up to 30 for a preferred indexer |

The score is computed for a rejected release too, so the interface can show why one release would have beaten another.

## Release groups

A group's reputation depends on the source: the same group can be in the first tier for Blu-ray and absent for web. The profile holds tiers per source class and a rejected list. The default table is written for Kura; the idea of tiers per source class is from the TRaSH Guides anime formats (MIT) and from SeaDex. It is not a copy of either, and it is meant to be edited.

## SeaDex

| Mode | Effect |
|---|---|
| `ignore` | SeaDex is not asked |
| `prefer` | A SeaDex pick gets the curated band |
| `require` | As `prefer`, and when SeaDex lists the anime every other release is rejected (`not_seadex`). An anime SeaDex does not list is not blocked. |
| `upgrade_target` | As `prefer`, and when SeaDex lists the anime only its best pick meets the cutoff: anything else stays upgradable until the pick is in the library |

A release is a SeaDex pick by info hash. When SeaDex redacts the hash (private trackers), by an exact match of the file list: names and byte lengths.

A pick matched by info hash is also described from the SeaDex record instead of from the indexer's title: size, file count, coverage and attributes ([acquisition.md](acquisition.md#seadex-records-as-the-description-of-a-result)).

## Cutoff and upgrades

The cutoff is a predicate, not a number: a rung of the source ladder and a resolution, both from a known value. An episode at the cutoff is not upgraded.

A candidate upgrades an episode when the episode is below the cutoff, no person pinned its asset, the profile allows upgrades, and either

- its score is at least `upgrades.min_increment` above the library's, or
- it is a higher version of the same group and source (`v2` over `v1`), whatever the increment.

## Which releases to take

A release is a coverage set: the episodes it holds. For each candidate the comparison with the library splits the coverage into

- **useful** episodes: wanted and missing, or a real upgrade, and
- **needless** ones: the library has them as good or better.

The optimiser covers every wanted episode that some accepted release is useful for, at the lowest total cost.

| Cost | |
|---|---|
| 10 | per release taken |
| 4 | per needless episode a release covers |
| -1 / +5 | for a batch when the profile prefers / avoids batches |

Quality comes first within reason: a release may cover an episode only when its score is within `comparable_margin` (default 10,000, one group tier) of the best release for that episode. The best is taken among releases with no needless episode when there is one, so a better batch cannot push out the single that adds the one missing episode.

Consequences:

- Four missing episodes, four singles and one comparable batch: the batch (cost 9 against 40).
- Eleven episodes at the cutoff, one missing, a single and a batch of all twelve: the single (cost 10 against 53). The batch would replace a complete collection to add one episode.
- A batch far below the singles in score: the singles.

### One release instead of a patchwork

The bar is set per episode, so a few releases that are a little better for a few episodes each can keep a complete release out of those episodes, and the plan becomes several releases from several groups. A last pass replaces such a plan by one release when all of these hold:

- the plan has more than one release, and the profile does not avoid batches;
- the release is accepted and useful for every episode the plan covers;
- it has no needless episode;
- the weakest release of the plan is not a source rung above it. Both scores are compared on the source band and the curated band above it; resolution, group and preferences are left out.

A patchwork is judged by its weakest part: it keeps its episodes only when every release in it is at least one source rung (or a SeaDex mark) above the complete release. Of several complete releases the highest score is taken, then the lower cost, the smaller size, the key. The explanation says `took "…" whole instead of N releases`.

- Two remux singles, two Blu-ray encode parts and a complete Blu-ray encode batch: the batch. The encode parts are on its rung.
- Remux singles for every episode and a complete Blu-ray encode batch: the singles.
- A complete 720p Blu-ray batch against 1080p Blu-ray singles from a better group: the batch, when the profile's resolution range accepts 720p. Raise `resolution.min` to rule that out.

The cover is built greedily, cheapest cost per newly covered episode first; ties go to the higher score, a group already chosen or in the library, the wider coverage, the smaller size, the candidate key. It is deterministic, every choice is explained in `plan.explanation`, and it is not always the optimum.

## Scoring from a Sonarr profile

A profile may carry a copy of a Sonarr quality profile in its `arr` section ([ADR 0024](adr/0024-sonarr-profile-as-scoring-source.md)). The copy is made and refreshed by a sync ([acquisition.md](acquisition.md#taking-the-scoring-from-sonarr)); it is not edited in Kura. With the section:

- Sonarr's allowed qualities and custom-format scores decide what is accepted and what ranks higher.
- `sources`, `source_strict`, `resolution`, `video`, `groups`, `audio.codec_ranks`, `cutoff` and `upgrades.min_increment` are **not read**. One exception: the groups table still vouches for a web season pack that is a batch by its title alone (`batch_unvouched`).
- Every other typed rule still rejects on top: blocklist, coverage, confidence, `off_target`, languages, `foreign_release`, dual audio, ASS, `signs_only`, sizes, and the SeaDex modes `require` and `upgrade_target`. A release must pass both.

### The match rule

It is Sonarr's, read from Sonarr's source (`develop`, 2026-12-01) and written again; no code is copied.

- A custom format has conditions ("specifications"). They are grouped by type. The format matches when **every group** passes. A group passes unless a `required` condition in it fails, or all of its conditions fail. So within one type: every required condition must hold, and at least one condition must hold. (`CustomFormatCalculationService.ParseCustomFormat`, `SpecificationMatchesGroup.DidMatch`.)
- `negate` inverts the result of one condition before the group is judged (`CustomFormatSpecificationBase.IsSatisfiedBy`).
- A pattern is a .NET regular expression, case-insensitive (`RegexSpecificationBase`). Kura runs it with `regexp2`, a port of that engine, compiled once, with a match timeout of 250 ms. Before it runs one, Kura looks for text that every match of the pattern contains (`demihuman` for `\b(DemiHuman)\b`); a title without it does not match, and the engine is not run. The text comes from the program `regexp2` compiled, and a pattern without such text is always run, so the answer is the engine's.
- The format score of a release is the sum of the scores of every matching format.

| Condition | Sonarr reads | Kura reads |
|---|---|---|
| `ReleaseTitleSpecification` | The release title, or the file name | The indexer's title. For a SeaDex pick described from its record, also the name of its largest video file. For a library file, the file name and its folder's name. A video extension is cut off, as Sonarr's titles have none |
| `ReleaseGroupSpecification` | Sonarr's parsed group | **Kura's** parsed group. No group: no match |
| `SourceSpecification` | Sonarr's parsed source | Kura's source and processing, mapped (below) |
| `ResolutionSpecification` | Sonarr's parsed resolution | Kura's height, mapped |
| `LanguageSpecification` | Sonarr's parsed languages; the series' original language when none | Kura's **audio** languages; Japanese when none is stated. `Original` is Japanese. `Any` matches always |
| `IndexerFlagSpecification` | The indexer's flags | Never matches: Kura reads no flags |
| Any other (`SizeSpecification`, `ReleaseTypeSpecification`, ...) | | The whole format is left out and listed under `arr.skipped` |

### Qualities

Kura's source, processing, remux flag and height become a Sonarr source and resolution, and the profile's quality with that pair is the release's quality (`quality.ArrQualityOf`, after Sonarr's `QualityParser.ParseQualityName`):

| Kura | Sonarr quality |
|---|---|
| `bd`, remux, 1080 or 2160, or no height | Bluray-1080p Remux / Bluray-2160p Remux |
| `bd` | Bluray-2160p, -1080p, -720p, -576p, -480p. No height: Bluray-720p, which is Sonarr's own default |
| `web`, WEB-DL | WEBDL-2160p, -1080p, -720p; otherwise WEBDL-480p |
| `web`, WEBRip | WEBRip-2160p, -1080p, -720p; otherwise WEBRip-480p |
| `dvd` | DVD |
| `tv` | HDTV-2160p, -1080p, -720p; otherwise SDTV |
| no source, a height | HDTV-2160p, -1080p, -720p; below that SDTV (Sonarr's fallback) |
| no source, no height | Unknown |

A quality the profile does not allow rejects with `quality_not_allowed`. So does Unknown, unless the profile allows Unknown, with one exception: a release Kura marks as a SeaDex pick by info hash whose title states nothing is taken at the lowest allowed quality instead of being refused.

### Rejections and the score

| Code | When |
|---|---|
| `quality_not_allowed` | The Sonarr quality is not allowed by the profile, or is Unknown |
| `format_rejected` | The format score is below `min_format_score` and a matching format has a score of -10000 or lower. One rejection per such format, naming it: `custom format "Anime LQ" (score -10000) matches` |
| `format_score_too_low` | The format score is below `min_format_score` and no such format matches. The sentence lists what did match |
| `format_timeout` | A pattern did not finish in 250 ms on this title. The release is rejected rather than scored without the format. A title that lacks a text the pattern needs is known not to match and does not time out |

Apart from the target of `upgrade_target`, the score has two bands and Kura's tie-breakers below them. Every matching format is one contribution (`format:<name>`), negative ones too.

| Band | Points | What |
|---|---|---|
| `curated` | 1,000,000,000,000 | The SeaDex best pick, only with `seadex` at `upgrade_target` |
| `arr_quality` | 2,000,000,000 per position | The position of the quality's item in the profile's list. Qualities grouped in one item rank equal, as in Sonarr |
| `arr_format` | 1,000 per format point | The format score, capped at ±999,999 points |
| tie-break | under 1,000 | As before: version, batch preference, preferred indexer |

This is Sonarr's order (`DownloadDecisionComparer`): quality first, then format score. The source, resolution, group and preference bands add nothing under such a profile, nor does the curated band in any other mode.

### SeaDex

Kura recognises a SeaDex pick by info hash; the Sonarr formats recognise one by a tag in the title, if at all. For a release Kura marks, the profile's SeaDex format is added once, unless its own conditions already matched. Which formats those are is `arr.seadex`: `best` (default `SeaDex (best)`, `SeaDex Best`), `alt` (`SeaDex (alt)`, `SeaDex Alt`) and `remux` (`SeaDex Remux`), the first name that exists in the profile. The `remux` format is added as well to a marked pick whose quality is a Blu-ray remux; in the TRaSH profile the cutoff score is only reachable with both. Such a contribution carries the note that the mark added it.

The profile's `seadex` mode keeps its meaning: `ignore` adds nothing, `require` rejects everything else when SeaDex lists the anime, `upgrade_target` keeps an episode upgradable until the best pick is in the library.

### Cutoff and upgrades

- An episode is at the cutoff when its quality item is at or above the profile's cutoff item **and** its format score is at or above `cutoff_format_score` (`UpgradableSpecification.CutoffNotMet`).
- A release upgrades an episode below the cutoff when its quality item ranks higher, or, within the same item, when its format score is higher by at least `min_upgrade_format_score` and the library's is below `cutoff_format_score`. A lower quality item never upgrades (`UpgradableSpecification.IsUpgradable`). One exception: with `seadex` at `upgrade_target`, the best pick replaces anything that is not one, whatever its quality item and score.
- Upgrades happen only when **both** Sonarr's `upgradeAllowed` and Kura's `upgrades.allowed` are on. A pinned asset is never replaced.
- A higher version of the same group still replaces a lower one (`prefer_higher_version`). Sonarr's own proper and repack rules are not implemented.
- The library's side is scored from the file name and its folder's name, with the same formats.

### The optimiser under such a profile

- `comparable_margin`, when 0, is **100 format points**: two releases in the same quality item that differ by up to 100 points are comparable, and the cheaper plan wins between them. That is one TRaSH group tier. A different quality item is never comparable. A value above 0 is in score units: 1,000 per format point.
- "A whole band below" in [One release instead of a patchwork](#one-release-instead-of-a-patchwork) means: a lower quality item, or within one item a format score lower by **1,000 points or more**. That is more than the spread of the group tiers of one source and less than a SeaDex format. So a complete release replaces a patchwork of slightly better-grouped singles, and does not replace a patchwork of SeaDex picks or of a higher quality.

### Where Kura differs from Sonarr

The same profile can accept in Kura what Sonarr refuses, and the reverse. Known places:

- **The parser is Kura's.** Group, source, height and languages come from `internal/parse`. A group Sonarr reads differently matches differently. A release-title condition is not affected.
- **Languages are audio languages.** Sonarr's language is one list per release; `VOSTFR` makes it French there. In Kura that release has Japanese audio and French subtitles, so a "language is French" condition does not match it, and Kura's subtitle rule rejects it instead. A title that states no language is Japanese in Kura and the series' original language in Sonarr.
- **Indexer flags never match.**
- **Heights.** Kura buckets an unusual height down to the next standard one (1040 is 720 for a Blu-ray). Sonarr's resolution fallbacks from a pixel size or from a codec alone, and its Raw-HD quality, are not reproduced. VHS and laserdisc are Unknown.
- **Kura's typed rejections are added**, as listed above. Sonarr has no rule about subtitle languages or scripts.
- **SeaDex formats come from the info hash**, not from the title. "SeaDex DL" and other SeaDex formats without a mapping match only by their own conditions.
- **A SeaDex pick of unknown quality is accepted** at the lowest allowed quality.
- **Formats with a score of 0 are not stored**; they cannot change a decision. Formats that cannot be evaluated are skipped and listed.
- **A pattern that times out rejects.**
- **No revision logic**: no proper or repack preference beyond Kura's version rule; no delay profiles, release profiles, indexer priorities or protocol preferences of Sonarr.
- **The plan is Kura's.** Sonarr decides per release; Kura then chooses the fewest releases that cover the wanted episodes.
- **Radarr is not supported.**

## The profile document

Stored in `quality_profiles` as JSON with `schema_version` 1. `GET /api/v1/quality-profiles/default` returns the default; `POST /api/v1/quality-profiles/validate` checks a document without storing it. An unknown field is refused.

| Field | Meaning |
|---|---|
| `sources`, `source_strict` | The ladder, best first; whether an unknown source is rejected |
| `resolution` | `min`, `max`, `preferred`, `strict` |
| `video` | `prefer_codecs`, `reject_codecs`, `ten_bit` and `hdr` (`ignore`, `prefer`, `avoid`) |
| `audio` | `required_languages`, `strict`, `dual_audio` (`ignore`, `wanted`, `required`, `unwanted`), `dual_audio_strict`, `codec_ranks` |
| `subtitles` | `required_languages`, `strict`, `ass` (`ignore`, `prefer`, `require`), `ass_strict`, `reject_signs_only` |
| `groups` | `tiers` per source class, `rejected` |
| `prefer_higher_version` | |
| `size` | `min_mb_per_minute`, `max_mb_per_minute`, `min_mb_per_episode`, `max_mb_per_episode` |
| `preferred_indexers`, `preferred_backends` | Names, best first |
| `batch` | `prefer`, `neutral`, `avoid` |
| `seadex` | `ignore`, `prefer`, `require`, `upgrade_target` |
| `uncensored` | `ignore`, `prefer` |
| `foreign_release` | `reject` (default, also when the field is missing), `ignore` |
| `cutoff` | `source`, `resolution` |
| `upgrades` | `allowed`, `min_increment` |
| `uncached` | `never`, `fallback`, `prefer_best` ([acquisition.md](acquisition.md#not-cached)) |
| `comparable_margin` | See above |
| `arr` | A copy of a Sonarr quality profile, written by a sync and kept when a saved document leaves it out ([Scoring from a Sonarr profile](#scoring-from-a-sonarr-profile)). `source`, `upgrade_allowed`, `min_format_score`, `cutoff_format_score`, `min_upgrade_format_score`, `cutoff`, `qualities` (worst first), `formats`, `skipped`, `seadex` |

## Not done

- Nothing confirms an attribute. A probe of the file, or an AniDB match, would; Kura does neither.
- No per-anime overrides.
- Custom formats cannot be edited in Kura, and an Arr instance cannot be registered in the web interface (command line and API only). Nothing of the Sonarr sync has run against a live Sonarr.
- `explain` judges a title without an anime, so it does not apply the per-minute size bounds.
- A library file imported by a scan is scored from its stored name parse, which no longer tells WEBRip from WEB-DL.
- The interface does not show any of this yet; the API returns it.
