# Identification

Kura identifies a file as one or more AniDB episodes without opening it. This page describes the pipeline, the evidence, what each tier label may claim, the decision rule, review, and the plan for external evidence.

**State.** The parser (`internal/parse`), the mapping resolver (`internal/mapping`), the identifier (`internal/identify`) and the schema (`identifications`, `identification_evidence`, `asset_episodes`, `match_rules`, `asset_source_findings`) exist and are tested. The constants and names quoted below were checked against the code on 2026-11-30, after the rule changes of that day (origins, source findings, size plausibility, `unknown_anime`). Where this page and that package disagree, the package and its README are right. The external index and the AniDB file lookup exist since 2026-11-30 (`internal/extindex`, `internal/anidb`, the `anidb_file_lookups` job of `internal/app`), so tier `verified` can be produced. **Neither has been run against a live service**: both are tested against fakes, and the AniDB clients are off until an operator registers a client at AniDB ([anidb.md](anidb.md)). Since 2026-12-01 a file record is asked for at ani.zip's file API first and at AniDB only when ani.zip has none (ADR 0023); that client has met only a fake as well.

## Principles

1. **An identification is a claim.** It records candidates, evidence, the provenance of each piece of evidence, a tier, a confidence, conflicts, whether a person confirmed it, and whether content was verified.
2. **Kura never hashes content.** `content_verified` is always false. The schema enforces it with a `CHECK` constraint.
3. **Ambiguity goes to review.** Kura never picks silently between two real episodes.
4. **A tier is not upgraded by confidence.** Only a new kind of evidence moves a claim up a tier.
5. **User corrections win** over automatic matching, and survive re-identification and dataset refreshes.
6. **Deterministic.** The same inputs and the same dataset versions give the same claim. No language model is involved.

## Pipeline

```
asset (path, size, link target)
   |
   v
1. match rules ------------> a remembered user correction applies first
   |
   v
2. parse ------------------> library path, and the link target's own name
   |
   v
3. gather evidence --------> ID tags, mapping lookups, titles, numbers, size, CRC
   |
   v
4. resolve candidates -----> EpisodeRef candidates per piece of evidence
   |
   v
5. decide -----------------> tier + confidence, or review with competing readings
   |
   v
6. record -----------------> identifications, identification_evidence, asset_episodes
```

1. **Match rules.** `match_rules` rows for the file's release folder or title group are applied before anything else: assign an anime, apply an episode offset, or ignore. A rule with a season applies only to files whose name states that season or none.
2. **Parse.** `parse.ParsePath` reads the library-relative path: file name plus up to three parent folders. When the library entry is a symlink, the target's file name is parsed as well. The parser reports each number as written, with its marker, and does not decide whether it is absolute or seasonal.
3. **Gather evidence.** See the table below.
4. **Resolve candidates.** Each positional reading is resolved through the mapping index to `EpisodeRef` candidates: `FromProvider` for a season and episode under a provider ID, `FromAbsolute` for an absolute number, direct for an AniDB number under a known `aid`.
5. **Decide.** Apply the decision rule.
6. **Record.** Write one current `identifications` row, its evidence rows, and one `asset_episodes` row per episode. A previous claim is kept and marked superseded.

## Evidence kinds

"Positional" evidence yields an episode position. Other evidence can support or contradict a candidate but cannot place a file by itself. Each piece of evidence is stored with its kind, its provenance, the readings it could mean, and a verdict relative to the decision: `supports`, `conflicts` or `neutral`.

| Evidence | Kind in code | Positional | Source | Available |
|---|---|---|---|---|
| Library numbering: provider ID tag on the show folder plus `SxxEyy` in the library path | `library_numbering` | Yes | The existing library (for example a Sonarr tree with `[tvdbid-N]` and `Season NN`) | Phase 1 |
| Library absolute number in the link name | `library_absolute` | Yes | The existing library | Phase 1 |
| Release numbering: the number in the release's own file name (the link target) | `release_numbering` | Yes | The release | Phase 1 |
| ID tag in the path, such as `[tvdbid-N]` or `{anidb-N}` | `id_tag` | Fixes the anime or series | The path | Phase 1 |
| Title match against dataset titles | `title_match` | No (fixes the anime) | Parser plus index | Phase 1 |
| Release group, version, resolution, CRC32 in the name | `release_tags` | No | Parser | Phase 1 |
| A remembered user correction | `match_rule` | Depends on the rule | The user | Phase 1 |
| Size plausibility: the file size against the number of regular episodes the names claim | `size_plausibility` | No. Neutral or conflicting; never supports a claim | `Stat` (metadata only) | Phase 1 |
| Exact file size | (input, not a kind) | No (confirms a candidate file record) | `Lstat` | Recorded in Phase 1; used in Phase 4 |
| Search context: the anime a search was for | `search_context` | No. It names an anime, never an episode | Kura's own record of the search | Exists |
| Manifest match: a catalogue's file list holds a file of this exact base name and byte length | `manifest_match` | No. It names the catalogue's anime | SeaDex; the AnimeTosho-successor index (opt-in) | Exists; tested against fakes only |
| Manifest match by size: for an acquired file with an obfuscated name, the one catalogue file of exactly its byte length, matched one-to-one across the acquisition | `manifest_match` with `matched_by: size` | No; its name is read in place of the obfuscated one, and that name's `release_numbering` is positional | SeaDex, regardless of info hash; the index for the acquisition's own info hash | Exists since 2026-12-03; tested against fakes only |
| Grab coverage: the one episode an acquisition was grabbed for, given to its only video file when no name of the file gives an episode | `grab_coverage` | Yes, only in that case | Kura's own record of the grab (`acquisition_episodes`) and the number of video files it delivered | Exists since 2026-12-03; tested against fakes only |
| AniDB file record for an exact size and an ED2K supplied by an external index | `anidb_file` | Yes, authoritative | External index, plus ani.zip's file API or, for what it lacks, AniDB UDP `FILE` | Exists; tested against fakes only. Shown with the label "hash from index", or "hash from index, file record from ani.zip" |
| Manual identification | (a claim with `manual = 1`) | Yes, final | The user | Phase 1 |

