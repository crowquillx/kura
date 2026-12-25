/** "5070, 5000 1" → [5070, 5000, 1]; [] for no part, null when a part is not a positive whole number. */
export function parseNumbers(text: string): number[] | null {
  const out: number[] = [];
  for (const p of text.split(/[\s,]+/).filter(Boolean)) {
    if (!/^[1-9]\d*$/.test(p)) return null;
    out.push(Number(p));
  }
  return out;
}
