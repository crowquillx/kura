/**
 * Every reason code the API can return, as a short label and one sentence
 * for a person. The codes are read from the Go side: identification and
 * review reasons (internal/identify, internal/importer), how a search
 * result was placed on episodes (internal/indexer/resolve.go,
 * internal/acquire/seadex_overlay.go), profile rejections
 * (internal/quality), search flags (internal/acquire/search.go), indexer
 * failures (internal/indexer/client.go), why an acquisition is stuck
 * (internal/api/queue.go) and what became of a candidate release
 * (internal/acquire/outcome.go, nzb.go), and why no pairing of an
 * acquisition's files is suggested (internal/api/assignment.go). A code missing here is shown humanised, never
 * hidden.
 */
import { humanize } from "./format";

export interface ReasonInfo {
  /** A few words, for a chip or a badge. */
  label: string;
  /** One sentence: what happened and, where it helps, what settles it. Empty when unknown. */
  text: string;
}

export type ReasonFamily = "identification" | "resolution" | "rejection" | "flag" | "stuck" | "indexer" | "blocklist" | "outcome" | "assignment";

/** Why a file is identified the way it is, or why it waits in Review. */
export const IDENTIFICATION_REASONS: Record<string, ReasonInfo> = {
  positional_conflict: {
    label: "Names disagree",
    text: "Two names of this file, such as the release name and a library link, point at different real episodes. Kura never picks between two real episodes by itself.",
  },
  ambiguous_anime: {
    label: "Which anime?",
    text: "The name fits more than one anime, and nothing in the names decides between them.",
  },
  ambiguous_episode: {
    label: "Which episode?",
    text: "The number can be read as more than one episode of this anime, for example as an absolute number or as a number within a season.",
  },
  no_anime_candidate: {
    label: "No anime found",
    text: "No ID tag, match rule or known title in the names points at an anime.",
  },
  no_episode_number: {
    label: "No episode number",
    text: "The anime is known, but no name carries a number Kura can use.",
  },
  unmapped_numbering: {
    label: "Number not in AniDB",
    text: "The numbers were read, but the mapping data leads them to no real AniDB episode. The episode may be newer than the datasets, or numbered another way.",
  },
  special_kind: {
    label: "Special or extra?",
    text: "The name looks like an opening, ending, special or OVA, but its number would land on a regular episode.",
  },
  below_threshold: {
    label: "Not sure enough",
    text: "The evidence points one way, but it is too weak for Kura to apply it by itself.",
  },
  rule_ignore: {
    label: "Ignored by a rule",
    text: "A match rule says to ignore files like this one.",
  },
  implausible_range: {
    label: "Too small for its episodes",
    text: "The file is too small to hold every episode its name claims.",
  },
  unknown_anime: {
    label: "Unknown title",
    text: "The release names a title that no anime in the mapping datasets carries. A newer dataset, or choosing the anime by hand, settles it.",
  },
  anidb_disagrees: {
    label: "AniDB disagrees",
    text: "The names say one thing and AniDB's file record another. The candidates are the two readings.",
  },
  source_link_conflict: {
    label: "Library link disagrees",
    text: "Which episode the file is, is settled; at least one library link points at it under another episode. That link is listed under link findings.",
  },
  folder_consensus: {
    label: "Release-folder consensus",
    text: "Identified by its own name: the other files of its release folder were identified under the same reading of their numbers, and its one library link disagrees. That link is listed under link findings.",
  },
  reopened: {
    label: "Decision taken back",
    text: "A person took back a decision on this file. The names would settle it by themselves, so it is held for a person instead of being applied again at once.",
  },
  manual_rejected: { label: "Rejected by a person", text: "A person said this file is none of the candidates." },
  manual_ignored: { label: "Ignored by a person", text: "A person said Kura should leave this file alone." },
  manual: { label: "Decided by a person", text: "A person chose the episode for this file." },
};

