import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Conversion, Plan, PresentationShow } from "../api/types";
import { refusal, renderWithQuery, stubApi } from "../test/server";
import { ConvertDialog, forcePhrase, PlanDialog, PlanPreview, PresentationForm } from "./presentations";

const base: Plan = {
  presentation: { id: 1, name: "anidb", root_path: "/srv/lib", mode: "anidb", show_id_mode: "none", season_order: "release", naming_options: {}, created_at: "2026-01-01T00:00:00Z" },
  dry_run: true,
  desired: { shows: 6, links: 1096, sidecars: 6, new_folder_names: 6 },
  op_counts: { create_link: 1096, mkdir: 12, write_file: 6 },
  ops_total: 1114,
  ops_sample: [
    { kind: "mkdir", rel_path: "Show [anidb-1]", old_rel_path: "", key: "", target: "", old_target: "" },
    { kind: "create_link", rel_path: "Show [anidb-1]/Season 01/Show - S01E01.mkv", old_rel_path: "", key: "ep:1:R:1", target: "/mnt/x/a.mkv", old_target: "" },
  ],
  removals: 0,
  remove_fraction: 0,
  owned_links: 0,
  foreign_total: 0,
  foreign_sample: [],
  held_total: 0,
  held_sample: [],
  conflicts_total: 0,
  conflicts: [],
  drifted_total: 0,
  drifted: [],
  alternates_total: 0,
  alternates: [],
  unpublished_kinds: {},
  missing_kept: 0,
  missing_expired: 0,
  mount_unavailable_kept: 0,
  provisional_anime_skipped: 0,
  notes: [],
  mounts: { mount: "healthy" },
  new_shows: [],
  new_seasons: [],
  out_of_order_seasons: [],
  title_changes: [],
};

describe("PlanPreview", () => {
  it("shows operation counts and sample operations", () => {
    render(<PlanPreview plan={base} />);
    const counts = within(screen.getByTestId("plan-op-counts"));
    expect(counts.getByText("Create link")).toBeInTheDocument();
    expect(counts.getByText("1,096")).toBeInTheDocument();
    expect(counts.getByText("12")).toBeInTheDocument();
    const sample = within(screen.getByTestId("plan-ops-sample"));
    expect(sample.getByText("Show [anidb-1]/Season 01/Show - S01E01.mkv")).toBeInTheDocument();
    expect(sample.getByText("→ /mnt/x/a.mkv")).toBeInTheDocument();
    expect(screen.getByText(/2 of 1,114 shown/)).toBeInTheDocument();
    expect(screen.getByText(/Nothing on disk or in the database was changed/)).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.getByText("Every identified episode has a place in this tree.")).toBeInTheDocument();
  });

  it("lists foreign files, held operations, alternates and unpublished kinds", () => {
    render(
      <PlanPreview
        plan={{
          ...base,
          foreign_total: 3,
          foreign_sample: [{ rel_path: "notes.txt", type: "file" }],
          held_total: 1,
          held_sample: [{ kind: "remove_link", rel_path: "Show/x.mkv", target: "/mnt/x/x.mkv", health: "unavailable" }],
          alternates_total: 1,
          alternates: [{ aid: 239, episodes: "5", published_asset: 10, alternate_assets: [11, 12] }],
          unpublished_kinds: { C: 4, T: 1 },
        }}
      />,
    );
    expect(within(screen.getByTestId("plan-foreign")).getByText("notes.txt")).toBeInTheDocument();
    expect(screen.getByText("1 of 3 shown")).toBeInTheDocument();
    expect(within(screen.getByTestId("plan-held")).getByText("Show/x.mkv")).toBeInTheDocument();
    expect(within(screen.getByTestId("plan-alternates")).getByText(/alternates 11, 12/)).toBeInTheDocument();
    const kinds = within(screen.getByTestId("plan-unpublished"));
    expect(kinds.getByText("C · 4")).toBeInTheDocument();
    expect(kinds.getByText("T · 1")).toBeInTheDocument();
  });

  it("warns when the plan crosses the removal gate", () => {
    render(<PlanPreview plan={{ ...base, removals: 300, remove_fraction: 0.3, owned_links: 1000 }} />);
    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("300");
    expect(alert).toHaveTextContent("30%");
    expect(alert).toHaveTextContent("holds the removals back unless it is forced; everything else is applied");
  });

  it("says so when there is nothing to do", () => {
    render(<PlanPreview plan={{ ...base, op_counts: {}, ops_total: 0, ops_sample: [] }} />);
    expect(screen.getByText(/already matches/)).toBeInTheDocument();
  });

  it("builds the confirmation phrase the API asks for", () => {
    expect(forcePhrase("anidb")).toBe("force publish anidb");
  });
});

