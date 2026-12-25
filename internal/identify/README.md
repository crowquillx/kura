# internal/identify

Decides which AniDB episodes `(aid, kind, number)` a file is, from names alone. `Identify(Input, *mapping.Index, *TitleIndex, Options) Result` is a pure function: no I/O, no clock, the same input always gives the same `Result` and the same `Result.Hash()`.

Kura never reads file content, so nothing here is "verified" unless an AniDB file record matched the exact size and a hash an external index supplied (see `ExternalIndex` and "AniDB file records" below). CRC32 values in file names are recorded and never checked.

## Inputs

- `Sources`: every library link that leads to the asset, each with `parse.ParsePath` of its library-relative path. One asset can have several links.
- `Release`: the parse of the content path (release folder and file name). `HasRelease` is false for a regular file in the library, whose only name is the library name.
- `Rules`: remembered corrections (`match_rules`). `External`: an AniDB file record found by the caller for the file's exact size and an ED2K an index supplied, with the episodes it covers and their percentages.
- `Size`: the file size from metadata, 0 when unknown. It is used by `size_plausibility` and by nothing else.

## Evidence producers

Each returns `Evidence{Kind, Provenance, Verdict, Weight, Detail, Readings}`. A *reading* is one episode set the evidence could mean. Positional evidence has readings; the rest only names anime.

| Kind | Origin | Source | Readings |
|---|---|---|---|
| `match_rule` | — | a rule whose scope matches the release folder or the normalised title plus group, and whose season (`Rule.HasSeason`), if any, is the one the release name states or the name states none | `ignore` ends identification; `assign_anime` pins the anime; `offset` shifts release numbers |
| `id_tag` | — | `tvdb`, `tmdb`, `imdb`, `anidb` tags in a link path or the release name | candidate anime through `AnimeByExternal`; an `anidb` tag pins the anime |
| `title_match` | — | the release title against the title index: exact normalised match, then the match after trailing year or season wording is removed | candidate anime only; supplies candidates when no tag did |
| `library_numbering` | library | `SxxEyy` in a link name | `FromProvider(series, season, episode)` |
| `library_absolute` | library | the absolute number after it (`S02E01 - 036 - …`) | `FromAbsolute(series, number)` |
| `release_numbering` | release | the number in the release name | with `SxxEyy`: `FromProvider`. Otherwise both readings: AniDB-relative regular episode N of each candidate anime, and series-absolute N through `FromAbsolute`; also `FromProvider` when a season was written some other way. With an `EpisodeKind` (NCOP, SP, OVA, Movie, PV, …) the number is read as that AniDB kind (`C`, `S`, `T`, `O`), plus regular episode N of a candidate anime whose type is not TV for OVA, ONA and Movie |
| `release_tags` | — | CRC32, version and group in the name | none; always `neutral` |
| `size_plausibility` | — | `Input.Size` against the number of regular episodes the chosen set claims | none; `neutral` or `conflicts`, never `supports` |
| `anidb_file` | — | `Input.External` | the episodes of the AniDB file record. Detail carries `label: "hash from index"` (or `ExternalMatch.Label` when the caller set one: "hash from index, file record from ani.zip") and `content_verified: false`. (Called `external_file` before 2026-11-30; nothing ever stored a row of that kind.) |

A reading is kept only when every episode in it is real: the number is at most the anime's known episode count (`AnimeRecord.Last`). An anime without counts is accepted for mapping lookups and, for the AniDB-relative reading, only when it is pinned. A range or multi-episode name gives one reading with several episodes. A fractional number (`11.5`) or a range of more than 100 numbers gives no reading.

Details of the title index: titles are compared after `parse.NormalizeTitle`. A dataset title that equals the query once its own trailing wording is removed also counts in both stages, so `Black Clover` finds `Black Clover` and `Black Clover (2017)` instead of silently preferring one.

## Decision rule