### Origins

Evidence is grouped by **origin**: one account of the file by one author.

| Origin | What belongs to it |
|---|---|
| One library source link | The `SxxEyy` and the absolute number in that link's name. They were written by the same manager into the same name, so they are one account, not two. Each link is its own origin. |
| The release name | The number, and the kind marker, in the file's own name. One origin. |
| The grab | `grab_coverage`. It exists only when no other origin gives an episode, so it never agrees or disagrees with a name. See "Acquired files". |
| An AniDB file record | Not an origin among the others: it is applied after the names were weighed. See "The verified tier" below. |

Two origins are **independent**: a link was named by the previous manager, the release by the release group. An origin *supports* an episode set when every piece of its resolved evidence allows that set.

### Wrong identity and wrong library link

When an existing library is imported, the links and the release name are independent accounts of the same file. Kura resolves each to AniDB coordinates and compares them. Disagreement means one account is wrong. Which one decides the outcome:

| What the origins say | Outcome |
|---|---|
| All agree | The claim rests on two independent origins: 0.95. |
| The release name and at least one link agree on a set; every origin that disagrees is a library link | **A link is wrong, not the identity.** The claim is applied at 0.90 with reason `source_link_conflict`. Each dissenting link is recorded as a **source finding** of kind `wrong_link`: the link, the episodes its name claims, the episodes the file is. |
| The release name disagrees with the only link, or with links that agree among themselves | **The identity is in doubt.** The file's own name is the dissenter and nothing independent backs either side: review, reason `positional_conflict`, with every reading. |
| More than one set would qualify under the second row | Review, `positional_conflict`. |

The second row exists because of the reference library. A Sonarr-managed tree of 1,114 files has 17 links that Sonarr created under the wrong episode. For 13 of them the same file is also linked correctly from a second episode slot, and that link agrees with the number in the release name: the file is known, and the only thing wrong is one library link. For the other 4 the wrong link is the only one, so the release name stands alone against it and a person decides. Before 2026-11-30 all 17 went to review.

A source finding is kept in `asset_source_findings` with `detected_at`, and gets `resolved_at` when the link goes away, moves, or the asset's identification no longer carries it. Findings are listed by `GET /api/v1/source-findings`, shown on the asset, counted on the dashboard and in `kura report`. They are a report about the *source library*: Kura never changes that library, and it publishes the file under what it is.

The synthetic fixture for both cases is in the tests of `internal/identify`, `internal/importer` and `internal/api`: file 103 with only a wrong `S01E03` link, and file 104 with a right `S03E21` link and a wrong `S01E04` link.

## Tiers

`domain.Tier`. The label shown to the user is fixed by the tier and may claim no more than the table allows.

| Tier | Requires | The label may say | The label may not say |
|---|---|---|---|
| `verified` | An AniDB file record matched this file's exact size and an ED2K hash that an external index supplied for this file by torrent info hash. The record came from AniDB, or from ani.zip's file API, which relays AniDB's records. | "Verified by AniDB file record (hash from index)"; when ani.zip relayed the record, the summary and the evidence add "file record from ani.zip". | "Content verified", "hash checked", or anything that implies Kura read the bytes. `content_verified` stays false. |
| `matched` | A candidate AniDB file or episode confirmed by at least two independent facts, for example exact size and file-name CRC32 against a candidate file record. | "Matched to AniDB file record by size and CRC" or the facts actually used. | "Verified". The link from the local file to the record is an inference. |
| `inferred` | Derived from mappings, ID tags or a clean title parse. | "Inferred from mapping", "from tag", "from file name", with the sources. | Any reference to an AniDB file record. |
| `weak` | A guess: a lone parse inside a batch, position in a sorted list. | "Unconfirmed guess". | Anything else. Never applied automatically. |

What `verified` rests on: Kura grabbed torrent H; the index lists file F in H with exact size S and ED2K E; AniDB has a record for (S, E). The assumption is that the backend serves the bytes of H for that path, and Kura never checks it. When the record came through ani.zip, there is a second assumption: that ani.zip relays AniDB's record as it is. (`research/anidb-identification.md`, section 4.1)

Without AniDB configured every automatic claim is `inferred` at best. `verified` is reachable since 2026-11-30 (below); `matched` is not: nothing looks for a candidate record by anime, group and episode.

The research report subdivides these tiers (1a to 1c, 2a to 2c, 3a to 3d) in its "Recommended identification pipeline". Kura keeps four tiers and records the finer distinction as evidence provenance.

## Decision rule

For automatic claims in the `inferred` tier:

