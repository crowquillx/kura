import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { refusal, renderWithQuery, stubApi } from "../test/server";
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
});
