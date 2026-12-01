import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Presentation, PresentationShow } from "../api/types";
import { toast, Toaster } from "../ui/Toast";
import { DeletePresentationDialog, renumbered, ShowsView } from "./presentations";

const PRESENTATION: Presentation = { id: 3, name: "main", root_path: "/srv/lib", mode: "franchise", naming_options: {}, created_at: "2026-01-01T00:00:00Z" };

const season = (anime_id: number, aid: number, n: number, title: string, position: number, extra: Partial<PresentationShow["seasons"][number]> = {}) => ({
  anime_id,
  aid,
  season: n,
  title,
  current_title: title,
  season_title: title,
  start_date: `200${position}-10-03`,
  manual: false,
  chronological_position: position,
  ...extra,
});

/** Naruto: Shippuuden was appended as season 3 although it aired second, and its name changed in the metadata. */
const NARUTO: PresentationShow = {
  id: 7,
  folder_name: "Naruto (2002) [anidb-239]",
  title: "Naruto",
  year: 2002,
  current_folder_name: "NARUTO (2002) [anidb-239]",
  out_of_order: true,
  title_changed: true,
  seasons: [season(1, 239, 1, "Naruto", 1), season(2, 1000, 2, "Naruto Movie", 3), season(3, 4880, 3, "Shippuuden", 2, { current_title: "Naruto Shippuden" })],
};
const BLEACH: PresentationShow = { id: 8, folder_name: "Bleach (2004) [anidb-2369]", title: "Bleach", year: 2004, current_folder_name: "Bleach (2004) [anidb-2369]", out_of_order: false, title_changed: false, seasons: [season(31, 2369, 1, "Bleach", 1)] };

interface Call {
  method: string;
  path: string;
  body: unknown;
}

function server(opts: { shows?: PresentationShow[]; notFranchise?: boolean; seasonTaken?: boolean; inUse?: boolean } = {}) {
  const calls: Call[] = [];
  const json = (status: number, body: unknown) => new Response(body === undefined ? null : JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
  const shows = opts.shows ?? [NARUTO, BLEACH];
  vi.stubGlobal(
    "fetch",
    vi.fn<typeof fetch>(async (input, init) => {
      const path = new URL(String(input), "http://kura.test").pathname.replace("/api/v1", "");
      const method = init?.method ?? "GET";
      const body: unknown = typeof init?.body === "string" ? JSON.parse(init.body) : undefined;
      if (method !== "GET") calls.push({ method, path, body });
      if (method === "GET" && path === "/presentations/3/shows") {
        if (opts.notFranchise) return json(409, { error: { code: "not_franchise", message: "the presentation is not in mode franchise" } });
        return json(200, { items: shows, total: shows.length });
      }
      if (method === "POST" && /\/shows\/7\/(renumber|rename)$/.test(path)) return json(200, { ...NARUTO, out_of_order: false, title_changed: false });
      if (method === "PUT" && path === "/presentations/3/seasons/3") {
        if (opts.seasonTaken) return json(409, { error: { code: "season_taken", message: "season 1 of the show is taken" } });
        return json(200, BLEACH);
      }
      if (method === "DELETE" && path === "/presentations/3") {
        if (opts.inUse && !(body as { unpublish?: boolean } | undefined)?.unpublish) {
          return json(409, { error: { code: "presentation_in_use", message: "the presentation owns published entries", details: { links: 1096, sidecars: 18, directories: 12 } } });
        }
        return new Response(null, { status: 204 });
      }
      return json(404, { error: { code: "not_found", message: path } });
    }),
  );
  return calls;
}

function wrap(ui: React.ReactNode) {
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      {ui}
      <Toaster />
    </QueryClientProvider>,
  );
}

beforeEach(() => toast.clear());
afterEach(() => vi.unstubAllGlobals());

describe("renumbered", () => {
  it("numbers the seasons 1 to n by first airing", () => {
    expect(renumbered(NARUTO).map((r) => [r.season.title, r.season.season, r.to])).toEqual([
      ["Naruto", 1, 1],
      ["Shippuuden", 3, 2],
      ["Naruto Movie", 2, 3],
    ]);
  });
});

