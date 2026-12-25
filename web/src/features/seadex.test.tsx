import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { type Answer, refusal, renderWithQuery, stubApi } from "../test/server";
import { SeaDexSettings } from "./seadex";

const STORED = { enabled: true, base_url: "https://seadex.test", cache_hours: 24 };

describe("SeaDex settings", () => {
  afterEach(() => vi.unstubAllGlobals());

  it.each(["2O", "0"])("does not test another entry when the AniList ID is %s", async (text) => {
    stubApi(() => ({ status: 200, body: STORED }));
    const user = userEvent.setup();
    renderWithQuery(<SeaDexSettings />);
    const id = await screen.findByLabelText("AniList ID to ask for");
    await user.type(id, text);
    expect(id).toHaveAttribute("aria-invalid", "true");
    expect(screen.getByRole("button", { name: "Test connection" })).toBeDisabled();
  });

  it("drops the error of a save when a test follows", async () => {
    stubApi((c) =>
      c.method === "GET"
        ? { status: 200, body: STORED }
        : c.method === "PUT"
          ? refusal(422, "validation_failed", "invalid", { cache_hours: "from 1 to 720" })
          : { status: 200, body: { ok: true, anilist_id: 1, found: false, base_url: STORED.base_url } },
    );
    const user = userEvent.setup();
    renderWithQuery(<SeaDexSettings />);
    await user.click(await screen.findByRole("button", { name: "Save" }));
    expect(await screen.findByText("from 1 to 720")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Test connection" }));
    expect(await screen.findByTestId("seadex-test")).toBeInTheDocument();
    expect(screen.queryByText("from 1 to 720")).not.toBeInTheDocument();
  });

  it("tests the entry that was asked for, or the default one", async () => {
    const calls = stubApi((c) => {
      if (c.path === "/settings/seadex/test") return { status: 200, body: { ok: true, base_url: STORED.base_url, anilist_id: 12, found: true, torrents: 1 } };
      return c.path === "/settings/seadex" ? { status: 200, body: STORED } : undefined;
    });
    const tests = () => calls.filter((c) => c.method === "POST").map((c) => c.body);
    const user = userEvent.setup();
    renderWithQuery(<SeaDexSettings />);
    const id = await screen.findByLabelText("AniList ID to ask for");
    const run = screen.getByRole("button", { name: "Test connection" });
    await user.type(id, "12 ");
    expect(id).toBeValid();
    await user.click(run);
    await waitFor(() => expect(tests()).toEqual([{ anilist_id: 12 }]));
    await user.clear(id);
    await user.click(run);
    await waitFor(() => expect(tests()).toEqual([{ anilist_id: 12 }, {}]));
  });

  it("takes no edits while a save runs, because its answer replaces the form", async () => {
    let answer: (a: Answer) => void = () => undefined;
    stubApi((c) => (c.method === "PUT" ? new Promise<Answer>((r) => (answer = r)) : { status: 200, body: STORED }));
    const user = userEvent.setup();
    renderWithQuery(<SeaDexSettings />);
    const form = await screen.findByRole("form", { name: "SeaDex" });
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(form).toHaveAttribute("inert"));
    answer({ status: 200, body: STORED });
    await waitFor(() => expect(form).not.toHaveAttribute("inert"));
  });
});
