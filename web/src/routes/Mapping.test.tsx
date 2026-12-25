import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderWithQuery, stubApi } from "../test/server";
import { OverrideForm } from "./Mapping";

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
