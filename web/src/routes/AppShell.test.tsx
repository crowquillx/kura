import { useQueryClient } from "@tanstack/react-query";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useEffect, useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { getEventStream } from "../api/events";
import { GlobalSearch } from "../features/globalsearch";
import { SEQUENCE_MS, shortcutOf, useGlobalShortcuts } from "../lib/shortcuts";
import { renderRouted, stubApi } from "../test/server";
import { ConnectionState, MOBILE_MORE, MOBILE_NAV, MORE_NAV, MoreSheet, PRIMARY_NAV, ShortcutHelp } from "./AppShell";

describe("ConnectionState", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("follows a stream that its parent starts after it has mounted", async () => {
    const sources: { onopen?: () => void }[] = [];
    vi.stubGlobal(
      "EventSource",
      class {
        onopen?: () => void;
        constructor() {
          sources.push(this);
        }
        close() {}
      },
    );
    function Shell() {
      const client = useQueryClient();
      useEffect(() => {
        const stream = getEventStream(client);
        stream.start();
        return () => stream.stop();
      }, [client]);
      return <ConnectionState />;
    }
    renderRouted(<Shell />);
    const badge = await screen.findByTestId("connection-state");
    await waitFor(() => expect(badge).toHaveAttribute("data-state", "connecting"));
    act(() => sources[0]?.onopen?.());
    expect(badge).toHaveAttribute("data-state", "open");
  });
});

describe("shortcutOf", () => {
  it("reads g and a letter as a page, / as search and ? as help", () => {
    const t = 1000;
    const g = shortcutOf({ key: "g" }, null, t);
    expect(g).toEqual({ action: null, pendingAt: t });
    expect(shortcutOf({ key: "l" }, g.pendingAt, t + 300).action).toEqual({ type: "go", to: "/library" });
    expect(shortcutOf({ key: "r" }, g.pendingAt, t + 300).action).toEqual({ type: "go", to: "/review" });
    expect(shortcutOf({ key: "d" }, g.pendingAt, t + 300).action).toEqual({ type: "go", to: "/" });
    // Too late, or not a page letter, or a letter alone: nothing.
    expect(shortcutOf({ key: "l" }, g.pendingAt, t + SEQUENCE_MS + 1).action).toBeNull();
    expect(shortcutOf({ key: "x" }, g.pendingAt, t + 300)).toEqual({ action: null, pendingAt: null });
    expect(shortcutOf({ key: "l" }, null, t).action).toBeNull();
    expect(shortcutOf({ key: "/" }, null, t).action).toEqual({ type: "search" });
    expect(shortcutOf({ key: "?" }, null, t).action).toEqual({ type: "help" });
    // A browser or system shortcut is never ours.
    expect(shortcutOf({ key: "g", ctrlKey: true }, null, t)).toEqual({ action: null, pendingAt: null });
    expect(shortcutOf({ key: "l", metaKey: true }, t, t + 1).action).toBeNull();
  });
});

function Harness({ onSearch, onHelp, pageKeys }: { onSearch: () => void; onHelp: () => void; pageKeys?: (e: KeyboardEvent) => void }) {
  useGlobalShortcuts({ onSearch, onHelp });
  // A page with keys of its own, as Review has: a bubble listener on the window.
  useEffect(() => {
    if (!pageKeys) return;
    window.addEventListener("keydown", pageKeys);
    return () => window.removeEventListener("keydown", pageKeys);
  }, [pageKeys]);
  const [text, setText] = useState("");
  return <input aria-label="A field" value={text} onChange={(e) => setText(e.target.value)} />;
}

describe("useGlobalShortcuts", () => {
  it("goes to a page on g and a letter, and never while typing", async () => {
    const user = userEvent.setup();
    const onSearch = vi.fn<() => void>();
    const { router } = renderRouted(<Harness onSearch={onSearch} onHelp={() => undefined} />);
    await screen.findByLabelText("A field");
    await user.keyboard("gl");
    await waitFor(() => expect(router.state.location.pathname).toBe("/library"));
    await user.keyboard("gc");
    await waitFor(() => expect(router.state.location.pathname).toBe("/calendar"));

    await user.click(screen.getByLabelText("A field"));
    await user.keyboard("gw/");
    expect(screen.getByLabelText("A field")).toHaveValue("gw/");
    expect(router.state.location.pathname).toBe("/calendar");
    expect(onSearch).not.toHaveBeenCalled();

    (screen.getByLabelText("A field") as HTMLInputElement).blur();
    await user.keyboard("/");
    expect(onSearch).toHaveBeenCalledTimes(1);
  });

  it("keeps the second key of a sequence from a page's own keys, and leaves ? to a page that answers it", async () => {
    const user = userEvent.setup();
    const pageKeys = vi.fn<(e: KeyboardEvent) => void>((e) => {
      if (e.key === "?") e.preventDefault();
    });
    const onHelp = vi.fn<() => void>();
    const { router } = renderRouted(<Harness onSearch={() => undefined} onHelp={onHelp} pageKeys={pageKeys} />);
    await screen.findByLabelText("A field");
    await user.keyboard("gr");
    await waitFor(() => expect(router.state.location.pathname).toBe("/review"));
    // The page saw the g, not the r.
    expect(pageKeys.mock.calls.map(([e]) => e.key)).toEqual(["g"]);

    await user.keyboard("?");
    await act(() => new Promise((r) => setTimeout(r, 5)));
    expect(onHelp).not.toHaveBeenCalled();
  });

  it("shows the list on ? where no page has its own", async () => {
    const onHelp = vi.fn<() => void>();
    renderRouted(<Harness onSearch={() => undefined} onHelp={onHelp} />);
    await screen.findByLabelText("A field");
    fireEvent.keyDown(document.body, { key: "?" });
    await waitFor(() => expect(onHelp).toHaveBeenCalledTimes(1));
  });
});

