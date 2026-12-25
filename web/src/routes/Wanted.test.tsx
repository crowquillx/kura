import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { QualityProfile, WantedAll, WantedAllItem, WantedMonitorSummary } from "../api/types";
import { MonitorForm } from "../features/monitor";
import { refusal, renderRouted, stubApi } from "../test/server";
import { Waiting } from "./Library";
import { WantedPage } from "./Wanted";

const SHIRO: WantedMonitorSummary = {
  monitor_id: 1,
  aid: 800001,
  anime_id: 5,
  title: "Kura no Shiro",
  poster_url: "/api/v1/anime/5/poster",
  mode: "all",
  profile_id: 1,
  enabled: true,
  last_search_at: null,
  episodes_in_library: 1,
  total: 3,
  missing: 2,
  upgrades: 1,
  in_flight: 0,
  shown: 3,
};
const NAGAI: WantedMonitorSummary = { ...SHIRO, monitor_id: 2, aid: 800003, anime_id: null, title: "Nagai Tabi", poster_url: null, episodes_in_library: 0, total: 1, missing: 1, upgrades: 0, shown: 1 };
const QUIET: WantedMonitorSummary = { ...SHIRO, monitor_id: 3, aid: 800002, anime_id: 6, title: "Shiro Zoku", total: 0, missing: 0, upgrades: 0, shown: 0 };

const item = (m: WantedMonitorSummary, number: number, reason: "missing" | "upgrade", air_date: string | null = null): WantedAllItem => ({
  monitor_id: m.monitor_id,
  aid: m.aid,
  anime_id: m.anime_id,
  title: m.title,
  poster_url: m.poster_url,
  kind: "R",
  number,
  label: String(number),
  reason,
  in_flight: false,
  air_date,
});

function answer(items: WantedAllItem[], monitors: WantedMonitorSummary[], over: Partial<WantedAll> = {}): WantedAll {
  return { items, total: items.length, page: 1, page_size: 200, kind: "all", counts: { all: 4, missing: 3, upgrades: 1, in_flight: 0 }, monitors, ...over };
}