| Situation | Outcome |
|---|---|
| Two or more independent origins agree on the same episodes, and none disagrees | `inferred`, confidence 0.95, applied automatically |
| The release name and at least one library link agree; only library links disagree | `inferred`, confidence 0.90, applied automatically, reason `source_link_conflict`, one source finding per dissenting link |
| One origin only | `inferred`, confidence 0.70 |
| Origins disagree in any other way | Review. No automatic claim. |
| A reading resolves to more than one real episode (for example a many-to-one or stacked mapping) | Review, with every candidate shown, unless a title tie-breaker settles it (below) |
| More than three regular episodes claimed by a file smaller than `identify.min_bytes_per_episode` per episode | Review, reason `implausible_range` |
| The mapping range used has dataset confidence `conflict` | Confidence penalty |
| The mapping range used has dataset confidence `default` | Confidence penalty |
| No positional evidence | `weak`, review |

Values in `internal/identify` on 2026-11-30:

| Constant | Value | Meaning |
|---|---|---|
| `ConfAgreed` | 0.95 | Two independent names agree. |
| `ConfLinkConflict` | 0.90 | The release name and at least one library link agree; only library links dissent. |
| `ConfSingle` | 0.70 | One name only. |
| `PenaltyConflict` | 0.15 | Subtracted when the mapping range used has dataset confidence `conflict`. |
| `PenaltyDefault` | 0.10 | Subtracted when it has dataset confidence `default`. |
| `DefaultThreshold` | 0.70 | The lowest confidence applied without review. Setting `identify.auto_threshold`. |
| `DefaultMinBytesPerEpisode` | 15,000,000 | Size floor per claimed regular episode. Setting `identify.min_bytes_per_episode`; 0 turns the check off. Applies only above three claimed regular episodes. |
| `ConfVerified` | 1.0 | An AniDB file record matched the exact size and an ED2K from an index (tier `verified`). |

So with the defaults a clean single-source claim is applied at exactly the threshold, and a single-source claim that rests on a `default` or `conflict` mapping falls below it and goes to review with reason `below_threshold`. Raise the threshold to require two agreeing sources for everything.

A claim sent to review carries one stable reason code, used to group the queue:

| Reason | Meaning |
|---|---|
| `positional_conflict` | Names point at different real episodes, and it is not the wrong-library-link case. |
| `ambiguous_anime` | Candidates in more than one anime, with no tie-breaker. |
| `ambiguous_episode` | Several readings inside one anime. |
| `unknown_anime` | The name carries a title, and no dataset anime, ID tag or rule answers to it: usually a show newer than the datasets. A person can confirm it as a provisional anime. |
| `no_anime_candidate` | No ID tag, rule or title match, and no title in the name either. Before 2026-11-30 this code also covered what is now `unknown_anime`. |
| `implausible_range` | The names claim more than three regular episodes and the file is too small to hold them. |
| `no_episode_number` | The anime is known but no name carries a usable number. |
| `unmapped_numbering` | Numbers were found but resolve to no real episode. |
| `special_kind` | A creditless, special or OVA-style file would land on a regular TV episode. |
| `below_threshold` | Confidence is under the automatic threshold. |
| `rule_ignore` | A match rule says to ignore the file. |
| `anidb_disagrees` | The names gave an automatic claim, and an AniDB file record for the file's exact size and index-supplied hash names other episodes. Both are shown as candidates. |

`source_link_conflict` is not a review reason: it is the `reason` of an applied claim, and says that the claim comes with source findings.

Agreement between two `inferred` sources raises confidence. It does not change the tier.

### Size plausibility

Kura reads a file's size from metadata and never its content. The size is used for exactly one judgement: a file that claims more than three regular episodes must be at least `identify.min_bytes_per_episode` (default 15 MB) per claimed episode. A 294 MB file that both its library link and its release name call episodes 1 to 26 is 11 MB per episode; no encode of 26 episodes is that small, so the range in the names is not believed and a person looks at it. Below the limit of three episodes nothing is checked, an unknown size (0) is not judged, and a plausible size adds neutral evidence that supports nothing. Size never chooses between candidates and never raises confidence.

### Title tie-breakers

When several episode sets in different anime remain, two title checks can settle it, in this order:

1. **The title index.** If exactly one set lies inside the anime that the release title matched in the title index (exact, or after trailing year or season wording is removed), it wins.
2. **The candidates' own titles.** The release title is compared with the dataset titles of the candidate anime only: as it is, and with the series title (the title the library links carry) removed from its front or its end, against each candidate's titles treated the same way. `Show The Lost Chapter` under a `Show` link matches a candidate titled `Show: The Lost Chapter` or `The Lost Chapter`.

Neither matches on shared words. Since 2026-12-01 both use every title Kura has stored for an anime, not only the dataset titles: AniDB's title list, and the English, romanised and native titles and the synonyms of AniList and ani.zip (`internal/app` `titleIndex`, `identify.NewTitleIndexMeta`). That covers every anime metadata was fetched for, in the library or not. Titles of type `short`, and AniList synonyms of three characters or fewer, are left out.

A tie broken this way is recorded as evidence of kind `title_match` with stage `tie_break`, whose origin is the release name (`release:<name>`): it lists the anime the title names and the anime of the tie.

**A year in the release name** is supporting evidence only together with such a title match. When it is the year of the anime the title names, the evidence says `year_agrees: true`. When the title names one candidate and the year is the year of another candidate and not of the named one, the name contradicts itself and the tie stays for a person (`year_conflict`). A year alone never breaks a tie. The year of an anime is the dataset's, or AniList's start year where the datasets have none.

**Breaking the tie decides the anime, not the confidence.** The claim then gets what its positional evidence gives (one name: 0.70, less a mapping penalty) and can still end as `below_threshold`.

