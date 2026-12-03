import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ImportPreview, RootListing } from "../api/types";
import type { ImportSearch } from "../router";
import { renderRouted, stubApi } from "../test/server";
import { ImportView } from "./Import";

const ROOTS = {
  items: [
    { id: 2, name: "debrid", kind: "mount", path: "/mnt/debrid", media_path: "/media", managed: false, sentinel: "__all__", allow_same_device: false, last_scan_at: null, created_at: "" },
    { id: 3, name: "shelf", kind: "reference", path: "/shelf", media_path: "/shelf", managed: false, sentinel: "", allow_same_device: false, last_scan_at: null, created_at: "" },
  ],
  total: 2,
};

function listing(root: (typeof ROOTS.items)[number], path: string, items: RootListing["items"]): RootListing {
  return { root: { id: root.id, name: root.name, kind: root.kind as "mount", path: root.path }, path, parent: path === "" ? null : "", items, total: items.length, videos: items.filter((i) => i.video).length, truncated: false, importable: root.kind !== "reference" };
}

const FOLDER = "__all__/Shiro";
const PREVIEW: ImportPreview = {
  root: { id: 2, name: "debrid", kind: "mount", path: "/mnt/debrid" },
  path: FOLDER,
  total: 3,
  titles: { "800001": "Kura no Shiro" },
  files: [
    { name: "Shiro - 01.mkv", link_path: null, content_path: "/mnt/debrid/__all__/Shiro/Shiro - 01.mkv", root: "debrid", rel_path: "__all__/Shiro/Shiro - 01.mkv", size: 1000, asset_id: null, current: "", manual: false,
      status: "auto", tier: "inferred", tier_label: "Inferred", confidence: 0.9, reason: "", summary: "read from the name", proposed: [{ aid: 800001, kind: "R", number: 1, label: "1" }], candidates: [], parsed: { title: "Shiro", episodes: [1], kind: "" } },
    { name: "Shiro - 02.mkv", link_path: null, content_path: "/mnt/debrid/__all__/Shiro/Shiro - 02.mkv", root: "debrid", rel_path: "__all__/Shiro/Shiro - 02.mkv", size: 1000, asset_id: null, current: "", manual: false,
      status: "review", tier: "weak", tier_label: "Weak", confidence: 0.5, reason: "positional_conflict", summary: "two readings", proposed: null,
      candidates: [{ refs: [{ aid: 800001, kind: "R", number: 2 }], label: "2", via: ["name:x"] }, { refs: [{ aid: 800001, kind: "R", number: 14 }], label: "14", via: ["name:y"] }], parsed: { title: "Shiro", episodes: [2], kind: "" } },
    { name: "Shiro - NCOP.mkv", link_path: null, content_path: "/mnt/debrid/__all__/Shiro/Shiro - NCOP.mkv", root: "debrid", rel_path: "__all__/Shiro/Shiro - NCOP.mkv", size: 10, asset_id: null, current: "", manual: false,
      status: "review", tier: "weak", tier_label: "Weak", confidence: 0.1, reason: "no_episode", summary: "no episode number", proposed: null, candidates: [], parsed: { title: "Shiro", episodes: [], kind: "NCOP" } },
  ],
};

function Harness({ initial }: { initial: ImportSearch }) {
  const [search, setSearch] = useState(initial);
  return <ImportView search={search} onSearch={setSearch} />;
}

