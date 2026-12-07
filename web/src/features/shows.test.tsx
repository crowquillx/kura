import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { LayoutPreview, Presentation, PresentationShow } from "../api/types";
import { toast, Toaster } from "../ui/Toast";
import { DeletePresentationDialog, ShowsView } from "./presentations";

const PRESENTATION: Presentation = { id: 3, name: "main", root_path: "/srv/lib", mode: "franchise", show_id_mode: "none", season_order: "release", naming_options: {}, created_at: "2026-01-01T00:00:00Z" };

/** A show that follows its presentation, in show ID mode none; its season order is release, not kept automatically (as in a frozen presentation). */
const NO_ID = { show_id_mode: "", effective_show_id_mode: "none", synthetic_imdb_id: "", tmdb_id: "", tmdb_problem: "", nfo_id: null, show_id_error: "", season_order: "release", automatic_order: false, reordered_at: "" } as const;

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
  ...NO_ID,
  tmdb_id: "46260",
  seasons: [season(1, 239, 1, "Naruto", 1), season(2, 1000, 2, "Naruto Movie", 3), season(3, 4880, 3, "Shippuuden", 2, { current_title: "Naruto Shippuden" })],
};
const BLEACH: PresentationShow = { id: 8, folder_name: "Bleach (2004) [anidb-2369]", title: "Bleach", year: 2004, current_folder_name: "Bleach (2004) [anidb-2369]", out_of_order: false, title_changed: false, ...NO_ID, tmdb_problem: 'refused: the reference library "shoko" holds this franchise', seasons: [season(31, 2369, 1, "Bleach", 1)] };

interface Call {
  method: string;
  path: string;
  body: unknown;
}

type Refusal = { status: number; code: string; message: string; fields?: Record<string, string> };

const RENUMBERED: PresentationShow = { ...NARUTO, out_of_order: false, seasons: [NARUTO.seasons[0]!, { ...NARUTO.seasons[2]!, season: 2 }, { ...NARUTO.seasons[1]!, season: 3 }] };

/** What the server's dry run answers; `plan` and `show` vary per test. */
function previewOf(show: PresentationShow, extra: Partial<LayoutPreview> = {}): LayoutPreview {
  return {
    dry_run: true,
    before: NARUTO,
    show,
    removed_shows: [],
    plan: {
      available: true,
      op_counts: { move_link: 440, write_file: 3 },
      ops_total: 443,
      removals: 0,
      moves_total: 440,
      moves: [
        { kind: "move_link", from: "Naruto (2002) [anidb-239]/Season 03/Shippuuden - S03E001.mkv", to: "Naruto (2002) [anidb-239]/Season 02/Shippuuden - S02E001.mkv" },
        { kind: "move_link", from: "Naruto (2002) [anidb-239]/Season 03/Shippuuden - S03E002.mkv", to: "Naruto (2002) [anidb-239]/Season 02/Shippuuden - S02E002.mkv" },
      ],
    },
    ...extra,
  };
}

interface ServerOptions {
  shows?: PresentationShow[];
  notFranchise?: boolean;
  inUse?: boolean;
  /** The answer to a dry run, by the request. Default: a preview of the renumbered show. */
  preview?: (path: string, body: Record<string, unknown>) => LayoutPreview | Refusal;
}

