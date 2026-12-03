import type { EpisodeInput, ImportFileInput, ImportPreviewFile } from "../api/types";

/**
 * What a person chose for one file of a preview: the identifier's own
 * reading, one of the candidates, episodes they entered, or nothing (the
 * file is left out).
 */
export type Choice =
  | { kind: "proposed" }
  | { kind: "candidate"; index: number }
  | { kind: "enter"; aid: string; episodeKind: string; numbers: string }
  | { kind: "skip" };

/**
 * The first choice of a row: the identifier's reading when it would decide
 * on its own, else nothing. An ambiguous file is never imported unless the
 * person resolves it.
 */
export function initialChoice(row: ImportPreviewFile): Choice {
  return row.proposed && row.proposed.length > 0 ? { kind: "proposed" } : { kind: "skip" };
}

/** "1, 2 5" → [1, 2, 5]; null when a part is not a positive whole number. */
export function numbersOf(text: string): number[] | null {
  const parts = text.split(/[\s,]+/).filter(Boolean);
  if (parts.length === 0) return null;
  const out: number[] = [];
  for (const p of parts) {
    if (!/^[1-9]\d*$/.test(p)) return null;
    out.push(Number(p));
  }
  return out;
}

/**
 * The episodes a choice names, or a sentence saying what is missing. null
 * for a file left out.
 */
export function episodesOf(row: ImportPreviewFile, c: Choice): EpisodeInput[] | string | null {
  switch (c.kind) {
    case "skip":
      return null;
    case "proposed":
      return (row.proposed ?? []).map((r) => ({ aid: r.aid, kind: r.kind, number: r.number }));
    case "candidate": {
      const cand = row.candidates[c.index];
      return cand ? cand.refs.map((r) => ({ aid: r.aid, kind: r.kind, number: r.number })) : "Pick a reading.";
    }
    case "enter": {
      const aid = Number(c.aid);
      if (!/^[1-9]\d*$/.test(c.aid.trim()) || !Number.isSafeInteger(aid)) return "Enter the AniDB anime ID.";
      const numbers = numbersOf(c.numbers);
      if (!numbers) return "Enter the episode numbers, for example 1 or 1, 2.";
      return numbers.map((n) => ({ aid, kind: c.episodeKind as EpisodeInput["kind"], number: n }));
    }
  }
}

/** The import request's files, and the rows whose choice is incomplete. */
export function importFiles(rows: readonly ImportPreviewFile[], choices: readonly Choice[]): { files: ImportFileInput[]; problems: Map<number, string> } {
  const files: ImportFileInput[] = [];
  const problems = new Map<number, string>();
  rows.forEach((row, i) => {
    const eps = episodesOf(row, choices[i] ?? { kind: "skip" });
    if (eps === null) return;
    if (typeof eps === "string") problems.set(i, eps);
    else files.push({ content_path: row.content_path, episodes: eps });
  });
  return { files, problems };
}

/**
 * The same anime for every file the person has not settled: each file's
 * own number, as the parser read it, as a regular episode of that anime.
 * A row with a choice already, or without a number, is left as it is.
 */
export function applyAnime(rows: readonly ImportPreviewFile[], choices: readonly Choice[], aid: string): Choice[] {
  return rows.map((row, i) => {
    const cur = choices[i] ?? { kind: "skip" };
    if (cur.kind !== "skip" || row.parsed.episodes.length === 0 || row.parsed.kind !== "") return cur;
    return { kind: "enter", aid, episodeKind: "R", numbers: row.parsed.episodes.join(", ") };
  });
}
