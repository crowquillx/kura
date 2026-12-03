import { describe, expect, it } from "vitest";
import type { ImportPreviewFile } from "../api/types";
import { applyAnime, episodesOf, importFiles, initialChoice, numbersOf } from "./manualimport";

function row(over: Partial<ImportPreviewFile>): ImportPreviewFile {
  return {
    name: "a.mkv",
    link_path: null,
    content_path: "/mnt/a.mkv",
    root: "debrid",
    rel_path: "a.mkv",
    size: 1,
    asset_id: null,
    current: "",
    manual: false,
    status: "review",
    tier: "weak",
    tier_label: "",
    confidence: 0.4,
    reason: "positional_conflict",
    summary: "",
    proposed: null,
    candidates: [],
    parsed: { title: "Kura no Shiro", episodes: [3], kind: "" },
    ...over,
  };
}

describe("manual import choices", () => {
  it("starts from Kura's reading only when it would decide on its own", () => {
    expect(initialChoice(row({ status: "auto", proposed: [{ aid: 1, kind: "R", number: 2, label: "2" }] }))).toEqual({ kind: "proposed" });
    expect(initialChoice(row({ candidates: [{ refs: [{ aid: 1, kind: "R", number: 2 }], label: "2", via: [] }] }))).toEqual({ kind: "skip" });
  });

  it("reads episode numbers", () => {
    expect(numbersOf("1, 2 5")).toEqual([1, 2, 5]);
    expect(numbersOf("")).toBeNull();
    expect(numbersOf("0")).toBeNull();
    expect(numbersOf("1.5")).toBeNull();
  });

  it("turns choices into the request and names what is incomplete", () => {
    const rows = [
      row({ content_path: "/a", proposed: [{ aid: 1, kind: "R", number: 1, label: "1" }] }),
      row({ content_path: "/b", candidates: [{ refs: [{ aid: 2, kind: "S", number: 1 }], label: "S1", via: [] }] }),
      row({ content_path: "/c" }),
      row({ content_path: "/d" }),
    ];
    const { files, problems } = importFiles(rows, [
      { kind: "proposed" },
      { kind: "candidate", index: 0 },
      { kind: "enter", aid: "", episodeKind: "R", numbers: "1" },
      { kind: "skip" },
    ]);
    expect(files).toEqual([
      { content_path: "/a", episodes: [{ aid: 1, kind: "R", number: 1 }] },
      { content_path: "/b", episodes: [{ aid: 2, kind: "S", number: 1 }] },
    ]);
    expect(problems.get(2)).toMatch(/AniDB anime ID/);
    expect(episodesOf(rows[2]!, { kind: "enter", aid: "800001", episodeKind: "R", numbers: "x" })).toMatch(/episode numbers/);
  });

  it("applies one anime to the files left out, by their own numbers", () => {
    const rows = [row({ parsed: { title: "", episodes: [1, 2], kind: "" } }), row({ parsed: { title: "", episodes: [], kind: "" } }), row({ parsed: { title: "", episodes: [1], kind: "NCOP" } }), row({})];
    const out = applyAnime(rows, [{ kind: "skip" }, { kind: "skip" }, { kind: "skip" }, { kind: "proposed" }], "800001");
    expect(out).toEqual([{ kind: "enter", aid: "800001", episodeKind: "R", numbers: "1, 2" }, { kind: "skip" }, { kind: "skip" }, { kind: "proposed" }]);
  });
});
