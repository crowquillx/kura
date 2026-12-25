# internal/mapping

Parses community mapping datasets into Kura's shared types and resolves between AniDB episode coordinates `(aid, kind, number)` and provider coordinates. The package is pure: readers in, values out, no database, no network, no global state, standard library only.

The design it implements is in `docs/research/mappings-and-parsing.md`, section 6.

```go
al, _ := mapping.ParseAnimeLists(xmlReader)
am, _ := mapping.ParseAnimap(jsonReader)
eff := mapping.Merge(am, al)          // or MergeWith(Options{Authority, Overrides}, ...)
ix := mapping.NewIndex(eff)

ix.ToProvider(domain.EpisodeRef{AID: 239, Kind: "R", Number: 103}, "tvdb", "aired") // S03E20
ix.FromProvider("tvdb", "78857", 3, 20)                                           // aid 239 R103
ix.FromAbsolute("tvdb", "78857", 103)                                             // aid 239 R103
```

Parsing both real files, merging and indexing takes about 0.8 s and about 150 MB of live heap on the 2026-11-30 downloads. On the 2026-12-07 downloads `TestRealDatasets` measures 192 MB with both parsed datasets, the merge and the index reachable, read after a collection (three runs, the same figure each time), against a bound of 300 MB; the parse allocates 733 MB on the way (938 MB before 2026-12-24). Until 2026-12-14 the test read the heap in use without collecting first, a figure that depended on what else was running, and it went over the bound once in a full parallel test run. On the 2026-12-07 downloads, with Animap's reading rule applied, the merged index holds 184,000 segments (87,000 without the rule) and keeps about 95 MB of heap (62 MB without it).

## Formats handled

### Anime-Lists `anime-list-master.xml` (`ParseAnimeLists`)

| Input | Result |
|---|---|
| `tvdbid` numeric | `tvdb` series link; segments as below |
| `tvdbid` empty | no TVDB link, no TVDB segments |
| `tvdbid` marker (`movie`, `OVA`, `ova`, `tv special`, `web`, `music video`, `other`, `hentai`, anything else) | no TVDB link; `AnimeRecord.Type` set from the marker where it names a type |
| `defaulttvdbseason="N"` (including `0`), optional `episodeoffset` | `R 1-open → season N, from 1+offset`, `State="default"`, cut around every regular episode that an explicit row covers |
| negative `episodeoffset` | the default starts at the first episode that lands on episode 1 or later |
| `defaulttvdbseason="a"` | `R 1-open → ordering "absolute"`, `State="default"`. It stands next to the per-season rows and is cut only around `-0` pairs |
| `<mapping start end offset>` | one linear `mapped` segment. A missing `end` is open. A missing `start` is 1, so a row with only `offset` shifts the whole kind |
| pair text `;1-2;` | `mapped` segments; consecutive pairs collapse into one linear run |
| `;1-3+4+5+6;`, or the same AniDB number in several pairs | one segment per contiguous target group with steps `1:k` |
| `;1-1;2-1;3-1;` | one segment `R 1-3 → 1-1` with steps `3:1` |
| `;4-0;` | `State="absent"`, consecutive numbers joined |
| range and text in one row | the pairs override the range for the episodes they name |
| `anidbseason="0"` numbers | 1-100 → `S`, 101-200 → `C`, 201-300 → `T`, 301-400 → `P`, 401+ → `O`. The research notes list only 201+ and 401+; the file also uses 101+ (credits) and 301+ (parodies) |
| `tmdbtv`, `tmdbseason`, `tmdboffset` | the same default as for TVDB, on provider `tmdb` |
| `<mapping tmdbseason=…>` | explicit TMDB row. A row carrying both `tvdbseason` and `tmdbseason` speaks for both |
| `<mapping tvdbseason=…>` without `tmdbseason` | applied to TMDB only when the entry declares its TMDB placement as a copy of the TVDB one (`tmdbseason` equals `defaulttvdbseason` and the offsets are equal), only for episodes no `tmdbseason` row covers, and with `State="default"` and a note. `-0` pairs are not inherited: "not on TVDB" says nothing about TMDB |
| `tmdbid`, `imdbid` (comma-separated) | `movie` links. One ID: `R 1-open → movie`. Several IDs: read by position, `R i → ID i`, with a note |

Not read: `<before>`, `<supplemental-info>`, `<name>` beyond the main title.

