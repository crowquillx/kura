import type { QueryClient, QueryKey } from "@tanstack/react-query";
import { useSyncExternalStore } from "react";
import { API_PREFIX } from "./client";
import { qk } from "./queries";
import type { EventRow } from "./types";

/**
 * Event kinds the server writes (internal/…, checked on 2026-11-30).
 *
 * The stream names each message after its kind (`event: <kind>`), and an
 * EventSource delivers a named message only to a listener registered for
 * that exact name. A kind missing from this list is therefore not seen
 * until it is added here.
 */
export const EVENT_KINDS = [
  "asset.discovered",
  "asset.changed",
  "source.changed",
  "source.removed",
  "identification.decided",
  "source_finding.detected",
  "source_finding.resolved",
  "anime.provisional_created",
  "anime.promoted",
  "scan.completed",
  "publish.applied",
  "publish.recovered",
  "dataset.activated",
  "dataset.rejected",
  "datasets.activated",
  "datasets.rejected",
  "storage_root.created",
  "storage_root.updated",
  "storage_root.deleted",
  "presentation.created",
  "presentation.updated",
  "mapping_override.created",
  "mapping_override.deleted",
  "match_rule.saved",
  "match_rule.deleted",
  "settings.changed",
  "media_server.request",
  "auth.setup",
  "auth.api_key_created",
  "auth.api_key_revoked",
  "auth.password_changed",
  "acquisition.transition",
  "acquisition.imported",
  "acquisition.candidate_skipped",
  "monitor.searched",
  "monitor.changed",
  "rss.synced",
  "blocklist.added",
  "blocklist.removed",
  "backend.destructive_call",
  "indexer.changed",
  "backend.changed",
  "quality_profile.changed",
] as const;

const LIBRARY: QueryKey[] = [qk.dashboard, qk.anime, qk.assets, qk.identifications];

/** Query families a given event kind makes stale. */
export function invalidationKeys(kind: string): QueryKey[] {
  // Every event changes the event log and the dashboard's recent activity.
  const always: QueryKey[] = [qk.events, qk.dashboard];
  const family = kind.split(".")[0] ?? "";
  switch (family) {
    case "asset":
    case "source":
    case "identification":
    case "anime":
      return [...always, ...LIBRARY];
    case "source_finding":
      return [...always, qk.findings, qk.assets];
    case "scan":
      return [...always, ...LIBRARY, qk.findings, qk.storage, qk.jobs];
    case "publish":
      return [...always, qk.anime, qk.presentations, qk.jobs];
    case "dataset":
    case "datasets":
      return [...always, qk.datasets, qk.health, qk.mapping, qk.jobs];
    case "storage_root":
      return [...always, qk.storage];
    case "presentation":
      return [...always, qk.presentations];
    case "mapping_override":
      return [...always, qk.mapping, qk.jobs];
    case "match_rule":
      return [...always, qk.rules, qk.identifications, qk.jobs];
    case "settings":
      return [...always, qk.settings, qk.mediaServer, qk.seadex, qk.rss];
    case "media_server":
      return [...always, qk.jobs];
    case "auth":
      return [...always, qk.apiKeys];
    case "acquisition":
      // An import adds files and episodes; a transition changes what a monitor still wants.
      return kind === "acquisition.imported"
        ? [...always, qk.acquisitions, qk.monitors, ...LIBRARY, qk.jobs]
        : [...always, qk.acquisitions, qk.monitors, qk.blocklist];
    case "monitor":
      return [...always, qk.monitors, qk.acquisitions, qk.jobs];
    case "rss":
      return [...always, qk.rss, qk.indexers, qk.acquisitions, qk.jobs];
    case "blocklist":
      return [...always, qk.blocklist];
    case "backend":
      return kind === "backend.destructive_call" ? [...always, qk.backendAudit] : [...always, qk.backends];
    case "indexer":
      return [...always, qk.indexers, qk.rss];
    case "quality_profile":
      return [...always, qk.profiles, qk.monitors];
    default:
      return always;
  }
}