describe("ShowsView", () => {
  it("lists the stored shows and seasons, with frozen names and out-of-order seasons flagged", async () => {
    server();
    wrap(<ShowsView presentation={PRESENTATION} />);
    const shows = await screen.findAllByTestId("stored-show");
    expect(shows).toHaveLength(2);
    const [naruto, bleach] = shows as [HTMLElement, HTMLElement];
    expect(naruto).toHaveAttribute("data-out-of-order", "true");
    expect(within(naruto).getByText("Naruto (2002)")).toBeInTheDocument();
    expect(within(naruto).getByText("frozen")).toBeInTheDocument();
    expect(within(naruto).getByText("Naruto (2002) [anidb-239]")).toBeInTheDocument();
    expect(within(naruto).getByText("seasons out of order")).toBeInTheDocument();
    expect(within(naruto).getByText("name changed in metadata")).toBeInTheDocument();
    expect(within(naruto).getByText("NARUTO (2002) [anidb-239]")).toBeInTheDocument();
    const seasons = within(naruto).getAllByTestId("stored-season");
    expect(seasons.map((s) => s.dataset.outOfOrder)).toEqual([undefined, "true", "true"]);
    expect(seasons[2]).toHaveTextContent("metadata now: Naruto Shippuden");
    expect(seasons[2]).toHaveTextContent("2 ≠ season");
    expect(bleach).not.toHaveAttribute("data-out-of-order");
    expect(within(bleach).queryByText("seasons out of order")).not.toBeInTheDocument();
    // One season: nothing to renumber.
    expect(within(bleach).getByRole("button", { name: "Renumber Bleach" })).toBeDisabled();
  });

  it("renumbers only after a preview of the new numbers was confirmed", async () => {
    const calls = server();
    const user = userEvent.setup();
    wrap(<ShowsView presentation={PRESENTATION} />);
    await user.click(await screen.findByRole("button", { name: "Renumber Naruto" }));
    const dialog = screen.getByRole("dialog", { name: "Renumber the seasons of Naruto?" });
    expect(dialog).toHaveTextContent("Nothing moves on disk now: the links move at the next publish.");
    const rows = within(within(dialog).getByTestId("show-action-preview")).getAllByRole("listitem");
    expect(rows.map((r) => r.textContent)).toEqual([expect.stringContaining("unchanged"), expect.stringContaining("Season 3 → Season 2"), expect.stringContaining("Season 2 → Season 3")]);
    expect(calls).toHaveLength(0);
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(calls).toHaveLength(0);

    await user.click(screen.getByRole("button", { name: "Renumber Naruto" }));
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Renumber" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0]).toEqual({ method: "POST", path: "/presentations/3/shows/7/renumber", body: undefined });
    expect(await screen.findByText("Seasons renumbered")).toBeInTheDocument();
    // The layout changed, nothing moved: the plan is offered.
    expect(screen.getByTestId("layout-changed")).toHaveTextContent("Nothing moved on disk");
  });

  it("renames from metadata with no body, after showing stored and current names", async () => {
    const calls = server();
    const user = userEvent.setup();
    wrap(<ShowsView presentation={PRESENTATION} />);
    await user.click(await screen.findByRole("button", { name: "Rename Naruto from metadata" }));
    const dialog = screen.getByRole("dialog", { name: "Take the names of Naruto from metadata?" });
    expect(dialog).toHaveTextContent("Naruto (2002) [anidb-239] → NARUTO (2002) [anidb-239]");
    expect(dialog).toHaveTextContent("Shippuuden → Naruto Shippuden");
    await user.click(within(dialog).getByRole("button", { name: "Rename from metadata" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0]).toEqual({ method: "POST", path: "/presentations/3/shows/7/rename", body: undefined });
  });

  it("renames to a given title and year", async () => {
    const calls = server();
    const user = userEvent.setup();
    wrap(<ShowsView presentation={PRESENTATION} />);
    await user.click(await screen.findByRole("button", { name: "Rename Naruto" }));
    const dialog = screen.getByRole("dialog", { name: "Rename Naruto" });
    const title = within(dialog).getByLabelText("Show title");
    await user.clear(title);
    expect(within(dialog).getByRole("button", { name: "Rename show" })).toBeDisabled();
    await user.type(title, "Naruto Complete");
    await user.clear(within(dialog).getByLabelText("Year"));
    await user.click(within(dialog).getByRole("button", { name: "Rename show" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0]).toEqual({ method: "POST", path: "/presentations/3/shows/7/rename", body: { title: "Naruto Complete", year: 0 } });
  });

  it("places an anime in another show, in a show of its own, or under another season number", async () => {
    const calls = server();
    const user = userEvent.setup();
    wrap(<ShowsView presentation={PRESENTATION} />);
    const place = async () => {
      await user.click((await screen.findAllByRole("button", { name: "Place Shippuuden" }))[0] as HTMLElement);
      return screen.getByRole("dialog", { name: "Place Naruto Shippuden" });
    };

    // Nothing changed yet: nothing to send.
    let dialog = await place();
    expect(dialog).toHaveTextContent("Now: season 3 of Naruto (2002).");
    expect(within(dialog).getByRole("button", { name: "Place anime" })).toBeDisabled();
    await user.click(within(dialog).getByRole("radio", { name: "Move it into another show" }));
    expect(within(dialog).getByRole("button", { name: "Place anime" })).toBeDisabled();
    await user.selectOptions(within(dialog).getByLabelText("Show"), "8");
    await user.clear(within(dialog).getByLabelText("Season number"));
    await user.click(within(dialog).getByRole("button", { name: "Place anime" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0]).toEqual({ method: "PUT", path: "/presentations/3/seasons/3", body: { show_id: 8 } });
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());

    dialog = await place();
    await user.click(within(dialog).getByRole("radio", { name: "Make it a show of its own" }));
    expect(within(dialog).queryByLabelText("Season number")).not.toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Place anime" }));
    await waitFor(() => expect(calls).toHaveLength(2));
    expect(calls[1]?.body).toEqual({ own_show: true });
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());

    dialog = await place();
    const number = within(dialog).getByLabelText("Season number");
    await user.clear(number);
    await user.type(number, "2");
    const name = within(dialog).getByLabelText("Title in file names");
    await user.clear(name);
    await user.type(name, "Naruto Shippuden");
    await user.click(within(dialog).getByRole("button", { name: "Place anime" }));
    await waitFor(() => expect(calls).toHaveLength(3));
    expect(calls[2]?.body).toEqual({ season: 2, title: "Naruto Shippuden" });
  });

  it("keeps the dialog open and explains a refusal", async () => {
    const calls = server({ seasonTaken: true });
    const user = userEvent.setup();
    wrap(<ShowsView presentation={PRESENTATION} />);
    await user.click((await screen.findAllByRole("button", { name: "Place Shippuuden" }))[0] as HTMLElement);
    const dialog = screen.getByRole("dialog");
    const number = within(dialog).getByLabelText("Season number");
    await user.clear(number);
    await user.type(number, "1");
    await user.click(within(dialog).getByRole("button", { name: "Place anime" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("That show already has a season with this number.");
    expect(screen.queryByTestId("layout-changed")).not.toBeInTheDocument();
  });

  it("says why a presentation in AniDB mode has no shows, and when nothing is stored yet", async () => {
    server({ notFranchise: true });
    const { unmount } = wrap(<ShowsView presentation={{ ...PRESENTATION, mode: "anidb" }} />);
    expect(await screen.findByText("This presentation has no stored shows")).toBeInTheDocument();
    unmount();
    server({ shows: [] });
    wrap(<ShowsView presentation={PRESENTATION} />);
    expect(await screen.findByText("No shows are stored yet")).toBeInTheDocument();
  });
});

describe("DeletePresentationDialog", () => {
  it("deletes a presentation that owns nothing with one confirmation and no unpublish", async () => {
    const calls = server();
    const user = userEvent.setup();
    const onClose = vi.fn();
    wrap(<DeletePresentationDialog presentation={PRESENTATION} onClose={onClose} />);
    await user.click(screen.getByRole("button", { name: "Delete presentation" }));
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(calls).toEqual([{ method: "DELETE", path: "/presentations/3", body: undefined }]);
  });

  it("asks for unpublish only after the server said what the presentation owns, behind a typed name", async () => {
    const calls = server({ inUse: true });
    const user = userEvent.setup();
    const onClose = vi.fn();
    wrap(<DeletePresentationDialog presentation={PRESENTATION} onClose={onClose} />);
    expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Delete presentation" }));
    const counts = await screen.findByTestId("in-use-counts");
    expect(counts).toHaveTextContent("1,096 links");
    expect(counts).toHaveTextContent("18 sidecars");
    const go = screen.getByRole("button", { name: "Unpublish and delete" });
    expect(go).toBeDisabled();
    await user.click(screen.getByRole("checkbox", { name: "Unpublish first" }));
    expect(go).toBeDisabled();
    await user.type(screen.getByLabelText("Type main to confirm"), "main");
    await user.click(go);
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(calls).toEqual([
      { method: "DELETE", path: "/presentations/3", body: undefined },
      { method: "DELETE", path: "/presentations/3", body: { unpublish: true } },
    ]);
  });
});
