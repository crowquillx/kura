import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { AssetDetail, Identification } from "../api/types";
import { renderWithQuery, stubApi } from "../test/server";
import { ReidentifyDialog } from "./reidentify";

const IDENT = {
  id: 30,
  asset_id: 7,
  status: "auto",
  tier: "matched",
  confidence: 0.9,
  manual: false,
  content_verified: false,
  reason: "",
  summary: "",
  current: true,
  superseded_by: null,
  evidence: [],
  candidates: [],
  episodes: [{ title: "Kura no Shiro", kind: "R", number: 1, percent_start: 0, percent_end: 100 }],
  created_at: "2026-12-03T10:00:00.000Z",
  decided_at: null,
} as unknown as Identification;

const ASSET = {
  id: 7,
  rel_path: "Kura no Shiro/[SubsPlease] Kura no Shiro - 01 (1080p).mkv",
  release_folder: "Kura no Shiro",
  size: 700,
  state: "available",
  storage_root: "mount",
  storage_root_id: 1,
  storage_root_kind: "mount",
  identification: IDENT,
} as unknown as AssetDetail;

const SHIRO = {
  aid: 800001,
  title: "Kura no Shiro",
  titles: [],
  type: "TV",
  year: 2019,
  episode_count_known: true,
  episodes: [
    { kind: "R", number: 1, label: "1", in_library: true },
    { kind: "R", number: 2, label: "2", in_library: false },
  ],
  episodes_truncated: false,
  last: { R: 4 },
};

describe("ReidentifyDialog", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("picks the anime and episode, shows the evidence to be recorded, and confirms only then", async () => {
    const user = userEvent.setup();
    const calls = stubApi((c) => {
      if (c.path === "/assets/7") return { status: 200, body: ASSET };
      if (c.path === "/identifications/30/candidates") return { status: 200, body: { items: [SHIRO], query: "", total: 1 } };
      if (c.method === "POST" && c.path === "/identifications/30/confirm") return { status: 200, body: { ...IDENT, id: 31, status: "confirmed", manual: true } };
      return undefined;
    });
    const onClose = vi.fn();
    renderWithQuery(<ReidentifyDialog assetId={7} onClose={onClose} />);
    const pick = await screen.findByRole("dialog", { name: "Assign manually" });
    await user.click(await within(pick).findByRole("button", { name: /Kura no Shiro/ }));
    await user.click(within(pick).getByRole("button", { name: "Episode 2" }));
    await user.click(within(pick).getByRole("button", { name: "Confirm 1 episode" }));

    const check = await screen.findByRole("dialog", { name: "Record this identification?" });
    expect(calls.some((c) => c.method === "POST")).toBe(false);
    expect(check).toHaveTextContent("Kura no Shiro, episode 1");
    expect(within(check).getByTestId("reidentify-evidence")).toHaveTextContent("provenance “user”");
    expect(within(check).getByTestId("reidentify-evidence")).toHaveTextContent("Status confirmed, tier inferred, confidence 1");

    await user.click(within(check).getByRole("button", { name: "Back" }));
    await user.click(within(await screen.findByRole("dialog", { name: "Assign manually" })).getByRole("button", { name: /Kura no Shiro/ }));
    const again = screen.getByRole("dialog", { name: "Assign manually" });
    await user.click(within(again).getByRole("button", { name: "Episode 2" }));
    await user.click(within(again).getByRole("button", { name: "Confirm 1 episode" }));
    await user.click(within(await screen.findByRole("dialog", { name: "Record this identification?" })).getByRole("button", { name: "Record it" }));
    await waitFor(() => expect(calls.find((c) => c.method === "POST")).toMatchObject({ path: "/identifications/30/confirm", body: { episodes: [{ aid: 800001, kind: "R", number: 2 }], remember: false } }));
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(await screen.findByText("Identification recorded")).toBeInTheDocument();
  });

  it("says when the file has no identification to replace", async () => {
    stubApi((c) => (c.path === "/assets/7" ? { status: 200, body: { ...ASSET, identification: null } } : undefined));
    renderWithQuery(<ReidentifyDialog assetId={7} onClose={() => {}} />);
    expect(await screen.findByText(/no identification to replace/)).toBeInTheDocument();
  });
});
