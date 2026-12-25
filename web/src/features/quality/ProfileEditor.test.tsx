import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ProfileDocument, QualityProfile } from "../../api/types";
import { PROFILE_DEFAULT } from "../../test/fixtures";
import { type Answer, renderWithQuery, stubApi } from "../../test/server";
import { toast } from "../../ui/Toast";
import { documentErrors, move, normalizeDocument } from "./logic";
import { ProfileEditor } from "./ProfileEditor";
import { ProfileForm } from "./profiles";

const DOC = normalizeDocument(PROFILE_DEFAULT.document);

function Harness({ errors = {}, onDoc }: { errors?: Record<string, string>; onDoc?: (d: ProfileDocument) => void }) {
  const [doc, setDoc] = useState(DOC);
  return (
    <ProfileEditor
      value={doc}
      errors={errors}
      sourceTiers={PROFILE_DEFAULT.source_tiers}
      onChange={(d) => {
        setDoc(d);
        onDoc?.(d);
      }}
    />
  );
}

function tierNames(): string[] {
  return within(screen.getByTestId("source-tiers"))
    .getAllByRole("listitem")
    .map((li) => li.querySelector("code")?.textContent ?? "");
}

describe("move", () => {
  it("moves one item and leaves the list alone for a move that goes nowhere", () => {
    expect(move(["a", "b", "c"], 2, 0)).toEqual(["c", "a", "b"]);
    expect(move(["a", "b", "c"], 0, 1)).toEqual(["b", "a", "c"]);
    const list = ["a", "b"];
    expect(move(list, 0, -1)).toBe(list);
    expect(move(list, 1, 2)).toBe(list);
  });
});

describe("documentErrors", () => {
  it("drops the document prefix the API puts before every path", () => {
    expect(documentErrors({ "document.resolution.preferred": "outside the bounds", "document.sources[1]": "listed twice", name: "taken" })).toEqual({
      "resolution.preferred": "outside the bounds",
      "sources[1]": "listed twice",
      name: "taken",
    });
  });
});