describe("GlobalSearch", () => {
  afterEach(() => vi.unstubAllGlobals());

  function serve() {
    return stubApi((c) => {
      if (c.path === "/anime") return { status: 200, body: { items: [{ id: 5, aid: 800001, title: "Kura no Shiro", poster_url: null }], total: 1, types: [] } };
      if (c.path === "/catalog/search")
        return {
          status: 200,
          body: {
            query: c.query.get("q"),
            items: [
              { aid: 800001, title: "Kura no Shiro", anime_id: 5, type: "TV Series", year: 2020, poster_url: null },
              { aid: 800002, title: "Shiro Zoku", anime_id: null, type: "OVA", year: 2021, poster_url: null },
            ],
            anilist: { state: "not_asked", unmapped: [] },
          },
        };
      return undefined;
    });
  }

  it("finds an anime in the library and in the catalogue, and opens it from the keyboard", async () => {
    const calls = serve();
    const user = userEvent.setup();
    const { router } = renderRouted(<GlobalSearch />);
    const box = await screen.findByRole("combobox", { name: "Search anime" });
    await user.type(box, "shiro");
    const list = await screen.findByRole("listbox", { name: "Search results" });
    await waitFor(() => expect(within(list).getAllByRole("option")).toHaveLength(4));
    const options = within(list).getAllByRole("option");
    expect(options[0]).toHaveTextContent("Kura no Shiro");
    expect(options[0]).toHaveTextContent("In the library");
    // The catalogue's copy of a library anime is not listed twice.
    expect(options[1]).toHaveTextContent("Shiro Zoku");
    expect(options[1]).toHaveTextContent("not in the library");
    expect(options[2]).toHaveTextContent("All library results for “shiro”");
    expect(calls.find((c) => c.path === "/anime")?.query.get("q")).toBe("shiro");
    expect(calls.find((c) => c.path === "/catalog/search")?.query.get("online")).toBeNull();

    expect(box).toHaveAttribute("aria-activedescendant", options[0]?.id);
    await user.keyboard("{Enter}");
    await waitFor(() => expect(router.state.location.pathname).toBe("/anime/5"));
    expect(box).toHaveValue("");
  });

  it("sends an anime that is not in the library to the Add page", async () => {
    serve();
    const user = userEvent.setup();
    const { router } = renderRouted(<GlobalSearch />);
    await user.type(await screen.findByRole("combobox", { name: "Search anime" }), "shiro");
    await waitFor(() => expect(screen.getAllByRole("option")).toHaveLength(4));
    await user.keyboard("{ArrowDown}{Enter}");
    await waitFor(() => expect(router.state.location.pathname).toBe("/add"));
    expect(router.state.location.search).toEqual({ q: "Shiro Zoku" });
  });
});

describe("navigation", () => {
  it("keeps the phone's bar to five places and puts every other page in More", async () => {
    expect(MOBILE_NAV.length + 1).toBeLessThanOrEqual(5);
    const everywhere = [...PRIMARY_NAV, ...MORE_NAV].map((n) => n.to).sort();
    expect([...MOBILE_NAV, ...MOBILE_MORE.map((n) => n.to)].sort()).toEqual(everywhere);
    expect(PRIMARY_NAV.map((n) => n.label)).toEqual(["Dashboard", "Library", "Calendar", "Wanted", "Activity", "Review", "Settings"]);

    const onClose = vi.fn<() => void>();
    renderRouted(<MoreSheet open onClose={onClose} />);
    const nav = await screen.findByRole("navigation", { name: "More pages" });
    for (const label of ["Calendar", "Wanted", "Settings", "Add anime", "Import", "Mapping", "Ownership", "System"]) {
      expect(within(nav).getByRole("link", { name: new RegExp(`^${label}`) })).toBeInTheDocument();
    }
    await userEvent.setup().click(within(nav).getByRole("link", { name: /^System/ }));
    expect(onClose).toHaveBeenCalled();
  });

  it("lists every shortcut", async () => {
    renderRouted(<ShortcutHelp open onClose={() => undefined} />);
    const list = await screen.findByTestId("shortcut-list");
    expect(list).toHaveTextContent("Go to Library");
    expect(list).toHaveTextContent("Go to Settings");
    expect(list).toHaveTextContent("Search anime");
  });
});
