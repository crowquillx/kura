# Identification

Kura identifies a file as one or more AniDB episodes without opening it. This page describes the pipeline, the evidence, what each tier label may claim, the decision rule, review, and the plan for external evidence.

**State.** The parser (`internal/parse`), the mapping resolver (`internal/mapping`) and the schema (`identifications`, `identification_evidence`, `asset_episodes`, `match_rules`) exist. `internal/identify` was being written on 2026-11-30; the constants and names quoted below were read from it that day, before it had tests in the tree. Where this page and that package disagree, the package and its README are right. External indexes and AniDB lookups are planned for Phase 4: the package defines an `ExternalIndex` interface that nothing implements, and nothing here has been run against a live service.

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

1. **Match rules.** `match_rules` rows for the file's release folder or title group are applied before anything else: assign an anime, apply an episode offset, or ignore.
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
| Exact file size | (input, not a kind) | No (confirms a candidate file record) | `Lstat` | Recorded in Phase 1; used in Phase 4 |
| Acquisition context: the episodes Kura asked for, the info hash | Not defined yet | Yes | Kura's own record | Phase 3 |
| AniDB file record for an exact size and an ED2K supplied by an external index | `external_file` | Yes, authoritative | External index plus AniDB | Phase 4, opt-in; nothing implements it |
| Manual identification | (a claim with `manual = 1`) | Yes, final | The user | Phase 1 |

Two positional kinds are **independent** when neither was derived from the other. The library's `SxxEyy` and the release's own number are independent: one was written by the previous manager, the other by the release group. The `SxxEyy` and the absolute number that the same manager wrote into the same file name are not independent of each other.

### Library numbering against release numbering

When an existing library is imported, the library's numbering and the release's numbering are two independent accounts of the same file. Kura resolves both to AniDB coordinates and compares them.

- If they agree, the claim rests on two independent sources.
- If they disagree, one of them is wrong, and Kura cannot know which. The file goes to review with both readings.

This is a first-class signal, not an edge case. The lead's first run over a real Sonarr-managed library of about 1,100 files found 17 files that Sonarr had imported under the wrong episode, each visible as a disagreement between the library path and the release name. (Reported by the lead on 2026-11-30; no fixture reproduces it in the repository yet.)

## Tiers

`domain.Tier`. The label shown to the user is fixed by the tier and may claim no more than the table allows.

| Tier | Requires | The label may say | The label may not say |
|---|---|---|---|
| `verified` | An AniDB file record matched this file's exact size and an ED2K hash that an external index supplied for this file by torrent info hash. | "Verified by AniDB file record (hash from index)". | "Content verified", "hash checked", or anything that implies Kura read the bytes. `content_verified` stays false. |
| `matched` | A candidate AniDB file or episode confirmed by at least two independent facts, for example exact size and file-name CRC32 against a candidate file record. | "Matched to AniDB file record by size and CRC" or the facts actually used. | "Verified". The link from the local file to the record is an inference. |
| `inferred` | Derived from mappings, ID tags or a clean title parse. | "Inferred from mapping", "from tag", "from file name", with the sources. | Any reference to an AniDB file record. |
| `weak` | A guess: a lone parse inside a batch, position in a sorted list. | "Unconfirmed guess". | Anything else. Never applied automatically. |

What `verified` rests on: Kura grabbed torrent H; the index lists file F in H with exact size S and ED2K E; AniDB has a record for (S, E). The assumption is that the backend serves the bytes of H for that path, and Kura never checks it. (`research/anidb-identification.md`, section 4.1)

In Phase 1 every automatic claim is `inferred` at best, because no external evidence source is connected. `verified` and `matched` become reachable in Phase 4.

The research report subdivides these tiers (1a to 1c, 2a to 2c, 3a to 3d) in its "Recommended identification pipeline". Kura keeps four tiers and records the finer distinction as evidence provenance.

## Decision rule

For automatic claims in the `inferred` tier:

| Situation | Outcome |
|---|---|
| Two or more independent positional evidence kinds agree on the same episodes | `inferred`, confidence 0.95, applied automatically |
| One positional source only | `inferred`, confidence 0.70 |
| Any two positional readings disagree | Review. No automatic claim. |
| A reading resolves to more than one real episode (for example a many-to-one or stacked mapping) | Review, with every candidate shown |
| The mapping range used has dataset confidence `conflict` | Confidence penalty |
| The mapping range used has dataset confidence `default` | Confidence penalty |
| No positional evidence | `weak`, review |

Values in `internal/identify` on 2026-11-30:

| Constant | Value | Meaning |
|---|---|---|
| `ConfAgreed` | 0.95 | Two independent names agree. |
| `ConfSingle` | 0.70 | One name only. |
| `PenaltyConflict` | 0.15 | Subtracted when the mapping range used has dataset confidence `conflict`. |
| `PenaltyDefault` | 0.10 | Subtracted when it has dataset confidence `default`. |
| `DefaultThreshold` | 0.70 | The lowest confidence applied without review. Setting `identify.auto_threshold`. |
| `ConfVerified` | 1.0 | An external AniDB file match (tier `verified`). |

So with the defaults a clean single-source claim is applied at exactly the threshold, and a single-source claim that rests on a `default` or `conflict` mapping falls below it and goes to review with reason `below_threshold`. Raise the threshold to require two agreeing sources for everything.

