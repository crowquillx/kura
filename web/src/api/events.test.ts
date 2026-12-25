import { QueryClient } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { applyJobChange, EventStream, invalidationKeys, jobInvalidationKeys } from "./events";
import { streamIsOpen } from "./live";
import { fallbackPoll, FALLBACK_POLL_MS, jobsQuery, qk } from "./queries";
import type { Job, JobChange, Page } from "./types";

describe("invalidationKeys", () => {
  it("refreshes the library families when an identification is decided", () => {
    const keys = invalidationKeys("identification.decided");
    for (const k of [qk.dashboard, qk.identifications, qk.anime, qk.assets]) expect(keys).toContainEqual(k);
    expect(keys).not.toContainEqual(qk.settings);
    expect(invalidationKeys("identification.reopened")).toContainEqual(qk.identifications);
  });
  it("maps by family and always includes the dashboard", () => {
    expect(invalidationKeys("storage_root.created")).toContainEqual(qk.storage);
    expect(invalidationKeys("source_finding.detected")).toContainEqual(qk.findings);
    expect(invalidationKeys("match_rule.deleted")).toContainEqual(qk.rules);
    expect(invalidationKeys("something.new")).toEqual([qk.events, qk.dashboard, qk.animeHistory]);
  });
  it("refreshes acquisitions and what monitors want when an acquisition moves", () => {
    const keys = invalidationKeys("acquisition.transition");
    for (const k of [qk.acquisitions, qk.monitors, qk.blocklist, qk.dashboard]) expect(keys).toContainEqual(k);
    expect(keys).not.toContainEqual(qk.anime);
    // An import adds files and episodes to the library.
    for (const k of [qk.acquisitions, qk.anime, qk.assets]) expect(invalidationKeys("acquisition.imported")).toContainEqual(k);
    expect(invalidationKeys("acquisition.owned_elsewhere")).toContainEqual(qk.acquisitions);
  });
  it("refreshes the calendar when the library, a monitor, an acquisition or metadata changes", () => {
    for (const kind of ["asset.imported", "acquisition.imported", "acquisition.transition", "monitor.changed", "metadata.refreshed", "anidb.fetched"]) {
      expect(invalidationKeys(kind)).toContainEqual(qk.calendar);
    }
    expect(jobInvalidationKeys({ kind: "metadata_refresh", state: "succeeded" })).toContainEqual(qk.calendar);
    expect(invalidationKeys("blocklist.removed")).not.toContainEqual(qk.calendar);
  });
  it("maps the other acquisition families", () => {
    expect(invalidationKeys("monitor.changed")).toContainEqual(qk.monitors);
    expect(invalidationKeys("monitor.skipped")).toContainEqual(qk.monitors);
    expect(invalidationKeys("rss.synced")).toContainEqual(qk.rss);
    expect(invalidationKeys("blocklist.removed")).toContainEqual(qk.blocklist);
    expect(invalidationKeys("indexer.changed")).toContainEqual(qk.indexers);
    expect(invalidationKeys("backend.changed")).toContainEqual(qk.backends);
    expect(invalidationKeys("backend.changed")).not.toContainEqual(qk.backendAudit);
    expect(invalidationKeys("backend.destructive_call")).toContainEqual(qk.backendAudit);
    expect(invalidationKeys("quality_profile.changed")).toContainEqual(qk.profiles);
    expect(invalidationKeys("settings.changed")).toContainEqual(qk.seadex);
  });
  it("maps ownership, reference scans and metadata", () => {
    for (const k of [qk.ownership, qk.anime]) expect(invalidationKeys("ownership.conflict")).toContainEqual(k);
    for (const k of [qk.ownership, qk.storage]) expect(invalidationKeys("reference.scanned")).toContainEqual(k);
    for (const k of [qk.anidb, qk.anime]) expect(invalidationKeys("anidb.metadata_stored")).toContainEqual(k);
    for (const k of [qk.anidb, qk.metadata, qk.backups]) expect(invalidationKeys("settings.changed")).toContainEqual(k);
  });
});

describe("jobInvalidationKeys", () => {
  it("always refreshes the job lists, and what a job made only once it settled", () => {
    expect(jobInvalidationKeys({ kind: "backup", state: "running" })).toEqual([qk.jobs, qk.dashboard]);
    expect(jobInvalidationKeys({ kind: "backup", state: "succeeded" })).toContainEqual(qk.backups);
    expect(jobInvalidationKeys({ kind: "metadata_refresh", state: "succeeded" })).toContainEqual(qk.anime);
    expect(jobInvalidationKeys({ kind: "anidb_metadata", state: "failed" })).toContainEqual(qk.anidb);
    expect(jobInvalidationKeys({ kind: "scan_reference", state: "succeeded" })).toContainEqual(qk.ownership);
    // The RSS screen shows its last job in every state.
    expect(jobInvalidationKeys({ kind: "rss_sync", state: "running" })).toContainEqual(qk.rss);
  });
});