describe("ImportView", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("browses a folder, previews it, leaves an undecided file out and imports the rest", async () => {
    const user = userEvent.setup();
    const calls = stubApi((c) => {
      if (c.path === "/storage/roots") return { status: 200, body: ROOTS };
      if (c.path === "/storage/roots/2/browse" && (c.query.get("path") ?? "") === "")
        return { status: 200, body: listing(ROOTS.items[0]!, "", [{ name: "__all__", path: "__all__", type: "dir", video: false }]) };
      if (c.path === "/storage/roots/2/browse" && c.query.get("path") === "__all__")
        return { status: 200, body: listing(ROOTS.items[0]!, "__all__", [{ name: "Shiro", path: FOLDER, type: "dir", video: false }]) };
      if (c.path === "/storage/roots/2/browse" && c.query.get("path") === FOLDER)
        return { status: 200, body: listing(ROOTS.items[0]!, FOLDER, [{ name: "Shiro - 01.mkv", path: `${FOLDER}/Shiro - 01.mkv`, type: "file", video: true }, { name: "notes.txt", path: `${FOLDER}/notes.txt`, type: "file", video: false }]) };
      if (c.method === "POST" && c.path === "/storage/roots/2/import/preview") return { status: 200, body: PREVIEW };
      if (c.method === "POST" && c.path === "/storage/roots/2/import")
        return { status: 200, body: { root: PREVIEW.root, path: FOLDER, imported: [], created: 2, left_out: 1, publish_job_ids: [9] } };
      return undefined;
    });
    renderRouted(<Harness initial={{ root: 2 }} />);
    await user.click(await screen.findByRole("button", { name: "__all__" }));
    await user.click(await screen.findByRole("button", { name: "Shiro" }));
    const entries = await screen.findByRole("list", { name: "Folder entries" });
    expect(within(entries).getByText("notes.txt")).toBeInTheDocument();
    expect(within(entries).getAllByText("video")).toHaveLength(1);
    await user.click(screen.getByRole("button", { name: "Preview this folder" }));
    expect(calls.find((c) => c.path === "/storage/roots/2/import/preview")?.body).toEqual({ path: FOLDER });

    const rows = await screen.findAllByTestId("import-row");
    expect(rows).toHaveLength(3);
    // Kura's own reading is the start for the first file; the ambiguous ones are left out.
    expect(within(rows[0]!).getByLabelText("Import as")).toHaveValue("proposed");
    expect(within(rows[1]!).getByLabelText("Import as")).toHaveValue("skip");
    expect(screen.getByText(/1 to import, 2 left out/)).toBeInTheDocument();

    await user.selectOptions(within(rows[1]!).getByLabelText("Import as"), "Candidate: Kura no Shiro, episode 2");
    await user.selectOptions(within(rows[2]!).getByLabelText("Import as"), "Enter the episodes…");
    expect(within(rows[2]!).getByRole("alert")).toHaveTextContent("Enter the AniDB anime ID.");
    expect(screen.getByRole("button", { name: /Import 2 files/ })).toBeDisabled();
    await user.selectOptions(within(rows[2]!).getByLabelText("Import as"), "Leave out");

    await user.click(screen.getByRole("button", { name: "Import 2 files" }));
    await waitFor(() => expect(calls.some((c) => c.method === "POST" && c.path === "/storage/roots/2/import")).toBe(true));
    expect(calls.find((c) => c.path === "/storage/roots/2/import")?.body).toEqual({
      path: FOLDER,
      publish: true,
      files: [
        { content_path: PREVIEW.files[0]!.content_path, episodes: [{ aid: 800001, kind: "R", number: 1 }] },
        { content_path: PREVIEW.files[1]!.content_path, episodes: [{ aid: 800001, kind: "R", number: 2 }] },
      ],
    });
    expect(await screen.findByTestId("import-done")).toHaveTextContent("1 left out");
    expect(screen.getByTestId("import-done")).toHaveTextContent("A publish is queued");
  });

  it("lists a reference root without a preview", async () => {
    const calls = stubApi((c) => {
      if (c.path === "/storage/roots") return { status: 200, body: ROOTS };
      if (c.path === "/storage/roots/3/browse") return { status: 200, body: listing(ROOTS.items[1]!, "", [{ name: "Show [anidb-800001]", path: "Show [anidb-800001]", type: "dir", video: false }]) };
      return undefined;
    });
    renderRouted(<Harness initial={{ root: 3 }} />);
    expect(await screen.findByRole("button", { name: "Show [anidb-800001]" })).toBeInTheDocument();
    expect(screen.getByText(/A reference library is listed and nothing else/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Preview this folder" })).not.toBeInTheDocument();
    expect(calls.every((c) => c.method === "GET")).toBe(true);
  });
});
