# 0021. Stored parses and evidence are compact, and bulk runs cap per-file events

Date: 2026-12-01. Status: Accepted. Implemented in `internal/parse` (`Result.Compact`, `Expand`), `internal/importer` (`compactProvenance`, `ExpandProvenance`, `SettingEventCap`); migrations `0014` and `0015`. Measurements in [testing.md](../testing.md#store-size-and-route-timings).

## Context

The synthetic library of 1,000 anime, 25,000 episodes and 50,000 files produced a database of 269 MB: 5.4 KB per file. By table: evidence 79 MB, the parse of each file's release name 67 MB, the parse of each library link 67 MB, events 26 MB, identifications 13 MB. Three things made most of it:

1. A parse result was stored as the full rendering of a struct of about sixty fields, nearly all empty for any one name, together with the name itself, which the row holds in its own column.
2. Each of the six evidence rows of an identification repeated the link path or the release name it came from.
3. A first import wrote two events per file (found, identified), each with the file's path or its episodes.

## Decision

- **A stored parse leaves out what is empty and what the row already holds.** `Compact` drops zero-valued fields and the raw name when it equals the row's path; `Expand` gives back the same result. Rows stored in full before the change read the same. The API renders parses by parsing the name again, as before, so no response changed.
- **An identification stores its origins once** (`identifications.origins`), and an evidence row refers to one by index. The reference is expanded where evidence is shown. Rows written before hold the full text and an empty list.
- **A scan or a re-identification writes at most `import.events_per_run` (500) events of one per-file kind** (`asset.discovered`, and `identification.decided` for decisions Kura made itself) and ends with one `scan.events_capped` event that counts the rest. A decision by a person and a file sent to review are always logged. 0 writes every event.
- **Indexes follow `EXPLAIN QUERY PLAN`**, not intuition: the index on current identifications by status now carries reason and tier, and published links are indexed by target.

## Consequences

- 154 MB for the same library: 3.1 KB per file, 43% less. A first import is about 10% faster and a scan that changes nothing three times faster, because a parse is rendered only when a row is written.
- Nothing a person can ask "why" about is lost: the evidence, its origins, the parse and the times a file was first seen and decided are in the tables. What is lost is the per-file line in the event log for the files of a bulk run beyond the cap, and with it a webhook or a stream client's view of each of them.
- A provenance is no longer readable in the evidence table alone; it needs the identification's `origins`. `importer.ExpandProvenance` is the one place that joins them.
- The unit separator (0x1F) marks a reference. A real path that contains it is stored in full.
