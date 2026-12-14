import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Explanation } from "../../api/types";
import { EXPLANATION } from "../../test/fixtures";
import { attrText, ruleText } from "./decision";
import { ExplainPanel, ExplanationView } from "./ExplainPanel";

const TITLE = "[SubsPlease] Sousou no Frieren - 03 (1080p) [8C5B2A1F].mkv";

function row(name: string): HTMLElement {
  const tr = screen.getByTestId("attr-table").querySelector<HTMLElement>(`tr[data-attr="${name}"]`);
  if (!tr) throw new Error(`no attribute row ${name}`);
  return tr;
}

describe("ExplanationView", () => {
  it("shows every attribute with its provenance badge", () => {
    render(<ExplanationView result={EXPLANATION} />);
    expect(within(row("group")).getByText("SubsPlease")).toBeInTheDocument();
    expect(row("group")).toHaveAttribute("data-provenance", "parsed");
    expect(within(row("group")).getByText("parsed")).toBeInTheDocument();
    expect(within(row("resolution")).getByText("1080")).toBeInTheDocument();
    // Japanese audio is a rule's guess, and is labelled as one.
    expect(within(row("audio_languages")).getByText("ja")).toBeInTheDocument();
    expect(within(row("audio_languages")).getByText("inferred")).toBeInTheDocument();
    expect(within(row("audio_languages")).getByText(/the name states no audio language/)).toBeInTheDocument();
    // What the name does not state is "unknown", never a zero or a "no".
    expect(row("source")).toHaveAttribute("data-provenance", "unknown");
    expect(within(row("source")).getAllByText("unknown")).toHaveLength(2);
    expect(within(row("dual_audio")).queryByText("no")).not.toBeInTheDocument();
    expect(within(row("bit_depth")).queryByText("0")).not.toBeInTheDocument();
    expect(screen.getByTestId("attr-table").querySelectorAll("tbody tr")).toHaveLength(Object.keys(EXPLANATION.attrs).length);
    expect(screen.getByText("source tier unknown")).toBeInTheDocument();
  });

  it("breaks the score down contribution by contribution", () => {
    render(<ExplanationView result={EXPLANATION} />);
    expect(screen.getByText("accepted")).toBeInTheDocument();
    expect(screen.getByText("below the cutoff")).toBeInTheDocument();
    const table = screen.getByTestId("score-breakdown");
    const rows = [...table.querySelectorAll<HTMLElement>("tr[data-rule]")];
    expect(rows.map((r) => r.dataset.rule)).toEqual(EXPLANATION.decision.contributions?.map((c) => c.rule));
    const preferred = table.querySelector<HTMLElement>('tr[data-rule="resolution_preferred"]') as HTMLElement;
    expect(within(preferred).getByText("+100,000")).toBeInTheDocument();
    expect(within(preferred).getByText("parsed")).toBeInTheDocument();
    const audio = table.querySelector<HTMLElement>('tr[data-rule="audio_languages"]') as HTMLElement;
    expect(within(audio).getByText("+500")).toBeInTheDocument();
    expect(within(audio).getByText(/scored at half/)).toBeInTheDocument();
    expect(within(audio).getByText("inferred")).toBeInTheDocument();
    expect(screen.getByTestId("score-total")).toHaveTextContent("100,500");
    const sum = (EXPLANATION.decision.contributions ?? []).reduce((n, c) => n + c.points, 0);
    expect(sum).toBe(EXPLANATION.decision.score);
  });

  it("lists rejections in words with their codes on focus, the attribute and its provenance", () => {
    const rejected: Explanation = {
      ...EXPLANATION,
      decision: {
        ...EXPLANATION.decision,
        accepted: false,
        rejections: [
          { code: "unconfirmed_subtitle_format", detail: "ASS subtitles are required and the release does not say", attr: "subtitle_format", provenance: "" },
          { code: "size_too_small", detail: "12 MiB per episode is below 30" },
        ],
      },
    };
    render(<ExplanationView result={rejected} />);
    expect(screen.getByText("rejected")).toBeInTheDocument();
    const list = within(screen.getByTestId("rejections"));
    expect(list.getByRole("button", { name: "Subtitle format not confirmed" })).toHaveAccessibleDescription(/unconfirmed_subtitle_format/);
    expect(list.getByText("ASS subtitles are required and the release does not say")).toBeInTheDocument();
    expect(list.getByText("unknown")).toBeInTheDocument();
    expect(list.getByRole("button", { name: "Too small" })).toHaveAccessibleDescription(/size_too_small/);
    // A rejected release still has its score.
    expect(screen.getByTestId("score-total")).toHaveTextContent("100,500");
  });
});

describe("attrText and ruleText", () => {
  it("treats a value without provenance as unknown", () => {
    expect(attrText({ value: false, provenance: "" })).toBeNull();
    expect(attrText({ value: 0, provenance: "" })).toBeNull();
    expect(attrText({ value: true, provenance: "parsed" })).toBe("yes");
    expect(attrText({ value: ["ja", "en"], provenance: "declared" })).toBe("ja, en");
    expect(attrText(undefined)).toBeNull();
  });
  it("splits a rule's parameters from its name", () => {
    expect(ruleText("group_tier:bd:1")).toBe("Group tier · bd · 1");
    expect(ruleText("resolution_preferred")).toBe("Resolution preferred");
  });
});

describe("ExplainPanel", () => {
  afterEach(() => vi.unstubAllGlobals());

  function mount() {
    const calls: { path: string; body: unknown }[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn<typeof fetch>(async (input, init) => {
        calls.push({ path: new URL(String(input), "http://kura.test").pathname, body: JSON.parse(String(init?.body)) });
        return new Response(JSON.stringify(EXPLANATION), { status: 200, headers: { "Content-Type": "application/json" } });
      }),
    );
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ExplainPanel profileId={3} unsaved />
      </QueryClientProvider>,
    );
    return calls;
  }

  it("sends the pasted title and the size in bytes to the profile's explain route", async () => {
    const user = userEvent.setup();
    const calls = mount();
    expect(screen.getByRole("button", { name: "Explain" })).toBeDisabled();
    await user.click(screen.getByLabelText("Release title"));
    await user.paste(TITLE);
    await user.type(screen.getByLabelText("Size"), "1.5");
    await user.selectOptions(screen.getByLabelText("Size unit"), "GiB");
    await user.click(screen.getByRole("button", { name: "Explain" }));
    await waitFor(() => expect(screen.getByTestId("explanation")).toBeInTheDocument());
    expect(calls).toEqual([{ path: "/api/v1/quality-profiles/3/explain", body: { title: TITLE, size: 1610612736 } }]);
    expect(screen.getByTestId("attr-table")).toBeInTheDocument();
    expect(screen.getByTestId("score-breakdown")).toBeInTheDocument();
    expect(screen.getByText(/uses the saved version/)).toBeInTheDocument();
  });

  it("leaves the size out when none is given, and sends a SeaDex pick", async () => {
    const user = userEvent.setup();
    const calls = mount();
    await user.type(screen.getByLabelText("Release title"), "Show - 01{Enter}");
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0]?.body).toEqual({ title: "Show - 01" });
    await user.selectOptions(screen.getByLabelText("SeaDex pick"), "best");
    await user.type(screen.getByLabelText("Episodes"), "12");
    await user.click(screen.getByRole("button", { name: "Explain" }));
    await waitFor(() => expect(calls).toHaveLength(2));
    expect(calls[1]?.body).toEqual({ title: "Show - 01", episodes: 12, seadex: "best" });
  });
});
