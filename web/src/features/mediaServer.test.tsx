import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { refusal, renderWithQuery, stubApi } from "../test/server";
import { MediaServerSettings } from "./mediaServer";

const STORED = { enabled: true, kind: "silo", base_url: "http://silo.test", library_id: "", api_key_set: true, path_map: [] };

describe("media server settings", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("shows the outcome of the last request only", async () => {
    let reachable = true;
    stubApi((c) => {
      if (c.method === "GET") return { status: 200, body: STORED };
      if (c.method === "PUT") return refusal(422, "validation_failed", "invalid", { base_url: "must be http or https" });
      return reachable ? { status: 200, body: { ok: true, state: "ok" } } : refusal(502, "unreachable", "no answer from the server");
    });
    const user = userEvent.setup();
    renderWithQuery(<MediaServerSettings />);
    await user.click(await screen.findByRole("button", { name: "Save" }));
    expect(await screen.findByText("must be http or https")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Test connection" }));
    expect(await screen.findByTestId("media-server-test")).toHaveTextContent("accepted");
    expect(screen.queryByText("must be http or https")).not.toBeInTheDocument();

    reachable = false;
    await user.click(screen.getByRole("button", { name: "Test connection" }));
    expect(await screen.findByText("no answer from the server")).toBeInTheDocument();
    expect(screen.queryByTestId("media-server-test")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.queryByText("no answer from the server")).not.toBeInTheDocument());
    expect(await screen.findByText("must be http or https")).toBeInTheDocument();
  });

  it("still shows a save that fails after a test was started", async () => {
    let refuse = () => {};
    const waiting = new Promise<void>((resolve) => (refuse = resolve));
    stubApi((c) => (c.method === "GET" ? { status: 200, body: STORED } : c.method === "PUT" ? refusal(422, "validation_failed", "invalid", { base_url: "must be http or https" }) : { status: 200, body: { ok: true, state: "ok" } }));
    const answered = fetch;
    vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
      if (init?.method === "PUT") await waiting;
      return answered(input, init);
    });
    const user = userEvent.setup();
    renderWithQuery(<MediaServerSettings />);
    await user.click(await screen.findByRole("button", { name: "Save" }));
    await user.click(screen.getByRole("button", { name: "Test connection" }));
    expect(await screen.findByTestId("media-server-test")).toBeInTheDocument();
    refuse();
    expect(await screen.findByText("must be http or https")).toBeInTheDocument();
  });
});
