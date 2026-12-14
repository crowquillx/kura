import type { ProfileDocument } from "../../api/types";

/** Moves the item at `from` to `to`; out-of-range moves return the same list. */
export function move<T>(list: readonly T[], from: number, to: number): T[] {
  if (from === to || from < 0 || to < 0 || from >= list.length || to >= list.length) return list as T[];
  const next = [...list];
  const [item] = next.splice(from, 1);
  next.splice(to, 0, item as T);
  return next;
}

/** `{ "document.resolution.preferred": "…" }` → `{ "resolution.preferred": "…" }`. */
export function documentErrors(fields: Record<string, string>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(fields)) out[k.startsWith("document.") ? k.slice("document.".length) : k] = v;
  return out;
}

/** The server writes null for an empty Go slice or map; the editor works on arrays. */
export function normalizeDocument(d: ProfileDocument): ProfileDocument {
  return {
    ...d,
    sources: d.sources ?? [],
    video: { ...d.video, prefer_codecs: d.video.prefer_codecs ?? [], reject_codecs: d.video.reject_codecs ?? [] },
    audio: { ...d.audio, required_languages: d.audio.required_languages ?? [], codec_ranks: d.audio.codec_ranks ?? [] },
    subtitles: { ...d.subtitles, required_languages: d.subtitles.required_languages ?? [] },
    groups: { tiers: d.groups.tiers ?? {}, rejected: d.groups.rejected ?? [] },
    preferred_indexers: d.preferred_indexers ?? [],
    preferred_backends: d.preferred_backends ?? [],
  };
}

export const SOURCE_NAMES: Record<string, string> = {
  bd_remux: "Blu-ray remux",
  bd: "Blu-ray",
  web_dl: "WEB-DL",
  webrip: "WEBRip",
  dvd: "DVD",
  tv: "TV",
  other: "Other (VHS, LaserDisc)",
};

export const SOURCE_CLASSES = ["bd", "web", "other"] as const;
export const SOURCE_CLASS_NAMES: Record<string, string> = { bd: "Blu-ray and DVD", web: "Web", other: "Everything else" };
