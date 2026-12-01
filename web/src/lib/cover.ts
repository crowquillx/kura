/**
 * Generated covers. The API has no artwork yet, so a cover is the title's
 * initials on a colour derived from the AniDB ID: stable across sessions and
 * machines, and distinct between neighbours in a grid.
 */
export interface CoverSpec {
  initials: string;
  hue: number;
}

const GOLDEN_ANGLE = 137.508;

export function coverHue(seed: number): number {
  return Math.round((Math.abs(seed) * GOLDEN_ANGLE) % 360);
}

const SKIP = new Set(["the", "a", "an", "no", "of", "to", "wa", "ga", "wo", "ni", "de"]);

export function coverInitials(title: string): string {
  const words = title
    .replace(/\(.*?\)|\[.*?\]/g, " ")
    .split(/[^\p{L}\p{N}]+/u)
    .filter(Boolean);
  const strong = words.filter((w) => !SKIP.has(w.toLowerCase()));
  const pick = (strong.length > 0 ? strong : words).slice(0, 2);
  const first = pick[0];
  if (!first) return "?";
  if (pick.length === 1) return [...first].slice(0, 2).join("").toUpperCase();
  return pick.map((w) => [...w][0] ?? "").join("").toUpperCase();
}

export function coverSpec(aid: number | null, id: number, title: string): CoverSpec {
  return { initials: coverInitials(title), hue: coverHue(aid ?? id * 7919) };
}
