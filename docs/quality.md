# Quality

Status: 2026-11-30. Implemented in `internal/release` and `internal/quality` as pure functions with table tests. The decision is [ADR 0012](adr/0012-anime-native-quality-model.md).

How Kura decides whether a release is acceptable, how good it is, and which releases to take. It is not Sonarr's model: there are no custom formats and no regular expressions over titles.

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
| `size_too_small`, `size_too_large` | Per episode, or per minute when the runtime is known (it never is today) |

## The score

Additive, in bands. A band's step is larger than everything below it can add up to, so a small preference never outvotes a large one. Every contribution names its rule, its attribute, the attribute's provenance and its band.

| Band | Points | What |
|---|---|---|
| curated | 10,000,000 / 5,000,000 | SeaDex best / alternative, when the profile uses SeaDex |
| source | 1,000,000 per rung | Position in the profile's ladder, best first: `bd_remux`, `bd`, `web_dl`, `webrip`, `dvd`, `tv`, `other` |
| resolution | 100,000 / 50,000 | The preferred height / another allowed one |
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

## Not done

- Nothing confirms an attribute. A probe of the file, or an AniDB match, would; Kura does neither.
- No per-anime overrides.
- Runtime is unknown, so the per-minute size bounds never apply.
- A library file imported by a scan is scored from its stored name parse, which no longer tells WEBRip from WEB-DL.
- The interface does not show any of this yet; the API returns it.
