import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Calendar, CalendarEntry } from "../api/types";
import { renderRouted, stubApi } from "../test/server";
import { CalendarBody, rangeOf } from "./Calendar";

const entry = (over: Partial<CalendarEntry>): CalendarEntry => ({
  anime_id: 5,
  aid: 800001,
  title: "Kura no Shiro",
  poster_url: null,
  monitored: false,
  monitor_id: null,
  kind: "R",
  number: 1,
  label: "1",
  episode_title: "",
  air_date: "2026-12-03",
  air_time: null,
  status: "have",
  ...over,
});

const answer = (items: CalendarEntry[]): Calendar => ({ start: "", end: "", today: "2026-12-03", items, total: items.length });

describe("Calendar", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("asks for the days a view shows", () => {
    expect(rangeOf("week", "2026-12-03")).toMatchObject({ start: "2026-11-30", end: "2026-12-06" });
    expect(rangeOf("month", "2026-12-17")).toMatchObject({ start: "2026-11-30", end: "2027-01-10" });
    expect(rangeOf("agenda", "2026-12-03")).toMatchObject({ start: "2026-12-03", end: "2026-12-30" });
  });

  it("lists episodes by day in the agenda, with their status and a link to the anime or a search", async () => {
    const items = [
      entry({ number: 1, label: "1", episode_title: "The gate", status: "have" }),
      entry({ anime_id: null, aid: 800003, title: "Nagai Tabi", number: 2, label: "2", status: "missing", monitored: true, monitor_id: 2 }),
      entry({ air_date: "2026-12-10", number: 2, label: "2", status: "not_aired" }),
    ];
    const calls = stubApi((c) => (c.path === "/calendar" ? { status: 200, body: answer(items) } : undefined));
    renderRouted(<CalendarBody search={{ view: "agenda", date: "2026-12-03" }} onSearch={() => {}} />);
    const days = await screen.findAllByTestId("agenda-day");
    expect(days.map((d) => d.dataset.date)).toEqual(["2026-12-03", "2026-12-10"]);
    const call = calls.find((c) => c.path === "/calendar");
    expect(call?.query.get("start")).toBe("2026-12-03");
    expect(call?.query.get("end")).toBe("2026-12-30");
    expect(call?.query.has("monitored_only")).toBe(false);
    const first = within(days[0] as HTMLElement);
    expect(first.getByRole("link", { name: "Kura no Shiro, episode 1, The gate: In the library" })).toHaveAttribute("href", "/anime/5");
    expect(first.getByRole("link", { name: "Nagai Tabi, episode 2: Missing" }).getAttribute("href")).toMatch(/^\/search\/800003\?.*kind=R/);
    expect(screen.getByTestId("calendar-counts")).toHaveTextContent("1 not aired yet");
  });

  it("fills a month grid, folds a busy day and opens it", async () => {
    const user = userEvent.setup();
    const busy = [1, 2, 3, 4, 5].map((n) => entry({ aid: 800000 + n, title: `Anime ${n}`, air_date: "2026-12-10" }));
    const calls = stubApi((c) => (c.path === "/calendar" ? { status: 200, body: answer(busy) } : undefined));
    renderRouted(<CalendarBody search={{ view: "month", date: "2026-12-10" }} onSearch={() => {}} />);
    await waitFor(() => expect(screen.getAllByTestId("calendar-entry")).toHaveLength(3));
    expect(screen.getAllByTestId("calendar-day")).toHaveLength(42);
    expect(calls[0]?.query.get("start")).toBe("2026-11-30");
    expect(calls[0]?.query.get("end")).toBe("2027-01-10");
    await user.click(screen.getByRole("button", { name: "2 more" }));
    expect(screen.getAllByTestId("calendar-entry")).toHaveLength(5);
  });

  it("moves by a week, filters to monitored anime and asks the server for that", async () => {
    const user = userEvent.setup();
    const onSearch = vi.fn();
    const calls = stubApi((c) => (c.path === "/calendar" ? { status: 200, body: answer([]) } : undefined));
    renderRouted(<CalendarBody search={{ view: "week", date: "2026-12-03", monitored: true }} onSearch={onSearch} />);
    await waitFor(() => expect(calls[0]?.query.get("monitored_only")).toBe("true"));
    await user.click(screen.getByRole("button", { name: "Later" }));
    expect(onSearch).toHaveBeenLastCalledWith({ view: "week", date: "2026-12-07", monitored: true });
    await user.click(screen.getByRole("checkbox", { name: "Only monitored anime" }));
    expect(onSearch).toHaveBeenLastCalledWith({ view: "week", date: "2026-12-03", monitored: undefined });
    await user.click(screen.getByRole("button", { name: "Month" }));
    expect(onSearch).toHaveBeenLastCalledWith({ view: "month", date: "2026-12-03", monitored: true });
  });

  it("makes a key limited to the calendar and shows the address with it", async () => {
    const user = userEvent.setup();
    const calls = stubApi((c) =>
      c.path === "/calendar"
        ? { status: 200, body: answer([]) }
        : c.method === "POST" && c.path === "/auth/api-keys"
          ? { status: 201, body: { id: 3, name: "Calendar", prefix: "kura_ab", scopes: ["read:calendar"], system: false, created_at: "", last_used_at: null, revoked_at: null, key: "kura_abc" } }
          : undefined,
    );
    renderRouted(<CalendarBody search={{ view: "agenda" }} onSearch={() => {}} />);
    await user.click(await screen.findByRole("button", { name: "Subscribe" }));
    const dialog = await screen.findByRole("dialog", { name: "Subscribe in a calendar application" });
    expect(calls.some((c) => c.path === "/auth/api-keys")).toBe(false);
    await user.click(within(dialog).getByRole("checkbox", { name: "Only monitored anime" }));
    await user.click(within(dialog).getByRole("button", { name: "Create a calendar key" }));
    const address = await within(dialog).findByRole("textbox", { name: "Calendar address" });
    expect(calls.find((c) => c.path === "/auth/api-keys")?.body).toEqual({ name: "Calendar", scopes: ["read:calendar"] });
    expect((address as HTMLInputElement).value).toBe(`${window.location.origin}/api/v1/calendar.ics?api_key=kura_abc&monitored_only=true`);
  });
});