Warnings (never errors): a non-numeric `anidbid`, a duplicate `anidbid`, `anidbseason` other than `0` or `1`, a row with neither season attribute, unparsable pairs such as `1+2-1`, a range with `end` before `start`, a range that crosses two AniDB episode types, a range that lies wholly before episode 1, non-numeric `tmdbtv`, `tmdbid`, offsets, and malformed `imdbid`. Numbers above 1,000,000 are treated as malformed. The parser returns an error only for unreadable XML or a wrong root element.

### Animap `animap.json`, version 2 (`ParseAnimap`)

The `anime` and `entries` arrays are decoded one element at a time. A top-level `version` other than 2 is an error; a missing one is a warning.

| Input | Result |
|---|---|
| `anidb_id`, `type`, `last` | `AnimeRecord` with `Type` (`TV`, `Movie`, `OVA`, `ONA`, `Special`) and `Last` per kind. `promotion` is AniDB kind `T` |
| `tvdb_id`, `mal_ids`, `tmdb_movies`, entry `anilist_id` and `ids.mal` | `AnimeLink` rows |
| run `anidb_episode_ids` | one `EpisodeRecord` with the EID per episode |
| run with one `tvdb` target | linear segment from `episode`, with `ProviderEpisodeIDs`; `default: true` → `State="default"` |
| single-episode run with several targets | one `1:k` segment per contiguous group |
| consecutive single-episode runs with the same target | one `n:1` segment |
| target `series` | the segment's `ExternalID`, instead of the anime's `tvdb_id` |
| `"tvdb": []` | `State="absent"` |
| no `tvdb` key, row with a `tvdb_id` | no segment: unknown |
| no `tvdb` key, row without a `tvdb_id` | `State="absent"` with no `ExternalID`: not on TheTVDB |
| an episode no run names, from 1 to the kind's `last` | `State="absent"` on the row's series (none without a `tvdb_id`), note "no run names the episode" |
| an episode no run names, past `last`, row with `episodes_listed` | `State="absent"` with `Note=NoteAnimapUnlisted`: AniDB did not list it when the file was built. The last such segment of each kind is open; a kind with no `last` is absent from 1 |
| an episode no run names, past `last`, row without `episodes_listed` | no segment: the file does not place it |
| `tmdb_movies` | one `tmdb` `movie` segment per movie, runs joined |
| entry `parts` | `anilist` (and `mal`, when the entry has exactly one MAL ID) segments with `Ordering="entry"`. The first part is numbered from 1 inside the entry; later parts and `combined` parts get `TgtStart=0`, meaning "in this entry, position unknown" |

## The segment model

A `domain.Segment` is one linear run from AniDB episodes `SrcStart..SrcEnd` of one kind to a provider object. `SrcEnd=0` is open. A step consumes `SrcPerStep` AniDB episodes and `TgtPerStep` provider episodes. All arithmetic lives in `targetRange` and `sourceRange` in `mapping.go`. Two shapes map every source episode to one fixed target: `ObjKind="movie"`, and an entry with `TgtStart=0`.

Worked examples, as produced from the real files:

| Case | Segments |
|---|---|
| Naruto (239, TVDB 78857, `a`) | `R 1-open → absolute 1-open` (default) and `R 1-35 → s1 1-35`, `R 36-83 → s2 1-48`, `R 84-131 → s3 1-48`, `R 132-179 → s4 1-48`, `R 180-220 → s5 1-41` (mapped). `R103` is absolute 103 and S03E20 |
| Naruto Shippuden (4880) | the same pattern; TVDB and TMDB rows are independent, so `R222` is TVDB S10E26 and TMDB S11E01 |
| Bakemonogatari (6327) | `R 1-open → s1 1-open` (default); `S 1-3 → s1 13-15`; `S 4 → s0 1` |
| Nekomonogatari Kuro (9453), `;1-3+4+5+6;2-3;3-4;4-5;5-6;` | `R 1 → s0 3-6` steps `1:4`; `R 2-5 → s0 3-6` steps `1:1`. TVDB S00E04 is the second of four parts of `R1` and all of `R3` |
| Koyomimonogatari (11827), season 0 offset 20 | `R 1-open → s0 21-open` (default); Animap confirms `R 1-12 → s0 21-32` and supplies the twelve TVDB episode IDs |
| UBW (9977, 10760) | `9977 R 1 → s0 1`, `9977 R 2-13 → s1 1-12`, `10760 R 1-open → s1 13-open` (default, offset 12), `10760 S 1 → s0 2` |
| Rurouni Kenshin Requiem (422), `;1-1;2-1;3-1;` | `R 1-3 → s0 1-1` steps `3:1` |
| Mardock Scramble (7439), marker `movie`, three IDs | `R 1 → tmdb movie 73529`, `R 2 → 73530`, `R 3 → 122662`, and the same for IMDb |
| `;1-0;2-0;3-0;` | `S 1-3 absent` |
| `;201-1;401-2;` | `T 1 → s0 1`, `O 1 → s0 2` |