**Where the titles come from.** The one `ambiguous_anime` file of the reference library is a film released under its English title and linked as `S00E26`, with two candidate anime; the merged datasets hold a romanised film title for one and `<series> 2nd Season` for the other. The English title is in neither. After a scan and after a re-identification, Kura therefore lists the candidates of every `ambiguous_anime` review that it has no metadata for, sends them through the ordinary, budgeted `metadata_refresh` job (at most 20 per run, the same polite clients and cache as every other refresh), rebuilds the title index and identifies those files again (`internal/app`, `ties.go`; `kura metadata refresh --ties` from the command line). A candidate is asked once. Tested in two halves, on fakes: the fetch and the rebuilt index in `internal/app` (`TestMetadataForTieCandidates`), the tie-break in `internal/identify` (`TestTitleTieBreak`). The real-manifest tests have no metadata source, so they still count that file as a review; **whether the live AniList title breaks this particular tie has not been run.**

### Release-folder consensus

Added on 2026-12-01. A file whose only library link claims another episode than the number in the file's own name is a `positional_conflict`: the release name is the lone dissenter, and one name against one name is not settled automatically. The rest of the release folder can settle it.

A release folder is the set of files that share a parent directory in a mount. For one reading of the folder's numbers (an anime, an episode kind and a constant offset: `Title.103` as episode 103 has offset 0, a series-absolute number that lands in a later AniDB entry has a negative one) the rule fires when:

- every file of the folder whose name carries exactly one usable number can be read that way, and no file that was identified automatically was identified as anything else;
- at least `identify.folder_consensus_min_files` files (default 8) were identified automatically as exactly that reading of their own number;
- of the files that have library links, at least `identify.folder_consensus_min_agreement` (default 0.95) have a link that agrees with the reading;
- no other reading of the folder satisfies the same.

Then a file of that folder that is a `positional_conflict`, has exactly one library link, and whose link does not allow the reading is identified by its own name: status `auto`, tier `inferred`, confidence 0.85, reason `folder_consensus`. Its link is recorded as a `wrong_link` source finding, like the links of a `source_link_conflict`. Evidence of kind `folder_consensus` lists the counts (`files`, `numbered_files`, `identified`, `with_library_links`, `links_agree`, `links_disagree`, `agreement`), the two floors and the reading.

It does not fire when the folder's files disagree among themselves, for a name that carries a range or a list, for a file with two links, or when the auto threshold is above 0.85. `identify.folder_consensus_min_files` 0 switches it off. It is a pure function (`identify.FolderConsensus`); the importer applies it at the end of a scan or a re-identification, when every file of the folder is recorded, writes the result once, and looks at such claims again on every run: a claim is withdrawn when its folder stops carrying it.

0.85 sits between a claim one name makes alone (0.70) and a claim a library link confirms (0.90, 0.95): the file's own link still disagrees, and what stands against it is the statistics of its neighbours, not a second account of the same file.

### Result on the reference library

Run over the private manifest (1,127 links, 1,114 files) with the datasets of 2026-11-30, last on 2026-12-01. Reproduced by `internal/identify` `TestRealLibrary` (no sizes) and `cmd/kura` `TestRealManifest` (with sizes) when the files are under `local/`. Neither test has a metadata source.

| | Without sizes, 2026-11-30 | Without sizes, 2026-12-01 | With sizes, 2026-11-30 | With sizes, 2026-12-01 |
|---|---|---|---|---|
| Applied at 0.95 | 1,096 | 1,096 | 1,095 | 1,095 |
| Applied at 0.90 (`source_link_conflict`) | 13 | 13 | 13 | 13 |
| Applied at 0.85 (`folder_consensus`) | — | 4 | — | 4 |
| Review, `positional_conflict` | 4 | 0 | 4 | 0 |
| Review, `ambiguous_anime` | 1 | 1 | 1 | 1 |
| Review, `implausible_range` | — | — | 1 | 1 |
| In review, total | 5 | 1 | 6 | 2 |
| Source findings, `wrong_link` | 13 | 17 | 13 | 17 |

The four files settled on 2026-12-01 are the ones whose only link is wrong. Their release folder has 150 linked files in the manifest; 146 were identified under the same reading of their own numbers with a link that agrees (97.3%). With sizes, the published tree has 1,109 links, not 1,112: three of the four episodes already had another file, and the newly identified ones are alternates.

A multi-episode file (`S01E01-E02`, `01-02`) is one claim with several `asset_episodes` rows. A range that maps cleanly to consecutive episodes of one anime is not ambiguous. Percent ranges are stored; a position inside an episode is treated as unknown unless a source gave both ends. For a `verified` claim the rows come from AniDB's "other episodes" list: one row per episode, 0 to 100 for a whole episode and 0 to N for one the record says the file covers N percent of.

## Review workflow

A claim with `status = 'review'` carries its evidence rows, including those with verdict `conflicts`, and the candidate lists.

| User action | Effect |
|---|---|
| Confirm a candidate | New current claim, `manual = 1`, `status = 'confirmed'`. |
| Confirm as a provisional anime | For a show the datasets do not know: an `anime` row with no AniDB ID is created (or reused, by title) and the file is confirmed as its episodes. See below. |
| Assign another anime or episode | The same, with the user's choice. |
| Resolve a multi-episode file | One claim with several associations. |
| Correct an offset for a release | Applies to the selected files; optionally saved as a match rule. |
| Bulk-correct a release folder or batch | One action over every file in scope. |
| Assign a download's files to episodes | One confirm per file, as chosen by the person, in one step. See below. |
| Reject | `status = 'rejected'`. The file is not published. |
| Ignore | `status = 'ignored'`. The file leaves the queue and is not published. |

