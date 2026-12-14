import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AnimeRelated, MetadataStatus } from "../api/types";
import { refusal, renderWithQuery, stubApi } from "../test/server";
import { toast } from "../ui/Toast";
import { FranchiseOverride, MetadataStatusCard, TMDBSettingsCard } from "./metadata";

const STATUS: MetadataStatus = {
  anilist_enabled: true,
  anizip_enabled: true,
  images_enabled: true,
  episode_thumbnails_enabled: true,
  library_anime: 87,
  with_metadata: 80,
  due: 7,
  anilist_records: 80,
  anizip_replies: 79,
  images: { ok: 300, pending: 2 },
};

const DERIVED: AnimeRelated = { aid: 4880, franchise_id: 239, franchise_members: [239, 4880], franchise_override: false, franchise_relations: ["sequel", "prequel"], related: [] };

beforeEach(() => toast.clear());
afterEach(() => vi.unstubAllGlobals());

describe("library-wide refresh", () => {
  it("queues the whole library with one call and shows what the server queued", async () => {
    const calls = stubApi((c) => (c.method === "POST" && c.path === "/metadata/refresh" ? { status: 202, body: { anime: 87, job_ids: [41, 42, 43], created: 2, sources: ["anilist", "ani.zip"], anidb_job_id: 44 } } : undefined));
    const user = userEvent.setup();
    renderWithQuery(<MetadataStatusCard status={STATUS} />);
    await user.click(screen.getByTestId("metadata-refresh-all"));
    const queued = await screen.findByTestId("metadata-refresh-queued");
    expect(queued).toHaveTextContent("87 anime in 3 jobs queued (1 already queued before).");
    expect(queued).toHaveTextContent("Sources asked: AniList, ani.zip.");
    expect(queued).toHaveTextContent("The AniDB backfill is job 44");
    expect(queued).toHaveTextContent("Jobs 41, 42, 43");
    // One request, and none per anime.
    expect(calls).toEqual([{ method: "POST", path: "/metadata/refresh", body: {} }]);
  });

  it("says that no source can be asked when the server refuses", async () => {
    const calls = stubApi(() => refusal(409, "anidb_not_configured", "no metadata source can be asked"));
    const user = userEvent.setup();
    renderWithQuery(<MetadataStatusCard status={{ ...STATUS, anilist_enabled: false, anizip_enabled: false }} />);
    await user.click(screen.getByTestId("metadata-refresh-all"));
    expect(await screen.findByTestId("metadata-refresh-refused")).toHaveTextContent("No metadata source can be asked");
    expect(screen.queryByTestId("metadata-refresh-queued")).not.toBeInTheDocument();
    expect(calls).toHaveLength(1);
  });
});