/** How a search result was placed on AniDB episodes, when its title did not name them plainly. */
export const RESOLUTION_REASONS: Record<string, ReasonInfo> = {
  batch_without_numbers: {
    label: "Batch, episodes assumed",
    text: "The title names no episode, so it is taken to hold every regular episode.",
  },
  batch_of_unknown_length: {
    label: "Batch of unknown length",
    text: "It looks like a batch, but the number of episodes the anime has is not known, so which episodes it holds is a guess.",
  },
  season_batch_unmapped: {
    label: "Season not mapped",
    text: "The title names a season, and the mapping data ties that season to no AniDB anime.",
  },
  year_mismatch: {
    label: "Different year",
    text: "The title names no episode and carries a year that is not this anime's, so it is probably another work.",
  },
  episode_count_mismatch: {
    label: "Wrong episode count",
    text: "The title states a number of episodes this anime does not have.",
  },
  likely_other_work: {
    label: "Probably another work",
    text: "A 2160p, HDR or Atmos web release of an anime from before 2015, or a stated episode count whose size per episode fits no episode. Kura does not grab it by itself.",
  },
  batch_unvouched: {
    label: "Unvouched web batch",
    text: "Taken to be the whole run only because of its title, and no batch marker, known group or SeaDex pick vouches for it. Kura does not grab it by itself.",
  },
  seadex_file_list: {
    label: "From SeaDex's file list",
    text: "SeaDex's record of this torrent lists its files, and their names give the episodes.",
  },
  seadex_file_count: {
    label: "From SeaDex's file count",
    text: "SeaDex's record holds one video file per regular episode, so it is taken to be the whole run.",
  },
};

/** Why a quality profile turned a release down. The detail of each rejection says what was seen. */
export const REJECTION_REASONS: Record<string, ReasonInfo> = {
  quality_not_allowed: { label: "Quality not allowed", text: "The profile, synced from Sonarr, does not allow this combination of source and resolution." },
  format_timeout: { label: "Format check timed out", text: "A pattern of a custom format took too long on this title, so the format could not be checked." },
  format_rejected: { label: "Custom format rejects it", text: "A custom format with a negative score matches, and it pulls the format score below the profile's minimum." },
  format_score_too_low: { label: "Format score too low", text: "The custom formats that match add up to less than the profile's minimum." },
  source_not_allowed: { label: "Source not allowed", text: "The source, such as web, TV or Blu-ray, is not in the profile's list." },
  resolution_too_low: { label: "Resolution too low", text: "The resolution is below the profile's minimum." },
  resolution_too_high: { label: "Resolution too high", text: "The resolution is above the profile's maximum." },
  group_rejected: { label: "Group rejected", text: "The release group is on the profile's rejected list." },
  codec_rejected: { label: "Codec rejected", text: "The video codec is one the profile rejects." },
  blocklisted: { label: "Blocklisted", text: "This release is on the blocklist, so Kura does not take it again." },
  not_grabbable: { label: "Not taken automatically", text: "Kura would not take this release by itself; the detail says why. A person can still grab it here unless it is already in the library." },
  off_target: { label: "Another anime", text: "The release resolves to another anime than the one searched." },
  no_coverage: { label: "No episode", text: "The release resolves to no episode, so there is nothing to put in the library." },
  not_seadex: { label: "Not a SeaDex pick", text: "SeaDex lists this anime, and the profile takes only SeaDex's picks." },
  dual_audio_unwanted: { label: "Dual audio not wanted", text: "The release has two audio languages, and the profile does not want that." },
  dual_audio_missing: { label: "Dual audio missing", text: "The profile requires two audio languages, and the release has one." },
  audio_language_missing: { label: "Audio language missing", text: "The release does not have the audio language the profile requires." },
  subtitle_language_missing: { label: "Subtitles missing", text: "The release does not have the subtitle language the profile requires." },
  subtitle_format_not_ass: { label: "Not ASS subtitles", text: "The profile requires styled ASS subtitles, and this release has another format." },
  foreign_release: {
    label: "Made for another language",
    text: "The name is written in another script, which marks a release made for another language, and it does not state both the audio and the subtitle language the profile needs.",
  },
  signs_only: { label: "Signs and songs only", text: "The subtitles translate signs and songs only, not the dialogue." },
  size_too_small: { label: "Too small", text: "The release is smaller than the profile's minimum size." },
  size_too_large: { label: "Too large", text: "The release is larger than the profile's maximum size." },
};

