import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { AcquisitionDetail, Transition, TriedCandidate } from "../api/types";
import { ACQUISITION_STATES } from "../api/types";
import { ACQUISITION } from "../test/fixtures";
import { renderRouted, stubApi } from "../test/server";
import { AcquisitionStateBadge, Blocklist, candidateStatus, CandidatesTried, LastResortBadge, LastResortNote, NZBFileList, NZBSummary, STATE_HELP, Timeline } from "./acquisitions";

const base = ACQUISITION.candidates[0] as TriedCandidate;
const cand = (index: number, title: string): TriedCandidate => ({ ...base, index, title, current: false });

/** Two cache misses, then the third candidate is accepted and imported. */
const MISSES: Transition[] = [
  { id: 1, ts: "2026-11-30T10:00:00Z", from: "", to: "pending", cause: "grabbed by a monitor", detail: { candidates: 3, episodes: 1 } },
  { id: 2, ts: "2026-11-30T10:00:01Z", from: "pending", to: "searching", cause: "started", detail: {} },
  { id: 3, ts: "2026-11-30T10:00:02Z", from: "searching", to: "not_cached", cause: "torrent_not_cached", detail: { backend: "decypharr", candidate: "A" } },
  { id: 4, ts: "2026-11-30T10:00:03Z", from: "not_cached", to: "searching", cause: "next_candidate", detail: { candidate: "A" } },
  { id: 5, ts: "2026-11-30T10:00:04Z", from: "searching", to: "not_cached", cause: "torrent_not_cached", detail: { backend: "decypharr", candidate: "B" } },
  { id: 6, ts: "2026-11-30T10:00:05Z", from: "not_cached", to: "searching", cause: "next_candidate", detail: { candidate: "B" } },
  { id: 7, ts: "2026-11-30T10:00:06Z", from: "searching", to: "submitted", cause: "accepted", detail: { backend: "decypharr", candidate: "C", uncached: false, adopted: false } },
  { id: 8, ts: "2026-11-30T10:00:20Z", from: "submitted", to: "available", cause: "complete", detail: null },
];
const missed = (at: string) => ({ state: "not_cached", reason: "torrent_not_cached", at });
const WITH_MISSES: AcquisitionDetail = {
  ...ACQUISITION,
  state: "available",
  candidate_index: 2,
  candidates_total: 4,
  candidates: [
    { ...cand(0, "A"), outcome: missed("2026-11-30T10:00:02Z") },
    { ...cand(1, "B"), outcome: missed("2026-11-30T10:00:04Z") },
    { ...cand(2, "C"), current: true, outcome: { state: "submitted", reason: "accepted", at: "2026-11-30T10:00:06Z" } },
    { ...cand(3, "D"), outcome: null },
  ],
  history: MISSES,
};