A claim sent to review carries one stable reason code, used to group the queue:

| Reason | Meaning |
|---|---|
| `positional_conflict` | Two names point at different real episodes. |
| `ambiguous_anime` | Candidates in more than one anime, with no tie-breaker. |
| `ambiguous_episode` | Several readings inside one anime. |
| `no_anime_candidate` | No ID tag, rule or title match. |
| `no_episode_number` | The anime is known but no name carries a usable number. |
| `unmapped_numbering` | Numbers were found but resolve to no real episode. |
| `special_kind` | A creditless, special or OVA-style file would land on a regular TV episode. |
| `below_threshold` | Confidence is under the automatic threshold. |
| `rule_ignore` | A match rule says to ignore the file. |

Agreement between two `inferred` sources raises confidence. It does not change the tier.

A multi-episode file (`S01E01-E02`, `01-02`) is one claim with several `asset_episodes` rows. A range that maps cleanly to consecutive episodes of one anime is not ambiguous. Percent ranges are stored; a position inside an episode is treated as unknown unless a source gave both ends.

## Review workflow

A claim with `status = 'review'` carries its evidence rows, including those with verdict `conflicts`, and the candidate lists.

| User action | Effect |
|---|---|
| Confirm a candidate | New current claim, `manual = 1`, `status = 'confirmed'`. |
| Assign another anime or episode | The same, with the user's choice. |
| Resolve a multi-episode file | One claim with several associations. |
| Correct an offset for a release | Applies to the selected files; optionally saved as a match rule. |
| Bulk-correct a release folder or batch | One action over every file in scope. |
| Reject | `status = 'rejected'`. The file is not published. |
| Ignore | `status = 'ignored'`. The file leaves the queue and is not published. |

Every decision is a new row; the previous claim is kept with `superseded_by` set. Statuses are `auto`, `review`, `confirmed`, `rejected` and `ignored`.

In Phase 1 the review queue is reachable from the command line first. The web interface for it is a Phase 1 acceptance criterion and does not exist yet.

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

Rules are applied before the decision rule and are recorded as evidence with provenance `user`, so a claim made through a rule says so. Rules can be disabled without being deleted.

## External evidence plan

Planned for Phase 4. Each source is behind its own setting. The order is fixed:

1. **Index lookup by info hash.** The successor to AnimeTosho serves a JSON API: `show=torrent&btih=<hash>` returns each file's name, exact size and ED2K. Kura joins files on name and size. Hashes for a completed torrent never change and are cached permanently.
2. **AniDB UDP `FILE` by `size + ed2k`.** Returns the authoritative file record: `fid`, `aid`, `eid`, other episodes with percentages, version, group. A hit makes the claim `verified` and replaces anything inferred. A disagreement with the earlier claim is logged.
3. **Heuristics.** For a file with no index entry: a candidate record from `FILE aid+gid+epno`, confirmed by exact size and file-name CRC32, gives `matched`.

A provisional claim is made first from the release name, and the stronger sources are asked on a backoff that ends. After the last attempt the file is marked "no AniDB record" and is not asked about again. (`research/anidb-identification.md`, section 6)

### Caveats

| Source | Caveat |
|---|---|
| AnimeTosho successor | **No published terms, no documented rate limits, one operator, closed software.** Off by default; the user enables it. Its own `anidb_aid` and `anidb_eid` are title-parse guesses and count only as `inferred` evidence. It skips most torrents over about 25 GB. Treat it as replaceable. |
| AniDB UDP API | **Needs a registered Kura client**, which does not exist yet, and the user's own AniDB account. One packet every 2 seconds in bursts, one every 4 seconds sustained; a 12-file batch takes about 48 seconds. Clients that exceed limits or re-ask for known data can be banned. Kura must never reuse another project's client name. Whether AniDB accepts lookups with hashes the user did not compute has not been asked. |
| `files.ani.zip` | **Unofficial mirror** of AniDB file records. Its client author calls it "semi-private"; no terms were found. It was used in the research to check two samples without calling AniDB. It is not in the planned path. If it is ever offered, it is off by default and labelled "via mirror". |
| The UDP `FILE size+ed2k` call itself | Not made during research. The mask proposed for a hashless client is derived from the documentation and untested. |
| ED2K variants | Files whose size is an exact multiple of 9,728,000 bytes have two historical ED2K variants. Which one the index stores and AniDB expects is unchecked. |
| Usenet | Only NZBs that the index itself posted link back to its per-file hashes. Other NZBs fall back to name and size. |
| Coverage | Two samples were checked. The share of releases with index hashes and AniDB records is unknown. |

Sources and details: `research/anidb-identification.md`, sections 1.5, 2.5 to 2.7, 4 and 5, and its unresolved questions.

### AniDB client conduct

When the UDP client is built it will use one global queue, cache every successful lookup permanently, re-ask about unknown files on a backoff measured in hours and days, and stop entirely on a ban reply or on silence. (`research/anidb-identification.md`, "AniDB client conduct")

## Not done

- No external evidence source is implemented.
- No AniDB title index of Kura's own. Titles come from the mapping datasets. Whether the AniDB title dump can still be downloaded automatically is unresolved.
- Franchise-wide absolute numbering across separate AniDB entries (Boruto 1 as 721) is not attempted.
- Merging a provisional anime into an existing one is not implemented.
