import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { AnimeListItem, AnimeListPage } from "../api/types";
import { type Call, renderRouted, stubApi } from "../test/server";
import type { LibrarySearch } from "../router";
import { LibraryView } from "./Library";

const anime = (over: Partial<AnimeListItem>): AnimeListItem =>
  ({
    id: 1,
    aid: 800001,
    title: "Kura no Shiro",
    preferred_title: null,
    type: "TV",
    year: 2019,
    provisional: false,
    episodes_have: 1,
    episodes_expected: 4,
    episodes_missing: 3,
    review_count: 0,
    poster_url: null,
    owned_elsewhere: null,
    monitor: null,
    airing: "airing",
    next_air_date: null,
    ...over,
  }) as AnimeListItem;

const SHIRO = anime({ monitor: { id: 4, enabled: true, mode: "missing", profile_id: 1 }, next_air_date: "2026-12-08" });
const ZOKU = anime({ id: 2, aid: 800002, title: "Kura no Shiro Zoku", airing: "finished" });
const LOOSE = anime({ id: 3, aid: null, title: "Unknown show", provisional: true });

function answer(c: Call) {
  if (c.path === "/anime") return { status: 200, body: { items: [SHIRO, ZOKU, LOOSE], total: 3, limit: 60, offset: 0, types: ["Movie", "TV"] } satisfies AnimeListPage };
  if (c.path === "/quality-profiles") return { status: 200, body: { items: [{ id: 1, name: "Default" }, { id: 2, name: "Strict" }], total: 2 } };
  return undefined;
}

