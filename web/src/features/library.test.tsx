import { screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { refusal, renderWithQuery, stubApi } from "../test/server";
import { useAnimeByAid, useAnimeByAids } from "./library";

afterEach(() => vi.unstubAllGlobals());

/** The library holds AniDB 239 as anime 1 and nothing else. */
function library() {
  return stubApi((c) => {
    const m = /^\/anime\/by-aid\/(\d+)$/.exec(c.path);
    if (!m) return undefined;
    if (m[1] === "239") return { status: 200, body: { id: 1, aid: 239, title: "Naruto", episodes: [] } };
    return refusal(404, "not_found", "anime not found");
  });
}

function One({ aid }: { aid: number | null }) {
  const a = useAnimeByAid(aid);
  return <p data-testid="one">{a ? `${a.id}:${a.title}` : "absent"}</p>;
}

function Many({ aids }: { aids: number[] }) {
  const map = useAnimeByAids(aids);
  return <p data-testid="many">{aids.map((aid) => `${aid}=${map.get(aid)?.id ?? "absent"}`).join(" ")}</p>;
}

describe("library anime by AniDB ID", () => {
  it("asks for one anime by its AniDB ID and never for a page of the library", async () => {
    const calls = library();
    renderWithQuery(<One aid={239} />);
    await waitFor(() => expect(screen.getByTestId("one")).toHaveTextContent("1:Naruto"));
    expect(calls.map((c) => c.path)).toEqual(["/anime/by-aid/239"]);
  });

  it("treats 404 as the answer: absent, and not asked again", async () => {
    const calls = library();
    const { rerender, client } = renderWithQuery(<One aid={4880} />);
    await waitFor(() => expect(calls).toHaveLength(1));
    await waitFor(() => expect(client.isFetching()).toBe(0));
    expect(screen.getByTestId("one")).toHaveTextContent("absent");
    rerender(<One aid={4880} />);
    expect(calls).toHaveLength(1);
  });

  it("asks nothing without an AniDB ID", () => {
    const calls = library();
    renderWithQuery(<One aid={null} />);
    expect(screen.getByTestId("one")).toHaveTextContent("absent");
    expect(calls).toHaveLength(0);
  });

  it("looks up a list one ID at a time, each ID once", async () => {
    const calls = library();
    renderWithQuery(<Many aids={[239, 4880, 239]} />);
    await waitFor(() => expect(screen.getByTestId("many")).toHaveTextContent("239=1 4880=absent 239=1"));
    expect(calls.map((c) => c.path).sort()).toEqual(["/anime/by-aid/239", "/anime/by-aid/4880"]);
  });
});
