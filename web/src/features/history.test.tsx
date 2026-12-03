import { screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { AnimeHistoryEntry, Page } from "../api/types";
import { renderRouted, stubApi } from "../test/server";
import { AnimeHistory } from "./history";

const base = { acquisition_id: null, acquisition_title: null, from: null, to: null, cause: null, detail: null, payload: null };
const ITEMS: AnimeHistoryEntry[] = [
  { ...base, source: "event", id: 40, ts: "2026-12-03T10:05:00.000Z", kind: "acquisition.imported", payload: { acquisition_id: 9, aid: 800001, assets: 1 } },
  { ...base, source: "acquisition", id: 12, ts: "2026-12-03T10:04:00.000Z", kind: "acquisition.transition", acquisition_id: 9, acquisition_title: "[SubsPlease] Kura no Shiro - 01", from: "processing", to: "available", cause: "import" },
  { ...base, source: "acquisition", id: 11, ts: "2026-12-03T10:00:00.000Z", kind: "acquisition.transition", acquisition_id: 9, acquisition_title: "[SubsPlease] Kura no Shiro - 01", from: "", to: "pending", cause: "handoff" },
];

describe("AnimeHistory", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("lists acquisition changes and events newest first, with a link to the acquisition", async () => {
    const page: Page<AnimeHistoryEntry> = { items: ITEMS, total: 3, limit: 50, offset: 0 };
    const calls = stubApi((c) => (c.path === "/anime/5/history" ? { status: 200, body: page } : undefined));
    renderRouted(<AnimeHistory animeId={5} />);
    const rows = await screen.findAllByTestId("history-entry");
    expect(rows.map((r) => r.dataset.source)).toEqual(["event", "acquisition", "acquisition"]);
    expect(within(rows[0] as HTMLElement).getByText("Acquisition imported")).toBeInTheDocument();
    expect(within(rows[1] as HTMLElement).getByRole("link", { name: "[SubsPlease] Kura no Shiro - 01" })).toHaveAttribute("href", "/acquisitions/9");
    expect(within(rows[2] as HTMLElement).getByText("Created")).toBeInTheDocument();
    expect(calls[0]?.query.get("limit")).toBe("50");
  });

  it("says when nothing happened yet", async () => {
    stubApi((c) => (c.path === "/anime/5/history" ? { status: 200, body: { items: [], total: 0, limit: 50, offset: 0 } } : undefined));
    renderRouted(<AnimeHistory animeId={5} />);
    expect(await screen.findByText("Nothing has happened yet")).toBeInTheDocument();
  });
});
