import type { InfiniteData } from "@tanstack/react-query";
import type { Dashboard, EpisodeInput, IdentificationListItem, IdentificationPage } from "../../api/types";

export type QueueData = InfiniteData<IdentificationPage>;

/** Every loaded item of the queue, in the server's order. */
export function queueItems(data: QueueData | undefined): IdentificationListItem[] {
  return data?.pages.flatMap((p) => p.items) ?? [];
}

/** The loaded pages of the queue without one item, with the totals and reason counts of every page adjusted. */
export function queueWithoutItem(data: QueueData, id: number): QueueData {
  const gone = queueItems(data).find((it) => it.id === id);
  if (!gone) return data;
  return {
    ...data,
    pages: data.pages.map((page) => ({
      ...page,
      items: page.items.filter((it) => it.id !== id),
      total: Math.max(0, page.total - 1),
      review_reasons: page.review_reasons.map((r) => (r.reason === gone.reason ? { ...r, count: r.count - 1 } : r)).filter((r) => r.count > 0),
    })),
  };
}

export interface FolderGroup {
  folder: string;
  rootId: number;
  items: IdentificationListItem[];
}

/** Groups the queue by release folder, keeping the server's order inside and between groups. */
export function groupByFolder(items: readonly IdentificationListItem[]): FolderGroup[] {
  const groups: FolderGroup[] = [];
  const index = new Map<string, FolderGroup>();
  for (const it of items) {
    const key = `${it.asset.storage_root_id}\u0000${it.asset.release_folder}`;
    let g = index.get(key);
    if (!g) {
      g = { folder: it.asset.release_folder, rootId: it.asset.storage_root_id, items: [] };
      index.set(key, g);
      groups.push(g);
    }
    g.items.push(it);
  }
  return groups;
}

/** Display order: the order the grouped list shows, which j and k walk. */
export function flatten(groups: readonly FolderGroup[]): IdentificationListItem[] {
  return groups.flatMap((g) => g.items);
}

/** The item to select once `id` leaves the list: the next one, else the previous. */
export function neighbour(items: readonly IdentificationListItem[], id: number): IdentificationListItem | undefined {
  const i = items.findIndex((it) => it.id === id);
  if (i < 0) return items[0];
  return items[i + 1] ?? items[i - 1];
}

export function step(items: readonly IdentificationListItem[], id: number | undefined, delta: 1 | -1): IdentificationListItem | undefined {
  if (items.length === 0) return undefined;
  const i = items.findIndex((it) => it.id === id);
  if (i < 0) return items[0];
  return items[Math.max(0, Math.min(items.length - 1, i + delta))];
}

/** A page of the review queue without one item, with totals and reason counts adjusted. */
export function withoutItem(page: IdentificationPage, id: number): IdentificationPage {
  const gone = page.items.find((it) => it.id === id);
  if (!gone) return page;
  return {
    ...page,
    items: page.items.filter((it) => it.id !== id),
    total: Math.max(0, page.total - 1),
    review_reasons: page.review_reasons
      .map((r) => (r.reason === gone.reason ? { ...r, count: r.count - 1 } : r))
      .filter((r) => r.count > 0),
  };
}

export function dashboardWithoutReview(d: Dashboard, reason: string): Dashboard {
  return {
    ...d,
    review: {
      count: Math.max(0, d.review.count - 1),
      by_reason: d.review.by_reason.map((r) => (r.reason === reason ? { ...r, count: r.count - 1 } : r)).filter((r) => r.count > 0),
    },
  };
}

export type KeyAction =
  | { type: "next" }
  | { type: "previous" }
  | { type: "confirm"; index: number }
  | { type: "reject" }
  | { type: "ignore" }
  | { type: "manual" }
  | { type: "bulk" }
  | { type: "remember" }
  | { type: "help" };

export interface KeyLike {
  key: string;
  metaKey?: boolean;
  ctrlKey?: boolean;
  altKey?: boolean;
}

/** The action bound to a key press, or null. Modifier chords are left to the browser. */
export function keyAction(e: KeyLike): KeyAction | null {
  if (e.metaKey || e.ctrlKey || e.altKey) return null;
  if (/^[1-9]$/.test(e.key)) return { type: "confirm", index: Number(e.key) - 1 };
  switch (e.key) {
    case "j":
      return { type: "next" };
    case "k":
      return { type: "previous" };
    case "x":
      return { type: "reject" };
    case "i":
      return { type: "ignore" };
    case "m":
      return { type: "manual" };
    case "b":
      return { type: "bulk" };
    case "r":
      return { type: "remember" };
    case "?":
      return { type: "help" };
    default:
      return null;
  }
}

/** True when a key press belongs to a form control or an open dialog, not to the queue. */
export function keyIsTaken(target: EventTarget | null): boolean {
  if (document.querySelector("[data-kura-dialog]")) return true;
  if (!(target instanceof HTMLElement)) return false;
  if (target.isContentEditable) return true;
  if (target.tagName === "TEXTAREA" || target.tagName === "SELECT") return true;
  if (target.tagName === "INPUT") {
    const type = (target as HTMLInputElement).type;
    return type !== "checkbox" && type !== "radio" && type !== "button";
  }
  return false;
}

export interface PickedEpisode {
  kind: string;
  number: number;
  label: string;
  /** Set when the file holds only part of the episode. */
  split: boolean;
  percentStart: string;
  percentEnd: string;
}

/** Builds the confirm body for manually picked episodes; an error string when a range is wrong. */
export function manualEpisodes(aid: number, picked: readonly PickedEpisode[]): EpisodeInput[] | string {
  if (picked.length === 0) return "Pick at least one episode.";
  const out: EpisodeInput[] = [];
  for (const p of picked) {
    const ep: EpisodeInput = { aid, kind: p.kind as EpisodeInput["kind"], number: p.number };
    if (p.split) {
      const a = Number(p.percentStart);
      const b = Number(p.percentEnd);
      if (!Number.isInteger(a) || !Number.isInteger(b) || a < 0 || a > 99 || b < 1 || b > 100 || a >= b) {
        return `Episode ${p.label}: the range must run from 0–99 to 1–100, start before end.`;
      }
      ep.percent_start = a;
      ep.percent_end = b;
    }
    out.push(ep);
  }
  return out;
}