export type StreamState = "idle" | "connecting" | "open" | "reconnecting";

interface Snapshot {
  state: StreamState;
  /** Newest first, at most RECENT_MAX. */
  recent: EventRow[];
}

const RECENT_MAX = 200;
const FLUSH_MS = 250;

/**
 * The single event stream of the page. It keeps the connection state and
 * the latest events for display, and invalidates TanStack Query families,
 * batched so that a scan writing thousands of events causes a few refetches.
 */
export class EventStream {
  private source: EventSource | null = null;
  private snapshot: Snapshot = { state: "idle", recent: [] };
  private listeners = new Set<() => void>();
  private pendingKeys = new Map<string, QueryKey>();
  private pendingEvents: EventRow[] = [];
  private timer: ReturnType<typeof setTimeout> | null = null;

  constructor(private readonly client: QueryClient) {}

  subscribe = (fn: () => void): (() => void) => {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  };

  getSnapshot = (): Snapshot => this.snapshot;

  private set(next: Partial<Snapshot>): void {
    this.snapshot = { ...this.snapshot, ...next };
    for (const fn of this.listeners) fn();
  }

  start(): void {
    if (this.source || typeof EventSource === "undefined") return;
    this.set({ state: "connecting" });
    const es = new EventSource(`${API_PREFIX}/events/stream`);
    this.source = es;
    es.onopen = () => {
      const wasReconnecting = this.snapshot.state === "reconnecting";
      this.set({ state: "open" });
      // The browser resumes with Last-Event-ID, but queries that failed
      // while the server was away are refreshed all the same.
      if (wasReconnecting) void this.client.invalidateQueries();
    };
    es.onerror = () => {
      // EventSource reconnects by itself (the server sends retry: 3000)
      // unless the connection was refused outright.
      if (es.readyState === EventSource.CLOSED) {
        this.stop();
        this.set({ state: "reconnecting" });
        setTimeout(() => {
          if (this.snapshot.state === "reconnecting" && !this.source) this.start();
        }, 5000);
      } else {
        this.set({ state: "reconnecting" });
      }
    };
    const onEvent = (msg: MessageEvent<string>) => this.receive(msg);
    for (const kind of EVENT_KINDS) es.addEventListener(kind, onEvent);
    es.onmessage = onEvent;
  }

  stop(): void {
    this.source?.close();
    this.source = null;
    if (this.timer) clearTimeout(this.timer);
    this.timer = null;
    this.pendingKeys.clear();
    this.pendingEvents = [];
    this.set({ state: "idle" });
  }

  private receive(msg: MessageEvent<string>): void {
    let row: EventRow;
    try {
      row = JSON.parse(msg.data) as EventRow;
    } catch {
      return;
    }
    if (!row || typeof row.kind !== "string") return;
    this.pendingEvents.push(row);
    for (const key of invalidationKeys(row.kind)) this.pendingKeys.set(JSON.stringify(key), key);
    this.timer ??= setTimeout(() => this.flush(), FLUSH_MS);
  }

  private flush(): void {
    this.timer = null;
    const keys = [...this.pendingKeys.values()];
    this.pendingKeys.clear();
    const fresh = this.pendingEvents.reverse();
    this.pendingEvents = [];
    this.set({ recent: [...fresh, ...this.snapshot.recent].slice(0, RECENT_MAX) });
    for (const queryKey of keys) void this.client.invalidateQueries({ queryKey });
  }
}

let current: EventStream | null = null;

export function getEventStream(client: QueryClient): EventStream {
  current ??= new EventStream(client);
  return current;
}

const idle: Snapshot = { state: "idle", recent: [] };

export function useEventStream(): Snapshot {
  return useSyncExternalStore(
    (fn) => current?.subscribe(fn) ?? (() => undefined),
    () => current?.getSnapshot() ?? idle,
  );
}