describe("Wanted", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("shows every monitor's wanted episodes from one request, grouped by anime", async () => {
    const all = answer([item(SHIRO, 2, "missing"), item(SHIRO, 3, "missing"), item(SHIRO, 1, "upgrade"), item(NAGAI, 1, "missing", "2019-04-05")], [SHIRO, NAGAI, QUIET]);
    const calls = stubApi((c) => (c.path === "/wanted" ? { status: 200, body: all } : undefined));
    renderRouted(<WantedPage />);
    const cards = await screen.findAllByTestId("wanted-monitor");
    expect(cards).toHaveLength(2);
    expect(calls.filter((c) => c.path === "/wanted")).toHaveLength(1);
    expect(calls.some((c) => c.path.startsWith("/monitors/"))).toBe(false);
    expect(screen.getByTestId("wanted-total")).toHaveTextContent("4");
    expect(within(cards[0] as HTMLElement).getAllByTestId("wanted-episode")).toHaveLength(3);
    expect(within(cards[0] as HTMLElement).getByRole("link", { name: "Kura no Shiro" })).toBeInTheDocument();
    const nagai = cards[1] as HTMLElement;
    expect(within(nagai).getByText("not in the library")).toBeInTheDocument();
    expect(within(nagai).getByRole("link", { name: "Search for episode 1 of Nagai Tabi" })).toHaveAttribute("title", "Aired 2019-04-05. Search for this episode");
    expect(screen.getByTestId("wanted-quiet")).toHaveTextContent("Shiro Zoku");
  });

  it("asks the server for the chosen kind and page", async () => {
    const user = userEvent.setup();
    const calls = stubApi((c) =>
      c.path === "/wanted"
        ? { status: 200, body: answer(c.query.get("kind") === "upgrades" ? [item(SHIRO, 1, "upgrade")] : [item(SHIRO, 2, "missing")], [SHIRO], { total: 450, kind: (c.query.get("kind") ?? "all") as WantedAll["kind"] }) }
        : undefined,
    );
    renderRouted(<WantedPage />);
    await screen.findAllByTestId("wanted-monitor");
    expect(calls[0]?.query.get("page_size")).toBe("200");
    await user.selectOptions(screen.getByRole("combobox", { name: "Show wanted episodes" }), "upgrades");
    await waitFor(() => expect(calls.some((c) => c.query.get("kind") === "upgrades" && c.query.get("page") === "1")).toBe(true));
    await user.click(within(screen.getByRole("navigation", { name: "Wanted pages" })).getByRole("button", { name: /next/i }));
    await waitFor(() => expect(calls.some((c) => c.query.get("kind") === "upgrades" && c.query.get("page") === "2")).toBe(true));
  });

  it("says that the profiles could not be loaded, not that none exists", async () => {
    const user = userEvent.setup();
    stubApi((c) => (c.path === "/wanted" ? { status: 200, body: answer([item(SHIRO, 2, "missing")], [SHIRO]) } : c.path === "/quality-profiles" ? refusal(500, "internal", "broken") : undefined));
    renderRouted(<WantedPage />);
    await user.click(await screen.findByRole("button", { name: "By AniDB ID" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("This could not be loaded");
    expect(screen.queryByRole("button", { name: "Create the default profile" })).toBeNull();
  });

  it("searches every monitor after a confirmation, through POST /wanted/search", async () => {
    const user = userEvent.setup();
    const calls = stubApi((c) =>
      c.path === "/wanted" ? { status: 200, body: answer([item(SHIRO, 2, "missing")], [SHIRO]) } : c.method === "POST" && c.path === "/wanted/search" ? { status: 202, body: { job_id: 77 } } : undefined,
    );
    renderRouted(<WantedPage />);
    await user.click(await screen.findByTestId("wanted-search-all"));
    const dialog = await screen.findByRole("dialog", { name: "Search every monitor now?" });
    expect(calls.some((c) => c.path === "/wanted/search")).toBe(false);
    await user.selectOptions(within(dialog).getByRole("combobox", { name: "Search for" }), "missing");
    await user.click(within(dialog).getByRole("button", { name: "Search for 3 episodes" }));
    await waitFor(() => expect(calls.find((c) => c.path === "/wanted/search")?.body).toEqual({ kind: "missing" }));
    expect(await screen.findByText("Job 77")).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("says when nothing is monitored", async () => {
    stubApi((c) => (c.path === "/wanted" ? { status: 200, body: answer([], [], { counts: { all: 0, missing: 0, upgrades: 0, in_flight: 0 } }) } : undefined));
    renderRouted(<WantedPage />);
    expect(await screen.findByTestId("wanted-empty")).toHaveTextContent("Nothing is monitored");
    expect(screen.queryByTestId("wanted-search-all")).toBeNull();
  });
});

describe("MonitorForm", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("shows the refusal of an anime the datasets do not know", async () => {
    stubApi((c) => (c.path === "/monitors" ? refusal(422, "validation_failed", "invalid", { aid: "the datasets do not know this AniDB anime" }) : undefined));
    renderRouted(<MonitorForm aid={999999} profiles={[{ id: 1, name: "Default" } as QualityProfile]} />);
    await userEvent.setup().click(await screen.findByRole("button", { name: "Start monitoring" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("the datasets do not know this AniDB anime");
  });
});

describe("Library waiting strip", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("lists the monitored anime the library has no file of, from GET /wanted", async () => {
    const calls = stubApi((c) => (c.path === "/wanted" ? { status: 200, body: answer([], [SHIRO, NAGAI]) } : undefined));
    renderRouted(<Waiting />);
    const cards = await screen.findAllByTestId("waiting-card");
    expect(cards).toHaveLength(1);
    expect(cards[0]).toHaveAttribute("data-aid", "800003");
    expect(cards[0]).toHaveTextContent("1 missing");
    expect(calls).toHaveLength(1);
    expect(calls[0]?.query.get("page_size")).toBe("1");
  });
});
