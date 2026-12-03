/**
 * Calendar dates as "YYYY-MM-DD" strings. The arithmetic runs on UTC
 * midnights, so a daylight-saving change never moves a date; only "today"
 * reads the browser's own clock and time zone.
 */

const DAY = 86_400_000;

/** A real date written as YYYY-MM-DD: 2026-13-03 and 2026-02-30 are not. */
export const isISODate = (s: unknown): s is string => typeof s === "string" && /^\d{4}-\d{2}-\d{2}$/.test(s) && toISO(fromISO(s)) === s;

export function fromISO(s: string): Date {
  const [y, m, d] = s.split("-").map(Number);
  return new Date(Date.UTC(y ?? 1970, (m ?? 1) - 1, d ?? 1));
}

export function toISO(d: Date): string {
  return d.toISOString().slice(0, 10);
}

/** The browser's local date. */
export function todayISO(now: Date = new Date()): string {
  return toISO(new Date(Date.UTC(now.getFullYear(), now.getMonth(), now.getDate())));
}

export function addDays(s: string, n: number): string {
  return toISO(new Date(fromISO(s).getTime() + n * DAY));
}

/** 0 for Monday to 6 for Sunday. */
export function weekday(s: string): number {
  return (fromISO(s).getUTCDay() + 6) % 7;
}

/** The Monday of the week the date is in. */
export function startOfWeek(s: string): string {
  return addDays(s, -weekday(s));
}

export function startOfMonth(s: string): string {
  return `${s.slice(0, 7)}-01`;
}

export function addMonths(s: string, n: number): string {
  const d = fromISO(startOfMonth(s));
  return toISO(new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth() + n, 1)));
}

/** The six weeks, Monday first, that show the date's month. */
export function monthGrid(s: string): string[] {
  const first = startOfWeek(startOfMonth(s));
  return Array.from({ length: 42 }, (_, i) => addDays(first, i));
}

const fmt = (s: string, o: Intl.DateTimeFormatOptions) => fromISO(s).toLocaleDateString(undefined, { ...o, timeZone: "UTC" });

/** "Thursday 3 December" in the browser's language. */
export const longDay = (s: string) => fmt(s, { weekday: "long", day: "numeric", month: "long" });
/** "3 Dec 2026". */
export const shortDate = (s: string) => fmt(s, { day: "numeric", month: "short", year: "numeric" });
/** "December 2026". */
export const monthName = (s: string) => fmt(s, { month: "long", year: "numeric" });
/** "Mon". */
export const weekdayShort = (s: string) => fmt(s, { weekday: "short" });
