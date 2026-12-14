import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Dashboard, Job, SystemTask } from "../api/types";
import { renderRouted, stubApi } from "../test/server";
import { interval, SystemPage, until } from "./System";

const job = (over: Partial<Job>): Job =>
  ({
    id: 7,
    kind: "datasets_update",
    dedupe_key: "datasets_update",
    payload: {},
    state: "succeeded",
    attempts: 1,
    max_attempts: 3,
    run_after: "2026-12-03T08:00:00Z",
    lease_until: null,
    last_error: "",
    result: null,
    created_at: "2026-12-03T08:00:00Z",
    updated_at: "2026-12-03T08:00:05Z",
    finished_at: "2026-12-03T08:00:05Z",
    ...over,
  }) as Job;

const TASKS: SystemTask[] = [
  {
    key: "rss_sync",
    kind: "rss_sync",
    name: "RSS sync",
    description: "Reads the newest releases.",
    scheduled: false,
    every_seconds: 0,
    off_reason: "Runs while an enabled indexer has RSS on.",
    runnable: false,
    last_job: null,
    next_run_at: null,
  },
  {
    key: "datasets_update",
    kind: "datasets_update",
    name: "Dataset update",
    description: "Downloads the mapping datasets.",
    scheduled: true,
    every_seconds: 86400,
    off_reason: "",
    runnable: true,
    last_job: job({}),
    next_run_at: new Date(Date.now() + 3 * 3600_000).toISOString(),
  },
  {
    key: "scan_root:1",
    kind: "scan_root",
    name: "Library scan: library",
    description: "Lists a library root.",
    scheduled: true,
    every_seconds: 900,
    off_reason: "",
    runnable: true,
    last_job: job({ id: 9, kind: "scan_root", dedupe_key: "scan_root:1", state: "running", finished_at: null }),
    next_run_at: null,
  },
];

const DASH = {
  storage_roots: [{ id: 1, name: "library", kind: "library", path: "/library", health: "unreachable", healthy: false, reason: "timed out after 5s" }],
  secrets: "ok",
  io: { roots: [{ root: "library", readdir_calls: 4, stat_calls: 2, lstat_calls: 9, readlink_calls: 3, errors: 0, timeouts: 0 }], metadata_calls: 18, content_opens: 0, content_bytes_read: 0 },
} as unknown as Dashboard;

function serve() {
  return stubApi((c) => {
    if (c.path === "/system/tasks" && c.method === "GET") return { status: 200, body: { items: TASKS, total: TASKS.length } };
    if (c.path.startsWith("/system/tasks/") && c.method === "POST") return { status: 202, body: { job_id: 12, created: true } };
    if (c.path === "/dashboard") return { status: 200, body: DASH };
    if (c.path === "/health") return { status: 200, body: { status: "ok", db: "ok", datasets: { loaded: true, sources: ["anime-lists"] }, version: "0.1.0", commit: "abc1234", build_date: "2026-12-01T00:00:00Z" } };
    if (c.path === "/indexers") return { status: 200, body: { items: [], total: 0 } };
    if (c.path === "/backends") return { status: 200, body: { items: [], total: 0 } };
    if (c.path === "/settings/media-server") return { status: 200, body: { enabled: false, kind: "silo", base_url: "", api_key_set: false, library_id: "", path_map: [] } };
    return undefined;
  });
}

describe("System", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("lists scheduled tasks first, says why one is off, and runs one now", async () => {
    const calls = serve();
    const user = userEvent.setup();
    renderRouted(<SystemPage />);
    const rows = await screen.findAllByTestId("system-task");
    expect(rows.map((r) => r.dataset.key)).toEqual(["datasets_update", "scan_root:1", "rss_sync"]);

    const datasets = rows[0] as HTMLElement;
    expect(within(datasets).getByText("every 24 h")).toBeInTheDocument();
    expect(within(datasets).getByText("in 3 h")).toBeInTheDocument();

    // A run in progress: its button waits.
    const scan = rows[1] as HTMLElement;
    expect(within(scan).getByRole("button", { name: "Run Library scan: library now" })).toBeDisabled();

    // Off: the reason, and no "Run now".
    const rss = rows[2] as HTMLElement;
    expect(within(rss).getByText("Runs while an enabled indexer has RSS on.")).toBeInTheDocument();
    expect(within(rss).getByRole("button", { name: "Run RSS sync now" })).toBeDisabled();

    await user.click(within(datasets).getByRole("button", { name: "Run Dataset update now" }));
    await waitFor(() => expect(calls.some((c) => c.method === "POST" && c.path === "/system/tasks/datasets_update/run")).toBe(true));
    expect(await screen.findByText("Dataset update: queued")).toBeInTheDocument();
  });

  it("shows the health of every connection, the remote I/O counters and the version", async () => {
    serve();
    renderRouted(<SystemPage />);
    const health = await screen.findByTestId("system-health");
    const root = await within(health).findByTestId("health-root");
    expect(root).toHaveTextContent("unreachable");
    expect(root).toHaveTextContent("timed out after 5s");
    expect(await within(health).findByText("Without an indexer Kura cannot find new releases.")).toBeInTheDocument();
    expect(await within(health).findByText("Without a backend Kura cannot download what it finds.")).toBeInTheDocument();
    expect(await within(health).findByTestId("health-media-server")).toHaveTextContent("off");
    // Moved here from the dashboard.
    expect(await screen.findByTestId("stat-content-opens")).toHaveTextContent("0");
    expect(screen.getByTestId("stat-metadata-calls")).toHaveTextContent("18");
    expect(await screen.findByTestId("system-version")).toHaveTextContent("0.1.0");
  });

  it("words intervals and the time to the next run", () => {
    expect(interval(900)).toBe("every 15 min");
    expect(interval(6 * 3600)).toBe("every 6 h");
    expect(interval(48 * 3600)).toBe("every 2 days");
    expect(interval(0)).toBe("off");
    const now = Date.parse("2026-12-03T10:00:00Z");
    expect(until("2026-12-03T09:00:00Z", now)).toBe("due now");
    expect(until("2026-12-03T10:20:00Z", now)).toBe("in 20 min");
    expect(until("2026-12-05T10:00:00Z", now)).toBe("in 2 days");
  });
});