## Authority and confidence

`Merge` groups segments by (anime, kind, provider, object kind, absolute or not), cuts each group at every segment boundary, and compares what each source says per resulting range. Two sources agree when they give the same set of provider coordinates for every episode of the range; the shape of the rows does not matter.

The winner is the best-ranked of the strongest sources. Ranks come from `Authority`, by edge kind. `DefaultAuthority()` puts Animap first on every edge it covers and keeps the order of research section 6.4 behind it (ADR 0033):

| Edge | Rank order |
|---|---|
| `anidb-tvdb-ep` | animap, anime-lists, anibridge |
| `anidb-tmdb-ep` | anime-lists, anibridge (Animap has no TMDB TV placements) |
| `anidb-movie` | animap, anime-lists, anibridge |
| `anidb-entry` | animap, aod, anibridge |
| `absolute` | anime-lists (Animap has no absolute numbering) |

A source not listed for an edge ranks after the listed ones, in argument order. Strength comes before rank, per range:

1. A stated placement or a stated absence.
2. A placement that rests only on an inherited default (Anime-Lists' `defaulttvdbseason`, Animap's `default: true`). Animap's default is Anime-Lists' default carried over, so an Anime-Lists row that states another place wins (`TestMergeAuthority`).
3. An absence that yields: Anime-Lists' `-0`, which cancels its own default and is weaker than another source naming an episode (Owarimonogatari 2017 regular 1 and 2), and an Animap absence read from AniDB's episode list past `last` (`NoteAnimapUnlisted`), which may be older than an episode AniDB lists now.

A losing row is recorded as a conflict, except an Animap list absence beside a placement: it says nothing about where an episode lands, so it neither agrees nor conflicts. When every row of a disagreeing source repeats one of the winner's (Anime-Lists names one of the movies Animap lists), each winning row it lacks is recorded against it.

| Confidence | When |
|---|---|
| `verified` | the segment comes from an `Override` |
| `agreed` | two or more sources give the same coordinates and at least one states them outright. A winning `default` row is raised to `State="mapped"` |
| `single` | one source, stated outright |
| `default` | every source that speaks rests on an inherited default |
| `conflict` | sources differ. The winner's row is kept; each differing row goes to `Effective.Conflicts` with the winner beside it |
| `derived` | set by `FromAbsolute` on results it computed; never stored |

Linear rows are split where the answer changes, so one Anime-Lists default can come out as `agreed`, `default` and an open `default` tail. Rows with steps other than `1:1` are kept whole and take the worst confidence of their episodes. When the winner has no provider episode IDs and an agreeing source does, the IDs are copied.

Overrides are applied last. `replace` and `suppress` remove the effective segments in scope (AID and provider, optionally a kind and an episode range), cutting linear rows at the scope's edges and dropping stepped rows that overlap it; `replace` and `add` then insert their segments with confidence `verified`.

On the 2026-11-30 files the two datasets disagree on 2,051 ranges: 1,923 on TVDB episodes and 128 on TMDB movies. On the 2026-12-07 files they disagree on 2,148: 2,020 on TVDB episodes, of which Animap wins 1,937 and Anime-Lists 83 (a stated row against an Animap default), and 128 on TMDB movies, all won by Animap. Under the old table Anime-Lists won 1,784 of the TVDB ranges and all 128 movie ranges.

## The resolver

- `ToProvider` returns one `Target` per effective segment covering the episode: several when the episode is filed in two places or under two orderings, one with `State="absent"` and no episodes when the provider is known not to have it.
- `FromProvider` returns one `Match` per segment that reaches the provider episode, across every AniDB anime. `Refs` has several elements for many-to-one. `PartIndex`/`PartCount` place the provider episode inside the AniDB episode for one-to-many.
- An open-ended segment runs past the end of its anime. When `AnimeRecord.Last` shows that a match lies on such a tail and another match does not, the tail match is dropped; when it is the only match it is kept, because the anime may have gained episodes since the dataset was built. Without this rule every second cour would be ambiguous with the first cour's default.
- `FromAbsolute` uses `ordering="absolute"` segments when the series has any. Otherwise it walks seasons 1..N, taking each season's length from the furthest episode its segments reach, and looks the result up as an aired episode with confidence `derived`.
- `FromEntry` addresses movies and AniList/MAL entries, which have no seasons.
- `AnimeByExternal`, `AnimeByExternalKind`, `Links`, `Anime`.

