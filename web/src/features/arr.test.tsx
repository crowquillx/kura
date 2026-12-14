import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ArrSource, SonarrImportRow } from "../api/types";
import { type Call, refusal, renderWithQuery, stubApi } from "../test/server";
import { toast } from "../ui/Toast";
import { ArrSources } from "./arr";

const SOURCE: ArrSource = { id: 3, name: "sonarr", kind: "sonarr", base_url: "http://sonarr.test:8989", api_key_set: true, profile: "", linked_profiles: 1 };

const row = (extra: Partial<SonarrImportRow>): SonarrImportRow => ({
  key: "11:800002",
  series_id: 11,
  title: "Kura no Shiro",
  tvdb_id: 990001,
  series_type: "anime",
  monitored: true,
  monitored_seasons: [1, 2],
  aid: 800002,
  anime_title: "Kura no Shiro Zoku",
  seasons: [2],
  mode: "all",
  profile_id: 1,
  profile_name: "Anime Remux",
  status: "new",
  suggested: true,
  problems: [],
  ...extra,
});

const ROWS: SonarrImportRow[] = [
  row({ key: "11:800001", aid: 800001, anime_title: "Kura no Shiro", seasons: [1], status: "owned_elsewhere", suggested: false, reason: "the reference library holds it" }),
  row({}),
  row({ key: "12:800003", series_id: 12, title: "Nagai Tabi", tvdb_id: 990002, monitored: false, monitored_seasons: [], aid: 800003, anime_title: "Nagai Tabi", seasons: [1, 2], mode: "none", suggested: false }),
  row({ key: "13:0", series_id: 13, title: "Unknown Show", tvdb_id: 990099, aid: 0, anime_title: "", seasons: [], mode: "none", status: "unmapped", suggested: false, profile_id: 0, profile_name: "", reason: "no AniDB anime" }),
];

function server(opts: { previewRefusal?: boolean } = {}) {
  let applied = false;
  return stubApi((c: Call) => {
    if (c.path === "/arr-sources") return { status: 200, body: { items: [SOURCE], total: 1 } };
    if (c.path === "/quality-profiles") return { status: 200, body: { items: [{ id: 5, name: "Anime" }], total: 1 } };
    if (c.path === "/arr-sources/3/test") return { status: 200, body: { ok: true, app_name: "Sonarr", version: "4.0.0", profiles: ["Anime Remux"] } };
    if (c.path === "/arr-sources/3/import/preview") {
      if (opts.previewRefusal) return refusal(422, "invalid", "the instance has no tag", { import: "the instance has no tag \"nope\"" });
      const rows = applied ? ROWS.map((r) => (r.key === "11:800002" ? { ...r, status: "already_monitored" as const, suggested: false } : r)) : ROWS;
      return { status: 200, body: { source: "sonarr", series: 4, considered: 3, rows } };
    }
    if (c.path === "/arr-sources/3/import") {
      applied = true;
      return { status: 200, body: { source: "sonarr", created: 2, rows: [], outcomes: [], skipped: [] } };
    }
    return undefined;
  });
}

beforeEach(() => toast.clear());
afterEach(() => vi.unstubAllGlobals());