Every decision is a new row; the previous claim is kept with `superseded_by` set. Statuses are `auto`, `review`, `confirmed`, `rejected` and `ignored`.

A manual decision is final for every automatic run. The identifier's result is written only after the asset's current claim was read again inside the write transaction, so a scan or a re-identification that was already running when the person decided does not overwrite the decision either.

The review queue is reachable through the API (`/api/v1/identifications`) and, for list and confirm, from the command line.

### Assigning a download's files together

Added on 2026-12-03 for obfuscated usenet packs ([ADR 0028](adr/0028-obfuscated-usenet-releases.md)). **Tested against fakes only; not validated against a live Decypharr or indexer, and not checked in a browser.**

A pack whose file names are scrambled sends every file to review one by one, each with a reason such as `no_episode_number`, when neither [grab coverage nor a size match](#obfuscated-usenet-releases) places it. "Assign files", on an acquisition's page and in Review on a file whose acquisition has two or more files in review, opens one dialog for all of them.

`GET /api/v1/acquisitions/{id}/assignment` lists the acquisition's video files that are not retired, with their current identification, the episodes the acquisition was grabbed for (with stored titles), the anime's other regular and special episodes the datasets know, and a **suggested** pairing:

- The files are those still in review; files a person decided (confirmed, rejected, ignored) or the identifier placed are listed but left out, unless `include_identified` is set. The episodes are the covered regular episodes in number order, less those a left-out file holds.
- The files are put in the NZB's order (`acquisitions.nzb_files`). A file is found in the list by its base name and a size that is either its own exactly (`nzb_match: exact`) or what yEnc encoding makes of it: an NZB states the sizes of the encoded articles, which are about 2 to 3 per cent larger than the file, so the bound is 5 per cent plus 64 KiB (`encoded`). Each list entry is used once. Files not found come after, by name; `order_basis` says `nzb`, `nzb_partial` or `name`.
- Files and episodes are paired one to one in that order only when the two counts are equal. Otherwise there is no suggestion, and `reason` says why (`counts_differ`, `no_open_files`, `no_open_episodes`).

The suggestion is only a suggestion: the server never applies it, and the dialog only fills it in when the person asks ("Fill in suggested order"). The person can change any episode, or move a file up or down, which swaps its episode with its neighbour's, then previews (`dry_run`) and confirms.

`POST /api/v1/acquisitions/{id}/assignment` takes `{assignments: [{asset_id, episodes}], note, dry_run}`. Every asset must be a video file of the acquisition, listed once; each episode list is validated as a confirm's is; no episode may go to two files. Each file is then confirmed exactly as `POST /identifications/{id}/confirm` would confirm it, a manual `confirmed` claim with `manual` evidence (provenance `user`, the note, or "assigned with the files of acquisition N"), all in one transaction (`importer.Engine.ConfirmMany`), and the publish is queued once at the end when `publish.auto` is on. A file already confirmed by a person with the same episodes is `unchanged` and not written again; replacing a person's earlier decision is reported as `replace_decision`. The answer warns, per file, about an episode outside what the acquisition was grabbed for and about one another file of the acquisition still holds.

This does not break "never pick automatically between two real episodes": the pairing that is written is the one a person submitted, file by file. Kura's part is the order it offers, which rests on the assumption that a pack is posted in episode order. That assumption is not verified, and the dialog says so.

### Re-identification

`POST /api/v1/identifications/rerun` queues the identifier again for a list of assets, for one release folder, or for everything (`kura identify --rerun` does the last from the command line). A result equal to the current one changes nothing; a different one supersedes it. It is queued automatically after a dataset update, after a match rule was remembered or deleted (for that rule's release folder), and by nothing else.

### Provisional identity

A show newer than the datasets has no AniDB coordinates Kura can look up. Its files arrive in review with reason `unknown_anime`.

1. **Confirm.** `POST /identifications/{id}/confirm` with `provisional: {title, type, episode_count?}` instead of AniDB references. Kura creates an `anime` row with `anidb_aid` NULL and `provisional = 1`, or reuses the provisional row with the same normalised title, and links the file to episodes addressed by `(anime row, kind, number)`. Without an episode list, the number in the release name is used. The claim is manual.
2. **Publish.** The anime is published like any other, in a folder named by its title without an AniDB tag. Its `tvshow.nfo` states no AniDB ID.
3. **Promote.** When the datasets know the show, `POST /anime/{id}/promote` with `aid` binds the row to the AniDB anime in one transaction: AniDB ID, type, year and titles from the dataset record, AniDB episode IDs where known, and the keys of its published links renamed. Episodes keep kind and number, which become AniDB coordinates, so each must exist in the AniDB anime. The folder name stored at first publish is kept: the tree does not move, and the next publish rewrites the NFO only.

Limits: the row cannot be promoted to an AniDB ID another row already has (merging is not implemented); a match rule cannot name a provisional anime, so `remember` is refused with `provisional` and each file of the show is confirmed on its own; if the AniDB anime has a longer episode count than the person stated and that needs wider zero padding, the link names change at the publish after promotion (each link is moved in place, not removed and recreated).

## Remembered match rules

A correction can be saved so that future files do not need it again (`match_rules`).

| Scope | Meaning |
|---|---|
| `release_folder` | Files whose content lives under a given release folder. |
| `title_group` | Files whose parsed title and release group match. |

| Action | Meaning |
|---|---|
| `assign_anime` | These files belong to this AniDB anime. |
| `offset` | Add this number to the parsed episode. |
| `ignore` | Do not identify or publish these files. |

Rules are applied before the decision rule and are recorded as evidence, so a claim made through a rule says so. The schema lets a rule be disabled without being deleted; no interface does that yet.

A rule is created by confirming with `remember` (one file, or a whole release folder through bulk confirm). The release folder is then re-identified at once, so the rule decides the folder's other files without another step. `GET /api/v1/match-rules` lists rules and `DELETE /api/v1/match-rules/{id}` removes one and re-identifies what it applied to; automatic claims made through the rule go back to what the names alone say, and manual decisions stay.

## Acquired files

A file Kura acquired has more to go on than a file it found in a library, and less: no library link names it.

| Origin | What it says | Counts as |
|---|---|---|
| Release name and file name | The episode numbers, as for any file on a mount | `release_numbering`, positional |
| Search context | Which anime the search that found the release was for | `search_context`: an account of the anime |
| Manifest match | SeaDex, or the external index, lists a file of exactly this base name and byte length under an anime | `manifest_match`: an account of the anime |
| Grab coverage | The acquisition is one video file and was grabbed for exactly one episode | `grab_coverage`: positional, only when no name gives an episode |
| Manifest match by size | For a file with an obfuscated name: the one catalogue file of exactly its byte length | `manifest_match` (`matched_by: size`); its name is read as the release name, provenance `manifest_name:` |

The two new kinds name an anime and never an episode. They do two things, and only these:

- **Break a tie between anime.** When the readings that every name allows lie in more than one anime, the readings inside the hinted anime are kept. Two readings inside one anime are still `ambiguous_episode` and go to review: a hint never picks between two episodes.
- **Raise the confidence of a claim that rests on one name.** One name alone is 0.70. With the search context naming the same anime it is 0.80 (`ConfContext`); with a manifest match it is 0.90 (`ConfManifest`).

The tier stays `inferred` in both cases. A manifest entry whose size differs from the file's is ignored and recorded as such. A hint for another anime than the name resolves to does not overrule the name.

The hints are stored with the asset (`media_assets.ident_hints`), so a later re-identification of everything reaches the same result.

### Obfuscated usenet releases

Added on 2026-12-03 ([ADR 0028](adr/0028-obfuscated-usenet-releases.md)). **Tested against fakes only; not validated against a live Decypharr or indexer.**

A usenet upload is often obfuscated: Decypharr's folder carries the release name Kura gave as `nzbname`, but the file inside is named like `5f4dcc3b5aa765d61d8327deb882cf99.mkv`. The parser flags such a name `Obfuscated` and reads nothing from it, and `parse.ParsePath` never takes an episode number from a folder, so the names give no episode. Only files Kura acquired get the rule below; a file found in a library scan is identified as before.

**Grab coverage.** The acquisition's only video file takes the one episode the acquisition was grabbed for (`grab_coverage`, tier `inferred`, confidence 0.70, `ConfGrab`) when all of these hold:

- no name of the file gives an episode: no `release_numbering` (resolved or not), no library numbering, no kind marker. A file whose own name carries a number keeps it, also when it differs from the grab's, and a number that resolves to nothing stays `unmapped_numbering`. The rule fills a gap and never overrules or contradicts a name;
- the acquisition delivered exactly one video file, counted by container extension (`importer.IsVideo`, the files `acquire.ResolveFolder` returns). Samples and extras are not told apart, because with obfuscated names nothing can tell them apart: a release with a sample has two video files and gets no claim;
- the grab covered exactly one episode (`Context.Wanted`, from `acquisition_episodes`). It never chooses between two;
- no ID tag or match rule pins another anime, and the names' candidate anime, when there are any, include the grab's.

**Catalogue name by exact size.** Obfuscated packs are usually byte-identical re-uploads of a known torrent. For a file whose name the parser flags `Obfuscated`, and for which no catalogue lists a file of its exact name and size, the importer asks for every catalogue file of the acquisition's anime with exactly its byte length, whatever the name: every SeaDex record of the anime regardless of info hash (a usenet acquisition has none), and the external index's file list when the acquisition has an info hash. The match is accepted only one-to-one, which needs the whole acquisition and so is decided in `importer.ImportAcquired`, not in the identifier:

- no other file of the acquisition, obfuscated or not, has the same byte length (two files of one length could each be either catalogue file), and
- the catalogue files of that length carry one base name (one length under two names could be either). The same name from several records or providers is one file; all its entries are kept.

An accepted match stores those entries with `matched_by: size` in `ident_hints`. The identifier then reads the catalogue's name in place of the obfuscated one, joined to the release folder (`release_numbering` with provenance `manifest_name:…`, `release_tags` with `name_from`), and records the `manifest_match` with `name_lent`. The catalogue names the anime, so a claim from one such name is 0.80 (`ConfManifestSize`, level with the search context, below an exact name-and-size match because the name is the catalogue's and not a second account). The tier stays `inferred`: this is not a content check. An ED2K among the entries (only the external index lists one) is recorded as `ed2k_from_index`, exactly as for a name-and-size match, so the `anidb_file_lookups` job can later make the claim `verified` through ani.zip or AniDB. A rejected size match is not stored, so it leaves no hash behind. A file whose own name is readable keeps the name-and-size rule unchanged, and a size match is ignored for it. When a size match lends a name, that name gives an episode, so grab coverage does not apply.

0.70 is the level of one name: the grab's episode is the release title as the search read it. The search context is the same account and does not raise it. It meets the default auto threshold (0.70) and no stricter one. When the names give no episode and the rule does not apply, the `grab_coverage` evidence is recorded as neutral with `not_applied` saying why. The number of video files is stored in the hints (`grab_files`), because a re-identification sees one asset and not the acquisition.

The same code resolves a search result before anything is downloaded: `indexer.Resolve` runs the identifier on the release title with the search context. Its two additions are in `internal/indexer/README.md`: a range of up to 2,000 episodes is allowed for a release title (a file is limited to 100), and a batch whose title names no episode is assumed to hold every regular episode of its one candidate anime, at confidence 0.50, marked as assumed.

### The verified tier

Implemented on 2026-11-30; ani.zip's file API was put ahead of AniDB on 2026-12-01 ([ADR 0023](adr/0023-anizip-first-anidb-gap-filler.md)). **Tested end to end on fakes; never run against AniDB, the index or `files.ani.zip`.**

1. **The hash.** A catalogue's file list (the AnimeTosho-successor index, by info hash) names a file of exactly this base name and byte length and gives its ED2K. The manifest entry is stored with the asset (`media_assets.ident_hints`).
2. **The queue.** The job `anidb_file_lookups` (every 5 minutes while the ani.zip file channel is on or the UDP client is configured) creates one row in `anidb_file_lookups` per `(ED2K, exact size)` pair. A pair that belongs only to files a person identified by hand is not queued: the answer could change nothing.
3. **ani.zip first.** Up to 20 due rows per run are asked at `files.ani.zip` (`GET /file/ed2k/<hash>`), one second apart, within a daily budget. A record counts only when its `fileSize` is the file's size and its `ed2k` the hash asked for; another size is recorded as a mismatch and is not a match. The record names its episodes by AniDB episode ID: each is turned into a coordinate from stored AniDB metadata, the library's rows or the datasets, and otherwise from ani.zip's mapping of the anime, fetched on demand. A record with an ID nothing translates is kept and tried again every hour; nothing is guessed. A hit ends the lookup, and AniDB is never asked about that file. Details and the outcomes table: [anidb.md](anidb.md#anizip-comes-first).
4. **Then AniDB, for what ani.zip has no record for** (a 404 or a mismatch), or for everything while the ani.zip channel is off. Up to 10 due rows per run are asked with UDP `FILE size=…&ed2k=…`, through the limiter: four seconds per packet, a daily budget, a stop on a ban. The job is small and ends, so it never holds a worker slot for long; the worker has no priorities, and this is what keeps the lookups behind other work.
5. **The record.** A hit is stored for good and never asked again: file ID, anime, episode, group, state bits (CRC ok, version, censored), size, hashes, quality, source, languages, length, "other episodes", the deprecated flag. The episode IDs are turned into coordinates from stored metadata, the library's rows, the datasets or the record's own episode number; one `EPISODE` packet is spent on an ID none of them knows. A record whose episodes stay unknown is kept and tried again on the waits of step 6, the last of which repeats; the files behind it are not held up.
6. **A miss at AniDB** is asked again after 1 hour, 6 hours, 1 day, 3 days and 1 week, then marked `no_record` and never asked again.
7. **The claim.** The affected assets are identified again. The identifier decides from the names first and then applies the record:

| The names alone gave | Outcome |
|---|---|
| a review, for any reason (a lower-tier guess) | `verified`, the record's episodes |
| an automatic claim for the same episodes | `verified` |
| an automatic claim for other episodes or another anime | review, reason `anidb_disagrees`, both readings shown as candidates |
| ignored by a match rule | unchanged |
| a person's decision | never touched: such an asset is not identified at all |

A `verified` claim says "hash from index" in its summary, in the `anidb_file` evidence (`label`, with `content_verified: false`), and in the API's `tier_label`. When the record came from ani.zip the summary and the evidence label read "hash from index, file record from ani.zip", the evidence's provenance is `anizip-files` instead of `anidb-udp`, and its note says that AniDB was not asked. `content_verified` stays false in the schema: Kura read nothing. A deprecated file record still verifies, and the summary and the evidence say that AniDB marks it deprecated.

Why a disagreement goes to review instead of letting AniDB win: the research says "AniDB wins and the change is logged" (section 6). Kura sends the case to a person because the chain has a link Kura cannot check (the index's word that this hash belongs to this file of this torrent), and because an applied claim may already be published. When the names gave nothing to contradict, AniDB does win.

### The external index is manifest evidence, not verification

`internal/extindex` implements `identify.ExternalIndex` for the AnimeTosho-successor JSON API by info hash. It is off by default (`index.animetosho.enabled`), and it has not been run against the live service.

What it returns is a file list: name, exact size, ED2K, CRC32. Kura uses it for one thing: when the backend's file and the index's file have the same base name and the same byte length, that is a `manifest_match`. For a backend file with an obfuscated name, the one file of the torrent with its exact byte length, accepted one-to-one, is a `manifest_match` by size (see "Obfuscated usenet releases"). It raises confidence to 0.90, and the ED2K and CRC32 are written into the evidence (`ed2k_from_index`) for a later AniDB lookup.

**By itself it does not produce tier `verified`.** `verified` means an AniDB file record matched the exact size and an ED2K; the index supplies the ED2K and the lookup above (ani.zip, then AniDB) does the rest. **The index is the only source of an ED2K.** While it is off, which is the default, no file has one and neither lookup channel has anything to ask about. `extindex.Client.AniDBFile` is that lookup behind the `identify.ExternalIndex` interface; it fails with a typed error while AniDB is off or unconfigured. The index's own `anidb_aid` is the index's claim about the torrent and is used only as the anime of the manifest match. Nothing in Kura compares an ED2K or a CRC32 with file content.

## External evidence plan

Steps 1 and 2 exist (see above); step 3 is not started. Each source is behind its own setting. The order is fixed, with one change since 2026-12-01: step 2 asks `files.ani.zip` before AniDB (ADR 0023).

1. **Index lookup by info hash.** The successor to AnimeTosho serves a JSON API: `show=torrent&btih=<hash>` returns each file's name, exact size and ED2K. Kura joins files on name and size. Hashes for a completed torrent never change and are cached permanently.
2. **The file record by ED2K: `files.ani.zip`, then AniDB UDP `FILE` by `size + ed2k`.** Either returns the file record; AniDB's is the authoritative one: `fid`, `aid`, `eid`, other episodes with percentages, version, group. A hit makes the claim `verified` and replaces anything inferred. A disagreement with the earlier claim is logged.
3. **Heuristics.** For a file with no index entry: a candidate record from `FILE aid+gid+epno`, confirmed by exact size and file-name CRC32, gives `matched`.

A provisional claim is made first from the release name, and the stronger sources are asked on a backoff that ends. After the last attempt the file is marked "no AniDB record" and is not asked about again. (`research/anidb-identification.md`, section 6)

### Caveats

| Source | Caveat |
|---|---|
| AnimeTosho successor | **No published terms, no documented rate limits, one operator, closed software.** Off by default; the user enables it. Its own `anidb_aid` and `anidb_eid` are title-parse guesses and count only as `inferred` evidence. It skips most torrents over about 25 GB. Treat it as replaceable. |
| AniDB UDP API | **Needs a client the operator registers** (Kura ships none) and the operator's own AniDB account. One packet every 2 seconds in bursts, one every 4 seconds sustained; a 12-file batch takes about 48 seconds. Clients that exceed limits or re-ask for known data can be banned. Kura must never reuse another project's client name. Whether AniDB accepts lookups with hashes the user did not compute has not been asked. |
| `files.ani.zip` | **Unofficial mirror** of AniDB file records. Its client author calls it "semi-private"; no terms, no rate limit and no statement of completeness were found. Three replies were read by hand (two in the research, one on 2026-12-01), none with a `relations` entry; Kura's client has never been run against it. **Since 2026-12-01 it is asked before AniDB, on by default while ani.zip is on** (`metadata.anizip.file_lookups`), by the owner's decision; an earlier version of this page kept it out of the path and off by default. Its claims are labelled "hash from index, file record from ani.zip". Kura sends it ED2K hashes of releases the library holds. |
| The UDP `FILE size+ed2k` call itself | Not made during research, and not made since: Kura's client has only met a fake. Its masks (`fmask=77F8C0E000`, `amask=00008040`) are built from the documented table and untested. Parts of the protocol are not in the research at all; `internal/anidb/README.md` lists them. |
| ED2K variants | Files whose size is an exact multiple of 9,728,000 bytes have two historical ED2K variants. Which one the index stores and AniDB expects is unchecked. |
| Usenet | Only NZBs that the index itself posted link back to its per-file hashes. Other NZBs fall back to name and size. |
| Coverage | Two samples were checked. The share of releases with index hashes and AniDB records is unknown. |

Sources and details: `research/anidb-identification.md`, sections 1.5, 2.5 to 2.7, 4 and 5, and its unresolved questions.

### AniDB client conduct

The UDP client uses one global queue with four seconds between packets, keeps every successful lookup for good, re-asks about unknown files on a schedule measured in hours and days that ends, and stops entirely on a ban reply (24 hours) or on silence (10 minutes, doubling). The rules are in code and cannot be overridden by a caller: [ADR 0014](adr/0014-anidb-politeness-in-code.md). (`research/anidb-identification.md`, "AniDB client conduct")

## Not done

- The release-folder consensus takes the folder as the names describe it. A decision a person made on a neighbouring file is not an input.
- No test drives a real tie between anime through the metadata fetch and the tie-break in one run, and the live AniList has not been asked for the reference library's tie.

- The external index, the ani.zip file lookup and the AniDB lookup are untested live. Until the index is enabled and one of the two lookups has run for real, `verified` is a tier Kura can produce only in its tests.
- A lookup ani.zip has not answered (its channel is stopped, or its budget is used up) is not passed to AniDB meanwhile, and a record ani.zip holds whose episode IDs never translate keeps its file from AniDB for good.
- The direct lookup behind `identify.ExternalIndex.AniDBFile` asks ani.zip first as well, and does not store what it learns: only the scheduled job does.
- Tier `matched` (a candidate record from `FILE aid+gid+epno` confirmed by size and file-name CRC32) is not started.
- A `verified` claim is not withdrawn when AniDB later deprecates or removes the record: a found record is never asked for again.
- A lookup whose only files were later decided by a person stays `pending` and is counted as due without ever being asked.
- The search context and the manifest evidence are not shown in the review interface yet; they are in the stored evidence.
- No AniDB title dump. Titles come from the mapping datasets and, for anime whose metadata was fetched through the HTTP API, from AniDB's own title list (main, official and synonym titles in every language; short titles are left out). An anime Kura has never fetched is still known by its dataset titles only. Whether the title dump can be downloaded automatically is unresolved.
- Franchise-wide absolute numbering across separate AniDB entries (Boruto 1 as 721) is not attempted.
- Merging a provisional anime into an existing one is not implemented: promotion refuses an AniDB ID that another row has.
- Match rules cannot be edited or disabled through any interface, and cannot name a provisional anime.
- A source finding can only be resolved by the library changing; a person cannot dismiss one.