### `ResolveEpisode`: one normalised answer (added 2026-12-01)

`Index.ResolveEpisode(ref, provider)` (`episode.go`) answers, for `tmdb` or `tvdb`, "where is this AniDB episode in the aired order, and does it stand alone there". It reads the index only and returns a `Resolution`: a state (`mapped`, `default`, `absent`, or `unknown` when no segment covers the episode), the confidence of the segment it rests on (the weakest when several agree), the sources, and a shape:

| Shape | Meaning |
|---|---|
| `one_to_one` | Exactly one provider episode, or one movie, and no other AniDB episode shares it. Only then is `Series` set |
| `one_to_many` | The AniDB episode spans several provider episodes |
| `many_to_one` | It is part of one provider episode or movie. The other parts are found with `FromProvider` (or `FromEntry` for a movie), so parts that belong to **another anime** count |
| `ambiguous` | The segments name different places, or more than one movie |
| `none` | No aired episode to name: absent, unknown, or placed only in an absolute or entry numbering |

It never picks between two places. `Index.TMDBSeries(aid)` returns the TMDB series an anime's links name, which is what show ID mode `tmdb` writes. Tests: `TestResolveEpisode` (16 cases over a synthetic index), `TestTMDBSeries`.

### `SeriesPlacements`: the AniDB anime of a provider series (added 2026-12-03)

`Index.SeriesPlacements(provider, externalID)` (`series.go`) lists, for one series, where each AniDB anime's episodes of each kind sit: in an aired season, or in the absolute order, with the number of AniDB episodes placed (a floor when a segment is open) and the weakest confidence. Absent segments are left out. It answers "which anime make up season 2 of this TVDB series" and lists every anime a season holds; `internal/app` (`SeriesOfTVDB`, `Resolve`) decides what a request for a season means. Test: `TestSeriesPlacements`.

## Known gaps

- No default is emitted for AniDB specials without a row. Consumers such as HAMA assume "special N is S00EN"; Animap does emit such defaults, so they appear when Animap is merged.
- TMDB TV placements are mostly copies of the TVDB ones and are marked `default`. Nothing checks them against TMDB.
- Reading several `tmdbid`/`imdbid` values by position is a convention, not something the file states. It conflicts with Animap, which lists every TMDB record of a work for every run, and Animap wins: such an episode names several movies, and `ResolveEpisode` answers `ambiguous` (Kizumonogatari).
- Animap's absence of a TMDB movie (a run without `tmdb_movies`) is not turned into an absent segment; only TheTVDB gets the reading rule.
- `<before>` (where a special sits in watch order) is not read.
- Anime-Lists has no episode counts, so its defaults are open ended; the tail rule above needs `Last` from Animap.
- Derived absolute numbers count provider episodes per season from mapped segments only. A season with unmapped episodes, a gap in season numbers, or a series spread over several AniDB entries with unknown lengths yields no answer. Franchise-wide numbering across separate series (Boruto 1 as 721) is not attempted.
- `FromProvider` reports each matching segment separately. Two rows of one anime that reach the same provider episode from different AniDB kinds are two matches, not one.
- Stepped rows are not split by `Merge` or by overrides.
- MAL entry segments are copied from the AniList entry when it has exactly one MAL ID; entries with several MAL IDs get links only.
- AOD, Fribb, AniBridge and ani.zip have no parser here yet. `Merge` already ranks them by name.
- `pin` overrides, shadow hashes and review states belong to the storage layer and are not modelled.
- `TgtEnd=0` means open, so a closed run ending at provider episode 0 cannot be told from an open one; the source range bounds it in practice.

## Tests

- `testdata/anime-lists.xml` and `testdata/animap.json` are hand-written fixtures in the two formats, with deliberately broken rows.
- `real_test.go` runs when `local/anime-list-master.xml` and `local/animap.json` exist at the repository root, or in the directory named by `KURA_LOCAL_DATA`. It logs counts, warnings, timings and ten conflicts, and checks real lookups and the round-trip property.
- `go test -fuzz FuzzParseAnimeLists` and `-fuzz FuzzParseAnimap` parse arbitrary bytes, then merge, index and resolve whatever parsed.
- `TestParseAnimapReadingRule` covers the reading rule for unnamed episodes; `TestMergeAnimapAbsences` how those absences meet Anime-Lists' placements; `TestMergeAuthority` the default table and the strength order.
