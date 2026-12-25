import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { MappingOverride, Segment } from "../api/types";
import { createAppRouter } from "../router";
import { renderWithQuery, stubApi } from "../test/server";
import { OverrideForm } from "./Mapping";

const SEGMENT: Segment = {
  aid: 239,
  kind: "R",
  src_start: 1,
  src_end: 3,
  provider: "tvdb",
  obj_kind: "series",
  external_id: "78857",
  ordering: "aired",
  season: 2,
  has_season: true,
  tgt_start: 5,
  tgt_end: 16,
  src_per_step: 1,
  tgt_per_step: 4,
  state: "default",
  provider_episode_ids: ["11", "12"],
  source: "override",
  note: "one covers four",
};
const OVERRIDE: MappingOverride = { id: 7, action: "replace", aid: 239, kind: "R", src_start: 1, src_end: 3, provider: "tvdb", segments: [SEGMENT], reason: "", enabled: true, created_at: "2026-12-01T00:00:00Z" };

/** The overrides tab of the application; returns the recorded calls. */
function mountOverrides(items: MappingOverride[]) {
  const calls = stubApi((c) => {
    if (c.path === "/auth/me") return { status: 200, body: { user: { id: 1, username: "admin" }, auth: "session" } };
    if (c.path === "/mapping/overrides") return c.method === "POST" ? { status: 201, body: OVERRIDE } : { status: 200, body: { items, total: items.length } };
    if (c.path === "/mapping/overrides/7") return { status: 200, body: OVERRIDE };
    return undefined;
  });
  window.history.replaceState({}, "", "/mapping?tab=overrides");
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={createAppRouter(client)} />
    </QueryClientProvider>,
  );
  return calls;
}

async function sent(calls: ReturnType<typeof stubApi>, method: string) {
  await waitFor(() => expect(calls.some((c) => c.method === method)).toBe(true));
  return calls.find((c) => c.method === method)?.body as { segments: Partial<Segment>[] };
}

