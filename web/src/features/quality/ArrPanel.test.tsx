import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ArrSection, QualityProfile } from "../../api/types";
import { PROFILE_DEFAULT } from "../../test/fixtures";
import { toast } from "../../ui/Toast";
import { ArrFormats } from "./decision";
import { ArrPanel, profileSummary, typedDocument } from "./profiles";

const ARR: ArrSection = {
  source: { instance: "sonarr", kind: "sonarr", url: "http://sonarr.test:8989", profile_id: 7, profile_name: "Anime Remux", synced_at: "2026-11-30T00:00:00Z", hash: "abc" },
  upgrade_allowed: true,
  min_format_score: 100,
  cutoff_format_score: 32000,
  min_upgrade_format_score: 1,
  cutoff: 1001,
  qualities: [
    { id: 1, name: "SDTV", allowed: false, qualities: [{ id: 1, name: "SDTV", source: "television", resolution: 480 }] },
    { id: 1000, name: "WEB 1080p", allowed: true, qualities: [{ id: 15, name: "WEBRip-1080p", source: "webRip", resolution: 1080 }, { id: 3, name: "WEBDL-1080p", source: "web", resolution: 1080 }] },
    { id: 20, name: "Bluray-1080p Remux", allowed: true, qualities: [{ id: 20, name: "Bluray-1080p Remux", source: "blurayRaw", resolution: 1080 }] },
  ],
  formats: [
    { id: 1, name: "Anime LQ", score: -10000, specifications: [{}, {}, {}] },
    { id: 2, name: "Anime BD Tier 01", score: 1600, specifications: [{}] },
  ],
  skipped: [{ name: "Broken", score: 50, reason: "specification \"x\": the pattern does not compile" }],
};

const PROFILE: QualityProfile = {
  id: 3,
  name: "Anime Remux",
  schema_version: 1,
  document: { ...PROFILE_DEFAULT.document, arr: ARR },
  created_at: "2026-11-30T00:00:00Z",
  updated_at: "2026-11-30T00:00:00Z",
  arr_sync: { source_id: 1, source: "sonarr", arr_profile: "Anime Remux", last_success_at: "2026-11-30T00:00:00Z", last_attempt_at: "2026-11-30T00:00:00Z", last_error: "", state: "ok" },
};

function renderPanel(profile: QualityProfile) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <ArrPanel profile={profile} />
    </QueryClientProvider>,
  );
}

describe("ArrPanel", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    toast.clear();
  });

  it("says where the scoring comes from, with counts, the score limits and what was skipped", () => {
    renderPanel(PROFILE);
    const panel = within(screen.getByTestId("arr-panel"));
    expect(panel.getByText("Scoring from Sonarr: Anime Remux")).toBeInTheDocument();
    expect(panel.getByText("http://sonarr.test:8989")).toBeInTheDocument();
    expect(screen.getByTestId("arr-counts")).toHaveTextContent("2 with 4 conditions");
    expect(panel.getByText("minimum 100 · cutoff 32,000")).toBeInTheDocument();
    expect(panel.getByText("Bluray-1080p Remux › WEB 1080p (WEBRip-1080p, WEBDL-1080p)")).toBeInTheDocument();
    expect(within(screen.getByTestId("arr-skipped")).getByText("Broken")).toBeInTheDocument();
    expect(panel.getByText("ok")).toBeInTheDocument();
  });

  it("shows a failed sync and that the last good copy is in use", () => {
    renderPanel({ ...PROFILE, arr_sync: { ...PROFILE.arr_sync!, state: "failing", last_error: "sonarr: unavailable" } });
    expect(screen.getByRole("alert")).toHaveTextContent("sonarr: unavailable");
    expect(screen.getByRole("alert")).toHaveTextContent("last good one");
  });

  it("syncs now through the API", async () => {
    const calls: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn<typeof fetch>(async (input, init) => {
        calls.push(`${init?.method ?? "GET"} ${new URL(String(input), "http://kura.test").pathname}`);
        const body = { result: { stored: true, dry_run: false, summary: ["1 score changed"], diff: { changed: true, formats: 2 } }, profile: PROFILE };
        return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
      }),
    );
    const ok = vi.spyOn(toast, "ok");
    renderPanel(PROFILE);
    await userEvent.setup().click(screen.getByRole("button", { name: "Sync now" }));
    await waitFor(() => expect(calls).toContain("POST /api/v1/quality-profiles/3/sync-arr"));
    await waitFor(() => expect(ok).toHaveBeenCalledWith("Synced: the profile changed", "1 score changed"));
    ok.mockRestore();
  });

  it("keeps the Sonarr section out of the editor's document and summarises it", () => {
    expect(typedDocument(PROFILE.document).arr).toBeUndefined();
    expect(profileSummary(PROFILE.document)).toContain("scoring from Sonarr profile Anime Remux · 2 custom formats · 3 allowed qualities · minimum format score 100");
  });
});

describe("ArrFormats", () => {
  it("lists the matching custom formats with their scores", () => {
    render(
      <ArrFormats
        arr={{
          quality: "Bluray-1080p",
          quality_item: "Bluray-1080p",
          quality_rank: 9,
          quality_allowed: true,
          format_score: -9900,
          min_format_score: 100,
          cutoff_format_score: 32000,
          formats: [{ name: "Anime LQ", score: -10000 }, { name: "Anime Dual Audio", score: 100 }],
        }}
      />,
    );
    expect(screen.getByTestId("arr-format-score")).toHaveTextContent("Format score -9,900");
    const list = within(screen.getByRole("list", { name: "Matching custom formats" }));
    expect(list.getByText("Anime LQ -10,000")).toBeInTheDocument();
    expect(list.getByText("Anime Dual Audio +100")).toBeInTheDocument();
  });
});