/** A stand-in EventSource that records how the client listens. */
class FakeEventSource {
  static instances: FakeEventSource[] = [];
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSED = 2;
  readyState = 0;
  onopen: (() => void) | null = null;
  onerror: (() => void) | null = null;
  onmessage: ((e: MessageEvent<string>) => void) | null = null;
  named: string[] = [];
  closed = false;
  constructor(readonly url: string) {
    FakeEventSource.instances.push(this);
  }
  addEventListener(name: string): void {
    this.named.push(name);
  }
  close(): void {
    this.closed = true;
    this.readyState = 2;
  }
  open(): void {
    this.readyState = 1;
    this.onopen?.();
  }
  /** An answer that is not a stream, such as a proxy's 502: the browser closes for good. */
  refuse(): void {
    this.readyState = 2;
    this.onerror?.();
  }
  /** What the server sends as `event: message`. */
  message(data: unknown): void {
    this.onmessage?.({ data: typeof data === "string" ? data : JSON.stringify(data) } as MessageEvent<string>);
  }
}

const job = (id: number, state: Job["state"]): Job => ({
  id,
  kind: "backup",
  state,
  attempts: 0,
  max_attempts: 3,
  run_after: "2026-12-01T10:00:00Z",
  lease_until: null,
  dedupe_key: "",
  last_error: "",
  created_at: "2026-12-01T10:00:00Z",
  updated_at: "2026-12-01T10:00:00Z",
  finished_at: null,
  payload: null,
  result: null,
});