const ATTR_WORDS: Record<string, string> = {
  source: "Source",
  resolution: "Resolution",
  audio_language: "Audio language",
  dual_audio: "Dual audio",
  subtitle_language: "Subtitle language",
  subtitle_format: "Subtitle format",
};

/** The marks on a search result. */
export const FLAG_REASONS: Record<string, ReasonInfo> = {
  seadex_best: { label: "SeaDex best", text: "SeaDex's best pick for this anime." },
  seadex_alt: { label: "SeaDex alternative", text: "One of SeaDex's alternative picks for this anime." },
  blocklisted: REJECTION_REASONS.blocklisted as ReasonInfo,
  in_library: { label: "Already have", text: "The library already holds this release. It cannot be grabbed again." },
  in_flight: { label: "In flight", text: "An acquisition of this release is under way. It cannot be grabbed twice." },
  low_confidence: { label: "Low confidence", text: "Which episodes it holds is a guess, below the confidence at which Kura grabs by itself. A person can grab it here." },
  likely_other_work: {
    label: "Other work?",
    text: "Probably another work of the same name, or a web batch nothing vouches for. Kura does not grab it by itself.",
  },
  no_payload: { label: "No download", text: "The indexer gave no magnet, hash or download address, so there is nothing to grab." },
  owned_elsewhere: { label: "Owned elsewhere", text: "A reference library already holds this anime, itself or through its franchise." },
  chosen: { label: "Plan's choice", text: "The release an automatic search would take." },
  off_target: { label: "Off target", text: "It resolves to another anime than the one searched." },
  coverage_assumed: { label: "Episodes assumed", text: "The title names no episode, so every regular episode is assumed to be in it." },
};

/** Why an acquisition in the queue is not moving. */
export const STUCK_REASONS: Record<string, ReasonInfo> = {
  not_cached: { label: "Not cached", text: "The debrid service does not have this release ready. Kura tries the next release it found." },
  backend_auth: {
    label: "Download client refused",
    text: "The download client refused Kura's credentials. Check the backend's settings; Kura carries on when it answers again.",
  },
  mount_unavailable: {
    label: "Storage unreachable",
    text: "The storage this file lives on is not reachable right now. This says nothing about the file itself.",
  },
  file_missing: { label: "File missing", text: "A file was missing once on reachable storage. Kura checks again before it gives up on it." },
  failed: { label: "Failed", text: "Kura gave up on this one. Retry tries the releases again; Remove takes it out of the library." },
  slow_search: { label: "Slow search", text: "Kura has been looking for a release to use for over an hour." },
  no_progress: { label: "No progress", text: "The download client has shown no progress for over an hour. It may have no source for this release." },
  waiting_for_files: { label: "Waiting for files", text: "The download client says it is done, but the files have not appeared on the storage yet." },
};

/** Why an indexer request failed. */
export const INDEXER_REASONS: Record<string, ReasonInfo> = {
  auth: { label: "Key refused", text: "The indexer refused the API key, or the account is suspended." },
  bad_response: { label: "Unreadable answer", text: "The indexer answered with something Kura could not read." },
  blocked_address: { label: "Address not allowed", text: "Kura's outbound rule refused the indexer's address." },
  indexer_error: { label: "Indexer error", text: "The indexer answered with an error of its own." },
  rate_limited: { label: "Rate limited", text: "The indexer asked Kura to slow down. Kura asks again later." },
  unavailable: { label: "Did not answer", text: "The request did not complete: the indexer is down, slow or unreachable." },
};

