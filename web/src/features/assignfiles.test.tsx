import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { AcquisitionAssignment, AssignmentResult } from "../api/types";
import { refusal, renderWithQuery, stubApi } from "../test/server";
import { AssignFilesDialog, duplicateKeys, fillSuggested, moveFile, planInput } from "./assignfiles";

const AID = 800001;
const name = (n: number) => `${"0".repeat(28)}5f4${n}.mkv`;

function file(id: number, n: number, nzb: number | null) {
  return {
    asset_id: id,
    name: name(n),
    rel_path: `pack/${name(n)}`,
    size: 1_000_000_000 + n,
    state: "available",
    nzb_index: nzb === null ? null : nzb - 1,
    nzb_position: nzb,
    nzb_match: nzb === null ? null : "exact",
    identification: { id: 100 + id, status: "review", tier: "weak", tier_label: "Weak", manual: false, reason: "no_episode_number", summary: "" },
    episodes: [],
    in_review: true,
    decided_by_person: false,
    auto_identified: false,
    in_suggestion: true,
  };
}

const ep = (n: number) => ({ aid: AID, kind: "R" as const, number: n, label: String(n), title: n === 1 ? "The Gate" : null, held_by: [] });
const ref = (n: number) => ({ aid: AID, kind: "R", number: n, label: String(n) });

const DATA = {
  acquisition_id: 9,
  aid: AID,
  anime_title: "Kura no Shiro",
  protocol: "usenet",
  nzb_obfuscated: true,
  nzb_listed: 3,
  include_identified: false,
  // Listed in the suggestion's order: NZB #1 (file 12), #2 (file 11), #3 (file 13).
  files: [file(12, 2, 1), file(11, 1, 2), file(13, 3, 3)],
  episodes: [ep(1), ep(2), ep(3)],
  other_episodes: [{ aid: AID, kind: "R", number: 4, label: "4", title: null }],
  suggestion: {
    is_suggestion: true,
    available: true,
    reason: null,
    message: "The files in the order the NZB lists them, paired with the episodes in number order.",
    order_basis: "nzb",
    pairs: [
      { asset_id: 12, episodes: [ref(1)] },
      { asset_id: 11, episodes: [ref(2)] },
      { asset_id: 13, episodes: [ref(3)] },
    ],
    files: 3,
    episodes: 3,
  },
} as unknown as AcquisitionAssignment;

function result(dry: boolean, confirmed: number): AssignmentResult {
  return {
    dry_run: dry,
    acquisition_id: 9,
    would_confirm: 3,
    unchanged: 0,
    confirmed,
    items: [12, 11, 13].map((id, i) => ({ asset_id: id, name: name(id - 10), episodes: [ref(i + 1)], label: `Kura no Shiro ${i + 1}`, change: "confirm", previous: null, warnings: [] })),
  } as unknown as AssignmentResult;
}

const selectFor = (n: number) => screen.getByRole("combobox", { name: `Episode for ${name(n)}` });

describe("plan helpers", () => {
  it("fills the suggestion, moves a file with its neighbour's episode, and finds duplicates", () => {
    const filled = fillSuggested({ order: [11, 12, 13], choice: {} }, DATA);
    expect(filled.order).toEqual([12, 11, 13]);
    expect(planInput(filled)).toEqual([
      { asset_id: 12, episodes: [{ aid: AID, kind: "R", number: 1 }] },
      { asset_id: 11, episodes: [{ aid: AID, kind: "R", number: 2 }] },
      { asset_id: 13, episodes: [{ aid: AID, kind: "R", number: 3 }] },
    ]);
    const moved = moveFile(filled, 1, -1);
    expect(moved.order).toEqual([11, 12, 13]);
    expect(moved.choice[11]).toBe(`${AID}:R:1`);
    expect(moved.choice[12]).toBe(`${AID}:R:2`);
    expect(moveFile(filled, 0, -1)).toBe(filled);
    expect(duplicateKeys({ order: [1, 2], choice: { 1: "a", 2: "a" } })).toEqual(new Set(["a"]));
  });
});