describe("Library", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("asks for the filters, offers the library's types and shows the monitor and next air date", async () => {
    const user = userEvent.setup();
    const onSearch = vi.fn();
    const calls = stubApi(answer);
    renderRouted(<LibraryView search={{ monitored: "yes", profile: 2, type: "TV", airing: "airing" }} onSearch={onSearch} />);
    const cards = await screen.findAllByTestId("anime-card");
    const list = calls.find((c) => c.path === "/anime");
    expect(Object.fromEntries(list?.query ?? [])).toMatchObject({ monitored: "true", profile_id: "2", type: "TV", airing: "airing" });
    expect(within(cards[0] as HTMLElement).getByText("monitored")).toBeInTheDocument();
    // A card is one link: what its badges mean is spoken with it.
    expect(within(cards[0] as HTMLElement).getAllByRole("link")[0]).toHaveAccessibleName(/monitored\. Kura looks for this anime's episodes by itself/);
    expect(within(cards[2] as HTMLElement).getAllByRole("link")[0]).toHaveAccessibleName(/provisional: not matched to an AniDB entry yet/);
    expect(cards[0]).toHaveTextContent(/next/);
    expect(within(cards[1] as HTMLElement).queryByText("monitored")).toBeNull();
    expect(within(screen.getByRole("combobox", { name: "Type" })).getAllByRole("option").map((o) => o.textContent)).toEqual(["Any type", "Movie", "TV"]);
    await user.selectOptions(screen.getByRole("combobox", { name: "Monitored" }), "no");
    expect(onSearch).toHaveBeenLastCalledWith({ monitored: "no", profile: 2, type: "TV", airing: "airing", page: undefined }, false);
  });

  it("follows a query that changes from elsewhere instead of writing the old text back", async () => {
    const user = userEvent.setup();
    const onSearch = vi.fn();
    stubApi(answer);
    function Host() {
      const [search, setSearch] = useState<LibrarySearch>({ q: "naruto" });
      return (
        <>
          <button onClick={() => setSearch({})}>Library link</button>
          <button onClick={() => setSearch({ q: "bleach" })}>Global search</button>
          <LibraryView search={search} onSearch={onSearch} />
        </>
      );
    }
    renderRouted(<Host />);
    const box = await screen.findByRole("searchbox", { name: "Search titles" });
    expect(box).toHaveValue("naruto");
    await user.click(screen.getByRole("button", { name: "Library link" }));
    expect(box).toHaveValue("");
    await user.click(screen.getByRole("button", { name: "Global search" }));
    expect(box).toHaveValue("bleach");
    await act(() => new Promise((r) => setTimeout(r, 400)));
    expect(onSearch).not.toHaveBeenCalled();
    await user.type(box, "!");
    await waitFor(() => expect(onSearch).toHaveBeenCalledWith({ q: "bleach!", page: undefined }, true));
  });

  it("counts and clears filters while keeping the search and sort", async () => {
    const user = userEvent.setup();
    const onSearch = vi.fn();
    stubApi(answer);
    renderRouted(<LibraryView search={{ q: "Shiro", sort: "-year", review: true, type: "TV", page: 2 }} onSearch={onSearch} />);
    const filters = await screen.findByRole("button", { name: "Filters (2)" });
    expect(filters).toHaveAttribute("aria-expanded", "true");
    await user.click(filters);
    expect(filters).toHaveAttribute("aria-expanded", "false");
    await user.click(filters);
    await user.click(screen.getByRole("button", { name: "Clear filters" }));
    expect(onSearch).toHaveBeenLastCalledWith({ q: "Shiro", sort: "-year" });
  });

  it("selects anime and monitors them in one request, keeping the refused ones selected", async () => {
    const user = userEvent.setup();
    const calls = stubApi((c) =>
      c.method === "POST" && c.path === "/monitors/bulk"
        ? {
            status: 200,
            body: {
              action: "monitor",
              succeeded: 1,
              failed: 1,
              results: [
                { aid: 800001, ok: true, code: "unchanged", message: "", monitor_id: 4 },
                { aid: 800002, ok: false, code: "no_datasets", message: "no mapping dataset is loaded", monitor_id: null },
              ],
            },
          }
        : answer(c),
    );
    renderRouted(<LibraryView search={{}} onSearch={() => {}} />);
    await screen.findAllByTestId("anime-card");
    await user.click(screen.getByRole("button", { name: "Select" }));
    expect(screen.getByRole("checkbox", { name: "Select Unknown show" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Monitor…" })).toBeDisabled();
    await user.click(screen.getByRole("button", { name: "Select this page" }));
    expect(screen.getByTestId("library-toolbar")).toHaveTextContent("2 selected");
    await user.click(screen.getByRole("button", { name: "Monitor…" }));
    const dialog = await screen.findByRole("dialog", { name: "Monitor 2 anime?" });
    expect(calls.some((c) => c.path === "/monitors/bulk")).toBe(false);
    await waitFor(() => expect(within(dialog).getByRole("combobox", { name: "Quality profile" })).toHaveValue("1"));
    await user.selectOptions(within(dialog).getByRole("combobox", { name: "Monitor" }), "missing");
    await user.click(within(dialog).getByRole("button", { name: "Monitor 2 anime" }));
    await waitFor(() => expect(calls.find((c) => c.path === "/monitors/bulk")?.body).toEqual({ aids: [800001, 800002], action: "monitor", profile_id: 1, mode: "missing" }));
    expect(await screen.findByText("1 done, 1 refused")).toBeInTheDocument();
    await waitFor(() => expect(screen.getByTestId("library-toolbar")).toHaveTextContent("1 selected"));
    expect(screen.getByRole("checkbox", { name: "Select Kura no Shiro Zoku" })).toBeChecked();
  });

  it("stops monitoring without a profile or mode", async () => {
    const user = userEvent.setup();
    const calls = stubApi((c) =>
      c.method === "POST" && c.path === "/monitors/bulk" ? { status: 200, body: { action: "unmonitor", succeeded: 1, failed: 0, results: [{ aid: 800001, ok: true, code: "disabled", message: "", monitor_id: 4 }] } } : answer(c),
    );
    renderRouted(<LibraryView search={{}} onSearch={() => {}} />);
    await screen.findAllByTestId("anime-card");
    await user.click(screen.getByRole("button", { name: "Select" }));
    await user.click(screen.getByRole("checkbox", { name: "Select Kura no Shiro" }));
    await user.click(screen.getByRole("button", { name: "Stop monitoring…" }));
    const dialog = await screen.findByRole("dialog", { name: "Stop monitoring 1 anime?" });
    expect(within(dialog).queryByRole("combobox")).toBeNull();
    await user.click(within(dialog).getByRole("button", { name: "Stop monitoring 1 anime" }));
    await waitFor(() => expect(calls.find((c) => c.path === "/monitors/bulk")?.body).toEqual({ aids: [800001], action: "unmonitor" }));
    await waitFor(() => expect(screen.getByTestId("library-toolbar")).toHaveTextContent("0 selected"));
  });
});