/** Why a release is on the blocklist (internal/acquire: advance.go, remove.go). */
export const BLOCKLIST_REASONS: Record<string, ReasonInfo> = {
  manual: { label: "Blocked by a person", text: "A person put this release on the blocklist. It stays until someone removes it." },
  not_cached: { label: "Not cached", text: "The debrid service had no copy ready. Kura leaves it for a while and tries others." },
  refused_by_backend: { label: "Refused by the client", text: "The download client would not take this release." },
  backend_failed: { label: "Download failed", text: "The download client reported that the job failed." },
  no_media_files: { label: "No video in it", text: "The finished download held no media file Kura could use." },
  size_mismatch: { label: "Wrong size", text: "The files that arrived did not match the size the release announced." },
  job_gone: { label: "Job vanished", text: "The download client no longer knew the job." },
};

/**
 * What became of a candidate release of an acquisition, and the causes in
 * its history that are about the release itself (internal/acquire:
 * outcome.go, nzb.go).
 */
export const OUTCOME_REASONS: Record<string, ReasonInfo> = {
  obfuscated_pack: {
    label: "Scrambled file names",
    text: "The NZB holds several video files whose names are scrambled, so Kura could not tell which file is which episode. Kura tries other releases first.",
  },
  obfuscated_last_resort: {
    label: "Last resort",
    text: "Every other release failed, so Kura took this one although its file names are scrambled. Expect its files in Review, to be matched to episodes by hand.",
  },
};

/** Why no pairing is suggested for an acquisition's files (internal/api/assignment.go). */
export const ASSIGNMENT_REASONS: Record<string, ReasonInfo> = {
  no_open_files: { label: "Nothing left to pair", text: "Every file already has its episodes. Include the identified files to change them." },
  no_open_episodes: {
    label: "No episode left",
    text: "This download was grabbed for no regular episode that is still without a file. Choose the episodes by hand.",
  },
  counts_differ: {
    label: "Counts differ",
    text: "There are not as many files as episodes, so they cannot be paired in order. Choose the episodes by hand.",
  },
};

const FAMILIES: Record<ReasonFamily, Record<string, ReasonInfo>> = {
  identification: IDENTIFICATION_REASONS,
  resolution: RESOLUTION_REASONS,
  rejection: REJECTION_REASONS,
  flag: FLAG_REASONS,
  stuck: STUCK_REASONS,
  indexer: INDEXER_REASONS,
  blocklist: BLOCKLIST_REASONS,
  outcome: OUTCOME_REASONS,
  assignment: ASSIGNMENT_REASONS,
};

/** The order in which families are tried when none is named. */
const SEARCH_ORDER: ReasonFamily[] = ["identification", "resolution", "rejection", "flag", "stuck", "indexer", "blocklist", "outcome", "assignment"];

/**
 * The label and sentence of a reason code. The family named is tried
 * first, then every other (a search result's reason can be an
 * identification reason). An unknown code is humanised, with no sentence.
 */
export function reasonInfo(code: string, family?: ReasonFamily): ReasonInfo {
  if (family) {
    const hit = FAMILIES[family][code];
    if (hit) return hit;
  }
  for (const f of SEARCH_ORDER) {
    const hit = FAMILIES[f][code];
    if (hit) return hit;
  }
  if (code.startsWith("unconfirmed_")) {
    const attr = code.slice("unconfirmed_".length);
    const word = ATTR_WORDS[attr] ?? humanize(attr);
    return {
      label: `${word} not confirmed`,
      text: `The profile requires this strictly, and the release only suggests it or does not say. A guessed value never meets a requirement.`,
    };
  }
  return { label: humanize(code), text: "" };
}

export function reasonLabel(code: string, family?: ReasonFamily): string {
  return reasonInfo(code, family).label;
}

export function reasonText(code: string, family?: ReasonFamily): string {
  return reasonInfo(code, family).text;
}

/** Every code with a sentence, for tests and for a glossary page. */
export function knownReasonCodes(): string[] {
  return SEARCH_ORDER.flatMap((f) => Object.keys(FAMILIES[f]));
}