1. A matching `ignore` rule gives status `ignored`.
2. `Input.External` with episodes is combined with what the names alone give (`withAniDBFile`): `auto`, tier `verified`, confidence 1.00 when the names gave no automatic claim or the same episodes; `review` with reason `anidb_disagrees` and both readings as candidates when the names gave an automatic claim for other episodes. This is the only way to reach `verified`. The steps below describe the names alone.
3. No positional evidence: `review`. Reason `unknown_anime` when the name carries a title and no dataset anime, tag or rule answers to it (typically a show newer than the datasets; a person can confirm it as a provisional anime); `no_anime_candidate` when the name has no title either; `no_episode_number` when an anime is known and no number is.
4. Positional evidence exists but none has a reading: `review`, reason `unmapped_numbering`.
5. **Consensus**: the episode sets that every positional evidence with readings allows (the intersection of their readings).
   - Empty: two more interpretations are tried, in this order.
     - **One file linked once per episode.** If each link agrees with itself on one set, the sets differ, and the release name names exactly their union, the union is the consensus.
     - **A wrong library link** (`linkConflict`). Evidence is grouped by origin, see below. If exactly one episode set is supported by the release name and by at least one library link, and every origin that does not support it is a library link, that set is the consensus. The claim is applied at **0.90** with reason `source_link_conflict`, and each dissenting link becomes a `SourceFinding` of kind `wrong_link` in `Result.SourceFindings`: the link, the episodes its own name claims, the episodes the file is.
     - Otherwise `review`, tier `weak`, reason `positional_conflict`; every candidate set is listed with the evidence behind it. A wrong link on its own lands here: the link says `S01E03`, the file is numbered 103, both are real episodes, and nothing else speaks. So do two links that agree with each other against the release name: when the file's own name is the dissenter, the identity is in doubt.
   - More than one set: a pin has already removed other anime; then, if exactly one set lies wholly inside the title-matched anime, it wins; then the candidate-title path below is tried. Otherwise `review`, tier `weak`, reason `ambiguous_anime` (sets in more than one anime) or `ambiguous_episode`.
   - **A stated season against the title** (`seasonSplit`, since 2026-12-05). A release name that states a season beside a number that is not `SxxEyy` (`[G] S2 - 02`, under a folder named after the franchise) is read both as the number inside an anime and as that season of the provider series. When some sets left come only from the first reading and some from the season reading, the name contradicts itself: every tie-breaker (title, candidate title, manifest, search context) may only keep the sets that follow the stated season (`seasonFollowers`, since 2026-12-06): a catalogue that files this exact file under the season's anime, or a search made for it, settles it; a hint for the title's anime, or for both, does not. A credit or special that states a season (`S2 - NCOP 01`) has no provider number; its readings follow the season when they lie in the anime that holds the season's first episode (`season_anime` in the evidence), and that anime is a candidate whatever the title says. A season 1 credit under the first anime's title is settled by the title as before. Otherwise the file goes to review with `ambiguous_anime`, its summary naming the season. Two readings inside one anime were already `ambiguous_episode`.
6. One set remains. Confidence:
   - **0.95** when both origins, a library link and the release name, have positional evidence for it;
   - **0.90** when it was reached through the wrong-library-link case;
   - **0.70** when one origin has (single source).
   - Evidence without a reading is not counted and is named in the summary.
7. Dataset rating: each supporting reading carries the confidence of the mapping segment it used. The best one counts (a solid segment, or a reading that used no mapping, confirms a doubtful one). `conflict` subtracts 0.15, `default` subtracts 0.10. The subtraction is written in the summary.
8. If the release name carries an `EpisodeKind` and the set contains a regular episode of a TV (or untyped) anime: `review`, reason `special_kind`. Such files are never applied to regular TV episodes without a person.
9. **Size plausibility.** When the set holds more than three regular episodes and the size is known, `size_plausibility` evidence is added. If the size divided by that number is under `Options.MinBytesPerEpisode` (setting `identify.min_bytes_per_episode`, default 15,000,000; a negative option or a setting of 0 turns the check off): `review`, tier `weak`, reason `implausible_range`, and the summary states the numbers. A 294 MB file that both names call episodes 1 to 26 is the case this exists for. Size is used for nothing else: it never supports a claim and never chooses between candidates.
10. Confidence below `Options.AutoThreshold` (setting `identify.auto_threshold`, default 0.70): `review`, tier `inferred`, reason `below_threshold`. Otherwise `auto`, tier `inferred`.

