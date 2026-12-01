import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderWithQuery, stubApi } from "../test/server";
import { EventKindFilter } from "./EventList";

afterEach(() => vi.unstubAllGlobals());

const KINDS = {
  items: [
    { kind: "asset.discovered", description: "A scan found a file it did not know.", known: true, count: 1096, last_event_id: 2200 },
    { kind: "publish.applied", description: "A publish changed the published tree.", known: true, count: 0, last_event_id: 0 },
    { kind: "legacy.thing", description: "", known: false, count: 3, last_event_id: 17 },
  ],
  total: 3,
};

function kinds() {
  return stubApi((c) => (c.path === "/events/kinds" ? { status: 200, body: KINDS } : undefined));
}

describe("EventKindFilter", () => {
  it("offers the server's kinds with their counts and sentences, unknown kinds included", async () => {
    kinds();
    renderWithQuery(<EventKindFilter kind={undefined} onChoose={() => {}} />);
    const select = screen.getByRole("combobox", { name: "Event kind" });
    const known = await within(select).findByRole("option", { name: "asset.discovered (1,096)" });
    expect(known).toHaveAttribute("title", "A scan found a file it did not know.");
    // A kind nothing was logged for yet is still offered.
    expect(within(select).getByRole("option", { name: "publish.applied (0)" })).toBeInTheDocument();
    const unknown = within(select).getByRole("option", { name: "legacy.thing (3) · unknown kind" });
    expect(unknown).toHaveAttribute("data-known", "false");
    expect(within(select).getAllByRole("option")).toHaveLength(4);
  });

  it("chooses a listed kind at once and shows its description", async () => {
    kinds();
    const onChoose = vi.fn();
    const user = userEvent.setup();
    const { rerender } = renderWithQuery(<EventKindFilter kind={undefined} onChoose={onChoose} />);
    const select = screen.getByRole("combobox", { name: "Event kind" });
    await within(select).findByRole("option", { name: /asset\.discovered/ });
    await user.selectOptions(select, "asset.discovered");
    expect(onChoose).toHaveBeenCalledWith("asset.discovered");
    rerender(<EventKindFilter kind="asset.discovered" onChoose={onChoose} />);
    expect(screen.getByTestId("event-kind-description")).toHaveTextContent("A scan found a file it did not know.");
    await user.click(screen.getByRole("button", { name: "Clear" }));
    expect(onChoose).toHaveBeenLastCalledWith("");
  });

  it("still takes a kind typed by hand, and keeps one the server does not list selected", async () => {
    kinds();
    const onChoose = vi.fn();
    const user = userEvent.setup();
    const { rerender } = renderWithQuery(<EventKindFilter kind={undefined} onChoose={onChoose} />);
    await user.type(screen.getByLabelText("Another kind"), "custom.kind{Enter}");
    expect(onChoose).toHaveBeenCalledWith("custom.kind");
    rerender(<EventKindFilter kind="custom.kind" onChoose={onChoose} />);
    const select = screen.getByRole("combobox", { name: "Event kind" });
    await within(select).findByRole("option", { name: /asset\.discovered/ });
    expect(select).toHaveValue("custom.kind");
    expect(screen.getByTestId("event-kind-description")).toHaveTextContent("The server lists no such kind.");
  });
});
