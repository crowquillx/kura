/**
 * Identification facts in words: the tier, the confidence, the kind and
 * origin of a piece of evidence, and how a reading was reached. The raw
 * codes stay available beside these; this module only says them plainly.
 * Sources: internal/domain (tiers), internal/identify (evidence kinds,
 * provenance prefixes, reading methods).
 */
import { humanize } from "./format";

const KIND_WORDS: Record<string, string> = { R: "regular", S: "special", C: "opening or ending", T: "trailer", P: "parody", O: "other" };

export const TIER_WORDS: Record<string, { short: string; text: string }> = {
  verified: {
    short: "Verified by an AniDB file record",
    text: "An AniDB file record matched the exact size and an ED2K hash that an external index supplied. Kura did not read the file.",
  },
  matched: {
    short: "Matched by two independent facts",
    text: "At least two independent facts, such as the exact size and a checksum in the name, point at the same AniDB file or episode.",
  },
  inferred: {
    short: "Inferred from names and mappings",
    text: "Read from ID tags, a clean title and episode number, or the mapping datasets. No file record confirms it.",
  },
  weak: {
    short: "A guess",
    text: "Too little points one way. Kura never applies a guess by itself; a person decides.",
  },
};

export function tierShort(tier: string): string {
  return TIER_WORDS[tier]?.short ?? humanize(tier);
}

/** 0.87 → "87 % sure". */
export function confidenceText(c: number): string {
  if (!Number.isFinite(c)) return "certainty unknown";
  const pct = Math.round(Math.max(0, Math.min(1, c)) * 100);
  return `${pct} % sure`;
}

/** "Inferred from names and mappings — 87 % sure". A person's decision says so instead of a percentage. */
export function identificationSentence(ident: { tier: string; confidence: number; manual?: boolean }): string {
  if (ident.manual) return "Decided by a person";
  return `${tierShort(ident.tier)} — ${confidenceText(ident.confidence)}`;
}

/** The kinds of evidence (internal/identify). */
export const EVIDENCE_KIND_NAMES: Record<string, string> = {
  id_tag: "ID tag in a name",
  library_numbering: "Library link's episode number",
  library_absolute: "Library link's absolute number",
  release_numbering: "Release name's episode number",
  title_match: "Title match",
  release_tags: "Release tags",
  match_rule: "Match rule",
  anidb_file: "AniDB file record",
  size_plausibility: "File size check",
  search_context: "The search that found it",
  manifest_match: "Catalogue file list",
  grab_coverage: "The episode the download was grabbed for",
  folder_consensus: "Release-folder consensus",
  manual: "A person's decision",
};

export function evidenceKindName(kind: string): string {
  return EVIDENCE_KIND_NAMES[kind] ?? humanize(kind);
}

/** The prefix of an evidence provenance ("link:…", "release:…"). */
export const ORIGIN_NAMES: Record<string, string> = {
  link: "Library link",
  release: "Release name",
  name: "Name",
  folder: "Release folder",
  candidates: "Title candidates",
  search: "Search",
  size: "File size",
  user: "A person",
  manifest: "Catalogue",
  manifest_name: "Catalogue's name for this file size",
  acquisition: "The download",
  context: "Search",
  anidb: "AniDB",
};

export function originName(origin: string): string {
  return ORIGIN_NAMES[origin] ?? humanize(origin);
}

/** How a reading of a number was reached. */
export function viaText(via: string): string {
  return via
    .split("+")
    .map((v) => {
      if (v.startsWith("anidb_kind_")) return `as an AniDB ${KIND_WORDS[v.slice("anidb_kind_".length)] ?? v.slice("anidb_kind_".length)} episode`;
      switch (v) {
        case "provider_season_episode":
          return "season and episode through the mapping data";
        case "provider_absolute":
          return "absolute number through the mapping data";
        case "anidb_relative":
          return "as AniDB's own episode number";
        case "anidb_regular_of_non_tv":
          return "as a regular episode of a film or OVA";
        case "union_of_links":
          return "the episodes of every library link together";
        case "anidb_file_record":
          return "AniDB's file record";
        case "grab_coverage":
          return "the one episode the download was grabbed for";
        default:
          return v.replace(/_/g, " ");
      }
    })
    .join(" + ");
}

/** What an identification status and an asset state mean, for the badges beside a file. */
export const STATUS_HELP: Record<string, string> = {
  auto: "Identified automatically from names and mappings.",
  review: "Waits for a person in Review.",
  confirmed: "Confirmed by a person.",
  rejected: "A person said this file is none of the candidates.",
  ignored: "A person said Kura should leave this file alone.",
  missing: "The file was not found at its place on reachable storage.",
  mount_unavailable: "The storage this file lives on is not reachable right now. This says nothing about the file itself.",
  retired: "No longer used: replaced by another file or removed.",
};