describe("Timeline", () => {
  it("lists the transitions oldest first, whatever order they arrive in", () => {
    render(<Timeline history={[...ACQUISITION.history].reverse()} />);
    const items = within(screen.getByTestId("acquisition-timeline")).getAllByRole("listitem");
    expect(items.map((li) => li.dataset.to)).toEqual(["pending", "searching", "failed"]);
    expect(items.map((li) => li.dataset.cause)).toEqual(["grabbed by a person", "started", "no_backend"]);
  });

  it("shows from and to as state badges, the cause and what was recorded", () => {
    render(<Timeline history={ACQUISITION.history} />);
    const [first, second, last] = within(screen.getByTestId("acquisition-timeline")).getAllByRole("listitem") as [HTMLElement, HTMLElement, HTMLElement];
    // The first entry has no state before it.
    expect(within(first).getByText("pending")).toBeInTheDocument();
    expect(within(first).queryByText("→")).not.toBeInTheDocument();
    expect(within(first).getByText("Grabbed by a person")).toBeInTheDocument();
    expect(within(first).getByText("5142500")).toBeInTheDocument();
    expect(within(second).getByText("pending")).toBeInTheDocument();
    expect(within(second).getByText("searching")).toBeInTheDocument();
    expect(within(last).getByText("failed")).toBeInTheDocument();
    expect(within(last).getByText("No backend")).toBeInTheDocument();
    expect(within(last).getByText("no enabled backend accepts torrent")).toBeInTheDocument();
    expect(last.querySelector("time")).toHaveAttribute("datetime", ACQUISITION.history[2]?.ts);
  });

  it("renders a long history with every cache miss", () => {
    render(<Timeline history={MISSES} />);
    const items = within(screen.getByTestId("acquisition-timeline")).getAllByRole("listitem");
    expect(items).toHaveLength(8);
    expect(items.filter((li) => li.dataset.to === "not_cached")).toHaveLength(2);
    expect(within(items[2] as HTMLElement).getByText("Torrent not cached")).toBeInTheDocument();
    // A false detail is noise and is left out; the rest is shown.
    expect(within(items[6] as HTMLElement).queryByText("uncached")).not.toBeInTheDocument();
    expect(within(items[6] as HTMLElement).getByText("C")).toBeInTheDocument();
  });

  it("says so when nothing is recorded", () => {
    render(<Timeline history={[]} />);
    expect(screen.getByText("No transition is recorded.")).toBeInTheDocument();
  });
});

describe("candidates tried", () => {
  it("takes each candidate's outcome from the API, not from the history", () => {
    expect(WITH_MISSES.candidates.map(candidateStatus)).toEqual(["not_cached", "not_cached", "submitted", "untried"]);
    // No outcome yet: the current candidate is the one being worked on, the others were not reached.
    expect(candidateStatus({ outcome: null, current: true })).toBe("current");
    expect(candidateStatus({ current: false })).toBe("untried");
    expect(candidateStatus({ outcome: { state: "skipped", reason: "blocklisted", at: "" }, current: false })).toBe("skipped");
    expect(candidateStatus({ outcome: { state: "rejected", reason: "backend_refused", at: "" }, current: true })).toBe("rejected");
    // A history that names no candidate changes nothing: the outcome alone decides.
    expect({ ...WITH_MISSES, history: [] }.candidates.map(candidateStatus)).toEqual(["not_cached", "not_cached", "submitted", "untried"]);
  });

  it("marks cache misses, the current candidate and those never tried, with the recorded reason", () => {
    render(<CandidatesTried acquisition={WITH_MISSES} />);
    const rows = within(screen.getByTestId("candidates-tried")).getAllByRole("listitem");
    expect(rows.map((r) => r.dataset.outcome)).toEqual(["not_cached", "not_cached", "submitted", "untried"]);
    expect(within(rows[0] as HTMLElement).getByText("not cached")).toBeInTheDocument();
    expect(within(rows[0] as HTMLElement).getByText("A")).toBeInTheDocument();
    expect(within(rows[0] as HTMLElement).getByTestId("candidate-outcome")).toHaveTextContent("Torrent not cached");
    expect(within(rows[2] as HTMLElement).getByText("submitted")).toBeInTheDocument();
    expect(within(rows[2] as HTMLElement).getByText("current")).toBeInTheDocument();
    expect(rows[2]).toHaveAttribute("data-current", "true");
    expect(within(rows[3] as HTMLElement).getByText("not tried")).toBeInTheDocument();
    expect(within(rows[3] as HTMLElement).queryByTestId("candidate-outcome")).not.toBeInTheDocument();
  });

  it("shows the current candidate of an acquisition that recorded no outcome", () => {
    render(<CandidatesTried acquisition={ACQUISITION} />);
    const row = within(screen.getByTestId("candidates-tried")).getByRole("listitem");
    expect(row.dataset.outcome).toBe("current");
    expect(within(row).getByText("current")).toBeInTheDocument();
  });

  it("marks a usenet pack passed over for its scrambled file names, and explains why", () => {
    const passed: AcquisitionDetail = {
      ...WITH_MISSES,
      candidates: [
        { ...cand(0, "Pack"), protocol: "usenet", outcome: { state: "obfuscated_pack", reason: "3 of its 3 video files have scrambled names, so they could not be told apart", at: "2026-12-03T10:00:02Z" } },
        { ...cand(1, "Named"), protocol: "usenet", current: true, outcome: { state: "submitted", reason: "backend decypharr-usenet", at: "2026-12-03T10:00:03Z" } },
      ],
    };
    expect(passed.candidates.map(candidateStatus)).toEqual(["obfuscated_pack", "submitted"]);
    render(<CandidatesTried acquisition={passed} />);
    const [first] = within(screen.getByTestId("candidates-tried")).getAllByRole("listitem") as [HTMLElement];
    expect(first.dataset.outcome).toBe("obfuscated_pack");
    expect(within(first).getByRole("button", { name: "scrambled names" })).toHaveAccessibleDescription(/could not tell which file is which episode/);
    expect(within(first).getByTestId("candidate-outcome")).toHaveTextContent("3 of its 3 video files have scrambled names");
  });

  it("explains an acquisition that has no candidate", () => {
    render(<CandidatesTried acquisition={{ ...ACQUISITION, candidates: [] }} />);
    expect(screen.getByText(/manual directory/)).toBeInTheDocument();
  });
});

