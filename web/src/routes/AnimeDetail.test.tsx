import { fireEvent, render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { AnimeDetail, Episode, EpisodeAsset } from "../api/types";
import { renderRouted } from "../test/server";
import { EpisodeRow, EpisodeStill, QualityLine } from "./AnimeDetail";

describe("EpisodeStill", () => {
  it("shows the cached still lazily in a fixed box", () => {
    render(<EpisodeStill src="/api/v1/episodes/12/still" />);
    const box = screen.getByTestId("episode-still");
    expect(box.className).toContain("aspect-video");
    const img = box.querySelector("img");
    expect(img).toHaveAttribute("src", "/api/v1/episodes/12/still");
    expect(img).toHaveAttribute("loading", "lazy");
    expect(box).not.toHaveAttribute("data-empty");
  });

  it("keeps the box and shows nothing when the episode has no still or the image fails", () => {
    const { rerender } = render(<EpisodeStill src={null} />);
    expect(screen.getByTestId("episode-still")).toHaveAttribute("data-empty", "true");
    expect(screen.getByTestId("episode-still").querySelector("img")).toBeNull();
    rerender(<EpisodeStill src="/api/v1/episodes/13/still" />);
    fireEvent.error(screen.getByTestId("episode-still").querySelector("img") as HTMLImageElement);
    expect(screen.getByTestId("episode-still").querySelector("img")).toBeNull();
    expect(screen.getByTestId("episode-still")).toHaveAttribute("data-empty", "true");
  });
});

describe("episode quality", () => {
  const asset: EpisodeAsset = {
    asset_id: 7,
    identification_id: 3,
    rel_path: "Kura no Shiro/[SubsPlease] Kura no Shiro - 01 (1080p).mkv",
    size: 700,
    state: "available",
    status: "auto",
    tier: "matched",
    confidence: 0.9,
    manual: false,
    percent_start: 0,
    percent_end: 100,
    published: true,
    release_version: 1,
    resolution: 1080,
    storage_root: "mount",
    storage_root_id: 1,
    release_group: "SubsPlease",
    source: "web_dl",
    quality_score: 412,
    meets_cutoff: false,
  };
  const ep: Episode = { episode_id: 1, anidb_eid: null, kind: "R", number: 1, label: "1", title: "The gate", available: true, upgrade_wanted: true, assets: [asset], published: [], alternates: [] };

  it("shows each file's group, source and score against the cutoff, and an episode's wanted upgrade", async () => {
    renderRouted(
      <ol>
        <EpisodeRow ep={ep} aid={800001} onWhy={() => {}} />
      </ol>,
    );
    const row = await screen.findByTestId("episode-row");
    expect(within(row).getByText("SubsPlease")).toBeInTheDocument();
    expect(within(row).getByText("WEB-DL")).toBeInTheDocument();
    const score = within(row).getByTestId("asset-score");
    expect(score).toHaveTextContent(/^below cutoff$/);
    expect(within(score).getByRole("button")).toHaveAccessibleDescription(/Quality score 412 .*below the profile's cutoff/);
    expect(within(row).getByRole("button", { name: "upgrade wanted" })).toHaveAccessibleDescription(/better file/);
    expect(within(row).getByRole("button", { name: "auto" })).toHaveAccessibleDescription("Identified automatically from names and mappings.");
  });

  it("leaves out what no profile judged", async () => {
    const bare = { ...asset, release_group: null, source: null, quality_score: null, meets_cutoff: null };
    renderRouted(
      <ol>
        <EpisodeRow ep={{ ...ep, upgrade_wanted: false, assets: [bare] }} aid={800001} onWhy={() => {}} />
      </ol>,
    );
    const row = await screen.findByTestId("episode-row");
    expect(within(row).queryByTestId("asset-score")).toBeNull();
    expect(within(row).queryByText("upgrade wanted")).toBeNull();
  });

  it("names the profile that judges the files and its cutoff", () => {
    const a = {
      episodes: [ep, { ...ep, number: 2, upgrade_wanted: true }],
      quality: { profile_id: null, profile_name: "Default", monitored: false, cutoff: { source: "bd", resolution: 1080 }, arr_scored: false, upgrades_allowed: true },
    } as unknown as AnimeDetail;
    render(<QualityLine a={a} />);
    expect(screen.getByTestId("quality-line")).toHaveTextContent("Scored under Default (nothing monitors this anime, so the default profile) · cutoff Blu-ray 1080p · 2 episodes to upgrade");
  });
});