describe("EventStream", () => {
  let client: QueryClient;
  let stream: EventStream;
  let es: FakeEventSource;
  let invalidated: unknown[];

  beforeEach(() => {
    vi.useFakeTimers();
    FakeEventSource.instances = [];
    vi.stubGlobal("EventSource", FakeEventSource);
    client = new QueryClient();
    invalidated = [];
    const real = client.invalidateQueries.bind(client);
    vi.spyOn(client, "invalidateQueries").mockImplementation((filters, options) => {
      invalidated.push(filters?.queryKey ?? "everything");
      return real(filters, options);
    });
    stream = new EventStream(client);
    stream.start();
    es = FakeEventSource.instances[0] as FakeEventSource;
    es.open();
  });
  afterEach(() => {
    stream.stop();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("listens through onmessage alone, with no listener per kind", () => {
    expect(FakeEventSource.instances).toHaveLength(1);
    expect(es.url).toBe("/api/v1/events/stream");
    expect(es.named).toEqual([]);
    expect(es.onmessage).toBeTypeOf("function");
    expect(stream.getSnapshot().state).toBe("open");
    expect(streamIsOpen()).toBe(true);
  });

  it("takes the kind from the payload, also a kind it has never heard of", () => {
    es.message({ id: 7, ts: "2026-12-01T10:00:00Z", kind: "identification.decided", payload: { asset_id: 2 } });
    es.message({ id: 8, ts: "2026-12-01T10:00:01Z", kind: "brand.new_kind", payload: null });
    expect(invalidated).toEqual([]); // batched
    vi.advanceTimersByTime(300);
    expect(stream.getSnapshot().recent.map((e) => [e.id, e.kind])).toEqual([
      [8, "brand.new_kind"],
      [7, "identification.decided"],
    ]);
    for (const k of [qk.events, qk.dashboard, qk.identifications, qk.anime]) expect(invalidated).toContainEqual(k);
    // One refetch per family for the batch, not one per event.
    expect(invalidated.filter((k) => JSON.stringify(k) === JSON.stringify(qk.dashboard))).toHaveLength(1);
  });

  it("handles a row once when it is delivered twice", () => {
    const row = { id: 9, ts: "2026-12-01T10:00:00Z", kind: "scan.completed", payload: null };
    es.message(row);
    es.message(row);
    es.message({ ...row, id: 5 });
    vi.advanceTimersByTime(300);
    expect(stream.getSnapshot().recent.map((e) => e.id)).toEqual([9]);
  });

  it("reads the event log again before the short list of recent events leaves a hole in it", () => {
    let id = 0;
    const send = (n: number) => {
      for (let i = 0; i < n; i++) es.message({ id: ++id, ts: "2026-12-01T10:00:00Z", kind: "asset.imported", payload: null });
      vi.advanceTimersByTime(300);
    };
    const reads = () => invalidated.filter((k) => JSON.stringify(k) === JSON.stringify(qk.eventLog)).length;
    send(200);
    expect(reads()).toBe(0);
    send(100);
    expect(stream.getSnapshot().recent).toHaveLength(200);
    expect(reads()).toBe(1);
    // Up to 300 were read with the log, so nothing is lost until event 301 is dropped.
    send(200);
    expect(reads()).toBe(1);
    send(1);
    expect(reads()).toBe(2);
  });

  it("ignores what is not an event", () => {
    es.message("not json");
    es.message({ id: 1 });
    es.message({ id: null, ts: "", kind: "scan.completed", payload: null });
    vi.advanceTimersByTime(300);
    expect(stream.getSnapshot().recent).toEqual([]);
    expect(invalidated).toEqual([]);
  });

  it("moves a job in the cached lists on job.state and refreshes them, without logging an event", () => {
    const params = { limit: 50, offset: 0 };
    const page: Page<Job> = { items: [job(4, "queued"), job(3, "succeeded")], total: 2, limit: 50, offset: 0 };
    client.setQueryData(jobsQuery(params).queryKey, page);
    const change: JobChange = { job_id: 4, kind: "backup", state: "running", attempts: 1, updated_at: "2026-12-01T10:00:05Z", has_error: false };
    es.message({ id: null, ts: change.updated_at, kind: "job.state", payload: change });
    // At once, before any refetch.
    const now = client.getQueryData(jobsQuery(params).queryKey);
    expect(now?.items.map((j) => [j.id, j.state, j.attempts])).toEqual([
      [4, "running", 1],
      [3, "succeeded", 0],
    ]);
    vi.advanceTimersByTime(300);
    expect(stream.getSnapshot().recent).toEqual([]);
    expect(invalidated).toContainEqual(qk.jobs);
    expect(invalidated).not.toContainEqual(qk.backups);
    es.message({ id: null, ts: "2026-12-01T10:00:09Z", kind: "job.state", payload: { ...change, state: "succeeded" } });
    vi.advanceTimersByTime(300);
    expect(invalidated).toContainEqual(qk.backups);
  });

  it("reads everything again when the stream says events were deleted before it resumed", () => {
    es.message({ id: null, ts: "2026-12-01T10:00:00Z", kind: "stream.gap", payload: { last_event_id: 4, first_retained_id: 90, missed: 85 } });
    expect(invalidated).toEqual(["everything"]);
    expect(stream.getSnapshot().recent).toEqual([]);
    // The events that are left follow as usual.
    es.message({ id: 90, ts: "2026-12-01T10:00:01Z", kind: "scan.completed", payload: null });
    vi.advanceTimersByTime(300);
    expect(stream.getSnapshot().recent.map((e) => e.id)).toEqual([90]);
  });

  it("reads everything again after a reconnect, because job.state is never replayed", () => {
    es.onerror?.();
    expect(stream.getSnapshot().state).toBe("reconnecting");
    expect(streamIsOpen()).toBe(false);
    es.open();
    expect(invalidated).toEqual(["everything"]);
  });

  it("reads nothing again when the first connection of a page opens", () => {
    vi.advanceTimersByTime(60_000);
    expect(stream.getSnapshot().state).toBe("open");
    expect(invalidated).toEqual([]);
  });

  it("reads everything again after the browser gave the connection up, as it does when a proxy answers 502", () => {
    es.message({ id: 7, ts: "2026-12-01T10:00:00Z", kind: "scan.completed", payload: null });
    vi.advanceTimersByTime(300);
    invalidated.length = 0;
    es.onerror?.(); // the connection drops, and the browser tries again
    es.refuse(); // the proxy answers 502: the browser does not try a third time
    expect(stream.getSnapshot().state).toBe("reconnecting");
    vi.advanceTimersByTime(5000);
    expect(FakeEventSource.instances).toHaveLength(2);
    // Still refused: nothing to read yet, and the next attempt follows.
    (FakeEventSource.instances[1] as FakeEventSource).refuse();
    vi.advanceTimersByTime(5000);
    expect(FakeEventSource.instances).toHaveLength(3);
    expect(invalidated).toEqual([]);
    (FakeEventSource.instances[2] as FakeEventSource).open();
    expect(stream.getSnapshot().state).toBe("open");
    // Once, and not again by a later message.
    expect(invalidated).toEqual(["everything"]);
    vi.advanceTimersByTime(60_000);
    expect(invalidated).toEqual(["everything"]);
  });

  it("starts clean after a sign-out, also one made while the connection was refused", () => {
    es.refuse();
    stream.stop();
    vi.advanceTimersByTime(60_000);
    expect(FakeEventSource.instances).toHaveLength(1);
    stream.start();
    (FakeEventSource.instances[1] as FakeEventSource).open();
    expect(invalidated).toEqual([]);
  });
});

describe("job lists without polling", () => {
  it("applies a change to a list and to a single job, and leaves others alone", () => {
    const c: JobChange = { job_id: 4, kind: "backup", state: "failed", attempts: 3, updated_at: "t", has_error: true };
    const page: Page<Job> = { items: [job(1, "queued")], total: 1, limit: 50, offset: 0 };
    expect(applyJobChange(page, c)).toBe(page);
    expect(applyJobChange(job(4, "running"), c)).toMatchObject({ state: "failed", attempts: 3 });
    expect(applyJobChange(undefined, c)).toBeUndefined();
  });

  it("polls only as a fallback while the stream is down and a job is active", () => {
    vi.stubGlobal("EventSource", FakeEventSource);
    FakeEventSource.instances = [];
    const stream = new EventStream(new QueryClient());
    expect(fallbackPoll(true)).toBe(FALLBACK_POLL_MS);
    stream.start();
    (FakeEventSource.instances[0] as FakeEventSource).open();
    expect(fallbackPoll(true)).toBe(false);
    expect(fallbackPoll(false)).toBe(false);
    stream.stop();
    expect(fallbackPoll(true)).toBe(FALLBACK_POLL_MS);
    expect(fallbackPoll(false)).toBe(false);
    vi.unstubAllGlobals();
  });
});