describe("AcquisitionStateBadge", () => {
  it("has a badge and a sentence for every lifecycle state", () => {
    expect(ACQUISITION_STATES).toHaveLength(13);
    for (const state of ACQUISITION_STATES) {
      const { unmount } = render(<AcquisitionStateBadge state={state} />);
      const badge = screen.getByTestId("acquisition-state");
      expect(badge).toHaveAttribute("data-state", state);
      expect(badge).toHaveTextContent(state.replace(/_/g, " "));
      expect(within(badge).getByRole("button")).toHaveAccessibleDescription(STATE_HELP[state]);
      expect(STATE_HELP[state].length).toBeGreaterThan(10);
      unmount();
    }
  });

  it("gives the states a person must act on a tone of their own", () => {
    const tone = (state: string) => {
      const { unmount } = render(<AcquisitionStateBadge state={state} />);
      const cls = screen.getByTestId("acquisition-state").querySelector("button")?.className ?? "";
      unmount();
      return cls;
    };
    expect(tone("failed")).toContain("text-danger");
    expect(tone("auth_failure")).toContain("text-danger");
    expect(tone("not_cached")).toContain("text-warn");
    expect(tone("available")).toContain("text-ok");
    expect(tone("processing")).toContain("text-accent");
    expect(tone("replacement_pending")).toContain("text-info");
  });
});

describe("Blocklist", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("says why a release is blocked, and asks before removing it", async () => {
    const entry = { id: 7, key: "btih:aa", title: "[Grp] Show - 05", reason: "not_cached", detail: "backend decypharr", acquisition_id: null, created_at: "2026-12-01T00:00:00Z", expires_at: "2026-12-08T00:00:00Z", active: true };
    const calls = stubApi((c) =>
      c.method === "GET" && c.path === "/blocklist" ? { status: 200, body: { items: [entry], total: 1, limit: 50, offset: 0 } } : c.method === "DELETE" ? { status: 204 } : undefined,
    );
    const user = userEvent.setup();
    renderRouted(<Blocklist />);
    const row = await screen.findByTestId("blocklist-row");
    expect(within(row).getByRole("button", { name: "Not cached" })).toHaveAccessibleDescription(/no copy ready/);
    await user.click(within(row).getByRole("button", { name: /^Remove / }));
    const dialog = screen.getByRole("dialog", { name: "Remove from the blocklist?" });
    expect(within(dialog).getByTestId("unblock-confirmation")).toHaveTextContent("Blocked because: Not cached · backend decypharr");
    expect(calls.some((c) => c.method === "DELETE")).toBe(false);
    await user.click(within(dialog).getByRole("button", { name: "Keep it blocked" }));
    expect(calls.some((c) => c.method === "DELETE")).toBe(false);
    await user.click(within(row).getByRole("button", { name: /^Remove / }));
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Remove from the blocklist" }));
    await waitFor(() => expect(calls.filter((c) => c.method === "DELETE").map((c) => c.path)).toEqual(["/blocklist/7"]));
  });
});

