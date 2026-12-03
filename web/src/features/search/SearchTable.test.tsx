import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { SearchCandidate } from "../../api/types";
import { SEARCH } from "../../test/fixtures";
import { grabBlocker, isOwnedElsewhere, needsConfirmation, needsOwnedOverride, publishedAt, SearchTable, sortCandidates } from "./SearchTable";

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
    expect(within(rowOf(CHOSEN)).getByText("Plan's choice")).toBeInTheDocument();
    const row = within(rowOf(flagged));
    expect(row.getByText("SeaDex best")).toBeInTheDocument();
    expect(row.getByText("Blocklisted")).toBeInTheDocument();
    expect(row.getByRole("button", { name: "Already have" })).toHaveAccessibleDescription(/already holds this release/);
    expect(row.getByText("No download")).toBeInTheDocument();
    expect(rowOf(flagged).querySelectorAll("[data-flag]")).toHaveLength(4);
    expect(within(rowOf(alt)).getByText("SeaDex alternative")).toBeInTheDocument();
    expect(within(rowOf(OFF_TARGET)).getByText("Low confidence")).toBeInTheDocument();
  });

  it("says on the row why the profile rejected a release, in words, and marks it as rejected", () => {
    render(<SearchTable candidates={SEARCH.candidates} onGrab={() => undefined} />);
    const row = within(rowOf(REJECTED));
    const list = row.getByTestId("candidate-rejections");
    expect(within(list).getByRole("button", { name: "Group rejected" })).toHaveAccessibleDescription(/rejected list.*group_rejected/);
    expect(list).toHaveTextContent(REJECTED.decision.rejections?.[0]?.detail ?? "missing detail");
    expect(within(list).getByText("group_rejected")).not.toBeVisible();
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
    expect(within(off).getByText("60% sure")).toBeInTheDocument();
    expect(within(off).getByText("Another anime")).toBeInTheDocument();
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
    expect(onGrab).toHaveBeenCalledExactlyOnceWith(CHOSEN, { overrideOwnedElsewhere: false });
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
    expect(within(dialog).getByText("Another anime")).toBeInTheDocument();
    expect(within(dialog).getByText("Not taken automatically")).toBeInTheDocument();

    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(onGrab).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: `Grab ${OFF_TARGET.title}` }));
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Grab anyway" }));
    expect(onGrab).toHaveBeenCalledExactlyOnceWith(OFF_TARGET, { overrideOwnedElsewhere: false });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("asks before grabbing a release the profile rejected", async () => {
    const user = userEvent.setup();
    const onGrab = vi.fn();
    render(<SearchTable candidates={SEARCH.candidates} onGrab={onGrab} />);
    await user.click(screen.getByRole("button", { name: `Grab ${REJECTED.title}` }));
    const dialog = screen.getByRole("dialog", { name: "Grab a rejected release?" });
    expect(within(dialog).getByText("Group rejected")).toBeInTheDocument();
    expect(within(dialog).queryByRole("alert")).not.toBeInTheDocument();
    await user.keyboard("{Escape}");
    expect(onGrab).not.toHaveBeenCalled();
  });

  describe("an anime a reference library already holds", () => {
    const OWNED: SearchCandidate = { ...CHOSEN, key: "k-owned", owned_elsewhere: true, flags: ["owned_elsewhere", "chosen"] };
    const where = { root: "main library", root_id: 4, show_folder: "Naruto (2002) [anidb-239]", season_folder: "Season 01", via_aid: 239, relation: "same" as const };

    it("shows the flag and reads it from either field", () => {
      render(<SearchTable candidates={[OWNED, PLAIN]} onGrab={() => undefined} ownedPolicy="refuse" owned={where} />);
      expect(within(rowOf(OWNED)).getByText("Owned elsewhere")).toBeInTheDocument();
      expect(within(rowOf(PLAIN)).queryByText("Owned elsewhere")).not.toBeInTheDocument();
      expect(isOwnedElsewhere(OWNED)).toBe(true);
      expect(isOwnedElsewhere({ ...PLAIN, flags: ["owned_elsewhere"] })).toBe(true);
      expect(isOwnedElsewhere({ ...PLAIN, owned_elsewhere: true })).toBe(true);
      expect(isOwnedElsewhere(PLAIN)).toBe(false);
    });

    it("needs the override under refuse and warn, and under an unknown policy, but not under allow", () => {
      expect(needsOwnedOverride(OWNED, "refuse")).toBe(true);
      expect(needsOwnedOverride(OWNED, "warn")).toBe(true);
      expect(needsOwnedOverride(OWNED, undefined)).toBe(true);
      expect(needsOwnedOverride(OWNED, "allow")).toBe(false);
      expect(needsOwnedOverride(PLAIN, "refuse")).toBe(false);
      expect(needsConfirmation(OWNED, "refuse")).toBe(true);
      expect(needsConfirmation(OWNED, "allow")).toBe(false);
    });

    it("grabs only after the override is ticked, and says where the anime already lives", async () => {
      const user = userEvent.setup();
      const onGrab = vi.fn();
      render(<SearchTable candidates={[OWNED]} onGrab={onGrab} ownedPolicy="refuse" owned={where} />);
      await user.click(screen.getByRole("button", { name: `Grab ${OWNED.title}` }));
      const dialog = screen.getByRole("dialog", { name: "Grab an anime a reference library already holds?" });
      expect(onGrab).not.toHaveBeenCalled();
      const note = within(dialog).getByTestId("owned-override");
      expect(note).toHaveTextContent("The reference library “main library” already holds this anime.");
      expect(note).toHaveTextContent("Naruto (2002) [anidb-239]/Season 01");
      expect(note).toHaveTextContent("Policy: refuse");
      const grab = within(dialog).getByRole("button", { name: "Grab anyway" });
      expect(grab).toBeDisabled();
      await user.click(within(dialog).getByRole("checkbox", { name: /Grab it anyway/ }));
      expect(grab).toBeEnabled();
      await user.click(grab);
      expect(onGrab).toHaveBeenCalledExactlyOnceWith(OWNED, { overrideOwnedElsewhere: true });
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    });

    it("forgets the tick between two dialogs, and cancelling grabs nothing", async () => {
      const user = userEvent.setup();
      const onGrab = vi.fn();
      render(<SearchTable candidates={[OWNED]} onGrab={onGrab} ownedPolicy="warn" owned={{ ...where, relation: "franchise", via_aid: 1735 }} />);
      await user.click(screen.getByRole("button", { name: `Grab ${OWNED.title}` }));
      expect(screen.getByTestId("owned-override")).toHaveTextContent("another part of this franchise (AniDB 1735)");
      await user.click(screen.getByRole("checkbox", { name: /Grab it anyway/ }));
      await user.click(screen.getByRole("button", { name: "Cancel" }));
      expect(onGrab).not.toHaveBeenCalled();
      await user.click(screen.getByRole("button", { name: `Grab ${OWNED.title}` }));
      expect(screen.getByRole("checkbox", { name: /Grab it anyway/ })).not.toBeChecked();
      expect(screen.getByRole("button", { name: "Grab anyway" })).toBeDisabled();
    });

    it("asks nothing when the policy allows it, and sends no override", async () => {
      const user = userEvent.setup();
      const onGrab = vi.fn();
      render(<SearchTable candidates={[OWNED]} onGrab={onGrab} ownedPolicy="allow" owned={where} />);
      await user.click(screen.getByRole("button", { name: `Grab ${OWNED.title}` }));
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(onGrab).toHaveBeenCalledExactlyOnceWith(OWNED, { overrideOwnedElsewhere: false });
    });

    it("asks for the override together with a rejection, in one dialog", async () => {
      const user = userEvent.setup();
      const onGrab = vi.fn();
      const both: SearchCandidate = { ...REJECTED, key: "k-both", owned_elsewhere: true };
      render(<SearchTable candidates={[both]} onGrab={onGrab} ownedPolicy="refuse" owned={where} />);
      await user.click(screen.getByRole("button", { name: `Grab ${both.title}` }));
      const dialog = screen.getByRole("dialog", { name: "Grab a rejected release?" });
      expect(within(dialog).getByText("Group rejected")).toBeInTheDocument();
      expect(within(dialog).getByRole("button", { name: "Grab anyway" })).toBeDisabled();
      await user.click(within(dialog).getByRole("checkbox", { name: /Grab it anyway/ }));
      await user.click(within(dialog).getByRole("button", { name: "Grab anyway" }));
      expect(onGrab).toHaveBeenCalledExactlyOnceWith(both, { overrideOwnedElsewhere: true });
    });
  });

  it("does not offer a grab the server would refuse", () => {
    const have: SearchCandidate = { ...PLAIN, key: "k-have", flags: ["in_library"] };
    const bare: SearchCandidate = { ...PLAIN, key: "k-bare", flags: ["no_payload"] };
    const nothing: SearchCandidate = { ...PLAIN, key: "k-none", coverage: [] };
    const flying: SearchCandidate = { ...PLAIN, key: "k-flying", flags: ["in_library", "in_flight"] };
    render(<SearchTable candidates={[have, bare, nothing, flying]} onGrab={() => undefined} />);
    expect(screen.queryAllByRole("button", { name: /^Grab / })).toHaveLength(0);
    expect(within(rowOf(have)).getByTestId("grab-blocked")).toHaveTextContent("The library already holds this release.");
    expect(within(rowOf(flying)).getByTestId("grab-blocked")).toHaveTextContent("An acquisition of this release is under way.");
    expect(within(rowOf(flying)).getByText("In flight")).toBeInTheDocument();
    expect(within(rowOf(flying)).queryByText("Already have")).toBeNull();
    expect(grabBlocker(have)).toMatch(/library/);
    expect(grabBlocker(bare)).toMatch(/nothing to download/);
    expect(grabBlocker(nothing)).toMatch(/no episode/);
    expect(grabBlocker(PLAIN)).toBeNull();
    expect(within(rowOf(nothing)).getByText("no episode")).toBeInTheDocument();
  });

  it("hides rejected releases on request, and says how many", async () => {
    const user = userEvent.setup();
    render(<SearchTable candidates={SEARCH.candidates} onGrab={() => undefined} />);
    const rejected = SEARCH.candidates.filter((c) => !c.decision.accepted).length;
    const box = screen.getByRole("checkbox", { name: `Hide rejected (${rejected})` });
    await user.click(box);
    expect(screen.getAllByTestId("candidate-row")).toHaveLength(SEARCH.candidates.length - rejected);
    expect(screen.queryByText(REJECTED.title)).toBeNull();
    await user.click(box);
    expect(screen.getAllByTestId("candidate-row")).toHaveLength(SEARCH.candidates.length);
  });

  it("shows the resolution and the source in their own columns", () => {
    const attrs = { ...PLAIN.attrs, resolution: { value: 1080, provenance: "parsed" as const }, source: { value: "bd", provenance: "parsed" as const } };
    const typed: SearchCandidate = { ...PLAIN, key: "k-typed", attrs };
    render(<SearchTable candidates={[typed]} onGrab={() => undefined} />);
    const row = rowOf(typed);
    expect(row.querySelector("td[data-label='Resolution']")).toHaveTextContent("1080p");
    expect(row.querySelector("td[data-label='Source']")).toHaveTextContent("bd");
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
    expect(within(detail.getByTestId("rejections")).getByText("Group rejected")).toBeInTheDocument();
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
