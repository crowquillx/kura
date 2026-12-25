const nf = new Intl.NumberFormat("en");

export function num(n: number | null | undefined): string {
  return n === null || n === undefined ? "–" : nf.format(n);
}

const UNITS = ["B", "KiB", "MiB", "GiB", "TiB"];

export function bytes(n: number | null | undefined): string {
  if (n === null || n === undefined) return "–";
  let v = n;
  let u = 0;
  while (v >= 1024 && u < UNITS.length - 1) {
    v /= 1024;
    u++;
  }
  return `${u === 0 ? v : v.toFixed(v >= 100 ? 0 : 1)} ${UNITS[u]}`;
}

/** What is wrong with the text of a number field; nothing when it is empty or a whole number. */
export function numberError(text: string): string | undefined {
  return /^\d*$/.test(text.trim()) ? undefined : "A whole number, in digits only.";
}

export function percent(fraction: number): string {
  return `${Math.round(fraction * 100)}%`;
}

const dtf = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });
const tf = new Intl.DateTimeFormat(undefined, { timeStyle: "medium" });

export function dateTime(iso: string | null | undefined): string {
  if (!iso) return "–";
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? iso : dtf.format(d);
}

export function clock(iso: string): string {
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? iso : tf.format(d);
}

export function relative(iso: string | null | undefined, now: number = Date.now()): string {
  if (!iso) return "never";
  const t = new Date(iso).getTime();
  if (Number.isNaN(t)) return iso;
  const s = Math.round((now - t) / 1000);
  if (s < 5) return "just now";
  if (s < 60) return `${s}s ago`;
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  if (s < 86400 * 30) return `${Math.floor(s / 86400)}d ago`;
  return dtf.format(new Date(t));
}

/** A short age: "3d", "5mo", "8y". */
export function age(iso: string | null | undefined, now: number = Date.now()): string {
  if (!iso) return "–";
  const t = new Date(iso).getTime();
  if (Number.isNaN(t)) return "–";
  const s = Math.max(0, Math.round((now - t) / 1000));
  if (s < 3600) return `${Math.max(1, Math.floor(s / 60))}m`;
  if (s < 86400) return `${Math.floor(s / 3600)}h`;
  const d = Math.floor(s / 86400);
  if (d < 60) return `${d}d`;
  if (d < 730) return `${Math.floor(d / 30.44)}mo`;
  return `${Math.floor(d / 365.25)}y`;
}

export function basename(path: string): string {
  const i = path.lastIndexOf("/");
  return i < 0 ? path : path.slice(i + 1);
}

/** "identification.decided" → "Identification decided". */
export function humanize(s: string): string {
  const t = s.replace(/[._]+/g, " ").trim();
  return t.charAt(0).toUpperCase() + t.slice(1);
}

export const KIND_NAMES: Record<string, string> = {
  R: "Regular",
  S: "Specials",
  C: "Credits",
  T: "Trailers",
  P: "Parodies",
  O: "Other",
};

export const KIND_ORDER = ["R", "S", "C", "T", "P", "O"] as const;

export function epLabel(kind: string, number: number): string {
  return kind === "R" ? String(number) : `${kind}${number}`;
}

/** [1, 2, 3, 7, 9, 10] → "1–3, 7, 9–10". */
export function ranges(numbers: readonly number[]): string {
  const sorted = [...new Set(numbers)].sort((a, b) => a - b);
  const parts: string[] = [];
  for (let i = 0; i < sorted.length; ) {
    let j = i;
    while (j + 1 < sorted.length && sorted[j + 1] === (sorted[j] as number) + 1) j++;
    parts.push(j === i ? String(sorted[i]) : `${sorted[i]}–${sorted[j]}`);
    i = j + 1;
  }
  return parts.join(", ");
}

/** Episode references of one or more kinds as short text: "1–26", "S1, S2". */
export function episodeText(refs: readonly { kind: string; number: number }[]): string {
  const byKind = new Map<string, number[]>();
  for (const r of refs) byKind.set(r.kind, [...(byKind.get(r.kind) ?? []), r.number]);
  return [...byKind.entries()]
    .map(([kind, list]) => (kind === "R" ? ranges(list) : ranges(list).replace(/(\d+)/g, `${kind}$1`)))
    .join(", ");
}

const SIZING = /^(w|h|min-h|min-w|max-w|px|py|p)-/;

/**
 * Joins a component's own classes with the caller's, dropping an own sizing
 * class (width, height, padding) when the caller sets the same property.
 * Two utilities for one property would otherwise be decided by their order
 * in the stylesheet, not by who asked last.
 */
export function override(own: string, extra?: string | false | null): string {
  if (!extra) return own;
  const taken = new Set<string>();
  for (const c of extra.split(/\s+/)) {
    const m = SIZING.exec(c.replace(/^.*:/, ""));
    if (m && !c.includes(":")) taken.add(m[1] as string);
  }
  if (taken.size === 0) return `${own} ${extra}`;
  const kept = own.split(/\s+/).filter((c) => {
    const m = SIZING.exec(c);
    return !(m && taken.has(m[1] as string));
  });
  return `${kept.join(" ")} ${extra}`;
}

export function cx(...parts: (string | false | null | undefined)[]): string {
  return parts.filter(Boolean).join(" ");
}
