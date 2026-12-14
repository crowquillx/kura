# 0004. Own deterministic release-name parser

Date: 2026-11-30. Status: Accepted.

## Context

The only maintained Go parser for anime release names is GPL-3.0, which Kura cannot import (ADR 0009). The dormant MPL-2.0 ports share the failures of the parser they were ported from: ranges with a tilde, four-digit ranges, Japanese episode markers. General torrent-title parsers drop the fields anime needs most: version, CRC and episode type. Regex lists built for a TVDB-first world bake into each pattern an assumption about whether a number is absolute. (`research/mappings-and-parsing.md`, sections 5.3 to 5.5)

The specification forbids a language model as a run-time dependency for parsing.

## Decision

Kura has its own parser, `internal/parse`:

- Tokenize, classify tokens with keyword tables, then apply a fixed, ordered list of named rules.
- Every claimed token is recorded with its class, byte span and rule name.
- **No number semantics.** The parser reports a number as written, with its marker and digit width, and whether a season marker was present. A resolver that knows the anime and the mappings decides what it means.
- File name and parent folders are parsed separately; the file wins; fields filled from a folder are listed.
- Competing readings are kept as ambiguities.
- No network, no model, no randomness. The same input always gives the same output.
- A golden corpus and a fuzz test guard it.

Ideas from other parsers and their test data inform corpus cases. No code is copied or ported.

## Consequences

- Kura maintains a parser. The corpus (346 cases on 2026-11-30) is the regression suite; every fix adds a case.
- Results are explainable: a field's value can be traced to a rule.
- Coverage of unusual naming grows only as cases are found. Unknown tokens are kept, not dropped.
- Deciding absolute versus seasonal moves to identification, where there is context to decide it and to notice a conflict.