/** A stand-in server that records what was asked of it. */
function server() {
  const show: PresentationShow = { id: 7, folder_name: "Naruto (2002)", title: "Naruto", year: 2002, current_folder_name: "Naruto (2002)", out_of_order: false, title_changed: false, seasons: [], show_id_mode: "", effective_show_id_mode: "none", synthetic_imdb_id: "", tmdb_id: "", tmdb_problem: "", nfo_id: null, show_id_error: "", season_order: "release", automatic_order: true, reordered_at: "" };
  return stubApi(({ method, path, body }) => {
    if (method === "POST" && path === "/presentations") return { status: 201, body: { ...base.presentation, ...(body as object) } };
    if (method === "POST" && /^\/presentations\/\d+\/shows\/\d+\/(renumber|rename)$/.test(path)) return { status: 200, body: show };
    return undefined;
  });
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("PresentationForm", () => {
  it("preselects the franchise mode, marks it as the default and sends it", async () => {
    const calls = server();
    const user = userEvent.setup();
    renderWithQuery(<PresentationForm />);
    const mode = screen.getByLabelText("Mode");
    expect(mode).toHaveValue("franchise");
    expect(within(mode).getByRole("option", { name: "Franchise (default)" })).toBeInTheDocument();
    expect(within(mode).getByRole("option", { name: "AniDB" })).toBeInTheDocument();
    expect(screen.getByText(/One show per franchise, one season per AniDB anime/)).toBeInTheDocument();
    expect(screen.getByText(/AniDB: One show per AniDB anime/)).toBeInTheDocument();
    await user.type(screen.getByLabelText("Root path"), "/srv/lib");
    await user.click(screen.getByRole("button", { name: "Create presentation" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0]).toEqual({ method: "POST", path: "/presentations", body: { name: "anidb", root_path: "/srv/lib", mode: "franchise" } });
  });

  it("sends the other mode when it is chosen", async () => {
    const calls = server();
    const user = userEvent.setup();
    renderWithQuery(<PresentationForm />);
    await user.selectOptions(screen.getByLabelText("Mode"), "anidb");
    await user.type(screen.getByLabelText("Root path"), "/srv/lib");
    await user.click(screen.getByRole("button", { name: "Create presentation" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0]?.body).toMatchObject({ mode: "anidb" });
  });

  it("shows the mode of an existing presentation without offering to change it", () => {
    renderWithQuery(<PresentationForm presentation={{ ...base.presentation, mode: "franchise" }} />);
    expect(screen.queryByLabelText("Mode")).not.toBeInTheDocument();
    expect(screen.getByText(/Mode: Franchise\./)).toBeInTheDocument();
  });
});

describe("PlanPreview layout", () => {
  const layout: Plan = {
    ...base,
    presentation: { ...base.presentation, id: 3, mode: "franchise" },
    new_shows: [{ ref: "f:20", folder_name: "Bleach (2004)", title: "Bleach", year: 2004 }],
    new_seasons: [
      { anime_id: 31, aid: 2369, show_ref: "f:20", season: 1, title: "Bleach" },
      { anime_id: 32, aid: 15449, show_id: 7, season: 3, title: "Boruto" },
    ],
    out_of_order_seasons: [
      { show_id: 7, show: "Naruto", anime_id: 1, aid: 239, title: "Naruto", season: 1, chronological_position: 1 },
      { show_id: 7, show: "Naruto", anime_id: 3, aid: 4880, title: "Naruto Shippuuden", season: 3, chronological_position: 2 },
      { show_id: 7, show: "Naruto", anime_id: 2, aid: 1000, title: "Naruto Movie", season: 2, chronological_position: 3 },
      { show_id: 0, show: "Bleach", anime_id: 31, aid: 2369, title: "Bleach", season: 2, chronological_position: 1 },
    ],
    title_changes: [
      { show_id: 7, show: "Naruto", what: "show", stored: "Naruto", current: "NARUTO" },
      { show_id: 7, show: "Naruto", anime_id: 3, what: "season", stored: "Shippuuden", current: "Naruto Shippuden" },
      { show_id: 0, show: "Bleach", what: "show", stored: "Bleach", current: "BLEACH" },
    ],
  };

  it("groups out-of-order seasons and changed names per show and counts what will be assigned", () => {
    render(<PlanPreview plan={layout} />);
    expect(screen.getByTestId("plan-new-layout")).toHaveTextContent("1 new show and 2 seasons will be assigned.");
    const order = within(screen.getByTestId("plan-out-of-order")).getAllByTestId("plan-show-group");
    expect(order).toHaveLength(2);
    expect(order[0]).toHaveTextContent("Naruto Shippuuden");
    expect(order[0]).toHaveTextContent("airing order 2");
    const names = within(screen.getByTestId("plan-title-changes")).getAllByTestId("plan-show-group");
    expect(names).toHaveLength(2);
    expect(names[0]).toHaveTextContent("Shippuuden → Naruto Shippuden");
    // Without a handler the preview is read-only.
    expect(screen.queryByRole("button", { name: "Renumber this show" })).not.toBeInTheDocument();
  });

  it("lists the new anime that wait for their relations", () => {
    render(<PlanPreview plan={{ ...layout, deferred_new_shows: [{ anime_id: 40, aid: 4644, title: "Bleach Movie" }] }} />);
    expect(screen.getByTestId("plan-deferred")).toHaveTextContent("Bleach MovieAniDB 4644");
  });

  it("lists the shows a plan puts into release order, and the ones it holds back", () => {
    render(
      <PlanPreview
        plan={{
          ...layout,
          reordered_shows: [{ show_id: 7, show: "Naruto (2002)", moves: [{ anime_id: 2, aid: 1000, title: "Naruto Movie", from: 2, to: 3 }] }],
          order_held: [{ show_id: 8, show: "Bleach (2004)", reason: "a mount the show's links point at is not healthy" }],
        }}
      />,
    );
    expect(screen.getByTestId("plan-reordered")).toHaveTextContent("Naruto (2002)");
    expect(screen.getByTestId("plan-reordered")).toHaveTextContent("Season 2 → Season 3");
    expect(screen.getByTestId("plan-order-held")).toHaveTextContent("Bleach (2004): a mount the show's links point at is not healthy");
  });

  it("shows no layout sections for a plan without them", () => {
    render(<PlanPreview plan={base} />);
    expect(screen.queryByTestId("plan-new-layout")).not.toBeInTheDocument();
    expect(screen.queryByTestId("plan-out-of-order")).not.toBeInTheDocument();
    expect(screen.queryByTestId("plan-title-changes")).not.toBeInTheDocument();
  });

  it("offers no action on a show that is not stored yet", () => {
    renderWithQuery(<PlanPreview plan={layout} onLayoutChanged={() => undefined} />);
    expect(screen.getAllByRole("button", { name: "Renumber this show" })).toHaveLength(1);
    expect(screen.getAllByRole("button", { name: "Rename from metadata" })).toHaveLength(1);
    expect(screen.getAllByText(/Not stored yet/)).toHaveLength(2);
  });

  it("renumbers a show only after the confirm step, then asks for a new plan", async () => {
    const calls = server();
    const changed = vi.fn();
    const user = userEvent.setup();
    renderWithQuery(<PlanPreview plan={layout} onLayoutChanged={changed} />);
    await user.click(screen.getByRole("button", { name: "Renumber this show" }));
    expect(calls).toHaveLength(0);
    const confirm = screen.getByRole("group", { name: "Renumber this show: Naruto" });
    expect(confirm).toHaveTextContent("changes the stored layout");
    expect(confirm).toHaveTextContent("links move at the next publish");
    await user.click(within(confirm).getByRole("button", { name: "Confirm" }));
    await waitFor(() => expect(changed).toHaveBeenCalledTimes(1));
    expect(calls).toEqual([{ method: "POST", path: "/presentations/3/shows/7/renumber", body: undefined }]);
  });

  it("renames a show from metadata, and cancelling the confirm step calls nothing", async () => {
    const calls = server();
    const changed = vi.fn();
    const user = userEvent.setup();
    renderWithQuery(<PlanPreview plan={layout} onLayoutChanged={changed} />);
    await user.click(screen.getByRole("button", { name: "Rename from metadata" }));
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(calls).toHaveLength(0);
    await user.click(screen.getByRole("button", { name: "Rename from metadata" }));
    await user.click(screen.getByRole("button", { name: "Confirm" }));
    await waitFor(() => expect(changed).toHaveBeenCalledTimes(1));
    expect(calls).toEqual([{ method: "POST", path: "/presentations/3/shows/7/rename", body: undefined }]);
  });
});

describe("PlanDialog", () => {
  it("offers the unforced publish above the removal gate, and force only behind the typed phrase", async () => {
    const calls = stubApi((c) => {
      if (c.path === "/presentations/1/plan") return { status: 200, body: { ...base, removals: 300, remove_fraction: 0.3, owned_links: 1000 } };
      if (c.path === "/presentations/1/publish") return { status: 202, body: { job_id: 5, created: true } };
      return undefined;
    });
    const published = () => calls.filter((c) => c.path === "/presentations/1/publish").map((c) => c.body);
    const user = userEvent.setup();
    renderWithQuery(<PlanDialog presentation={base.presentation} onClose={() => {}} />);
    await user.click(await screen.findByRole("button", { name: "Publish without removals" }));
    await waitFor(() => expect(published()).toEqual([{}]));

    const force = screen.getByRole("button", { name: "Force publish" });
    expect(force).toBeDisabled();
    await user.type(screen.getByLabelText(/To lift the removal gate/), "force publish anidb");
    await user.click(force);
    await waitFor(() => expect(published()).toEqual([{}, { force: true, confirm: "force publish anidb" }]));
  });
});

describe("ConvertDialog", () => {
  const presentation = { ...base.presentation, id: 3, name: "main", mode: "franchise" as const };
  const PLAN: Conversion = {
    presentation: { ...presentation, mode: "anidb" },
    dry_run: true,
    from_mode: "franchise",
    to_mode: "anidb",
    desired: { shows: 18, links: 1096, sidecars: 18 },
    op_counts: { move_link: 1096, mkdir: 30, remove_file: 12, rmdir: 9 },
    ops_total: 1147,
    removals: 0,
    remove_fraction: 0,
    owned_links: 1096,
    conflicts_total: 0,
    drifted_total: 1,
    held_total: 0,
    foreign_total: 2,
    result: { Done: 0, Skipped: 0, Drifted: 0, Failed: 0, Changed: 0 },
    new_shows: [{ ref: "a239", folder_name: "Naruto (2002) [anidb-239]", title: "Naruto", year: 2002 }],
    new_seasons: [],
    out_of_order_seasons: [],
    title_changes: [],
  };
  type ConvertBody = { mode: string; dry_run?: boolean; force?: boolean; confirm?: string };
  const converts = (calls: { method: string; body: unknown }[]) => calls.filter((c) => c.method === "POST").map((c) => c.body as ConvertBody);

  it("runs the dry run first, shows its plan, and converts only when asked", async () => {
    const calls = stubApi((c) => {
      if (c.path !== "/presentations/3/convert") return undefined;
      const b = c.body as ConvertBody;
      return { status: 200, body: b.dry_run ? PLAN : { ...PLAN, dry_run: false, result: { Done: 1147, Skipped: 0, Drifted: 0, Failed: 0, Changed: 1147 } } };
    });
    const user = userEvent.setup();
    const onClose = vi.fn();
    renderWithQuery(<ConvertDialog presentation={presentation} onClose={onClose} />);
    const dialog = screen.getByRole("dialog", { name: "Convert main to AniDB mode" });
    // Nothing can be converted before the plan is there.
    expect(within(dialog).getByRole("button", { name: "Convert" })).toBeDisabled();
    const plan = await within(dialog).findByTestId("conversion-plan");
    expect(converts(calls)).toEqual([{ mode: "anidb", dry_run: true }]);
    expect(plan).toHaveTextContent("A dry run: nothing was changed.");
    expect(plan).toHaveTextContent("1,096 links in 18 shows");
    const counts = within(plan).getByTestId("conversion-op-counts");
    expect(within(counts).getByText("Move link")).toBeInTheDocument();
    expect(counts.querySelector("[data-op='move_link']")).toHaveTextContent("1,096");
    expect(counts.querySelector("[data-op='remove_file']")).toHaveTextContent("12");
    expect(plan).toHaveTextContent("Removals (0% of 1,096 links)");
    expect(within(plan).getByTestId("conversion-new-shows")).toHaveTextContent("Naruto (2002) [anidb-239]");
    // Force is not on offer: the server has not asked for it.
    expect(within(dialog).queryByRole("button", { name: "Force convert" })).not.toBeInTheDocument();
    expect(within(dialog).queryByLabelText(/To lift the removal gate/)).not.toBeInTheDocument();

    await user.click(within(dialog).getByRole("button", { name: "Convert" }));
    const done = await within(dialog).findByTestId("conversion-done");
    expect(converts(calls)).toEqual([{ mode: "anidb", dry_run: true }, { mode: "anidb" }]);
    expect(done).toHaveTextContent("main is in AniDB mode now.");
    expect(done).toHaveTextContent("1,147 done");
    await user.click(within(dialog).getByRole("button", { name: "Done" }));
    expect(onClose).toHaveBeenCalled();
  });

  it("offers force only after the server refused over the removal gate, behind the typed phrase", async () => {
    const calls = stubApi((c) => {
      if (c.path !== "/presentations/3/convert") return undefined;
      const b = c.body as ConvertBody;
      if (b.dry_run) return { status: 200, body: { ...PLAN, removals: 400, remove_fraction: 0.36 } };
      if (!b.force) return refusal(409, "too_many_removals", "the plan removes 36% of the published links");
      return { status: 200, body: { ...PLAN, dry_run: false } };
    });
    const user = userEvent.setup();
    renderWithQuery(<ConvertDialog presentation={presentation} onClose={() => {}} />);
    const dialog = screen.getByRole("dialog");
    await within(dialog).findByTestId("conversion-plan");
    // The dry run shows the removals, and still no force.
    expect(within(dialog).queryByRole("button", { name: "Force convert" })).not.toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Convert" }));
    const refused = await within(dialog).findByTestId("conversion-refused");
    expect(refused).toHaveAttribute("data-code", "too_many_removals");
    expect(refused).toHaveTextContent("the plan removes 36% of the published links");
    const force = within(dialog).getByRole("button", { name: "Force convert" });
    expect(force).toBeDisabled();
    const typed = within(dialog).getByLabelText(/To lift the removal gate, type force publish main/);
    await user.type(typed, "force publish mai");
    expect(force).toBeDisabled();
    await user.type(typed, "n");
    await user.click(force);
    await within(dialog).findByTestId("conversion-done");
    expect(converts(calls).at(-1)).toEqual({ mode: "anidb", force: true, confirm: "force publish main" });
  });

  it("explains a conversion that cannot be planned or did not go through, and offers no force for it", async () => {
    stubApi(() => refusal(409, "no_targets", "no storage root can hold link targets; run an import first"));
    const { unmount } = renderWithQuery(<ConvertDialog presentation={{ ...presentation, mode: "anidb" }} onClose={() => {}} />);
    let dialog = screen.getByRole("dialog", { name: "Convert main to Franchise mode" });
    let refused = await within(dialog).findByTestId("conversion-refused");
    expect(refused).toHaveAttribute("data-code", "no_targets");
    expect(refused).toHaveTextContent("run an import first");
    expect(within(dialog).getByRole("button", { name: "Convert" })).toBeDisabled();
    unmount();

    stubApi((c) => ((c.body as ConvertBody).dry_run ? { status: 200, body: PLAN } : refusal(409, "convert_failed", "publish: 3 operations failed")));
    const user = userEvent.setup();
    renderWithQuery(<ConvertDialog presentation={presentation} onClose={() => {}} />);
    dialog = screen.getByRole("dialog");
    await within(dialog).findByTestId("conversion-plan");
    await user.click(within(dialog).getByRole("button", { name: "Convert" }));
    refused = await within(dialog).findByTestId("conversion-refused");
    expect(refused).toHaveAttribute("data-code", "convert_failed");
    expect(refused).toHaveTextContent("publish: 3 operations failed");
    expect(within(dialog).queryByRole("button", { name: "Force convert" })).not.toBeInTheDocument();
  });
});