describe("ArrSources", () => {
  it("lists sources without a URL or a key, and tests one", async () => {
    const calls = server();
    const user = userEvent.setup();
    renderWithQuery(<ArrSources />);
    const src = await screen.findByTestId("arr-source-sonarr");
    expect(within(src).getByText("key set")).toBeInTheDocument();
    expect(document.body.textContent).not.toContain("sonarr.test");
    await user.click(within(src).getByRole("button", { name: "Test" }));
    expect(await within(src).findByTestId("arr-test-result")).toHaveTextContent("Sonarr 4.0.0 answers");
    expect(calls.some((c) => c.method === "POST" && c.path === "/arr-sources/3/test")).toBe(true);
  });

  it("previews an import, ticks the suggested rows, and applies only the ticked ones", async () => {
    const calls = server();
    const user = userEvent.setup();
    renderWithQuery(<ArrSources />);
    const form = await screen.findByRole("form", { name: "Sonarr import" });
    await user.selectOptions(within(form).getByLabelText("Mode"), "missing");
    await user.selectOptions(within(form).getByLabelText("Kura profile"), "5");
    await user.type(within(form).getByLabelText("Sonarr tag"), "anime");
    await user.click(within(form).getByRole("button", { name: "Preview" }));
    const table = await screen.findByTestId("import-table");
    const previewCall = calls.find((c) => c.path === "/arr-sources/3/import/preview");
    expect(previewCall?.body).toEqual({ filter: "anime", mode: "missing", tag: "anime", profile_id: 5 });
    expect(screen.getByTestId("import-summary")).toHaveTextContent("3 of 4 series considered · 4 rows · 1 ticked");

    const box = (key: string) => within(within(table).getByTestId(`import-row-${key}`)).getByRole("checkbox");
    expect(box("11:800002")).toBeChecked();
    expect(box("11:800001")).toBeDisabled();
    expect(box("13:0")).toBeDisabled();
    expect(box("12:800003")).not.toBeChecked();
    expect(within(table).getByTestId("import-row-11:800001")).toHaveTextContent("in a reference library");
    expect(within(table).getByTestId("import-row-13:0")).toHaveTextContent("unmapped");

    // An unmonitored series' anime can be ticked by hand; it is monitored with mode none.
    await user.click(box("12:800003"));
    await user.click(screen.getByRole("checkbox", { name: "Search each new monitor" }));
    await user.click(screen.getByRole("button", { name: "Apply 2 rows" }));
    await waitFor(() => expect(calls.some((c) => c.path === "/arr-sources/3/import")).toBe(true));
    const applyCall = calls.find((c) => c.path === "/arr-sources/3/import");
    expect(applyCall?.body).toEqual({ filter: "anime", mode: "missing", tag: "anime", profile_id: 5, keys: ["11:800002", "12:800003"], search: true });
    // The preview is read again: the applied row is no longer new.
    await waitFor(() => expect(within(screen.getByTestId("import-row-11:800002")).getByText("already monitored")).toBeInTheDocument());
    expect(screen.getByRole("button", { name: "Apply 0 rows" })).toBeDisabled();
  });

  it("shows why a preview was refused", async () => {
    server({ previewRefusal: true });
    const user = userEvent.setup();
    renderWithQuery(<ArrSources />);
    await user.click(await screen.findByRole("button", { name: "Preview" }));
    await waitFor(() => expect(document.body.textContent).toContain("The preview failed"));
    expect(screen.queryByTestId("import-table")).not.toBeInTheDocument();
  });
});

describe("ArrSourceForm", () => {
  it("adds a Sonarr instance from the web, with a write-only key and the server's field errors", async () => {
    const sources: ArrSource[] = [];
    let refuse = true;
    const calls = stubApi((c: Call) => {
      if (c.path === "/arr-sources" && c.method === "GET") return { status: 200, body: { items: sources, total: sources.length } };
      if (c.path === "/arr-sources" && c.method === "POST") {
        if (refuse) {
          refuse = false;
          return refusal(422, "validation_failed", "invalid", { name: "another Arr source has this name" });
        }
        const b = c.body as { name: string; base_url: string };
        const s: ArrSource = { id: 9, name: b.name, kind: "sonarr", base_url: b.base_url, api_key_set: true, profile: "Anime", linked_profiles: 0 };
        sources.push(s);
        return { status: 201, body: s };
      }
      if (c.path === "/quality-profiles") return { status: 200, body: { items: [], total: 0 } };
      return undefined;
    });
    const user = userEvent.setup();
    renderWithQuery(<ArrSources />);
    // With nothing registered the form is open at once.
    const form = await screen.findByRole("form", { name: "Add Sonarr instance" });
    await user.type(within(form).getByLabelText("Address"), "http://sonarr.test:8989");
    await user.type(within(form).getByLabelText("API key"), "the-key");
    expect(within(form).getByLabelText("API key")).toHaveAttribute("type", "password");
    await user.type(within(form).getByLabelText("Profile to sync (optional)"), "Anime");
    await user.click(within(form).getByRole("button", { name: "Add instance" }));
    expect(await within(form).findByText("another Arr source has this name")).toBeInTheDocument();

    await user.click(within(form).getByRole("button", { name: "Add instance" }));
    await screen.findByTestId("arr-source-sonarr");
    const posts = calls.filter((c) => c.method === "POST" && c.path === "/arr-sources");
    expect(posts[1]?.body).toEqual({ name: "sonarr", kind: "sonarr", base_url: "http://sonarr.test:8989", api_key: "the-key", profile: "Anime" });
    // Saved: the form closes, and the key is nowhere on the page.
    expect(screen.queryByRole("form", { name: "Add Sonarr instance" })).toBeNull();
    expect(document.body.innerHTML).not.toContain("the-key");
    expect(screen.getByRole("button", { name: "Add Sonarr instance" })).toBeInTheDocument();
  });
});