describe("ProfileEditor", () => {
  it("lists the source tiers in the profile's order, best first", () => {
    render(<Harness />);
    expect(tierNames()).toEqual(["bd_remux", "bd", "web_dl", "webrip", "dvd", "tv"]);
    expect(screen.getByRole("button", { name: "Move Blu-ray remux up" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Move TV down" })).toBeDisabled();
  });

  it("reorders a tier with its buttons, keeps focus on it and announces the new position", async () => {
    const user = userEvent.setup();
    const onDoc = vi.fn();
    render(<Harness onDoc={onDoc} />);
    await user.click(screen.getByRole("button", { name: "Move WEB-DL up" }));
    expect(tierNames()).toEqual(["bd_remux", "web_dl", "bd", "webrip", "dvd", "tv"]);
    expect(onDoc).toHaveBeenLastCalledWith(expect.objectContaining({ sources: ["bd_remux", "web_dl", "bd", "webrip", "dvd", "tv"] }));
    expect(screen.getByRole("button", { name: "Move WEB-DL up" })).toHaveFocus();
    expect(screen.getByText("WEB-DL moved to position 2 of 6")).toBeInTheDocument();
    // Enter on the focused button moves it again: the keyboard path needs nothing else.
    await user.keyboard("{Enter}");
    expect(tierNames()[0]).toBe("web_dl");
    // At the top "up" is disabled, so focus goes to the tier's other move button.
    expect(screen.getByRole("button", { name: "Move WEB-DL down" })).toHaveFocus();
  });

  it("reorders with Alt and an arrow key while a tier has focus", async () => {
    const user = userEvent.setup();
    render(<Harness />);
    screen.getByRole("button", { name: "Move Blu-ray up" }).focus();
    await user.keyboard("{Alt>}{ArrowDown}{/Alt}");
    expect(tierNames()).toEqual(["bd_remux", "web_dl", "bd", "webrip", "dvd", "tv"]);
    await user.keyboard("{Alt>}{ArrowDown}{/Alt}");
    expect(tierNames()).toEqual(["bd_remux", "web_dl", "webrip", "bd", "dvd", "tv"]);
    await user.keyboard("{Alt>}{ArrowUp}{/Alt}");
    expect(tierNames()).toEqual(["bd_remux", "web_dl", "bd", "webrip", "dvd", "tv"]);
    // An arrow without Alt is left to the browser.
    await user.keyboard("{ArrowDown}");
    expect(tierNames()[2]).toBe("bd");
  });

  it("removes a tier and offers it again, and narrows the cutoff choices to the listed tiers", async () => {
    const user = userEvent.setup();
    render(<Harness />);
    expect(screen.getByLabelText("Add a tier at the bottom")).toHaveTextContent("Other");
    await user.click(screen.getByRole("button", { name: "Remove TV" }));
    expect(tierNames()).toEqual(["bd_remux", "bd", "web_dl", "webrip", "dvd"]);
    expect(within(screen.getByLabelText("Cutoff source")).queryByRole("option", { name: "TV" })).not.toBeInTheDocument();
    await user.selectOptions(screen.getByLabelText("Add a tier at the bottom"), "tv");
    expect(tierNames()).toEqual(["bd_remux", "bd", "web_dl", "webrip", "dvd", "tv"]);
  });

  it("reorders group tiers per source class", async () => {
    const user = userEvent.setup();
    const onDoc = vi.fn();
    render(<Harness onDoc={onDoc} />);
    const web = within(screen.getByTestId("group-tiers-web"));
    await user.click(web.getByRole("button", { name: "Move tier 2 up" }));
    const tiers = (onDoc.mock.lastCall?.[0] as ProfileDocument).groups.tiers?.web ?? [];
    expect(tiers[0]).toContain("SubsPlease");
    expect(tiers[1]).toContain("MTBB");
  });

  it("edits strict toggles, the dual-audio preference, SeaDex, the cutoff, size bounds and the uncached policy", async () => {
    const user = userEvent.setup();
    const onDoc = vi.fn();
    render(<Harness onDoc={onDoc} />);
    await user.click(screen.getByLabelText("Strict audio language"));
    await user.click(screen.getByLabelText("Strict subtitle language"));
    await user.selectOptions(screen.getByLabelText("Dual audio"), "required");
    await user.selectOptions(screen.getByLabelText("SeaDex mode"), "require");
    await user.selectOptions(screen.getByLabelText("Uncached releases"), "fallback");
    await user.selectOptions(screen.getByLabelText("Cutoff source"), "web_dl");
    await user.clear(screen.getByLabelText("Maximum per episode"));
    await user.type(screen.getByLabelText("Maximum per episode"), "4000");
    await user.type(screen.getByLabelText("Required audio languages"), "en{Enter}");
    const d = onDoc.mock.lastCall?.[0] as ProfileDocument;
    expect(d.audio).toMatchObject({ strict: true, dual_audio: "required", required_languages: ["ja", "en"] });
    expect(d.subtitles.strict).toBe(true);
    expect(d.seadex).toBe("require");
    expect(d.uncached).toBe("fallback");
    expect(d.cutoff.source).toBe("web_dl");
    expect(d.size.max_mb_per_episode).toBe(4000);
    expect(screen.getByText(/every other release is rejected/)).toBeInTheDocument();
  });

  it("shows the server's problems beside the fields they name", () => {
    render(<Harness errors={{ "resolution.preferred": "outside the bounds", "sources[1]": "listed twice", "cutoff.source": "must be one of the profile's sources", size: "a minimum is above its maximum", "groups.tiers.bd": "at most 9 tiers" }} />);
    const preferred = screen.getByLabelText("Preferred");
    expect(preferred).toHaveAttribute("aria-invalid", "true");
    expect(preferred).toHaveAccessibleDescription("outside the bounds");
    expect(screen.getByLabelText("Cutoff source")).toHaveAccessibleDescription("must be one of the profile's sources");
    const second = within(screen.getByTestId("source-tiers")).getAllByRole("listitem")[1] as HTMLElement;
    expect(within(second).getByRole("alert")).toHaveTextContent("listed twice");
    expect(screen.getByText("a minimum is above its maximum")).toBeInTheDocument();
    expect(within(screen.getByTestId("group-tiers-bd")).getByText("at most 9 tiers")).toBeInTheDocument();
  });
});

describe("ProfileForm", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    toast.clear();
  });

  /** A stand-in for POST /quality-profiles/validate with the server's own resolution rule. */
  function server() {
    const bodies: { path: string; body: { name?: string; document: ProfileDocument } }[] = [];
    const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
    vi.stubGlobal(
      "fetch",
      vi.fn<typeof fetch>(async (input, init) => {
        const path = new URL(String(input), "http://kura.test").pathname.replace("/api/v1", "");
        const body = JSON.parse(String(init?.body)) as { name?: string; document: ProfileDocument };
        bodies.push({ path, body });
        const r = body.document.resolution;
        const fields: Record<string, string> = r.max !== 0 && r.min > r.max ? { "document.resolution": "min is above max" } : {};
        if (path === "/quality-profiles/validate") return json(200, Object.keys(fields).length > 0 ? { valid: false, fields } : { valid: true, fields: {}, document: body.document });
        if (path === "/quality-profiles") {
          if (Object.keys(fields).length > 0) return json(422, { error: { code: "validation_failed", message: "invalid", details: { fields } } });
          return json(201, { id: 7, name: body.name, schema_version: 1, document: body.document, created_at: "2026-11-30T00:00:00Z", updated_at: "2026-11-30T00:00:00Z" });
        }
        return json(404, { error: { code: "not_found", message: path } });
      }),
    );
    return bodies;
  }

  function renderForm(onSaved = vi.fn()) {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={client}>
        <ProfileForm initial={PROFILE_DEFAULT.document} sourceTiers={PROFILE_DEFAULT.source_tiers} view="rules" onView={() => undefined} onSaved={onSaved} onDeleted={() => undefined} onBack={() => undefined} />
      </QueryClientProvider>,
    );
    return onSaved;
  }

  it("asks the server to validate after a change, shows its problems inline and refuses to save", async () => {
    const user = userEvent.setup();
    const bodies = server();
    renderForm();
    await waitFor(() => expect(screen.getByTestId("profile-validity")).toHaveAttribute("data-valid", "true"));
    expect(screen.getByText("The server accepts this document.")).toBeInTheDocument();
    await user.type(screen.getByLabelText("Profile name"), "Strict BD");

    await user.clear(screen.getByLabelText("Minimum"));
    await user.type(screen.getByLabelText("Minimum"), "2160");
    await waitFor(() => expect(screen.getByTestId("profile-validity")).toHaveAttribute("data-valid", "false"));
    const problems = within(screen.getByTestId("profile-problems"));
    expect(problems.getByText("resolution")).toBeInTheDocument();
    expect(problems.getByText("min is above max")).toBeInTheDocument();
    // The same problem is shown in the section it belongs to.
    expect(screen.getAllByText("min is above max")).toHaveLength(2);
    expect(screen.getByRole("button", { name: "Create profile" })).toBeDisabled();
    expect(bodies.at(-1)?.path).toBe("/quality-profiles/validate");
    expect(bodies.at(-1)?.body.document.resolution.min).toBe(2160);

    await user.clear(screen.getByLabelText("Minimum"));
    await user.type(screen.getByLabelText("Minimum"), "720");
    await waitFor(() => expect(screen.getByTestId("profile-validity")).toHaveAttribute("data-valid", "true"));
    expect(screen.queryByTestId("profile-problems")).not.toBeInTheDocument();
  });

  it("creates the profile from the edited document", async () => {
    const user = userEvent.setup();
    const bodies = server();
    const onSaved = renderForm();
    await user.type(screen.getByLabelText("Profile name"), "Web first");
    await user.click(screen.getByRole("button", { name: "Move WEB-DL up" }));
    await waitFor(() => expect(screen.getByTestId("profile-validity")).toHaveAttribute("data-valid", "true"));
    await user.click(screen.getByRole("button", { name: "Create profile" }));
    await waitFor(() => expect(onSaved).toHaveBeenCalled());
    const sent = bodies.find((b) => b.path === "/quality-profiles");
    expect(sent?.body.name).toBe("Web first");
    expect(sent?.body.document.sources.slice(0, 3)).toEqual(["bd_remux", "web_dl", "bd"]);
    expect(onSaved.mock.lastCall?.[0]).toMatchObject({ id: 7, name: "Web first" });
  });

  it("keeps what is edited while a save runs, as an unsaved change", async () => {
    const user = userEvent.setup();
    const profile = { id: 7, name: "Web first", schema_version: 1, document: PROFILE_DEFAULT.document, created_at: "2026-11-30T00:00:00Z", updated_at: "2026-11-30T00:00:00Z" } as QualityProfile;
    let answer: (a: Answer) => void = () => undefined;
    stubApi((c) => (c.method === "PUT" ? new Promise<Answer>((r) => (answer = r)) : c.path === "/quality-profiles/validate" ? { status: 200, body: { valid: true, fields: {} } } : undefined));
    renderWithQuery(<ProfileForm profile={profile} initial={profile.document} sourceTiers={PROFILE_DEFAULT.source_tiers} view="rules" onView={() => undefined} onSaved={() => undefined} onDeleted={() => undefined} onBack={() => undefined} />);
    await user.click(screen.getByRole("button", { name: "Move WEB-DL up" }));
    const sent = tierNames();
    await user.click(screen.getByRole("button", { name: "Save profile" }));
    await user.click(screen.getByRole("button", { name: "Move WEB-DL up" }));
    const edited = tierNames();
    expect(edited).not.toEqual(sent);
    answer({ status: 200, body: profile });
    expect(await screen.findByText("Profile saved")).toBeInTheDocument();
    expect(tierNames()).toEqual(edited);
    expect(screen.getByText("unsaved changes")).toBeInTheDocument();
  });
});