describe("Blocklist pages", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("goes back a page when the last entry of the last page is removed", async () => {
    let entries = Array.from({ length: 51 }, (_, i) => ({ id: i + 1, key: `btih:${i}`, title: `Release ${i + 1}`, reason: "not_cached", detail: "", acquisition_id: null, created_at: "2026-12-01T00:00:00Z", expires_at: null, active: true }));
    stubApi((c) => {
      if (c.method === "DELETE") {
        entries = entries.filter((e) => c.path !== `/blocklist/${e.id}`);
        return { status: 204 };
      }
      if (c.path !== "/blocklist") return undefined;
      const offset = Number(c.query.get("offset"));
      return { status: 200, body: { items: entries.slice(offset, offset + 50), total: entries.length, limit: 50, offset } };
    });
    const user = userEvent.setup();
    renderRouted(<Blocklist />);
    await user.click(await screen.findByRole("button", { name: "Next" }));
    await user.click(await screen.findByRole("button", { name: "Remove Release 51 from the blocklist" }));
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Remove from the blocklist" }));
    await waitFor(() => expect(screen.getAllByTestId("blocklist-row")).toHaveLength(50));
    expect(screen.queryByText("The blocklist is empty")).not.toBeInTheDocument();
  });
});

describe("NZB marks", () => {
  it("says an acquisition was a last resort, and nothing when it was not", () => {
    const { rerender } = render(
      <p>
        <LastResortBadge acquisition={{ last_resort: true }} />
        <LastResortNote acquisition={{ last_resort: true }} />
      </p>,
    );
    expect(screen.getByRole("button", { name: "last resort" })).toHaveAccessibleDescription(/Every other release failed/);
    expect(screen.getByTestId("last-resort")).toHaveTextContent(/^Taken as a last resort\. .*Review/);
    rerender(
      <p>
        <LastResortBadge acquisition={{ last_resort: false }} />
        <LastResortNote acquisition={{}} />
      </p>,
    );
    expect(screen.queryByRole("button", { name: "last resort" })).toBeNull();
    expect(screen.queryByTestId("last-resort")).toBeNull();
  });

  it("counts the NZB's files and flags scrambled video names", () => {
    const files = [
      { name: "a8f7d6e5c4b3a2f1e0d9c8b7.mkv", size: 10, index: 0 },
      { name: "b8f7d6e5c4b3a2f1e0d9c8b7.mkv", size: 10, index: 1 },
    ];
    const { rerender } = render(<NZBSummary acquisition={{ nzb_files: files, nzb_obfuscated: true }} />);
    expect(screen.getByTestId("nzb-files")).toHaveTextContent("2 files named · scrambled video names");
    rerender(<NZBSummary acquisition={{ nzb_files: files.slice(0, 1), nzb_obfuscated: false }} />);
    expect(screen.getByTestId("nzb-files")).toHaveTextContent(/^1 file named$/);
  });
});

describe("NZBFileList", () => {
  it("lists the NZB's files in its order with their position and size", () => {
    render(
      <NZBFileList
        files={[
          { name: "b8f7d6e5c4b3a2f1e0d9c8b7.mkv", size: 2048, index: 0 },
          { name: "pack.par2", size: 10, index: 3 },
        ]}
      />,
    );
    const rows = within(screen.getByRole("list", { name: "NZB files" })).getAllByRole("listitem");
    expect(rows).toHaveLength(2);
    expect(rows[0]).toHaveTextContent("#1b8f7d6e5c4b3a2f1e0d9c8b7.mkv2.0 KiB");
    expect(rows[1]).toHaveTextContent("#2pack.par2");
  });
});
