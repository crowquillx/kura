import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { SearchCandidate } from "../../api/types";
import { SEARCH } from "../../test/fixtures";
import { grabBlocker, needsConfirmation, publishedAt, SearchTable, sortCandidates } from "./SearchTable";

const [CHOSEN, PLAIN, REJECTED, OFF_TARGET] = SEARCH.candidates as [SearchCandidate, SearchCandidate, SearchCandidate, SearchCandidate];

function rowOf(c: SearchCandidate): HTMLElement {
  const tr = screen.getAllByTestId("candidate-row").find((r) => r.dataset.key === c.key);
  if (!tr) throw new Error(`no row for ${c.title}`);
  return tr;
}

function titles(): string[] {
  return screen.getAllByTestId("candidate-row").map((r) => r.querySelector("td")?.querySelector("span")?.textContent ?? "");
}

describe("SearchTable", () => {
  it("shows every candidate in the server's order with group, size, seeders, indexer and score", () => {
    render(<SearchTable candidates={SEARCH.candidates} onGrab={() => undefined} />);
    expect(titles()).toEqual(SEARCH.candidates.map((c) => c.title));
    const row = within(rowOf(CHOSEN));
    expect(row.getByText("MTBB")).toBeInTheDocument();
    expect(row.getByText("1.4 GiB")).toBeInTheDocument();
    expect(row.getByText("41")).toBeInTheDocument();
    expect(row.getByText("Fake")).toBeInTheDocument();
    expect(row.getByText("5,142,500")).toBeInTheDocument();
    expect(row.getByText("grab")).toBeInTheDocument();
    expect(within(rowOf(REJECTED)).getByText("skip")).toBeInTheDocument();
  });

  it("renders flags as badges", () => {
    const flagged: SearchCandidate = { ...PLAIN, key: "k-flags", flags: ["seadex_best", "blocklisted", "in_library", "no_payload"] };
    const alt: SearchCandidate = { ...PLAIN, key: "k-alt", flags: ["seadex_alt"] };
    render(<SearchTable candidates={[CHOSEN, flagged, alt, OFF_TARGET]} onGrab={() => undefined} />);
    expect(within(rowOf(CHOSEN)).getByText("plan's choice")).toBeInTheDocument();
    const row = within(rowOf(flagged));
    expect(row.getByText("SeaDex best")).toBeInTheDocument();
    expect(row.getByText("blocklisted")).toBeInTheDocument();
    expect(row.getByText("in library")).toBeInTheDocument();
    expect(row.getByText("no download")).toBeInTheDocument();
    expect(rowOf(flagged).querySelectorAll("[data-flag]")).toHaveLength(4);
    expect(within(rowOf(alt)).getByText("SeaDex alt")).toBeInTheDocument();
    expect(within(rowOf(OFF_TARGET)).getByText("low confidence")).toBeInTheDocument();
  });

  it("shows rejection codes on the row and marks the release as rejected", () => {
    render(<SearchTable candidates={SEARCH.candidates} onGrab={() => undefined} />);
    const row = within(rowOf(REJECTED));
    expect(row.getByText("group_rejected")).toBeInTheDocument();
    expect(row.getByText("rejected")).toBeInTheDocument();
    expect(rowOf(REJECTED)).toHaveAttribute("data-accepted", "false");
    expect(within(rowOf(PLAIN)).queryByText("rejected")).not.toBeInTheDocument();
  });

  it("gives the coverage in AniDB numbers and marks an off-target release clearly", () => {
    render(<SearchTable candidates={SEARCH.candidates} onGrab={() => undefined} />);
    expect(within(rowOf(CHOSEN)).getByTestId("candidate-coverage")).toHaveTextContent(/^5/);
    expect(rowOf(CHOSEN)).not.toHaveAttribute("data-off-target");
    const off = rowOf(OFF_TARGET);
    expect(off).toHaveAttribute("data-off-target", "true");
    expect(within(off).getByText("off target · AniDB 4880")).toBeInTheDocument();
    expect(within(off).getByText("60%")).toBeInTheDocument();
    expect(within(off).getByText("off_target")).toBeInTheDocument();
  });

  it("marks coverage that was assumed", () => {
    const batch: SearchCandidate = { ...PLAIN, key: "k-batch", resolution: { ...PLAIN.resolution, coverage_assumed: true }, coverage: [1, 2, 3, 4].map((number) => ({ aid: 239, kind: "R" as const, number })) };
    render(<SearchTable candidates={[batch]} onGrab={() => undefined} />);
    expect(within(rowOf(batch)).getByTestId("candidate-coverage")).toHaveTextContent("1–4");
    expect(within(rowOf(batch)).getByText("assumed")).toBeInTheDocument();
  });

  it("grabs an accepted, on-target release at once", async () => {
    const user = userEvent.setup();
    const onGrab = vi.fn();
    render(<SearchTable candidates={SEARCH.candidates} onGrab={onGrab} />);
    await user.click(screen.getByRole("button", { name: `Grab ${CHOSEN.title}` }));
    expect(onGrab).toHaveBeenCalledExactlyOnceWith(CHOSEN);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("asks before grabbing an off-target release, and grabs only on confirmation", async () => {
    const user = userEvent.setup();
    const onGrab = vi.fn();
    render(<SearchTable candidates={SEARCH.candidates} onGrab={onGrab} />);
    await user.click(screen.getByRole("button", { name: `Grab ${OFF_TARGET.title}` }));
    const dialog = screen.getByRole("dialog", { name: "Grab a release for another anime?" });
    expect(onGrab).not.toHaveBeenCalled();
    expect(within(dialog).getByRole("alert")).toHaveTextContent("resolves to AniDB 4880, not to the anime you searched");
    expect(within(dialog).getByText("off_target")).toBeInTheDocument();
    expect(within(dialog).getByText("not_grabbable")).toBeInTheDocument();

    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(onGrab).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: `Grab ${OFF_TARGET.title}` }));
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Grab anyway" }));
    expect(onGrab).toHaveBeenCalledExactlyOnceWith(OFF_TARGET);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("asks before grabbing a release the profile rejected", async () => {
    const user = userEvent.setup();
    const onGrab = vi.fn();
    render(<SearchTable candidates={SEARCH.candidates} onGrab={onGrab} />);
    await user.click(screen.getByRole("button", { name: `Grab ${REJECTED.title}` }));
    const dialog = screen.getByRole("dialog", { name: "Grab a rejected release?" });
    expect(within(dialog).getByText("group_rejected")).toBeInTheDocument();
    expect(within(dialog).queryByRole("alert")).not.toBeInTheDocument();
    await user.keyboard("{Escape}");
    expect(onGrab).not.toHaveBeenCalled();
  });

  it("does not offer a grab the server would refuse", () => {
    const have: SearchCandidate = { ...PLAIN, key: "k-have", flags: ["in_library"] };
    const bare: SearchCandidate = { ...PLAIN, key: "k-bare", flags: ["no_payload"] };
    const nothing: SearchCandidate = { ...PLAIN, key: "k-none", coverage: [] };
    render(<SearchTable candidates={[have, bare, nothing]} onGrab={() => undefined} />);
    for (const b of screen.getAllByRole("button", { name: /^Grab / })) expect(b).toBeDisabled();
    expect(grabBlocker(have)).toMatch(/library/);
    expect(grabBlocker(bare)).toMatch(/nothing to download/);
    expect(grabBlocker(nothing)).toMatch(/no episode/);
    expect(grabBlocker(PLAIN)).toBeNull();
    expect(within(rowOf(nothing)).getByText("no episode")).toBeInTheDocument();
  });

  it("sorts by a column, reverses on a second click and returns to the server's order on a third", async () => {
    const user = userEvent.setup();
    render(<SearchTable candidates={SEARCH.candidates} onGrab={() => undefined} />);
    const size = screen.getByRole("button", { name: "Size" });
    await user.click(size);
    expect(titles()).toEqual([...SEARCH.candidates].sort((a, b) => b.size - a.size).map((c) => c.title));
    expect(size.closest("th")).toHaveAttribute("aria-sort", "descending");
    await user.click(size);
    expect(titles()).toEqual([...SEARCH.candidates].sort((a, b) => a.size - b.size).map((c) => c.title));
    expect(size.closest("th")).toHaveAttribute("aria-sort", "ascending");
    await user.click(size);
    expect(titles()).toEqual(SEARCH.candidates.map((c) => c.title));
    expect(size.closest("th")).toHaveAttribute("aria-sort", "none");
    await user.click(screen.getByRole("button", { name: "Score" }));
    expect(titles()[0]).toBe(CHOSEN.title);
    await user.click(screen.getByRole("button", { name: "Age" }));
    expect(titles()[0]).toBe(PLAIN.title);
  });

  it("expands a score into its breakdown, the rejections and the verdict", async () => {
    const user = userEvent.setup();
    render(<SearchTable candidates={SEARCH.candidates} onGrab={() => undefined} />);
    expect(screen.queryByTestId("candidate-detail")).not.toBeInTheDocument();
    const toggle = within(rowOf(REJECTED)).getByRole("button", { name: /show the breakdown/ });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    await user.click(toggle);
    const detail = within(screen.getByTestId("candidate-detail"));
    expect(detail.getByTestId("score-breakdown").querySelectorAll("tr[data-rule]")).toHaveLength(REJECTED.decision.contributions?.length ?? -1);
    expect(detail.getByTestId("score-total")).toHaveTextContent("5,051,300");
    expect(within(detail.getByTestId("rejections")).getByText("group_rejected")).toBeInTheDocument();
    expect(detail.getByText(/rejected: group_rejected/)).toBeInTheDocument();
    expect(within(rowOf(REJECTED)).getByRole("button", { name: /hide the breakdown/ })).toHaveAttribute("aria-expanded", "true");
    await user.click(within(rowOf(REJECTED)).getByRole("button", { name: /hide the breakdown/ }));
    expect(screen.queryByTestId("candidate-detail")).not.toBeInTheDocument();
  });
});

describe("search helpers", () => {
  it("needs a confirmation for a rejected or off-target release only", () => {
    expect(needsConfirmation(CHOSEN)).toBe(false);
    expect(needsConfirmation(REJECTED)).toBe(true);
    expect(needsConfirmation(OFF_TARGET)).toBe(true);
    expect(needsConfirmation({ ...PLAIN, flags: ["off_target"] })).toBe(true);
  });
  it("reads Go's zero time as no date", () => {
    expect(publishedAt({ ...PLAIN, published_at: "0001-01-01T00:00:00Z" })).toBeNull();
    expect(publishedAt({ ...PLAIN, published_at: undefined })).toBeNull();
    expect(publishedAt(PLAIN)).toBe(PLAIN.published_at);
  });
  it("sorts without changing the list it was given", () => {
    const before = SEARCH.candidates.map((c) => c.key);
    const sorted = sortCandidates(SEARCH.candidates, { key: "seeders", dir: "desc" });
    expect(sorted[0]?.key).toBe(PLAIN.key);
    expect(SEARCH.candidates.map((c) => c.key)).toEqual(before);
  });
});
