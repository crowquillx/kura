# internal/parse

A deterministic parser for anime release names. No network, no model, no
randomness: the same input always gives the same `Result`, and no input makes
it panic (`FuzzParse`).

```go
r := parse.Parse("[SubsPlease] Sousou no Frieren - 03 (1080p) [8C5B2A1F].mkv")
p := parse.ParsePath("Naruto (2002) [tvdbid-78857]/Season 01/Naruto (2002) - S01E03 - 003 - ... .mkv")
k := parse.NormalizeTitle("Re:ZERO -Starting Life in Another World-")
```

## Design

1. **Tokenize** (`tokenize.go`). The name is cut into words and top-level
   bracket groups (`[] () {} 【】 「」 『』`). Each token keeps its byte span and
   the delimiter text before it, so rules can tell ` - 03` from `-03`. Dots
   that belong to a value stay inside the token (`5.1`, `11.5`, `AAC2.0`,
   `H.264`, `v2.5`). Full-width characters are folded for matching only.
2. **Classify** (`keywords.go`). Keyword tables map tokens to a class and a
   value. A keyword is *strong* (applies anywhere), *weak* (also an ordinary
   word: applies in brackets, in the technical tail, or at the end of a
   title) or *context-only* (brackets and technical tail only, such as `TV`,
   `END`, `CR`).
3. **Rules** (`rules.go`). A fixed, ordered list of named rules claims tokens.
   Every claim is recorded in `Result.Tokens` with its class, span and rule
   name, so a UI can show why a field has its value.
4. **No number semantics.** An episode is reported as written: number or
   range, marker (`none`, `E`, `SxxEyy`, `EP`, `#`, `第…話`, `dash`, `of`),
   digit width and fraction. `HasSeason` says whether a season marker was
   present. Deciding absolute versus seasonal is the resolver's job.
5. **Paths** (`path.go`). `ParsePath` parses the file name and up to three
   parent folders separately. The file wins; a folder fills only empty fields
   and each such field is listed in `FromFolder`. Episodes, version, CRC and
   flags never come from a folder. Pass library-relative paths.
6. **Ambiguity.** When two readings compete, the better one is kept and the
   other is described in `Ambiguities` (`"field: kept | alternative"`).

## Rule order

The order is the `rules` table in `rules.go`. Earlier rules win.

| Rule | Reads |
|---|---|
| `extension` | file extension |
| `site_banner`, `tracker_tag` | site junk around a name, blanked before tokenizing and kept as `info` tokens: a leading `www.host - `, `[www.host]`, `[host.tld]` or `【… host …】`; a trailing `[rartv]`, `[eztv re]`, `[TGx]`, `[host.tld]` or bare `www.host` (`junk.go`) |
| `obfuscated` | usenet-style scrambled names |
| `compound` | multi-word keywords: `Dual Audio`, `WEB-DL`, `DTS-HD MA` |
| `id_tag` | `[tvdbid-1]`, `{anidb-1}`, `[Shoko Series=1]`, other `{…}` tags |
| `checksum` | eight hex digits alone in `[]` or `()` |
| `group_leading` | `[Group]` at the start |
| `season_tv_n` | Russian pack tag `[TB-1]` |
| `episode_count` | a stated number of episodes: `全10集`, `10集全`, `10 Episodes`, `10 eps` (`StatedEpisodes`); never a range |
| `keyword` | resolution, source, service, codecs, audio, languages, flags |
| `episode_sxxeyy` | `S01E03`, `S01E01-E02`, lone `S2`, `S01-S03` |
| `episode_kind` | `NCOP1`, `SP1`, `OVA 2`, kinds inside brackets |
| `episode_dash` | ` - 03`, ` - 03v2`, ` - 11.5`, ` - 01 ~ 16` |
| `episode_marker` | `E03`, `EP03`, `Episode 3`, `#03`, `第05話` in free text |
| `episode_marker_bracket` | the same inside brackets: `[Episode 83]` |
| `kind_weak` | `Movie 3`, ` - Menu`, ` - ED` |
| `season_word` | `Season 2`, `2nd Season`, `Part 2`, `Cour 2`, `Vol.1` |
| `bracket_number` | `(2002)`, `[720]`, `[01]`, `(01-12)`, `(027)`, `[07 of 25]` |
| `year` | free-standing year after the title |
| `episode_bare` | unmarked number after the title: `Title 001`, `Naruto.103.v4` |
| `episode_leading` | names that start with the number: `052.mkv`, `01 - Pilot.mkv` |
| `group_trailing` | `x264-JySzE`, `[x264]-JySzE` |
| `keyword_weak` | weak keywords, now that the episode and tail are known |
| `title` | title, alternates, native title, episode title, Roman-numeral hint |
| `unknown` | everything left |
| `language_roles` | last: decides for every language tag whether it is audio or subtitles (`AudioLanguages`, `SubtitleLanguages`, `OriginalAudio`). It reads only tokens the earlier rules classified, never a title or leading-group word. The rules are in `langs.go` and in [docs/quality.md](../../docs/quality.md#languages-a-name-states) |

A rule that finds a second episode numbering after the first adds it to
`AltEpisodes` instead of replacing the first. `episode_dash` also takes a
dashed number of two or more digits that sits right before a dashed
`SxxEyy` as an alternate (`Title - 049 - S02E24`), so it does not end up in
the title; `Title - 2 - S01E05` keeps its `2` in the title.

`ParsePath` also corrects one reading of `Parse`: a file name with no title
of its own (`[Group] S1 - 01 - Name.mkv`) has its leading bracket read as the
title (`title_leading_bracket`). When a parent folder names the same bracket
as its release group (`[Group] Title (Complete)/…`), it is the group, and
the folder's title is the file's.

Two facts about the whole name are set outside the rule table. `Script` names
the first script other than Latin, kana and Han that the name has a word of
three letters in (`cyrillic`, `arabic`, `hangul`, `thai`, `hebrew`,
`devanagari`). `Result.SceneStyle()` is true when the first thing in the name
is not a bracketed release group: `Title.S01.1080p.WEB-DL-GROUP`, as against
`[Group] Title - 01`.

## Adding a rule

1. Write `func (p *parser) ruleName()` in `rules.go`. Read `p.toks`; claim
   tokens with `p.mark` or `p.claimSpan`, giving the rule name; set fields
   through `p.set`, `p.setStr` or `p.setInt` so conflicts become ambiguities.
2. Insert it in the `rules` table at the position its evidence deserves, and
   add a row to the table above.
3. Add corpus cases for what it reads and for the nearest thing it must not
   read. Run the tests and the fuzzer.

A new keyword needs only a line in `keywords.go`. Choose the weakest level
that still works: a word that can appear in a title must not be strong.

## Corpus

`testdata/corpus.json` is an array of `{"input", "path", "want"}`. `want`
names only the fields the case asserts, by their JSON names; objects are
compared on the keys given, and `null`, `[]` and `{}` are equal. Set
`"path": true` to parse with `ParsePath`. Keep one case per line.

```
nix shell nixpkgs#go -c go test ./internal/parse/...
nix shell nixpkgs#go -c go test -run XXX -fuzz FuzzParse -fuzztime 30s ./internal/parse/
KURA_PARSE_DUMP=names.txt nix shell nixpkgs#go -c go test -v -run TestDump ./internal/parse/
KURA_PARSE_LOCAL=local/links.tsv nix shell nixpkgs#go -c go test -v -run TestLocal ./internal/parse/
```

`TestDump` prints the parse of each line of a file. `TestLocal` runs a
private tab-separated file of link and target paths and prints statistics.
Both are skipped unless their variable is set.
