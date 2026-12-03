/**
 * Terms Kura uses that a person may not know, each in one or two
 * sentences. `ui/Term` shows them where they appear.
 */
export const GLOSSARY = {
  presentation: "One way of laying out the library for a media server: Kura's own folder of links, in franchise mode (one show per franchise, a season per AniDB anime) or AniDB mode (one show per AniDB anime).",
  provisional: "An anime Kura created from a release title it could not tie to any anime in the mapping datasets. Bind it to the real anime once the datasets know it.",
  reference_library: "A library Kura only lists and never changes, such as an older collection. Kura uses it to know what you already own.",
  ownership_conflict: "An anime that Kura's library and a reference library both hold, itself or through its franchise.",
  link_findings: "Library links that point at a file under another episode than the one the file is. Kura reports them; it never changes a link outside its own library.",
  anidb_numbering: "Episode numbers as AniDB counts them: per AniDB anime, starting at 1, with specials, openings and endings counted apart. A later season is usually its own AniDB anime, starting at 1 again.",
  acquisition: "One download Kura asked for: the release it chose, the client fetching it, and the files it brought into the library.",
  tier: "How strongly an identification is backed: verified (an AniDB file record), matched (two independent facts), inferred (names and mappings) or weak (a guess).",
  cutoff: "The quality at which a quality profile stops looking for upgrades. A file that meets the cutoff is good enough.",
  seadex: "A community list of the best release of each anime. Kura reads it to prefer those releases; a profile can also take nothing else.",
  confidence: "How sure Kura is of an identification or a search result, from 0 to 100 %. Below a threshold, Kura waits for a person.",
  provenance: "Where a value came from: confirmed by a file record, declared by an indexer, parsed from the name, or only inferred. A guessed value never meets a requirement.",
  monitor: "Kura's watch on an anime: which episodes it wants and the quality profile it judges releases by.",
  blocklist: "Releases Kura will not take again, for example after a debrid service had no copy ready.",
  batch: "One release that holds many episodes, often a whole season.",
} as const;

export type GlossaryTerm = keyof typeof GLOSSARY;

/** How a term is written when it heads a definition. */
export const GLOSSARY_TITLES: Record<GlossaryTerm, string> = {
  presentation: "Presentation",
  provisional: "Provisional anime",
  reference_library: "Reference library",
  ownership_conflict: "Ownership conflict",
  link_findings: "Link findings",
  anidb_numbering: "AniDB numbering",
  acquisition: "Acquisition",
  tier: "Tier",
  cutoff: "Cutoff",
  seadex: "SeaDex",
  confidence: "Confidence",
  provenance: "Provenance",
  monitor: "Monitor",
  blocklist: "Blocklist",
  batch: "Batch",
};