describe("FranchiseOverride", () => {
  it("shows the derived franchise, and states what an override does and does not change", () => {
    stubApi(() => undefined);
    renderWithQuery(<FranchiseOverride animeId={3} aid={4880} related={DERIVED} />);
    const box = screen.getByTestId("franchise-override");
    expect(within(box).getByTestId("franchise-override-state")).toHaveTextContent("Franchise AniDB 239 is derived from the relations; no override is set.");
    expect(box).toHaveTextContent("matters only until it is placed in a show");
    expect(box).toHaveTextContent("never moves a season that is already stored or published");
    // Nothing to remove while nothing is set.
    expect(within(box).queryByRole("button", { name: "Remove override" })).not.toBeInTheDocument();
  });

  it("joins another franchise by AniDB ID, or makes the anime a franchise of its own", async () => {
    const calls = stubApi((c) => (c.method === "PUT" ? { status: 200, body: { aid: 4880, franchise_id: (c.body as { franchise_id: number }).franchise_id, franchise_members: [4880], franchise_override: true } } : undefined));
    const user = userEvent.setup();
    renderWithQuery(<FranchiseOverride animeId={3} aid={4880} related={DERIVED} />);
    await user.click(screen.getByRole("button", { name: "Set franchise…" }));
    const join = screen.getByRole("button", { name: "Join franchise" });
    expect(join).toBeDisabled();
    await user.type(screen.getByLabelText("Franchise to join"), "2369");
    await user.click(join);
    await waitFor(() => expect(calls.filter((c) => c.method === "PUT")).toHaveLength(1));
    expect(calls.find((c) => c.method === "PUT")).toEqual({ method: "PUT", path: "/anime/3/franchise", body: { franchise_id: 2369 } });
    expect(await screen.findByText("Franchise set by hand")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Set franchise…" }));
    await user.click(screen.getByRole("button", { name: "Own franchise" }));
    await waitFor(() => expect(calls.filter((c) => c.method === "PUT")).toHaveLength(2));
    // Its own AniDB ID is the franchise of an anime that stands alone.
    expect(calls.filter((c) => c.method === "PUT")[1]?.body).toEqual({ franchise_id: 4880 });
  });

  it("shows the server's refusal at the field", async () => {
    stubApi(() => refusal(422, "validation_failed", "invalid", { franchise_id: "must be a positive AniDB anime ID" }));
    const user = userEvent.setup();
    renderWithQuery(<FranchiseOverride animeId={3} aid={4880} related={DERIVED} />);
    await user.click(screen.getByRole("button", { name: "Set franchise…" }));
    await user.type(screen.getByLabelText("Franchise to join"), "999999999");
    await user.click(screen.getByRole("button", { name: "Join franchise" }));
    expect(await screen.findByText("must be a positive AniDB anime ID")).toBeInTheDocument();
  });

  it("says when a person set the franchise, and removes the override with DELETE", async () => {
    const calls = stubApi((c) => (c.method === "DELETE" ? { status: 204 } : undefined));
    const user = userEvent.setup();
    renderWithQuery(<FranchiseOverride animeId={3} aid={4880} related={{ ...DERIVED, franchise_id: 2369, franchise_override: true }} />);
    expect(screen.getByTestId("franchise-override")).toHaveAttribute("data-overridden", "true");
    expect(screen.getByTestId("franchise-override-state")).toHaveTextContent("A person put this anime into franchise AniDB 2369.");
    await user.click(screen.getByRole("button", { name: "Remove override" }));
    expect(await screen.findByText("Franchise override removed")).toBeInTheDocument();
    expect(calls.filter((c) => c.method === "DELETE")).toEqual([{ method: "DELETE", path: "/anime/3/franchise", body: undefined }]);
  });
});

describe("TMDBSettingsCard", () => {
  it("sends a new key, never shows a stored one, and clears it on request", async () => {
    let stored = false;
    const calls = stubApi((c) => {
      if (c.path !== "/settings/tmdb") return undefined;
      if (c.method === "PUT") {
        const body = c.body as { api_key?: string; clear_api_key?: boolean };
        stored = body.clear_api_key ? false : stored || Boolean(body.api_key);
      }
      return { status: 200, body: { enabled: true, api_key_set: stored } };
    });
    const user = userEvent.setup();
    renderWithQuery(<TMDBSettingsCard />);
    expect(await screen.findByText("No key is stored: TMDB is not asked.")).toBeInTheDocument();
    expect(screen.getByTestId("tmdb-settings")).toHaveTextContent("not endorsed or certified by TMDB");
    await user.type(screen.getByTestId("tmdb-key"), " abc123 ");
    await user.click(screen.getByTestId("tmdb-save"));
    expect(await screen.findByText("A key is stored. Leave empty to keep it.")).toBeInTheDocument();
    expect(screen.getByTestId("tmdb-key")).toHaveValue("");
    // Saving with the field empty keeps the stored key: no api_key is sent.
    await user.click(screen.getByTestId("tmdb-save"));
    await user.click(await screen.findByTestId("tmdb-clear-key"));
    expect(await screen.findByText("No key is stored: TMDB is not asked.")).toBeInTheDocument();
    const puts = calls.filter((c) => c.method === "PUT").map((c) => c.body);
    expect(puts).toEqual([{ enabled: true, api_key: "abc123" }, { enabled: true }, { enabled: true, clear_api_key: true }]);
  });
});