describe("Mapping overrides", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    window.history.replaceState({}, "", "/");
  });

  async function openCreate(user: ReturnType<typeof userEvent.setup>) {
    await user.click(await screen.findByRole("button", { name: "Add override" }));
    const form = await screen.findByRole("form", { name: "Create override" });
    await user.type(within(form).getByLabelText("AniDB anime ID"), "239");
    return form;
  }

  it("says what kind of object a new segment points at", async () => {
    const user = userEvent.setup();
    const calls = mountOverrides([]);
    const form = await openCreate(user);
    await user.type(within(form).getByLabelText("Provider ID"), "78857");
    await user.click(within(form).getByRole("button", { name: "Create override" }));
    expect((await sent(calls, "POST")).segments).toEqual([{ kind: "R", obj_kind: "series", external_id: "78857", ordering: "aired", season: 1, has_season: true, src_start: 1, src_end: 0, tgt_start: 1, tgt_end: 0 }]);
  });

  it("follows the provider to its usual object", async () => {
    const user = userEvent.setup();
    const calls = mountOverrides([]);
    const form = await openCreate(user);
    await user.selectOptions(within(form).getByLabelText("Provider"), "anilist");
    await user.type(within(form).getByLabelText("Provider ID"), "21");
    await user.click(within(form).getByRole("button", { name: "Create override" }));
    expect((await sent(calls, "POST")).segments[0]).toMatchObject({ obj_kind: "anime", ordering: "entry", has_season: false });
  });

  it("asks each segment for its kind when the override covers every kind", async () => {
    const user = userEvent.setup();
    const calls = mountOverrides([]);
    const form = await openCreate(user);
    await user.selectOptions(within(form).getByLabelText("Kind"), "");
    const segment = within(form).getByRole("group", { name: "Segments" });
    await user.selectOptions(within(segment).getByLabelText("Kind"), "S");
    await user.type(within(segment).getByLabelText("Provider ID"), "78857");
    await user.click(within(form).getByRole("button", { name: "Create override" }));
    expect(await sent(calls, "POST")).toMatchObject({ kind: "", segments: [{ kind: "S" }] });
  });

  it("keeps a segment's own kind until the override's kind changes", async () => {
    const user = userEvent.setup();
    const calls = mountOverrides([{ ...OVERRIDE, segments: [{ ...SEGMENT, kind: "S" }] }]);
    await user.click(await screen.findByRole("button", { name: "Edit override 7" }));
    let form = await screen.findByRole("form", { name: "Edit override" });
    expect(within(within(form).getByRole("group", { name: "Segments" })).getByLabelText("Kind")).toHaveValue("S");
    await user.click(within(form).getByRole("button", { name: "Save override" }));
    expect(await sent(calls, "PATCH")).toMatchObject({ kind: "R", segments: [{ kind: "S" }] });

    calls.length = 0;
    await waitFor(() => expect(screen.queryByRole("form", { name: "Edit override" })).toBeNull());
    await user.click(screen.getByRole("button", { name: "Edit override 7" }));
    form = await screen.findByRole("form", { name: "Edit override" });
    await user.selectOptions(within(form).getAllByLabelText("Kind")[0] as HTMLElement, "C");
    await user.click(within(form).getByRole("button", { name: "Save override" }));
    expect(await sent(calls, "PATCH")).toMatchObject({ kind: "C", segments: [{ kind: "C" }] });
  });

  it("clears the stored segments when an edit turns the override into Suppress", async () => {
    const user = userEvent.setup();
    const calls = mountOverrides([OVERRIDE]);
    await user.click(await screen.findByRole("button", { name: "Edit override 7" }));
    const form = await screen.findByRole("form", { name: "Edit override" });
    await user.selectOptions(within(form).getByLabelText("Action"), "suppress");
    await user.click(within(form).getByRole("button", { name: "Save override" }));
    expect(await sent(calls, "PATCH")).toMatchObject({ action: "suppress", segments: [] });
  });

  it("keeps what an edit does not show, and drops episode IDs only when the target changes", async () => {
    const user = userEvent.setup();
    const calls = mountOverrides([OVERRIDE]);
    await user.click(await screen.findByRole("button", { name: "Edit override 7" }));
    let form = await screen.findByRole("form", { name: "Edit override" });
    await user.click(within(form).getByRole("button", { name: "Save override" }));
    const kept = { state: "default", src_per_step: 1, tgt_per_step: 4, note: "one covers four", obj_kind: "series", season: 2, has_season: true };
    expect((await sent(calls, "PATCH")).segments[0]).toMatchObject({ ...kept, provider_episode_ids: ["11", "12"] });

    calls.length = 0;
    await waitFor(() => expect(screen.queryByRole("form", { name: "Edit override" })).toBeNull());
    await user.click(screen.getByRole("button", { name: "Edit override 7" }));
    form = await screen.findByRole("form", { name: "Edit override" });
    await user.type(within(form).getByLabelText("Provider from"), "0");
    await user.click(within(form).getByRole("button", { name: "Save override" }));
    const segment = (await sent(calls, "PATCH")).segments[0];
    expect(segment).toMatchObject({ ...kept, tgt_start: 50 });
    expect(segment).not.toHaveProperty("provider_episode_ids");
  });
});

describe("mapping override form", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("refuses text that is not a number instead of sending it as none", async () => {
    const calls = stubApi(() => ({ status: 201, body: {} }));
    const user = userEvent.setup();
    renderWithQuery(<OverrideForm override={undefined} onDone={() => {}} />);
    await user.type(screen.getByLabelText(/^AniDB anime ID/), "239");
    await user.type(screen.getByLabelText("Provider ID"), "78857");
    const to = screen.getByLabelText("To episode");
    await user.clear(to);
    await user.type(to, "1O{Enter}");
    expect(to).toHaveAttribute("aria-invalid", "true");
    expect(screen.getByRole("button", { name: "Create override" })).toBeDisabled();
    expect(calls).toEqual([]);

    await user.clear(to);
    await user.type(to, "10");
    await user.click(screen.getByRole("button", { name: "Create override" }));
    expect(calls[0]?.body).toMatchObject({ aid: 239, src_end: 10 });
  });
});
