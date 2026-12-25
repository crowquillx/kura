import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Dashboard } from "../api/types";
import { todayISO } from "../lib/dates";
import { LIBRARY_ONLY_PREF } from "../lib/prefs";
import { renderRouted, stubApi } from "../test/server";
import { DashboardPage, problemsOf, SetupPrompt, setupGaps } from "./Dashboard";

const ROOT = { id: 1, name: "library", kind: "library", path: "/library", health: "healthy", healthy: true, reason: "", last_scan_at: null };

function dash(over: Partial<Dashboard> = {}): Dashboard {
  return {
    anime: 3,
    episodes: 30,
    assets: { total: 31, by_state: { available: 31 } },
    identifications: [],
    review: { count: 0, by_reason: [] },
    missing_episodes: { anime_with_known_count: 3, incomplete_anime: 1, missing_episodes: 2, datasets_loaded: true },
    storage_roots: [ROOT],
    jobs: { failed: 0, by_kind_state: [], recent_failed: [] },
    recent_events: [],
    io: { roots: [], metadata_calls: 10, content_opens: 0, content_bytes_read: 0 },
    datasets: { loaded: true, sources: ["anime-lists"], loaded_at: "2026-12-03T00:00:00Z" },
    acquisitions: { in_flight: 1, failed: 0, not_cached_24h: 0 },
    pending_upgrades: 0,
    ownership_conflicts: 0,
    secrets: "ok",
    setup: { indexers: 1, backends: 1, monitors: 1, quality_profiles: 1 },
    ...over,
  } as Dashboard;
}

describe("setup gaps", () => {
  it("asks for a storage root first, then for what downloads need", () => {
    expect(setupGaps(dash({ storage_roots: [] })).library.map((g) => g.step)).toEqual(["storage"]);
    expect(setupGaps(dash({ setup: { indexers: 0, backends: 1, monitors: 0, quality_profiles: 0 } })).downloads.map((g) => g.step)).toEqual(["indexer", "monitor"]);
    expect(setupGaps(dash()).downloads).toEqual([]);
    // An older server sends no counts: nothing is claimed.
    expect(setupGaps(dash({ setup: undefined })).downloads).toEqual([]);
  });
});

describe("SetupPrompt", () => {
  beforeEach(() => window.localStorage.clear());

  it("prompts while an indexer, a backend or a monitor is missing, and can be told the library is all", async () => {
    const user = userEvent.setup();
    const d = dash({ setup: { indexers: 0, backends: 0, monitors: 1, quality_profiles: 1 } });
    renderRouted(<SetupPrompt d={d} />);
    const prompt = await screen.findByTestId("setup-prompt");
    expect(prompt).toHaveTextContent("no indexer, no download backend");
    expect(within(prompt).getByRole("link", { name: "Set up downloads" })).toHaveAttribute("href", "/welcome?step=indexer");
    await user.click(within(prompt).getByRole("button", { name: "Use library only" }));
    expect(screen.queryByTestId("setup-prompt")).toBeNull();
    expect(window.localStorage.getItem(LIBRARY_ONLY_PREF)).toBe("1");
  });

  it("still asks for a storage root of a library-only setup", async () => {
    window.localStorage.setItem(LIBRARY_ONLY_PREF, "1");
    renderRouted(<SetupPrompt d={dash({ storage_roots: [] })} />);
    expect(await screen.findByTestId("setup-prompt")).toHaveTextContent("Nothing is connected yet");
  });
});

describe("problemsOf", () => {
  it("ends the state of a storage root with a full stop, with and without a reason", async () => {
    const roots = [
      { ...ROOT, health: "empty", healthy: false, reason: "root lists nothing" },
      { ...ROOT, id: 2, name: "second", health: "missing", healthy: false },
    ] as Dashboard["storage_roots"];
    renderRouted(<>{problemsOf(dash({ storage_roots: roots }), undefined).map((p) => <p key={p.key} data-testid={p.key}>{p.text}</p>)}</>);
    expect(await screen.findByTestId("root-1")).toHaveTextContent("Storage root library is empty: root lists nothing. Nothing that depends on it");
    expect(screen.getByTestId("root-2")).toHaveTextContent("Storage root second is missing. Nothing that depends on it");
  });

  it("lists what a person must act on", () => {
    const d = dash({
      datasets: { loaded: false, sources: [], loaded_at: null } as unknown as Dashboard["datasets"],
      storage_roots: [{ ...ROOT, health: "unreachable", healthy: false, reason: "timed out" }] as Dashboard["storage_roots"],
      acquisitions: { in_flight: 0, failed: 2, not_cached_24h: 0 },
      jobs: { failed: 1, by_kind_state: [], recent_failed: [] },
    });
    expect(problemsOf(d, undefined).map((p) => p.key)).toEqual(["datasets", "root-1", "acq-failed", "jobs-failed"]);
    expect(problemsOf(dash(), { status: "ok", db: "ok", datasets: { loaded: true, sources: [] }, version: "x", anidb: { state: "backoff", banned: false, backoff_until: "2026-12-04T00:00:00Z" } }).map((p) => p.key)).toEqual(["anidb"]);
    expect(problemsOf(dash(), undefined)).toEqual([]);
  });
});

describe("DashboardPage", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("shows the queue, what is wanted and what airs this week, and no remote I/O", async () => {
    const today = todayISO();
    stubApi((c) => {
      if (c.path === "/dashboard") return { status: 200, body: dash() };
      if (c.path === "/health") return { status: 200, body: { status: "ok", db: "ok", datasets: { loaded: true, sources: [] }, version: "x" } };
      if (c.path === "/wanted") return { status: 200, body: { items: [], total: 0, page: 1, page_size: 1, kind: "all", counts: { all: 5, missing: 4, upgrades: 1, in_flight: 2 }, monitors: [] } };
      if (c.path === "/calendar")
        return {
          status: 200,
          body: {
            start: c.query.get("start"),
            end: c.query.get("end"),
            today,
            total: 1,
            items: [{ anime_id: 5, aid: 800001, title: "Kura no Shiro", poster_url: null, monitored: true, monitor_id: 1, kind: "R", number: 4, label: "Episode 4", episode_title: "", air_date: today, air_time: null, status: "not_aired" }],
          },
        };
      return undefined;
    });
    renderRouted(<DashboardPage />);
    expect(await screen.findByTestId("acquisitions-card")).toBeInTheDocument();
    await waitFor(() => expect(screen.getByTestId("stat-wanted-missing")).toHaveTextContent("4"));
    expect(screen.getByTestId("stat-wanted-in-flight")).toHaveTextContent("2");
    const episode = await screen.findByTestId("upcoming-episode");
    expect(episode).toHaveTextContent("Today");
    expect(episode).toHaveTextContent("Kura no Shiro");
    expect(episode).toHaveTextContent("not aired");
    expect(screen.queryByTestId("remote-io")).toBeNull();
    expect(screen.queryByTestId("setup-prompt")).toBeNull();
    expect(screen.queryByTestId("attention")).toBeNull();
  });
});
