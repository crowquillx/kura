# internal/identify

Decides which AniDB episodes `(aid, kind, number)` a file is, from names alone. `Identify(Input, *mapping.Index, *TitleIndex, Options) Result` is a pure function: no I/O, no clock, the same input always gives the same `Result` and the same `Result.Hash()`.

Kura never reads file content, so nothing here is "verified" unless an external index supplies a hash (see `ExternalIndex`). CRC32 values in file names are recorded and never checked.

## Inputs

- `Sources`: every library link that leads to the asset, each with `parse.ParsePath` of its library-relative path. One asset can have several links.
- `Release`: the parse of the content path (release folder and file name). `HasRelease` is false for a regular file in the library, whose only name is the library name.
- `Rules`: remembered corrections (`match_rules`). `External`: an AniDB file record found by the caller through an `ExternalIndex`.

## Evidence producers

Each returns `Evidence{Kind, Provenance, Verdict, Weight, Detail, Readings}`. A *reading* is one episode set the evidence could mean. Positional evidence has readings; the rest only names anime.

| Kind | Origin | Source | Readings |
|---|---|---|---|
| `match_rule` | — | a rule whose scope matches the release folder or the normalised title plus group | `ignore` ends identification; `assign_anime` pins the anime; `offset` shifts release numbers |
| `id_tag` | — | `tvdb`, `tmdb`, `imdb`, `anidb` tags in a link path or the release name | candidate anime through `AnimeByExternal`; an `anidb` tag pins the anime |
| `title_match` | — | the release title against the title index: exact normalised match, then the match after trailing year or season wording is removed | candidate anime only; supplies candidates when no tag did |
| `library_numbering` | library | `SxxEyy` in a link name | `FromProvider(series, season, episode)` |
| `library_absolute` | library | the absolute number after it (`S02E01 - 036 - …`) | `FromAbsolute(series, number)` |
| `release_numbering` | release | the number in the release name | with `SxxEyy`: `FromProvider`. Otherwise both readings: AniDB-relative regular episode N of each candidate anime, and series-absolute N through `FromAbsolute`; also `FromProvider` when a season was written some other way. With an `EpisodeKind` (NCOP, SP, OVA, Movie, PV, …) the number is read as that AniDB kind (`C`, `S`, `T`, `O`), plus regular episode N of a candidate anime whose type is not TV for OVA, ONA and Movie |
| `release_tags` | — | CRC32, version and group in the name | none; always `neutral` |
| `external_file` | — | `Input.External` | the episodes of the AniDB file record |

A reading is kept only when every episode in it is real: the number is at most the anime's known episode count (`AnimeRecord.Last`). An anime without counts is accepted for mapping lookups and, for the AniDB-relative reading, only when it is pinned. A range or multi-episode name gives one reading with several episodes. A fractional number (`11.5`) or a range of more than 100 numbers gives no reading.

Details of the title index: titles are compared after `parse.NormalizeTitle`. A dataset title that equals the query once its own trailing wording is removed also counts in both stages, so `Black Clover` finds `Black Clover` and `Black Clover (2017)` instead of silently preferring one.

## Decision rule

1. A matching `ignore` rule gives status `ignored`.
2. `Input.External` with episodes gives `auto`, tier `verified`, confidence 1.00. This is the only way to reach `verified`.
3. No positional evidence: `review`, reason `no_anime_candidate` (nothing names an anime) or `no_episode_number`.
4. Positional evidence exists but none has a reading: `review`, reason `unmapped_numbering`.
5. **Consensus**: the episode sets that every positional evidence with readings allows (the intersection of their readings).
   - Empty: one more interpretation is tried. If each link agrees with itself on one set, the sets differ, and the release name names exactly their union, the union is the consensus (one file linked once per episode). Otherwise `review`, tier `weak`, reason `positional_conflict`; every candidate set is listed with the evidence behind it. The wrong-link case lands here: the link says `S01E03`, the file is numbered 103, and both are real episodes.
   - More than one set: a pin has already removed other anime; then, if exactly one set lies wholly inside the title-matched anime, it wins. Otherwise `review`, tier `weak`, reason `ambiguous_anime` (sets in more than one anime) or `ambiguous_episode`.
6. One set remains. Confidence:
   - **0.95** when both origins, a library link and the release name, have positional evidence for it;
   - **0.70** when one origin has (single source).
   - Evidence without a reading is not counted and is named in the summary.
7. Dataset rating: each supporting reading carries the confidence of the mapping segment it used. The best one counts (a solid segment, or a reading that used no mapping, confirms a doubtful one). `conflict` subtracts 0.15, `default` subtracts 0.10. The subtraction is written in the summary.
8. If the release name carries an `EpisodeKind` and the set contains a regular episode of a TV (or untyped) anime: `review`, reason `special_kind`. Such files are never applied to regular TV episodes without a person.
9. Confidence below `Options.AutoThreshold` (setting `identify.auto_threshold`, default 0.70): `review`, tier `inferred`, reason `below_threshold`. Otherwise `auto`, tier `inferred`.

The rule never picks between two real episodes: any disagreement or tie that the listed tie-breakers do not settle goes to review.

"Independent" is read by origin, not by evidence kind. `library_numbering` and `library_absolute` both come from one Sonarr name, so together they are one source: a link alone gives 0.70, and 0.95 needs the release name to agree.

Verdicts are set against the decision: positional evidence `supports` when it has the chosen reading, `conflicts` when it has readings but not that one, `neutral` when it has none; in a `positional_conflict` every positional evidence is `conflicts`. `id_tag` and `title_match` `support` when they name the chosen anime and are `neutral` otherwise; a title match is never a conflict.

Manual decisions are not made here. The importer stores them with `manual=1`, status `confirmed`, and never replaces them.

## Tests

`identify_test.go` is table-driven over a small hand-built index. `real_test.go` runs when `local/` (or `KURA_LOCAL_DATA`) holds the private manifest and datasets, and checks that the 17 wrong JySzE links are caught.
