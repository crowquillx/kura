import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { countNotCached } from "../api/queries";
import type { AcquisitionDetail, Transition, TriedCandidate } from "../api/types";
import { ACQUISITION_STATES } from "../api/types";
import { ACQUISITION } from "../test/fixtures";
import { AcquisitionStateBadge, candidateOutcomes, CandidatesTried, STATE_HELP, Timeline } from "./acquisitions";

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
const WITH_MISSES: AcquisitionDetail = { ...ACQUISITION, state: "available", candidate_index: 2, candidates_total: 4, candidates: [cand(0, "A"), cand(1, "B"), { ...cand(2, "C"), current: true }, cand(3, "D")], history: MISSES };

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
  it("reads each candidate's outcome from the history", () => {
    expect(candidateOutcomes(WITH_MISSES).map((o) => o.outcome)).toEqual(["not_cached", "not_cached", "in_use", "untried"]);
    expect(candidateOutcomes(ACQUISITION).map((o) => o.outcome)).toEqual(["in_use"]);
  });

  it("marks cache misses, the current candidate and those never tried", () => {
    render(<CandidatesTried acquisition={WITH_MISSES} />);
    const rows = within(screen.getByTestId("candidates-tried")).getAllByRole("listitem");
    expect(rows.map((r) => r.dataset.outcome)).toEqual(["not_cached", "not_cached", "in_use", "untried"]);
    expect(within(rows[0] as HTMLElement).getByText("not cached")).toBeInTheDocument();
    expect(within(rows[0] as HTMLElement).getByText("A")).toBeInTheDocument();
    expect(within(rows[2] as HTMLElement).getByText("current")).toBeInTheDocument();
    expect(within(rows[3] as HTMLElement).getByText("not tried")).toBeInTheDocument();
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
      expect(badge.title).toBe(STATE_HELP[state]);
      expect(STATE_HELP[state].length).toBeGreaterThan(10);
      unmount();
    }
  });

  it("gives the states a person must act on a tone of their own", () => {
    const tone = (state: string) => {
      const { unmount } = render(<AcquisitionStateBadge state={state} />);
      const cls = screen.getByTestId("acquisition-state").firstElementChild?.className ?? "";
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

describe("countNotCached", () => {
  const now = new Date("2026-11-30T12:00:00Z").getTime();
  const ev = (id: number, ts: string, to: string) => ({ id, ts, kind: "acquisition.transition", payload: { to } });
  it("counts the cache misses of the last day", () => {
    const events = [ev(4, "2026-11-30T11:00:00Z", "not_cached"), ev(3, "2026-11-30T10:00:00Z", "searching"), ev(2, "2026-11-29T13:00:00Z", "not_cached"), ev(1, "2026-11-28T10:00:00Z", "not_cached")];
    expect(countNotCached(events, now, 500)).toEqual({ count: 2, complete: true });
  });
  it("reports a lower bound when a full page did not reach a day back", () => {
    const events = [ev(2, "2026-11-30T11:00:00Z", "not_cached"), ev(1, "2026-11-30T10:00:00Z", "not_cached")];
    expect(countNotCached(events, now, 2)).toEqual({ count: 2, complete: false });
    expect(countNotCached(events, now, 500)).toEqual({ count: 2, complete: true });
  });
});
