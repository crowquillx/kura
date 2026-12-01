import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Plan } from "../api/types";
import { forcePhrase, PlanPreview } from "./presentations";

const base: Plan = {
  presentation: { id: 1, name: "anidb", root_path: "/srv/lib", mode: "anidb", naming_options: {}, created_at: "2026-01-01T00:00:00Z" },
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
    expect(alert).toHaveTextContent("unless it is forced");
  });

  it("says so when there is nothing to do", () => {
    render(<PlanPreview plan={{ ...base, op_counts: {}, ops_total: 0, ops_sample: [] }} />);
    expect(screen.getByText(/already matches/)).toBeInTheDocument();
  });

  it("builds the confirmation phrase the API asks for", () => {
    expect(forcePhrase("anidb")).toBe("force publish anidb");
  });
});