`Result.SourceFindings` is set only on a result that is applied. A claim that ends in review for any reason carries none: a finding says "the identity is settled and this link is wrong", and that is not true of a review.

The rule never picks between two real episodes: any disagreement or tie that the listed tie-breakers do not settle goes to review.

### Origins

"Independent" is read by origin, not by evidence kind. An origin is one account of the file: **each library link is one origin** (its `library_numbering` and `library_absolute` come from one Sonarr name), **the release name is one origin**, and an external index will be one. An origin supports an episode set when every piece of its resolved evidence allows that set. A link alone gives 0.70, 0.95 needs the release name to agree with every link, and 0.90 is the release name plus at least one link against other links.

### The candidate-title path

When several episode sets in different anime remain and the title index did not settle it, the release title is compared with the dataset titles of the candidate anime only (`candidateTitles`): the normalised release title, and the same title with the series title removed from its front or its end, against each candidate's titles treated the same way. The series title is the title the library links carry. `Show The Lost Chapter` under a `Show` link therefore matches a candidate whose dataset title is `Show: The Lost Chapter` or `The Lost Chapter`. If exactly one set lies wholly inside the anime named this way, it wins, and a `title_match` evidence row with stage `candidate_subtitle` records the title that matched.

It never matches on word overlap. Besides the dataset titles it uses every other title the application has stored for a candidate (`TitleIndex.ExtraTitles`): AniDB's title list, and the English, romanised and native titles and the synonyms of AniList and ani.zip.

### Titles from metadata, and the tie between anime (2026-12-01)

`NewTitleIndexMeta(records, extra, years)` indexes the dataset titles plus, per anime, the extra titles and the year it first aired. The application passes what it has stored for every anime it holds metadata for, in the library or not. Titles of type `short` are left out.

A tie between anime (several episode sets in different anime survive the consensus) is broken when the release title matches a title of exactly one candidate, through the index or through the candidate-title path. `titleTie` records that as a `title_match` evidence row with stage `tie_break`, whose provenance is the release name (`release:<name>`), and which lists the anime named and the anime of the tie.

A year in the release name counts only together with such a title match:

- it is the year of the anime the title names: the evidence says `year_agrees: true`;
- it is the year of another candidate and not of the named one: the name contradicts itself, the evidence says `year_conflict`, and the tie stays for a person (the hints of a search or a catalogue do not settle it either);
- otherwise it says nothing.

A year alone never breaks a tie (`TestTitleTieBreak`, ten cases). Breaking the tie decides the anime, not the confidence: the claim then gets the confidence its positional evidence gives (one name: 0.70, less the mapping penalty), so it can still end as `below_threshold`.

The one `ambiguous_anime` file of the reference library (a film whose release title is its English title, linked as `S00E26`, candidates aid 16176 and aid 19433) cannot be settled from dataset titles: the merged datasets hold `Eiga Black Clover: Mahoutei no Ken` and `Black Clover 2nd Season`. It needs the film's English title, which only a metadata source has. The application fetches metadata for the candidates of such a tie and identifies the file again (`internal/app`, `ties.go`). The tests of this package have no metadata, so `TestRealLibrary` still counts that file as a review.

## Release-folder consensus (2026-12-01)

`FolderConsensus(folder, results, opt)` is a pure function over the first-pass results of every file of one release folder (the files that share a parent directory in a mount). It settles the file whose single library link contradicts the number in the file's own name, when the rest of the folder shows that the name is right.

