import { screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { SearchResult } from "../api/types";
import { SEARCH } from "../test/fixtures";
import { renderWithQuery, stubApi } from "../test/server";
import { SearchProgress, SearchReport, searchBody } from "./Search";

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("searchBody", () => {
  const ep = { aid: 239, kind: "R" as const, number: 5 };
  it("asks for one episode, the wanted set, batches only or single episodes only", () => {
    expect(searchBody(239, "episode", ep, undefined)).toEqual({ aid: 239, episodes: [ep] });
    expect(searchBody(239, "wanted", ep, 3)).toEqual({ aid: 239, profile_id: 3 });
    expect(searchBody(239, "batch", ep, undefined)).toEqual({ aid: 239, only: "batch" });
    expect(searchBody(239, "episodes", undefined, undefined)).toEqual({ aid: 239, only: "episodes" });
  });
});

describe("SearchProgress", () => {
  it("names the enabled indexers being asked", async () => {
    stubApi((c) =>
      c.path === "/indexers"
        ? { status: 200, body: { items: [{ id: 1, name: "Nyaa", enabled: true }, { id: 2, name: "Off", enabled: false }, { id: 3, name: "Usenet", enabled: true }] } }
        : undefined,
    );
    renderWithQuery(<SearchProgress scope="batch" />);
    const status = screen.getByRole("status");
    expect(status).toHaveTextContent("batches only (whole seasons)");
    const list = await screen.findByRole("list", { name: "Indexers asked" });
    expect(within(list).getAllByRole("listitem").map((li) => li.textContent?.trim())).toEqual(["Nyaa", "Usenet"]);
    expect(status).toHaveTextContent("Asking 2 indexers");
  });
});

describe("SearchReport", () => {
  it("says why an indexer failed in words", () => {
    const result: SearchResult = { ...SEARCH, failures: [{ indexer: "Nyaa", query: "Naruto 05", code: "rate_limited", detail: "429" }] } as SearchResult;
    renderWithQuery(<SearchReport result={result} />);
    const failures = screen.getByTestId("indexer-failures");
    expect(within(failures).getByRole("button", { name: "Rate limited" })).toHaveAccessibleDescription(/slow down/);
    expect(failures).toHaveTextContent("429");
  });
});