function server(opts: ServerOptions = {}) {
  const calls: Call[] = [];
  const json = (status: number, body: unknown) => new Response(body === undefined ? null : JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
  let shows = opts.shows ?? [NARUTO, BLEACH];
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
      const layout = (method === "POST" && /\/shows\/\d+\/(renumber|rename|place)$/.test(path)) || (method === "PUT" && (path === "/presentations/3/seasons/3" || /\/shows\/\d+\/season-order$/.test(path)));
      if (layout) {
        const b = (body ?? {}) as Record<string, unknown>;
        if (b.dry_run === true) {
          const answer = opts.preview ? opts.preview(path, b) : previewOf(RENUMBERED);
          if ("code" in answer) return json(answer.status, { error: { code: answer.code, message: answer.message, ...(answer.fields ? { details: { fields: answer.fields } } : {}) } });
          return json(200, answer);
        }
        if (path.endsWith("/season-order")) return json(200, { ...NARUTO, out_of_order: false, season_order: (b as { mode?: string }).mode === "release" ? "release" : "manual", automatic_order: (b as { mode?: string }).mode === "release" });
        return json(200, path.includes("/shows/8/") ? BLEACH : { ...NARUTO, out_of_order: false, title_changed: false });
      }
      const showId = /^\/presentations\/3\/shows\/(\d+)\/show-id$/.exec(path);
      if (method === "PUT" && showId) {
        const mode = (body as { mode: string }).mode;
        if (mode === "tmdb" && showId[1] === "8") return json(409, { error: { code: "show_id_refused", message: 'show ID mode tmdb: refused: the reference library "shoko" holds this franchise' } });
        const own = mode === "inherit" ? "" : mode;
        const stored = { ...NARUTO, show_id_mode: own, effective_show_id_mode: own || "none", synthetic_imdb_id: "tt9417000007", nfo_id: mode === "synthetic_imdb" ? { type: "imdb", value: "tt9417000007" } : null } as PresentationShow;
        // The list is read again after the change: it answers with what was stored.
        shows = shows.map((s) => (s.id === stored.id ? stored : s));
        return json(200, stored);
      }
      if (method === "PATCH" && path === "/presentations/3") return json(200, { ...PRESENTATION, ...(body as object) });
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

const real = (calls: Call[]) => calls.filter((c) => (c.body as { dry_run?: boolean } | undefined)?.dry_run !== true);
const dry = (calls: Call[]) => calls.filter((c) => (c.body as { dry_run?: boolean } | undefined)?.dry_run === true);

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

describe("ShowsView", () => {
  it("lists the stored shows and seasons, with frozen names, season posters and out-of-order seasons flagged", async () => {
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

    // Each season asks the season-poster route; one the server has none for hides itself.
    const posters = within(naruto).getAllByTestId("season-poster");
    expect(posters.map((p) => p.getAttribute("src"))).toEqual([1, 2, 3].map((n) => `/api/v1/presentations/3/shows/7/seasons/${n}/poster`));
    expect(posters[0]).toHaveAttribute("loading", "lazy");
    fireEvent.error(posters[1] as HTMLElement);
    expect(within(naruto).getAllByTestId("season-poster")).toHaveLength(2);
  });

  it("renumbers behind the server's dry run: the preview is the server's answer, the confirmation the same call without dry_run", async () => {
    const calls = server();
    const user = userEvent.setup();
    wrap(<ShowsView presentation={PRESENTATION} />);
    await user.click(await screen.findByRole("button", { name: "Renumber Naruto" }));
    const dialog = screen.getByRole("dialog", { name: "Renumber the seasons of Naruto?" });
    expect(dialog).toHaveTextContent("Nothing moves on disk now: the links move at the next publish.");
    const preview = await within(dialog).findByTestId("layout-preview");
    expect(calls).toEqual([{ method: "POST", path: "/presentations/3/shows/7/renumber", body: { dry_run: true } }]);
    const rows = within(within(preview).getByTestId("layout-preview-seasons")).getAllByRole("listitem");
    expect(rows.map((r) => r.textContent)).toEqual([expect.stringContaining("Season 1 (unchanged)"), expect.stringContaining("Season 3 → Season 2"), expect.stringContaining("Season 2 → Season 3")]);
    expect(within(preview).getByTestId("layout-preview-show")).toHaveTextContent("Naruto (2002) [anidb-239] (unchanged)");
    // The publish that would follow, as the server counted it.
    expect(within(preview).getByTestId("layout-preview-ops")).toHaveTextContent("440 move link");
    expect(within(preview).getByTestId("layout-preview-ops")).toHaveTextContent("0 removals");
    expect(preview).toHaveTextContent("the first 2 of 440");
    expect(within(preview).getByTestId("layout-preview-moves")).toHaveTextContent("Season 03/Shippuuden - S03E001.mkv → Naruto (2002) [anidb-239]/Season 02/Shippuuden - S02E001.mkv");
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(real(calls)).toHaveLength(0);

    await user.click(screen.getByRole("button", { name: "Renumber Naruto" }));
    const confirm = within(screen.getByRole("dialog")).getByRole("button", { name: "Renumber" });
    await waitFor(() => expect(confirm).toBeEnabled());
    await user.click(confirm);
    await waitFor(() => expect(real(calls)).toHaveLength(1));
    expect(real(calls)[0]).toEqual({ method: "POST", path: "/presentations/3/shows/7/renumber", body: undefined });
    expect(await screen.findByText("Seasons renumbered")).toBeInTheDocument();
    // The layout changed, nothing moved: the plan is offered.
    expect(screen.getByTestId("layout-changed")).toHaveTextContent("Nothing moved on disk");
  });

  it("renames from metadata with no body, after the server showed stored and new names", async () => {
    const renamed: PresentationShow = { ...NARUTO, title: "NARUTO", folder_name: "NARUTO (2002) [anidb-239]", title_changed: false, seasons: NARUTO.seasons.map((s) => ({ ...s, title: s.current_title })) };
    const calls = server({ preview: () => previewOf(renamed) });
    const user = userEvent.setup();
    wrap(<ShowsView presentation={PRESENTATION} />);
    await user.click(await screen.findByRole("button", { name: "Rename Naruto from metadata" }));
    const dialog = screen.getByRole("dialog", { name: "Take the names of Naruto from metadata?" });
    const preview = await within(dialog).findByTestId("layout-preview");
    expect(dry(calls)).toEqual([{ method: "POST", path: "/presentations/3/shows/7/rename", body: { dry_run: true } }]);
    expect(preview).toHaveTextContent("Naruto (2002) [anidb-239] → NARUTO (2002) [anidb-239]");
    expect(preview).toHaveTextContent("Shippuuden → Naruto Shippuden");
    await user.click(within(dialog).getByRole("button", { name: "Rename from metadata" }));
    await waitFor(() => expect(real(calls)).toHaveLength(1));
    expect(real(calls)[0]).toEqual({ method: "POST", path: "/presentations/3/shows/7/rename", body: undefined });
  });

  it("previews a typed rename after a pause, and confirms with the previewed title and year", async () => {
    const calls = server({
      preview: (_path, b) => previewOf({ ...NARUTO, title: String(b.title), year: Number(b.year) || null, folder_name: `${String(b.title)} [anidb-239]` }),
    });
    const user = userEvent.setup();
    wrap(<ShowsView presentation={PRESENTATION} />);
    await user.click(await screen.findByRole("button", { name: "Rename Naruto" }));
    const dialog = screen.getByRole("dialog", { name: "Rename Naruto" });
    const confirm = within(dialog).getByRole("button", { name: "Rename show" });
    await within(dialog).findByTestId("layout-preview");
    const title = within(dialog).getByLabelText("Show title");
    await user.clear(title);
    // No title: no request can be made, and nothing can be confirmed.
    expect(confirm).toBeDisabled();
    expect(within(dialog).getByTestId("layout-preview-incomplete")).toBeInTheDocument();
    await user.type(title, "Naruto Complete");
    await user.clear(within(dialog).getByLabelText("Year"));
    // The inputs changed: the old preview does not allow a confirmation.
    expect(confirm).toBeDisabled();
    await waitFor(() => expect(within(dialog).getByTestId("layout-preview-show")).toHaveTextContent("Naruto (2002) [anidb-239] → Naruto Complete [anidb-239]"));
    // Typing was debounced: not one request per key.
    expect(dry(calls).length).toBeLessThan(6);
    expect(dry(calls).at(-1)?.body).toEqual({ title: "Naruto Complete", year: 0, dry_run: true });
    await waitFor(() => expect(confirm).toBeEnabled());
    await user.click(confirm);
    await waitFor(() => expect(real(calls)).toHaveLength(1));
    expect(real(calls)[0]).toEqual({ method: "POST", path: "/presentations/3/shows/7/rename", body: { title: "Naruto Complete", year: 0 } });
  });

  it("shows a refusal of the dry run in the dialog and does not offer the confirmation", async () => {
    const calls = server({
      preview: (_path, b) => (b.title === "Bleach" ? { status: 409, code: "folder_taken", message: "another show has the folder Bleach (2004)" } : b.year === 99 ? { status: 422, code: "validation_failed", message: "invalid", fields: { year: "a year has four digits" } } : previewOf(NARUTO)),
    });
    const user = userEvent.setup();
    wrap(<ShowsView presentation={PRESENTATION} />);
    await user.click(await screen.findByRole("button", { name: "Rename Naruto" }));
    const dialog = screen.getByRole("dialog", { name: "Rename Naruto" });
    const confirm = within(dialog).getByRole("button", { name: "Rename show" });
    await waitFor(() => expect(confirm).toBeEnabled());
    const title = within(dialog).getByLabelText("Show title");
    await user.clear(title);
    await user.type(title, "Bleach");
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("Another show of this presentation already has that folder name.");
    expect(within(dialog).queryByTestId("layout-preview")).not.toBeInTheDocument();
    expect(confirm).toBeDisabled();
    // A field problem (422) is shown at its field.
    await user.clear(title);
    await user.type(title, "Naruto");
    const year = within(dialog).getByLabelText("Year");
    await user.clear(year);
    await user.type(year, "99");
    expect(await within(dialog).findByText("a year has four digits")).toBeInTheDocument();
    expect(confirm).toBeDisabled();
    expect(real(calls)).toHaveLength(0);
  });

  it("says why the publish plan is missing when the server could not compute it", async () => {
    server({ preview: () => previewOf(RENUMBERED, { plan: { available: false, reason: "no storage root can hold link targets; run an import first", op_counts: {}, ops_total: 0, removals: 0, moves: [], moves_total: 0 } }) });
    const user = userEvent.setup();
    wrap(<ShowsView presentation={PRESENTATION} />);
    await user.click(await screen.findByRole("button", { name: "Renumber Naruto" }));
    const dialog = screen.getByRole("dialog");
    expect(await within(dialog).findByTestId("layout-preview-unavailable")).toHaveTextContent("The publish plan is not available: no storage root can hold link targets; run an import first");
    // The stored layout is still previewed, so the action can be confirmed.
    expect(within(dialog).getByTestId("layout-preview-seasons")).toHaveTextContent("Season 3 → Season 2");
    expect(within(dialog).getByRole("button", { name: "Renumber" })).toBeEnabled();
  });

  it("places an anime in another show, in a show of its own, or under another season number, each behind its dry run", async () => {
    const moved = { ...NARUTO.seasons[2]!, season: 2 };
    const calls = server({
      preview: (path, b) =>
        b.own_show
          ? previewOf({ id: -1, folder_name: "Naruto Shippuden (2007) [anidb-4880]", title: "Naruto Shippuden", year: 2007, current_folder_name: "Naruto Shippuden (2007) [anidb-4880]", out_of_order: false, title_changed: false, ...NO_ID, seasons: [{ ...moved, season: 1 }] }, { before: null })
          : path.includes("/shows/8/")
            ? previewOf({ ...BLEACH, seasons: [...BLEACH.seasons, moved] }, { before: BLEACH })
            : previewOf(RENUMBERED),
    });
    const user = userEvent.setup();
    wrap(<ShowsView presentation={PRESENTATION} />);
    const place = async () => {
      await user.click((await screen.findAllByRole("button", { name: "Place Shippuuden" }))[0] as HTMLElement);
      return screen.getByRole("dialog", { name: "Place Naruto Shippuden" });
    };
    const confirmIn = async (dialog: HTMLElement) => {
      const confirm = within(dialog).getByRole("button", { name: "Place anime" });
      await waitFor(() => expect(confirm).toBeEnabled());
      await user.click(confirm);
    };

    // Nothing changed yet: nothing to send.
    let dialog = await place();
    expect(dialog).toHaveTextContent("Now: season 3 of Naruto (2002).");
    await within(dialog).findByTestId("layout-preview");
    expect(within(dialog).getByRole("button", { name: "Place anime" })).toBeDisabled();
    await user.click(within(dialog).getByRole("radio", { name: "Move it into another show" }));
    expect(within(dialog).getByRole("button", { name: "Place anime" })).toBeDisabled();
    await user.selectOptions(within(dialog).getByLabelText("Show"), "8");
    await user.clear(within(dialog).getByLabelText("Season number"));
    await waitFor(() => expect(within(dialog).getByTestId("layout-preview-seasons")).toHaveTextContent("joins this show"));
    expect(dry(calls).at(-1)).toEqual({ method: "POST", path: "/presentations/3/shows/8/place", body: { anime_id: 3, dry_run: true } });
    await confirmIn(dialog);
    await waitFor(() => expect(real(calls)).toHaveLength(1));
    expect(real(calls)[0]).toEqual({ method: "POST", path: "/presentations/3/shows/8/place", body: { anime_id: 3 } });
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());

    dialog = await place();
    await user.click(within(dialog).getByRole("radio", { name: "Make it a show of its own" }));
    expect(within(dialog).queryByLabelText("Season number")).not.toBeInTheDocument();
    // The show does not exist yet: the server names it, and the preview says it is new.
    await waitFor(() => expect(within(dialog).getByTestId("layout-preview-show")).toHaveTextContent("Naruto Shippuden (2007) new show"));
    expect(dry(calls).at(-1)).toEqual({ method: "PUT", path: "/presentations/3/seasons/3", body: { own_show: true, dry_run: true } });
    await confirmIn(dialog);
    await waitFor(() => expect(real(calls)).toHaveLength(2));
    expect(real(calls)[1]).toEqual({ method: "PUT", path: "/presentations/3/seasons/3", body: { own_show: true } });
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());

    dialog = await place();
    const number = within(dialog).getByLabelText("Season number");
    await user.clear(number);
    await user.type(number, "2");
    const name = within(dialog).getByLabelText("Title in file names");
    await user.clear(name);
    await user.type(name, "Naruto Shippuden");
    await waitFor(() => expect(dry(calls).at(-1)?.body).toEqual({ anime_id: 3, title: "Naruto Shippuden", season: 2, dry_run: true }));
    await confirmIn(dialog);
    await waitFor(() => expect(real(calls)).toHaveLength(3));
    expect(real(calls)[2]).toEqual({ method: "POST", path: "/presentations/3/shows/7/place", body: { anime_id: 3, title: "Naruto Shippuden", season: 2 } });
  });

  it("flags a season whose franchise is in another show and moves it there in one step, behind the dry run", async () => {
    const STRAY: PresentationShow = {
      id: 9,
      folder_name: "Bleach Movie (2006) [anidb-4644]",
      title: "Bleach Movie",
      year: 2006,
      current_folder_name: "Bleach Movie (2006) [anidb-4644]",
      out_of_order: false,
      title_changed: false,
      ...NO_ID,
      seasons: [season(41, 4644, 1, "Bleach Movie", 1, { franchise_show_id: 8, franchise_show: BLEACH.folder_name })],
    };
    const calls = server({ shows: [NARUTO, BLEACH, STRAY], preview: () => previewOf({ ...BLEACH, seasons: [...BLEACH.seasons, { ...STRAY.seasons[0]!, season: 2 }] }, { before: BLEACH }) });
    const user = userEvent.setup();
    wrap(<ShowsView presentation={PRESENTATION} />);
    expect((await screen.findAllByTestId("season-franchise-show"))[0]).toHaveTextContent("Its franchise is in Bleach (2004) [anidb-2369]");
    // Only the flagged season offers the move.
    expect(screen.getAllByRole("button", { name: /^Move .* to / })).toHaveLength(screen.getAllByTestId("season-franchise-show").length);
    await user.click(screen.getAllByRole("button", { name: "Move Bleach Movie to Bleach (2004) [anidb-2369]" })[0] as HTMLElement);
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getByRole("radio", { name: "Move it into another show" })).toBeChecked();
    expect(within(dialog).getByLabelText("Show")).toHaveValue("8");
    expect(within(dialog).getByLabelText("Season number")).toHaveValue("");
    await waitFor(() => expect(dry(calls).at(-1)).toEqual({ method: "POST", path: "/presentations/3/shows/8/place", body: { anime_id: 41, dry_run: true } }));
    const confirm = within(dialog).getByRole("button", { name: "Place anime" });
    await waitFor(() => expect(confirm).toBeEnabled());
    await user.click(confirm);
    await waitFor(() => expect(real(calls)).toEqual([{ method: "POST", path: "/presentations/3/shows/8/place", body: { anime_id: 41 } }]));
  });

  it("keeps the dialog open, explains a taken season from the dry run, and sends nothing", async () => {
    const calls = server({ preview: (_path, b) => (b.season === 1 ? { status: 409, code: "season_taken", message: "season 1 of the show is taken" } : previewOf(NARUTO)) });
    const user = userEvent.setup();
    wrap(<ShowsView presentation={PRESENTATION} />);
    await user.click((await screen.findAllByRole("button", { name: "Place Shippuuden" }))[0] as HTMLElement);
    const dialog = screen.getByRole("dialog");
    const number = within(dialog).getByLabelText("Season number");
    await user.clear(number);
    await user.type(number, "1");
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("That show already has a season with this number.");
    expect(within(dialog).getByRole("button", { name: "Place anime" })).toBeDisabled();
    expect(real(calls)).toHaveLength(0);
    expect(screen.queryByTestId("layout-changed")).not.toBeInTheDocument();
  });

  it("explains the three show ID modes with what each costs, and sets the presentation's mode", async () => {
    const calls = server();
    const user = userEvent.setup();
    wrap(<ShowsView presentation={PRESENTATION} />);
    await screen.findAllByTestId("stored-show");
    const card = screen.getByTestId("show-id-mode");
    // Two sentences per mode: what it does, and its risk.
    for (const [mode, does, risk] of [
      ["none", /keeps the show apart from every other library/, /asks no marker provider/],
      ["synthetic_imdb", /IMDb-shaped ID that no real title has/, /will find nothing for it/],
      ["tmdb", /real TMDB series of the show's first member/, /may merge the show with the same TMDB show in any other library/],
    ] as const) {
      const text = within(card).getByTestId(`show-id-mode-${mode}`).textContent ?? "";
      expect(text).toMatch(does);
      expect(text).toMatch(risk);
      expect(text.split(". ").length).toBe(2);
    }
    const select = within(card).getByLabelText("Show ID mode of the presentation");
    expect(select).toHaveValue("none");
    await user.selectOptions(select, "synthetic_imdb");
    await waitFor(() => expect(calls).toEqual([{ method: "PATCH", path: "/presentations/3", body: { show_id_mode: "synthetic_imdb" } }]));
    expect(await screen.findByText("Show ID mode set")).toBeInTheDocument();
    // Only files are rewritten, and only at the next publish.
    expect(screen.getByTestId("layout-changed")).toHaveTextContent("Nothing moved on disk");
  });

  it("sets one show's own show ID mode, shows the ID its tvshow.nfo carries, and does not offer TMDB where it is refused", async () => {
    const calls = server();
    const user = userEvent.setup();
    wrap(<ShowsView presentation={PRESENTATION} />);
    const [naruto, bleach] = (await screen.findAllByTestId("stored-show")) as [HTMLElement, HTMLElement];
    const own = within(naruto).getByLabelText("Show ID mode of Naruto");
    expect(own).toHaveValue("inherit");
    expect(within(own).getByRole("option", { name: "As the presentation (No ID)" })).toBeInTheDocument();
    expect(within(naruto).getByTestId("show-id")).toHaveTextContent("tvshow.nfo carries no provider ID");
    // A reference library holds Bleach's franchise: the reason is shown and the option is off.
    expect(within(within(bleach).getByLabelText("Show ID mode of Bleach")).getByRole("option", { name: "TMDB series ID (not available)" })).toBeDisabled();
    expect(within(bleach).getByTestId("show-id")).toHaveTextContent('the reference library "shoko" holds this franchise');
    expect(within(within(naruto).getByLabelText("Show ID mode of Naruto")).getByRole("option", { name: "TMDB series ID" })).toBeEnabled();

    await user.selectOptions(own, "synthetic_imdb");
    await waitFor(() => expect(calls).toEqual([{ method: "PUT", path: "/presentations/3/shows/7/show-id", body: { mode: "synthetic_imdb" } }]));
    await waitFor(() => expect(within(screen.getAllByTestId("stored-show")[0]!).getByTestId("show-id")).toHaveTextContent("tvshow.nfo carries IMDb tt9417000007"));
  });

  it("orders the seasons by hand with the arrow buttons, by dragging, or by release date, behind the server's dry run", async () => {
    const calls = server();
    const user = userEvent.setup();
    wrap(<ShowsView presentation={PRESENTATION} />);
    await user.click(await screen.findByRole("button", { name: "Reorder Naruto" }));
    const dialog = screen.getByRole("dialog", { name: "Order the seasons of Naruto" });
    const names = () => within(dialog).getAllByTestId("season-order-item").map((li) => Number(li.dataset.animeId));
    expect(names()).toEqual([1, 2, 3]);
    await within(dialog).findByTestId("layout-preview");
    expect(dry(calls)).toEqual([{ method: "PUT", path: "/presentations/3/shows/7/season-order", body: { anime_ids: [1, 2, 3], dry_run: true } }]);
    // The keyboard path: one place at a time; the ends are disabled.
    expect(within(dialog).getByRole("button", { name: "Move Naruto up" })).toBeDisabled();
    expect(within(dialog).getByRole("button", { name: "Move Shippuuden down" })).toBeDisabled();
    await user.click(within(dialog).getByRole("button", { name: "Move Shippuuden up" }));
    expect(names()).toEqual([1, 3, 2]);
    expect(within(dialog).getByRole("status")).toHaveTextContent("Shippuuden is now season 2.");
    expect(within(dialog).getAllByTestId("season-order-item")[1]).toHaveTextContent("Season 3 → Season 2");
    await waitFor(() => expect(dry(calls).at(-1)?.body).toEqual({ anime_ids: [1, 3, 2], dry_run: true }));
    // Dragging the first season onto the last place.
    const items = within(dialog).getAllByTestId("season-order-item");
    fireEvent.dragStart(items[0]!);
    fireEvent.dragOver(items[2]!);
    fireEvent.drop(items[2]!);
    expect(names()).toEqual([3, 2, 1]);
    // Back to the order of release, as the server ranked the seasons.
    await user.click(within(dialog).getByRole("button", { name: "Sort by release date" }));
    expect(names()).toEqual([1, 3, 2]);
    const confirm = within(dialog).getByRole("button", { name: "Apply this order" });
    await waitFor(() => expect(confirm).toBeEnabled());
    await user.click(confirm);
    await waitFor(() => expect(real(calls)).toHaveLength(1));
    expect(real(calls)[0]).toEqual({ method: "PUT", path: "/presentations/3/shows/7/season-order", body: { anime_ids: [1, 3, 2] } });
    expect(await screen.findByText("Season order set")).toBeInTheDocument();
  });

  it("shows a show's season order and returns a manual one to release order", async () => {
    const manual: PresentationShow = { ...NARUTO, out_of_order: true, season_order: "manual" };
    const kept: PresentationShow = { ...BLEACH, automatic_order: true, reordered_at: "2026-12-02T08:00:00Z", seasons: [{ ...BLEACH.seasons[0]!, start_date_source: "first_episode" }] };
    const calls = server({ shows: [manual, kept] });
    const user = userEvent.setup();
    wrap(<ShowsView presentation={PRESENTATION} />);
    const [naruto, bleach] = (await screen.findAllByTestId("stored-show")) as [HTMLElement, HTMLElement];
    expect(naruto).toHaveAttribute("data-season-order", "manual");
    expect(within(naruto).getByText("manual order")).toBeInTheDocument();
    expect(within(naruto).queryByRole("button", { name: "Renumber Naruto" })).not.toBeInTheDocument();
    expect(within(bleach).getByText("release order")).toBeInTheDocument();
    expect(within(bleach).getByTestId("reordered-at")).toHaveTextContent("Renumbered into release order by a publish on 2026-12-02");
    expect(within(bleach).getByTestId("stored-season")).toHaveTextContent("from first episode");

    await user.click(within(naruto).getByRole("button", { name: "Back to release order for Naruto" }));
    const dialog = screen.getByRole("dialog", { name: "Return Naruto to release order?" });
    await within(dialog).findByTestId("layout-preview");
    expect(dry(calls)).toEqual([{ method: "PUT", path: "/presentations/3/shows/7/season-order", body: { mode: "release", dry_run: true } }]);
    await user.click(within(dialog).getByRole("button", { name: "Back to release order" }));
    await waitFor(() => expect(real(calls)).toHaveLength(1));
    expect(real(calls)[0]).toEqual({ method: "PUT", path: "/presentations/3/shows/7/season-order", body: { mode: "release" } });
    expect(await screen.findByText("Back in release order")).toBeInTheDocument();
  });

  it("says the next publish renumbers a show kept in release order, and sets the presentation's season order", async () => {
    const calls = server({ shows: [{ ...NARUTO, automatic_order: true }] });
    const user = userEvent.setup();
    wrap(<ShowsView presentation={PRESENTATION} />);
    const naruto = await screen.findByTestId("stored-show");
    expect(naruto).toHaveTextContent("The next publish puts the seasons in release order.");
    const card = screen.getByTestId("season-order-mode");
    expect(within(card).getByLabelText("Season order of the presentation")).toHaveValue("release");
    await user.selectOptions(within(card).getByLabelText("Season order of the presentation"), "frozen");
    await waitFor(() => expect(calls).toEqual([{ method: "PATCH", path: "/presentations/3", body: { season_order: "frozen" } }]));
    expect(await screen.findByText("Season order set")).toBeInTheDocument();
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
