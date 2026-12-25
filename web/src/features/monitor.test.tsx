import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Monitor, QualityProfile } from "../api/types";
import { type Answer, renderWithQuery, stubApi } from "../test/server";
import { MonitorForm } from "./monitor";

describe("MonitorForm", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("takes no edits while a save runs, because its answer replaces the form", async () => {
    const monitor = { id: 4, aid: 800001, title: "Kura no Shiro", mode: "all", profile_id: 1, enabled: true, episodes: [] } as unknown as Monitor;
    let answer: (a: Answer) => void = () => undefined;
    stubApi((c) => (c.method === "PATCH" ? new Promise<Answer>((r) => (answer = r)) : undefined));
    const user = userEvent.setup();
    renderWithQuery(<MonitorForm aid={800001} monitor={monitor} profiles={[{ id: 1, name: "Default" } as QualityProfile]} />);
    const form = screen.getByRole("form", { name: "Monitor" });
    await user.click(screen.getByRole("checkbox", { name: "Enabled" }));
    await user.click(screen.getByRole("button", { name: "Save monitor" }));
    await waitFor(() => expect(form).toHaveAttribute("inert"));
    answer({ status: 200, body: { ...monitor, enabled: false } });
    await waitFor(() => expect(form).not.toHaveAttribute("inert"));
  });
});