A reading of a folder is `(anime, kind, offset)`: the number written in a name, plus the offset, is an episode of that kind of that anime. `Title.103` read as episode 103 has offset 0; a series-absolute number that lands in a later AniDB entry has a negative one. The rule fires for a reading when:

- every file of the folder whose name carries exactly one usable number can be read that way, and no automatically identified file among them was identified as anything else (the folder's files do not disagree among themselves);
- at least `MinFiles` files (default 8) were identified automatically as exactly that reading of their own number;
- of the files that have library links, at least `MinAgreement` (default 0.95) have a link that agrees;
- no other reading satisfies the same.

Then a file that is a `positional_conflict` review, has exactly one library link, and whose link does not allow the reading becomes: status `auto`, tier `inferred`, confidence 0.85 (`ConfFolderConsensus`), reason `folder_consensus`, one `wrong_link` source finding for the link. Evidence kind `folder_consensus` lists `files`, `numbered_files`, `identified`, `with_library_links`, `links_agree`, `links_disagree`, `agreement`, the two floors and the reading. A name that carries a range, a list or a kind marker is never touched, neither is a file with two links, and an auto threshold above 0.85 switches the rule off. Every other result is returned unchanged.

Tests: `TestFolderConsensus` (220 files `Title.NNN.v4…`, 4 with only a wrong link, 3 with a right and a wrong one: 216 identified, 4 settled, counts in the evidence), `TestFolderConsensusDoesNotFire` (eight nearest cases), `TestFolderConsensusOffset`. On the reference library (`TestRealLibrary`): the 4 `positional_conflict` files are settled; 1,113 applied, 1 in review.

Limits: the function needs results straight from `Identify` (it reads the origin of each piece of evidence, which is not stored); a person's manual decision on a sibling is not an input, only what the names say; the confidence is fixed and takes no mapping penalty.

Verdicts are set against the decision: positional evidence `supports` when it has the chosen reading, `conflicts` when it has readings but not that one, `neutral` when it has none; in a `positional_conflict` every positional evidence is `conflicts`. `id_tag` and `title_match` `support` when they name the chosen anime and are `neutral` otherwise; a title match is never a conflict.

Manual decisions are not made here. The importer stores them with `manual=1`, status `confirmed`, and never replaces them.

## Tests

`identify_test.go` is table-driven over a small hand-built index; each new rule has a case for what it reads and one for the nearest thing it must not read. `real_test.go` runs when `local/` (or `KURA_LOCAL_DATA`) holds the private manifest and datasets. It checks the 17 wrong links of the reference library (13 next to a right link: applied at 0.90 with a finding each; 4 alone: review) and pins the counts: per file 1,109 applied (1,096 at 0.95, 13 at 0.90) and 5 in review (4 `positional_conflict`, 1 `ambiguous_anime`); after the release-folder consensus 1,113 applied and 1 in review. That test passes no sizes; with sizes (`cmd/kura` `TestRealManifest`) one more file goes to review as `implausible_range`.

## Hints: search context and manifest evidence

Added on 2026-11-30 for acquired files and for search results. `Input.Context` is the search a release was found by (the anime the query was for); `Input.Manifest` holds catalogue file-list entries of the file's exact base name and size (SeaDex, the external index). Both name an anime and never an episode.

- They break a tie between anime, after the two title tie-breakers: readings inside the hinted anime are kept. Two readings inside one anime remain `ambiguous_episode`. Between a stated season and the title (`seasonFollowers`) they count only when they keep the readings that follow the season.
- They raise the confidence of a claim that rests on one name: 0.80 with the search context (`ConfContext`), 0.90 with a manifest match (`ConfManifest`). The tier stays `inferred`.
- A manifest entry whose size differs from `Input.Size` is ignored and recorded with `ignored`. A hint for another anime does not overrule the name.
- Evidence kinds `search_context` and `manifest_match`. A manifest entry's ED2K and CRC32 are stored in its detail (`ed2k_from_index`) and compared with nothing.

`Options.MaxRange` lifts the 100-episode limit of one name; `internal/indexer` sets 2,000 for release titles.

Tests: `TestHints`, `TestManifestEvidenceRecordsTheHash`.

## Grab coverage (added 2026-12-03)

For an acquired file whose names give no episode (a usenet file with an obfuscated name, a film without a number). `Input.GrabFiles` is the number of video files the acquisition delivered (0 when the file was not acquired); `Context.Wanted` is what it was grabbed for. When `GrabFiles` is 1, `Wanted` holds one episode, no positional evidence exists at all, and no ID tag, match rule or candidate anime points elsewhere, `grab_coverage` is positional evidence for that episode. Its claim is tier `inferred` at `ConfGrab` (0.70, one name: the release title as the search read it); the search context does not raise it, because it is the same account. In every other case where the names give no episode it is neutral evidence with `not_applied`. It never chooses between episodes and never meets a name, so it can neither agree nor disagree with one. See [docs/identification.md](../../docs/identification.md#obfuscated-usenet-releases).

Tests: `TestGrabCoverage`.

## Catalogue name by size (added 2026-12-03)

A `ManifestEntry` with `MatchedBy: "size"` was matched by exact byte length alone, for a file whose own name is obfuscated; the caller (`importer.ImportAcquired`) sets it only for a match it accepted as unique and one-to-one across the acquisition. When `Input.Release` carries the parser's `Obfuscated` flag and every such entry of `Input.Size` carries one base name (`catalogueName`), `Identify` parses that name joined to the release folder and uses it as the release name: `release_numbering` gets provenance `manifest_name:…`, `release_tags` gets `name_from`, and the `manifest_match` evidence `matched_by` and `name_lent`. As an anime hint it counts at `ConfManifestSize` (0.80), below an exact name-and-size match. A size-matched entry for a readable name, or beside a second name, lends nothing and is recorded as `ignored`. An entry's ED2K is recorded as for any manifest entry. Tier stays `inferred`.

Tests: `TestCatalogueNameBySize`, `TestSizeMatchRecordsTheHash`.

## AniDB file records

Added on 2026-11-30. `ExternalIndex` is implemented by `internal/extindex`: the file list by info hash, and `AniDBFile` through the AniDB UDP client that `internal/app` hands it. Not validated against AniDB.

`Input.External` is an `ExternalMatch`: the file ID, the ED2K and size it was found by, the episodes (`Refs`, and `Episodes` with AniDB's percentage per episode), the deprecated flag, the version and the group. The caller sets it only for a hash that an index listed for a file of exactly this size. `Identify` first decides from the names alone, then:

| The names alone gave | Outcome |
|---|---|
| a review (any reason) | `auto`, `verified`, the record's episodes |
| an automatic claim for the same episodes | `auto`, `verified` |
| an automatic claim for other episodes, or another anime | `review`, reason `anidb_disagrees`, two candidates: the names' and the record's |
| `ignored` by a match rule | unchanged: the rule is a person's instruction |

A manual decision never reaches `Identify`: the importer does not identify an asset a person decided.

`Result.Coverage` holds, per episode, the part of it the file covers. AniDB gives a percentage and no position, so a partial file is recorded from 0 to the percentage. The summary and the evidence detail say "hash from index" (`LabelHashFromIndex`); a deprecated record is noted in both. A record that reached Kura through a relay carries `ExternalMatch.Label` (`LabelRecordFromAniZip` for ani.zip's file API) and its own `Provider`; the label replaces the default wording in the summary, the candidate and the evidence, and the evidence note says that AniDB was not asked. The decision is the same whoever supplied the record.

`NewTitleIndexMeta` adds AniDB's own titles of an anime (main, official, synonym; not short) to the dataset titles.

Tests: `TestAniDBFileRecord`, `TestRicherTitles`.
