import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider } from "@tanstack/react-router";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { CatalogItem, CatalogSearch } from "../api/types";
import { type Call, stubApi } from "../test/server";
import { Toaster } from "../ui/Toast";
import { AddPage } from "./Add";

const item = (aid: number, title: string, extra: Partial<CatalogItem> = {}): CatalogItem => ({
  aid,
  title,
  matched_title: title,
  via: "title",
  rank: 0,
  type: "TV",
  year: 2002,
  episodes: 220,
  anilist_id: null,
  anime_id: null,
  monitor_id: null,
  poster_url: null,
  owned_elsewhere: null,
  ...extra,
});

const PROFILE = { id: 4, name: "Default", document: {}, created_at: "", updated_at: "" };

/** Renders the Add page at a URL under a memory router with the page's real route ID. */
function renderAt(url: string) {
  const root = createRootRoute({ component: () => <Outlet /> });
  const app = createRoute({ getParentRoute: () => root, id: "app", component: () => <Outlet /> });
  const add = createRoute({
    getParentRoute: () => app,
    path: "/add",
    validateSearch: (s: Record<string, unknown>) => ({ ...(typeof s.q === "string" ? { q: s.q } : {}), ...(s.online === true || s.online === "true" ? { online: true as const } : {}) }),
    component: AddPage,
  });
  const router = createRouter({ routeTree: root.addChildren([app.addChildren([add])]), history: createMemoryHistory({ initialEntries: [url] }) });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
      <Toaster />
    </QueryClientProvider>,
  );
  return router;
}

function catalogAnswer(items: CatalogItem[], online: CatalogSearch["anilist"] = { state: "not_asked", unmapped: [] }): CatalogSearch {
  return { query: "naruto", items, anilist: online };
}

describe("Add anime", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("lists matches, marks what is held, and starts a monitor with a search", async () => {
    const searches: string[] = [];
    const calls: Call[] = stubApi((c) => {
      if (c.path === "/catalog/search") return { status: 200, body: catalogAnswer([item(239, "Naruto"), item(1576, "Naruto Shippuuden", { rank: 2, monitor_id: 9, anime_id: 31 })]) };
      if (c.path === "/quality-profiles") return { status: 200, body: { items: [PROFILE], total: 1 } };
      if (c.path === "/monitors" && c.method === "POST") return { status: 201, body: { id: 12, aid: 239, title: "Naruto", mode: "all", profile_id: 4, episodes: [], enabled: true } };
      if (c.path === "/monitors/12/search") {
        searches.push(c.path);
        return { status: 202, body: { job_id: 77, created: true } };
      }
      return undefined;
    });
    renderAt("/add?q=naruto");
    const rows = await screen.findAllByTestId("add-result");
    expect(rows).toHaveLength(2);
    expect(within(rows[1]!).getByText("monitored")).toBeTruthy();
    expect(within(rows[1]!).getByText("in the library")).toBeTruthy();
    // A monitored anime offers a search instead of Add.
    expect(within(rows[1]!).queryByTestId("add-open")).toBeNull();
    expect(within(rows[0]!).getByText(/TV · 2002 · 220 episodes · AniDB/)).toBeTruthy();

    const user = userEvent.setup();
    await user.click(within(rows[0]!).getByTestId("add-open"));
    const panel = await screen.findByTestId("add-panel");
    await user.click(await within(panel).findByRole("button", { name: "Start monitoring" }));
    await waitFor(() => expect(searches).toEqual(["/monitors/12/search"]));
    expect(calls.find((c) => c.path === "/monitors" && c.method === "POST")?.body).toMatchObject({ aid: 239, mode: "all", profile_id: 4 });
    // Without the online flag AniList is not asked.
    expect(calls.some((c) => c.path === "/catalog/search" && c.query.get("online") !== null)).toBe(false);
  });

  it("asks AniList only on request, and lists what it cannot tie to AniDB", async () => {
    const calls = stubApi((c) => {
      if (c.path === "/catalog/search") {
        return {
          status: 200,
          body: catalogAnswer([item(9977, "Kakusareta", { via: "anilist", anilist_id: 19603, matched_title: "Hidden English Name", rank: 2 })], {
            state: "fetched",
            unmapped: [{ anilist_id: 756, title: "Hidden English Extra", format: "TV", year: 2006 }],
          }),
        };
      }
      return undefined;
    });
    const onlineAsked = () => calls.filter((c) => c.path === "/catalog/search").map((c) => c.query.get("online"));
    const router = renderAt("/add?q=hidden+english");
    await screen.findAllByTestId("add-result");
    expect(onlineAsked()).toEqual([null]);
    expect(router.state.location.search).toEqual({ q: "hidden english" });
    const user = userEvent.setup();
    await user.click(screen.getAllByRole("button", { name: "Search AniList too" })[0]!);
    await waitFor(() => expect(router.state.location.search).toEqual({ q: "hidden english", online: true }));
    await waitFor(() => expect(onlineAsked()).toEqual([null, "true"]));
    expect(await screen.findByText("AniList asked")).toBeTruthy();
    expect(screen.getByText(/Matched “Hidden English Name”/)).toBeTruthy();
    expect(screen.getByText(/1 AniList result is not tied to an AniDB anime/)).toBeTruthy();
  });

  it("follows a query that changes from elsewhere, and keeps what is typed while a write is under way", async () => {
    stubApi((c) => (c.path === "/catalog/search" ? { status: 200, body: catalogAnswer([item(239, "Naruto")]) } : undefined));
    const router = renderAt("/add");
    const user = userEvent.setup();
    const box = await screen.findByTestId("add-search");
    await user.type(box, "naruto");
    await waitFor(() => expect(router.state.location.search).toEqual({ q: "naruto" }));
    await user.type(box, " s");
    await waitFor(() => expect(router.state.location.search).toEqual({ q: "naruto s" }));
    expect(box).toHaveValue("naruto s");
    await act(() => router.navigate({ to: "/add", search: { q: "Shiro Zoku" } } as never));
    expect(box).toHaveValue("Shiro Zoku");
    await act(() => new Promise((r) => setTimeout(r, 400)));
    expect(router.state.location.search).toEqual({ q: "Shiro Zoku" });
  });

  it("explains an empty search", async () => {
    stubApi(() => undefined);
    renderAt("/add");
    expect(await screen.findByText("Type a title to begin")).toBeTruthy();
  });
});
