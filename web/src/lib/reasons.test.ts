import { describe, expect, it } from "vitest";
import { ASSIGNMENT_REASONS, IDENTIFICATION_REASONS, knownReasonCodes, OUTCOME_REASONS, reasonInfo, reasonLabel, RESOLUTION_REASONS, REJECTION_REASONS, STUCK_REASONS } from "./reasons";
import { confidenceText, identificationSentence, viaText } from "./identification";

// Copied from the Go side. A code added there and not here fails this test
// only when it is added to these lists too; they are the inventory of
// 2026-12-03 (internal/identify, internal/indexer, internal/acquire,
// internal/quality, internal/api/queue.go).
const IDENT = ["positional_conflict", "ambiguous_anime", "ambiguous_episode", "no_anime_candidate", "no_episode_number", "unmapped_numbering", "special_kind", "below_threshold", "rule_ignore", "implausible_range", "unknown_anime", "anidb_disagrees", "source_link_conflict", "folder_consensus", "reopened", "manual_rejected", "manual_ignored"];
const RESOLUTION = ["batch_without_numbers", "batch_of_unknown_length", "season_batch_unmapped", "year_mismatch", "episode_count_mismatch", "likely_other_work", "batch_unvouched", "seadex_file_list", "seadex_file_count"];
const REJECTION = ["quality_not_allowed", "format_timeout", "format_rejected", "format_score_too_low", "source_not_allowed", "resolution_too_low", "resolution_too_high", "group_rejected", "codec_rejected", "blocklisted", "not_grabbable", "off_target", "no_coverage", "not_seadex", "dual_audio_unwanted", "dual_audio_missing", "audio_language_missing", "subtitle_language_missing", "subtitle_format_not_ass", "foreign_release", "signs_only", "size_too_small", "size_too_large"];
const STUCK = ["not_cached", "backend_auth", "mount_unavailable", "file_missing", "failed", "slow_search", "no_progress", "waiting_for_files"];
// internal/acquire/outcome.go OutcomeObfuscated, nzb.go CauseObfuscatedPack and CauseLastResort (2026-12-03).
const OUTCOME = ["obfuscated_pack", "obfuscated_last_resort"];
// internal/api/assignment.go, the suggestion's reason (2026-12-03).
const ASSIGNMENT = ["no_open_files", "no_open_episodes", "counts_differ"];

describe("reasons", () => {
  it.each([
    ["identification", IDENT, IDENTIFICATION_REASONS],
    ["resolution", RESOLUTION, RESOLUTION_REASONS],
    ["rejection", REJECTION, REJECTION_REASONS],
    ["stuck", STUCK, STUCK_REASONS],
    ["outcome", OUTCOME, OUTCOME_REASONS],
    ["assignment", ASSIGNMENT, ASSIGNMENT_REASONS],
  ] as const)("every %s code has a label and a sentence", (_, codes, table) => {
    for (const code of codes) {
      const info = table[code];
      expect(info, code).toBeDefined();
      expect(info?.label.length, code).toBeGreaterThan(2);
      expect(info?.text, code).toMatch(/\.$/);
      expect(info?.label, code).not.toContain("_");
    }
  });

  it("names the attribute of an unconfirmed requirement", () => {
    expect(reasonLabel("unconfirmed_subtitle_language")).toBe("Subtitle language not confirmed");
    expect(reasonInfo("unconfirmed_source").text).toMatch(/never meets a requirement/);
  });

  it("humanises a code it does not know, with no sentence", () => {
    expect(reasonInfo("brand_new_code")).toEqual({ label: "Brand new code", text: "" });
  });

  it("prefers the family asked for", () => {
    expect(reasonLabel("blocklisted", "flag")).toBe("Blocklisted");
    expect(reasonLabel("off_target", "flag")).toBe("Off target");
    expect(reasonLabel("off_target", "rejection")).toBe("Another anime");
  });

  it("says in words why a usenet pack was passed over or taken as a last resort", () => {
    expect(reasonLabel("obfuscated_pack")).toBe("Scrambled file names");
    expect(reasonInfo("obfuscated_pack", "outcome").text).toMatch(/could not tell which file is which episode/);
    expect(reasonLabel("obfuscated_last_resort", "outcome")).toBe("Last resort");
    expect(reasonInfo("obfuscated_last_resort").text).toMatch(/Review/);
  });

  it("lists every known code once per family", () => {
    expect(knownReasonCodes()).toContain("positional_conflict");
    expect(knownReasonCodes()).toContain("waiting_for_files");
  });
});

describe("identification in words", () => {
  it("says the tier and the confidence", () => {
    expect(identificationSentence({ tier: "inferred", confidence: 0.87 })).toBe("Inferred from names and mappings — 87 % sure");
    expect(identificationSentence({ tier: "weak", confidence: 0.2, manual: true })).toBe("Decided by a person");
    expect(confidenceText(1.4)).toBe("100 % sure");
  });

  it("says how a reading was reached", () => {
    expect(viaText("provider_season_episode+anidb_relative")).toBe("season and episode through the mapping data + as AniDB's own episode number");
    expect(viaText("anidb_kind_S")).toBe("as an AniDB special episode");
    expect(viaText("something_new")).toBe("something new");
  });
});
