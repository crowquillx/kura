import type { QueryClient, QueryKey } from "@tanstack/react-query";
import { useSyncExternalStore } from "react";
import { API_PREFIX } from "./client";
import { setStreamOpen } from "./live";
import { qk } from "./queries";
import type { EventRow, Job, JobChange, Page } from "./types";

/**
 * The server writes every event twice with the same `id`: once named after
 * its kind (`event: <kind>`) and once as a plain `message` whose data
 * carries the kind. This client listens for the plain form only, through
 * `onmessage`, so a kind the interface has never heard of still arrives and
 * nothing is handled twice. Job-state changes come the same way, with kind
 * `job.state` and no `id`: they are not rows of the event log.
 */
export const JOB_STATE = "job.state";

/**
 * The first message of a stream that resumed after events retention has
 * deleted: the log has a hole between the last event this client saw and the
 * oldest one left. Like `job.state` it has no `id`.
 */
export const STREAM_GAP = "stream.gap";

const LIBRARY: QueryKey[] = [qk.dashboard, qk.anime, qk.assets, qk.identifications, qk.calendar];

/** Query families a given event kind makes stale. */
export function invalidationKeys(kind: string): QueryKey[] {
  // Every event changes the event log and the dashboard's recent activity,
  // and may be part of an anime's history (only a shown one is fetched).
  const always: QueryKey[] = [qk.events, qk.dashboard, qk.animeHistory];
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
    case "reference":
      return [...always, qk.storage, qk.ownership, qk.anime];
    case "ownership":
      return [...always, qk.ownership, qk.anime];
    case "publish":
      return [...always, qk.anime, qk.presentations, qk.jobs];
    case "dataset":
    case "datasets":
      return [...always, qk.datasets, qk.health, qk.mapping, qk.jobs];
    case "storage_root":
      return [...always, qk.storage, qk.ownership];
    case "presentation":
      return [...always, qk.presentations];
    case "mapping_override":
      return [...always, qk.mapping, qk.jobs];
    case "match_rule":
      return [...always, qk.rules, qk.identifications, qk.jobs];
    case "settings":
      return [...always, qk.settings, qk.mediaServer, qk.seadex, qk.rss, qk.anidb, qk.metadata, qk.backups, qk.ownership, qk.anilist];
    case "media_server":
      return [...always, qk.jobs];
    case "auth":
      return [...always, qk.apiKeys];
    case "anidb":
      return [...always, qk.anidb, qk.metadata, qk.anime, qk.identifications, qk.calendar];
    case "metadata":
      return [...always, qk.metadata, qk.anime, qk.calendar];
    case "backup":
      return [...always, qk.backups];
    case "anilist":
      // A sync creates, stops and resumes monitors.
      return [...always, qk.anilist, qk.monitors, qk.jobs];
    case "acquisition":
      // An import adds files and episodes; a transition changes what a monitor still wants.
      return kind === "acquisition.imported"
        ? [...always, qk.acquisitions, qk.monitors, ...LIBRARY, qk.jobs]
        : [...always, qk.acquisitions, qk.monitors, qk.blocklist, qk.calendar];
    case "monitor":
      return [...always, qk.monitors, qk.acquisitions, qk.jobs, qk.anilist, qk.calendar];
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

const SETTLED: ReadonlySet<string> = new Set(["succeeded", "failed", "cancelled"]);

/**
 * Query families a job-state change makes stale. The job lists always; what
 * the job produced only once it has settled.
 */
export function jobInvalidationKeys(change: Pick<JobChange, "kind" | "state">): QueryKey[] {
  const keys: QueryKey[] = [qk.jobs, qk.dashboard];
  if (change.kind === "rss_sync") keys.push(qk.rss);
  if (!SETTLED.has(change.state)) return keys;
  if (change.kind === "backup") keys.push(qk.backups);
  else if (change.kind.startsWith("metadata_")) keys.push(qk.metadata, qk.anime, qk.calendar);
  else if (change.kind.startsWith("anidb_")) keys.push(qk.anidb, qk.metadata, qk.anime, qk.calendar);
  else if (change.kind === "scan_reference") keys.push(qk.storage, qk.ownership, qk.anime);
  else if (change.kind === "publish") keys.push(qk.presentations, qk.anime);
  return keys;
}

/** A cached job list or job with one change applied, so a row moves before the refetch answers. */
export function applyJobChange<T extends Page<Job> | Job | undefined>(data: T, c: JobChange): T {
  if (!data) return data;
  const patch = (j: Job): Job => (j.id === c.job_id ? { ...j, state: c.state, attempts: c.attempts, updated_at: c.updated_at } : j);
  if ("items" in data) {
    return data.items.some((j) => j.id === c.job_id) ? ({ ...data, items: data.items.map(patch) } as T) : data;
  }
  return patch(data) as T;
}

function isJobChange(p: unknown): p is JobChange {
  if (!p || typeof p !== "object") return false;
  const o = p as Record<string, unknown>;
  return typeof o.job_id === "number" && typeof o.kind === "string" && typeof o.state === "string";
}

export type StreamState = "idle" | "connecting" | "open" | "reconnecting";

interface Snapshot {
  state: StreamState;
  /** Newest first, at most RECENT_MAX. Rows of the event log only. */
  recent: EventRow[];
}

/** What a stream message carries: an event-log row, or a job-state change without an `id`. */
interface StreamMessage {
  id: number | null;
  ts: string;
  kind: string;
  payload: Record<string, unknown> | null;
}

const RECENT_MAX = 200;
const FLUSH_MS = 250;

/**
 * Families whose reads cost a large library's server hundreds of
 * milliseconds or more. While events keep coming, each is read again at most
 * this often; the first event after a quiet time is not held back.
 */
const HEAVY_MS = 5000;
const HEAVY: ReadonlySet<string> = new Set([...LIBRARY, qk.ownership].map(familyId));

/** A family waits at most this long for a read on its way, so that one that hangs cannot stop updates. */
const PATIENCE_MS = 60_000;

/** How long after a person's own action its events are looked out for. They normally come within a second. */
const ACTION_MS = 2000;

function familyId(key: QueryKey): string {
  return JSON.stringify(key);
}

/** The jobs an answer to a change says it queued (`job_id`, `publish_job_ids`, …), or the job it returns. */
export function jobIdsOf(answer: unknown): number[] {
  if (!answer || typeof answer !== "object") return [];
  const ids = Object.entries(answer).flatMap(([k, v]): unknown[] => (/(^|_)job_ids?$/.test(k) ? [v].flat() : []));
  if ("id" in answer && "max_attempts" in answer) ids.push(answer.id);
  return ids.filter((id) => typeof id === "number");
}

interface Pending {
  key: QueryKey;
  since: number;
}

/**
 * The single event stream of the page. It keeps the connection state and
 * the latest events for display, and invalidates TanStack Query families.
 *
 * Events are batched, and a family with news stays pending until a read of it
 * starts after them. A read on its way is let finish and followed by one
 * more: aborting it for every batch would mean that none finishes while a
 * scan runs. What a person did in this page does not wait for either rule.
 */
export class EventStream {
  private source: EventSource | null = null;
  private snapshot: Snapshot = { state: "idle", recent: [] };
  private listeners = new Set<() => void>();
  private pending = new Map<string, Pending>();
  private pendingEvents: EventRow[] = [];
  private timer: ReturnType<typeof setTimeout> | null = null;
  /** The highest event-log ID handled on this connection: a guard against a row delivered twice. */
  private lastId = 0;
  /** When each family was last read again because of events. */
  private readAt = new Map<string, number>();
  /** When a change made in this page, or a job it queued, last finished. */
  private actedAt = -Infinity;
  private ownJobs = new Set<number>();
  private unwatch: (() => void) | null = null;
  /** The connection was lost since it last opened: events may have been missed. */
  private missed = false;

  constructor(private readonly client: QueryClient) {}

  subscribe = (fn: () => void): (() => void) => {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  };

  getSnapshot = (): Snapshot => this.snapshot;

  private set(next: Partial<Snapshot>): void {
    this.snapshot = { ...this.snapshot, ...next };
    setStreamOpen(this.snapshot.state === "open");
    for (const fn of this.listeners) fn();
  }

  start(): void {
    if (this.source || typeof EventSource === "undefined") return;
    this.set({ state: "connecting" });
    const es = new EventSource(`${API_PREFIX}/events/stream`);
    this.source = es;
    this.unwatch ??= this.client.getMutationCache().subscribe((e) => {
      if (e.type !== "updated" || (e.action.type !== "success" && e.action.type !== "error")) return;
      this.actedAt = performance.now();
      if (e.action.type === "success") for (const id of jobIdsOf(e.action.data)) this.ownJobs.add(id);
    });
    es.onopen = () => {
      const missed = this.missed;
      this.missed = false;
      this.set({ state: "open" });
      // The browser resumes with Last-Event-ID, but queries that failed
      // while the server was away are refreshed all the same. Job-state
      // messages are never replayed, so the job lists are read again too.
      // A connection made anew after a refusal resumes nothing at all.
      if (missed) void this.client.invalidateQueries();
    };
    es.onerror = () => {
      // EventSource reconnects by itself (the server sends retry: 3000)
      // unless the connection was refused outright.
      if (es.readyState === EventSource.CLOSED) {
        // What is pending is still read.
        this.disconnect();
        this.set({ state: "reconnecting" });
        setTimeout(() => {
          if (this.snapshot.state === "reconnecting" && !this.source) this.start();
        }, 5000);
      } else {
        this.set({ state: "reconnecting" });
      }
      this.missed = true;
    };
    // One listener. The copies named after their kind have no listener and are dropped by the browser.
    es.onmessage = (msg: MessageEvent<string>) => this.receive(msg);
  }

  private disconnect(): void {
    this.source?.close();
    this.source = null;
    this.lastId = 0;
  }

  stop(): void {
    this.disconnect();
    this.unwatch?.();
    this.unwatch = null;
    if (this.timer) clearTimeout(this.timer);
    this.timer = null;
    this.pending.clear();
    this.pendingEvents = [];
    this.readAt.clear();
    this.actedAt = -Infinity;
    this.ownJobs.clear();
    this.missed = false;
    this.set({ state: "idle" });
  }

  private want(keys: QueryKey[]): void {
    const since = performance.now();
    for (const key of keys) {
      const id = familyId(key);
      if (!this.pending.has(id)) this.pending.set(id, { key, since });
    }
    this.timer ??= setTimeout(() => this.flush(), FLUSH_MS);
  }

  private receive(msg: MessageEvent<string>): void {
    let row: StreamMessage;
    try {
      row = JSON.parse(msg.data) as StreamMessage;
    } catch {
      return;
    }
    if (!row || typeof row.kind !== "string") return;
    if (row.kind === JOB_STATE) {
      if (!isJobChange(row.payload)) return;
      const change = row.payload;
      // The row moves at once; the refetch brings the result, the error and the finish time.
      this.client.setQueriesData<Page<Job> | Job>({ queryKey: qk.jobs }, (old) => applyJobChange(old, change));
      if (SETTLED.has(change.state) && this.ownJobs.delete(change.job_id)) this.actedAt = performance.now();
      this.want(jobInvalidationKeys(change));
      return;
    }
    if (row.kind === STREAM_GAP) {
      // Changes were missed that no later event will announce: read everything again.
      void this.client.invalidateQueries();
      return;
    }
    if (typeof row.id !== "number" || row.id <= this.lastId) return;
    this.lastId = row.id;
    this.pendingEvents.push({ id: row.id, ts: row.ts, kind: row.kind, payload: row.payload });
    this.want(invalidationKeys(row.kind));
  }

  /** Whether a pending family may be read now. */
  private ready(id: string, p: Pending, now: number): boolean {
    const last = this.readAt.get(id) ?? -Infinity;
    const reading = this.client.getQueryCache().findAll({ queryKey: p.key, fetchStatus: "fetching" });
    // The first read of a query cannot be started over: an invalidation joins it.
    if (reading.some((q) => q.state.data === undefined)) return false;
    // Once for each action, also when that aborts a read that began before it.
    if (last <= this.actedAt && now - this.actedAt < ACTION_MS) return true;
    if (HEAVY.has(id) && now - last < HEAVY_MS) return false;
    return reading.length === 0 || now - p.since >= PATIENCE_MS;
  }

  private flush(): void {
    this.timer = null;
    if (this.pendingEvents.length > 0) {
      const fresh = this.pendingEvents.reverse();
      this.pendingEvents = [];
      this.set({ recent: [...fresh, ...this.snapshot.recent].slice(0, RECENT_MAX) });
    }
    const now = performance.now();
    for (const [id, p] of [...this.pending]) {
      if (this.ready(id, p, now)) {
        this.pending.delete(id);
        this.readAt.set(id, now);
        void this.client.invalidateQueries({ queryKey: p.key });
      } else {
        // Stale at once all the same: a page opened meanwhile reads for itself.
        void this.client.invalidateQueries({ queryKey: p.key, refetchType: "none" });
      }
    }
    if (this.pending.size > 0) this.timer ??= setTimeout(() => this.flush(), FLUSH_MS);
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