describe("AssignFilesDialog", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("fills the suggested order, takes an edit, previews and then confirms the body shown", async () => {
    const user = userEvent.setup();
    const calls = stubApi((c) => {
      if (c.method === "GET" && c.path === "/acquisitions/9/assignment") return { status: 200, body: DATA };
      if (c.method === "POST" && c.path === "/acquisitions/9/assignment") {
        const dry = (c.body as { dry_run: boolean }).dry_run;
        return { status: 200, body: result(dry, dry ? 0 : 3) };
      }
      return undefined;
    });
    const onClose = vi.fn();
    renderWithQuery(<AssignFilesDialog acquisitionId={9} onClose={onClose} />);
    const dialog = await screen.findByRole("dialog", { name: "Assign files to episodes" });
    await within(dialog).findByRole("button", { name: "Fill in suggested order" });
    expect(within(dialog).getByTestId("assign-suggestion")).toHaveTextContent("NZB lists them");
    expect(within(dialog).getByRole("button", { name: "Confirm" })).toBeDisabled();
    expect(within(dialog).getByRole("button", { name: "Preview" })).toBeDisabled();

    await user.click(within(dialog).getByRole("button", { name: "Fill in suggested order" }));
    expect(selectFor(2)).toHaveValue(`${AID}:R:1`);
    expect(selectFor(1)).toHaveValue(`${AID}:R:2`);
    expect(selectFor(3)).toHaveValue(`${AID}:R:3`);
    expect(within(dialog).getByTestId("assign-summary")).toHaveTextContent("3 files will be confirmed as your decision");

    // Two files on one episode: the preview waits until it is fixed.
    await user.selectOptions(selectFor(3), `${AID}:R:2`);
    expect(within(dialog).getByTestId("assign-summary")).toHaveTextContent("chosen twice");
    expect(within(dialog).getByRole("button", { name: "Preview" })).toBeDisabled();
    // The pack holds episode 4, not 3.
    await user.selectOptions(selectFor(3), `${AID}:R:4`);

    await user.click(within(dialog).getByRole("button", { name: "Preview" }));
    await within(dialog).findByTestId("assign-preview");
    const confirm = within(dialog).getByRole("button", { name: "Confirm 3 files" });
    await user.click(confirm);
    await waitFor(() => expect(onClose).toHaveBeenCalled());

    const posts = calls.filter((c) => c.method === "POST");
    expect(posts).toHaveLength(2);
    expect(posts[0]?.body).toEqual({
      dry_run: true,
      assignments: [
        { asset_id: 12, episodes: [{ aid: AID, kind: "R", number: 1 }] },
        { asset_id: 11, episodes: [{ aid: AID, kind: "R", number: 2 }] },
        { asset_id: 13, episodes: [{ aid: AID, kind: "R", number: 4 }] },
      ],
    });
    expect(posts[1]?.body).toEqual({ ...(posts[0]?.body as object), dry_run: false });
  });

  it("asks for a new preview after a change, and shows a refusal on the file it is about", async () => {
    const user = userEvent.setup();
    stubApi((c) => {
      if (c.method === "GET") return { status: 200, body: DATA };
      if ((c.body as { dry_run: boolean }).dry_run && (c.body as { assignments: unknown[] }).assignments.length === 3) return { status: 200, body: result(true, 0) };
      return refusal(422, "validation_failed", "the request is not valid", { "assignments[0].asset_id": "not a video file of this acquisition" });
    });
    renderWithQuery(<AssignFilesDialog acquisitionId={9} onClose={() => {}} />);
    const dialog = await screen.findByRole("dialog", { name: "Assign files to episodes" });
    await within(dialog).findByRole("button", { name: "Fill in suggested order" });
    await user.click(within(dialog).getByRole("button", { name: "Fill in suggested order" }));
    await user.click(within(dialog).getByRole("button", { name: "Preview" }));
    await within(dialog).findByRole("button", { name: "Confirm 3 files" });

    // Moving a file swaps episodes: the preview no longer matches.
    await user.click(within(dialog).getByRole("button", { name: `Move ${name(1)} up` }));
    expect(selectFor(1)).toHaveValue(`${AID}:R:1`);
    expect(selectFor(2)).toHaveValue(`${AID}:R:2`);
    expect(within(dialog).getByRole("button", { name: "Confirm" })).toBeDisabled();

    // Leave two files as they are; the server refuses the first file.
    await user.selectOptions(selectFor(2), "");
    await user.selectOptions(selectFor(3), "");
    await user.click(within(dialog).getByRole("button", { name: "Preview" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("not a video file of this acquisition");
  });

  it("says why there is no suggestion", async () => {
    const none = { ...DATA, suggestion: { ...DATA.suggestion, available: false, reason: "counts_differ", message: "3 files and 4 episodes: they cannot be paired in order.", pairs: [] } };
    stubApi((c) => (c.method === "GET" ? { status: 200, body: none } : undefined));
    renderWithQuery(<AssignFilesDialog acquisitionId={9} onClose={() => {}} />);
    const dialog = await screen.findByRole("dialog", { name: "Assign files to episodes" });
    await within(dialog).findByRole("button", { name: "Fill in suggested order" });
    expect(within(dialog).getByRole("button", { name: "Fill in suggested order" })).toBeDisabled();
    expect(within(dialog).getByTestId("assign-suggestion")).toHaveTextContent("Counts differ: 3 files and 4 episodes");
  });
});
