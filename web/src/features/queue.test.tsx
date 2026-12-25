import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Acquisition, AcquisitionPage } from "../api/types";
import { STUCK_REASONS } from "../lib/reasons";
import { ACQUISITION } from "../test/fixtures";
import { type Call, renderRouted, stubApi } from "../test/server";
import { etaText, Queue } from "./queue";

const base: Acquisition = { ...ACQUISITION, candidates_total: 1 } as Acquisition;

const DOWNLOADING: Acquisition = {
  ...base,
  id: 11,
  state: "processing",
  in_flight: true,
  title: "[SubsPlease] Kura no Shiro - 01 (1080p)",
  candidate_title: "Kura no Shiro - 01 (SubsPlease, 1080p)",
  size: 1000,
  state_since: "2026-12-03T10:00:00Z",
  progress: { backend_state: "downloading", fraction: 0.4, size: 1000, downloaded: 400, at: "2026-12-03T10:05:00Z", eta_seconds: 3720 },
  stuck: null,
};
const FAILED: Acquisition = {
  ...base,
  id: 12,
  state: "failed",
  in_flight: false,
  title: "[Group] Kura no Shiro - 02",
  candidate_title: null,
  last_error: "no enabled backend accepts torrent",
  progress: null,
  stuck: { code: "failed", since: "2026-12-03T09:00:00Z", detail: "no enabled backend accepts torrent" },
};

function page(items: Acquisition[]): AcquisitionPage {
  return { items, total: items.length, limit: 50, offset: 0, by_state: { processing: 1, failed: 1 }, states: [] } as unknown as AcquisitionPage;
}

