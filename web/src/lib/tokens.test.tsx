import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { ParserToken } from "../api/types";
import { TokenText } from "../ui/TokenText";
import { tokenFamily, tokenSpans } from "./tokens";

const tok = (cls: string, text: string, start: number): ParserToken => ({ class: cls, text, start, end: start + new TextEncoder().encode(text).length, rule: "test" });

describe("tokenSpans", () => {
  const raw = "[Group] Show Name - 03 (1080p).mkv";
  const tokens = [tok("release_group", "Group", 1), tok("title", "Show Name", 8), tok("episode", "03", 20), tok("resolution", "1080p", 24), tok("container", "mkv", 31)];

  it("covers the whole name, alternating plain runs and tokens", () => {
    const spans = tokenSpans(raw, tokens);
    expect(spans.map((s) => s.text).join("")).toBe(raw);
    expect(spans.filter((s) => s.token).map((s) => [s.token?.class, s.text])).toEqual([
      ["release_group", "Group"],
      ["title", "Show Name"],
      ["episode", "03"],
      ["resolution", "1080p"],
      ["container", "mkv"],
    ]);
    expect(spans[0]).toEqual({ text: "[", token: null });
  });

  it("reads offsets as UTF-8 bytes, as the Go parser reports them", () => {
    const name = "[サブ] 進撃の巨人 - 05.mkv";
    const bytes = new TextEncoder().encode(name);
    const at = (s: string) => bytes.indexOf(new TextEncoder().encode(s)[0] as number, 0) >= 0 ? new TextEncoder().encode(name.slice(0, name.indexOf(s))).length : -1;
    const list = [tok("release_group", "サブ", at("サブ")), tok("title_native", "進撃の巨人", at("進撃の巨人")), tok("episode", "05", at("05"))];
    const spans = tokenSpans(name, list);
    expect(spans.map((s) => s.text).join("")).toBe(name);
    expect(spans.filter((s) => s.token).map((s) => s.text)).toEqual(["サブ", "進撃の巨人", "05"]);
  });

  it("falls back to UTF-16 indices, then to plain text, rather than highlight wrongly", () => {
    const name = "é Show 07";
    const units: ParserToken[] = [{ class: "title", text: "Show", start: 2, end: 6, rule: "t" }];
    expect(tokenSpans(name, units).find((s) => s.token)?.text).toBe("Show");
    const wrong: ParserToken[] = [{ class: "title", text: "Show", start: 4, end: 8, rule: "t" }];
    expect(tokenSpans(name, wrong)).toEqual([{ text: name, token: null }]);
  });

  it("ignores overlapping and malformed tokens, and handles no tokens", () => {
    const spans = tokenSpans("Show 01", [tok("title", "Show", 0), { class: "unknown", text: "ho", start: 1, end: 3, rule: "x" }, { class: "x", text: "", start: 5, end: 5, rule: "x" }]);
    expect(spans).toEqual([
      { text: "Show", token: expect.objectContaining({ class: "title" }) as ParserToken },
      { text: " 01", token: null },
    ]);
    expect(tokenSpans("plain", null)).toEqual([{ text: "plain", token: null }]);
    expect(tokenSpans("", [])).toEqual([]);
  });

  it("groups classes into colour families", () => {
    expect(tokenFamily("episode_range")).toBe("episode");
    expect(tokenFamily("release_group")).toBe("group");
    expect(tokenFamily("never_heard_of")).toBe("other");
  });
});

describe("TokenText", () => {
  it("marks each token with its class and family", () => {
    render(<TokenText raw="[Group] Show - 03" tokens={[tok("release_group", "Group", 1), tok("title", "Show", 8), tok("episode", "03", 15)]} />);
    const ep = screen.getByText("03");
    expect(ep).toHaveClass("tok");
    expect(ep).toHaveAttribute("data-class", "episode");
    expect(ep).toHaveAttribute("data-family", "episode");
    expect(screen.getByText("Group")).toHaveAttribute("data-family", "group");
    expect(screen.getByTestId("token-text")).toHaveTextContent("[Group] Show - 03");
  });
});