describe("Queue", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("asks for the queue, and shows progress, time left and why something is stuck", async () => {
    const calls = stubApi((c) => (c.path === "/acquisitions" ? { status: 200, body: page([DOWNLOADING, FAILED]) } : c.path === "/backends" ? { status: 200, body: { items: [], total: 0, kinds: [] } } : undefined));
    renderRouted(<Queue filter="queue" onFilter={() => {}} />);
    const rows = await screen.findAllByTestId("queue-row");
    expect(rows).toHaveLength(2);
    const first = rows[0] as HTMLElement;
    expect(within(first).getByText("Kura no Shiro - 01 (SubsPlease, 1080p)")).toBeInTheDocument();
    expect(within(first).getByRole("progressbar")).toHaveAttribute("aria-valuenow", "400");
    expect(within(first).getByTestId("queue-progress")).toHaveTextContent("40% · 400 B of 1000 B");
    expect(within(first).getByTestId("queue-progress")).toHaveTextContent("1h 2m left");
    const second = rows[1] as HTMLElement;
    expect(within(second).getByTestId("queue-stuck")).toHaveTextContent(`Failed. ${STUCK_REASONS.failed?.text}`);
    expect(within(second).getByTestId("queue-stuck")).toHaveTextContent("no enabled backend accepts torrent");
    expect(calls.find((c) => c.path === "/acquisitions")?.query.get("queue")).toBe("true");
  });

  it("applies a bulk action to the selection, and asks first before removing", async () => {
    const user = userEvent.setup();
    const posts: Call[] = [];
    stubApi((c) => {
      if (c.path === "/acquisitions") return { status: 200, body: page([DOWNLOADING, FAILED]) };
      if (c.path === "/backends") return { status: 200, body: { items: [], total: 0, kinds: [] } };
      if (c.path === "/acquisitions/bulk") {
        posts.push(c);
        const body = c.body as { ids: number[]; action: string };
        return {
          status: 200,
          body: {
            action: body.action,
            succeeded: 1,
            failed: body.ids.length - 1,
            results: body.ids.map((id, i) => ({ id, ok: i === 0, code: i === 0 ? null : "state_conflict", message: i === 0 ? null : "not in a state that allows this" })),
          },
        };
      }
      return undefined;
    });
    renderRouted(<Queue filter="queue" onFilter={() => {}} />);
    await screen.findAllByTestId("queue-row");
    expect(screen.queryByTestId("queue-toolbar")).not.toBeInTheDocument();
    await user.click(screen.getByRole("checkbox", { name: "Select every acquisition on this page" }));
    const bar = screen.getByTestId("queue-toolbar");
    expect(bar).toHaveTextContent("2 selected");

    await user.click(within(bar).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(posts).toHaveLength(1));
    expect(posts[0]?.body).toEqual({ ids: [11, 12], action: "retry" });
    // What was refused stays selected.
    await waitFor(() => expect(screen.getByTestId("queue-toolbar")).toHaveTextContent("1 selected"));
    expect(screen.getByRole("checkbox", { name: `Select ${FAILED.title}` })).toBeChecked();

    await user.click(within(screen.getByTestId("queue-toolbar")).getByRole("button", { name: "Remove…" }));
    const dialog = await screen.findByRole("dialog", { name: "Remove 1 acquisition?" });
    expect(posts).toHaveLength(1);
    await user.type(within(dialog).getByLabelText("Reason (optional)"), "wrong release");
    await user.click(within(dialog).getByLabelText("Also put each release on the blocklist"));
    await user.click(within(dialog).getByRole("button", { name: "Remove 1 acquisition" }));
    await waitFor(() => expect(posts).toHaveLength(2));
    expect(posts[1]?.body).toEqual({ ids: [12], action: "remove", reason: "wrong release", blocklist: true });
  });

  it("goes back a page when the last row of the last page is removed", async () => {
    const user = userEvent.setup();
    let all = Array.from({ length: 51 }, (_, i): Acquisition => ({ ...DOWNLOADING, id: i + 1, candidate_title: `Release ${i + 1}` }));
    stubApi((c) => {
      if (c.path === "/acquisitions") {
        const offset = Number(c.query.get("offset") ?? 0);
        return { status: 200, body: { ...page(all.slice(offset, offset + 50)), total: all.length, offset } };
      }
      if (c.path === "/backends") return { status: 200, body: { items: [], total: 0, kinds: [] } };
      if (c.path === "/acquisitions/bulk") {
        all = all.slice(0, 50);
        return { status: 200, body: { action: "cancel", succeeded: 1, failed: 0, results: [{ id: 51, ok: true, code: null, message: null }] } };
      }
      return undefined;
    });
    renderRouted(<Queue filter="queue" onFilter={() => {}} />);
    await user.click(await screen.findByRole("button", { name: "Next" }));
    await user.click(await screen.findByRole("checkbox", { name: "Select Release 51" }));
    await user.click(within(screen.getByTestId("queue-toolbar")).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByText("Release 51")).not.toBeInTheDocument());
    await waitFor(() => expect(screen.getAllByTestId("queue-row")).toHaveLength(50));
    expect(screen.queryByText("The queue is empty")).not.toBeInTheDocument();
  });

  it("gives the time in a state as a length, however short or long", async () => {
    const since = (ms: number) => new Date(Date.now() - ms).toISOString();
    const items = [
      { ...DOWNLOADING, state_since: since(1000) },
      { ...FAILED, state_since: since(90 * 86400_000) },
    ];
    stubApi((c) => (c.path === "/acquisitions" ? { status: 200, body: page(items) } : c.path === "/backends" ? { status: 200, body: { items: [], total: 0, kinds: [] } } : undefined));
    renderRouted(<Queue filter="queue" onFilter={() => {}} />);
    const rows = await screen.findAllByTestId("queue-row");
    expect(within(rows[0] as HTMLElement).getByText("for 1m")).toBeInTheDocument();
    expect(within(rows[1] as HTMLElement).getByText("for 2mo")).toBeInTheDocument();
  });

  it("says when the queue is empty", async () => {
    stubApi((c) => (c.path === "/acquisitions" ? { status: 200, body: page([]) } : c.path === "/backends" ? { status: 200, body: { items: [], total: 0, kinds: [] } } : undefined));
    renderRouted(<Queue filter="queue" onFilter={() => {}} />);
    expect(await screen.findByText("The queue is empty")).toBeInTheDocument();
  });

  it("writes the time left briefly", () => {
    expect(etaText(30)).toBe("30s");
    expect(etaText(600)).toBe("10m");
    expect(etaText(3720)).toBe("1h 2m");
    expect(etaText(3 * 86400)).toBe("3d");
  });
});
