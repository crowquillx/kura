import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { LIBRARY_ONLY_PREF } from "../lib/prefs";
import { createAppRouter, WELCOME_STEPS } from "../router";
import { type Answer, refusal, stubApi } from "../test/server";
import { STEP_KIND, stepsFor } from "./Welcome";

describe("setup steps", () => {
  it("puts what everything needs and what downloads need before the optional media server", () => {
    expect(WELCOME_STEPS).toEqual(["datasets", "storage", "indexer", "backend", "presentation", "scan", "monitor", "media-server"]);
    expect(WELCOME_STEPS.filter((s) => STEP_KIND[s] === "downloads")).toEqual(["indexer", "backend", "monitor"]);
    expect(WELCOME_STEPS[WELCOME_STEPS.length - 1]).toBe("media-server");
    expect(stepsFor(true)).toEqual(["datasets", "storage", "presentation", "scan", "media-server"]);
    expect(stepsFor(false)).toEqual([...WELCOME_STEPS]);
  });
});

/** The application as main.tsx mounts it, at an address, against a stand-in API. */
function mountApp(url: string) {
  window.history.replaceState({}, "", url);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const router = createAppRouter(client);
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return router;
}

function serve(over: Record<string, Answer> = {}) {
  const empty = { status: 200, body: { items: [], total: 0 } };
  return stubApi((c) => {
    if (over[c.path]) return over[c.path];
    switch (c.path) {
      case "/auth/me":
        return { status: 200, body: { user: { id: 1, username: "admin" }, auth: "session" } };
      case "/health":
        return { status: 200, body: { status: "ok", db: "ok", datasets: { loaded: true, sources: [] }, version: "test" } };
      case "/dashboard":
        return { status: 200, body: { review: { count: 0, by_reason: [] } } };
      case "/datasets":
        return { status: 200, body: { state: { loaded: true, sources: ["anime-lists"] }, known_sources: [], imports: [], total: 0 } };
      case "/storage/roots":
        return {
          status: 200,
          body: {
            items: [
              { id: 1, name: "library", kind: "library", path: "/library", last_scan_at: "2026-12-03T00:00:00Z" },
              { id: 2, name: "debrid", kind: "mount", path: "/mnt", last_scan_at: null },
            ],
            total: 2,
          },
        };
      case "/presentations":
        return { status: 200, body: { items: [{ id: 1 }], total: 1 } };
      case "/settings/media-server":
        return { status: 200, body: { enabled: false, kind: "silo", base_url: "", api_key_set: false, library_id: "", path_map: [] } };
      case "/backends":
        return { status: 200, body: { items: [], total: 0, kinds: ["manual"] } };
      case "/indexers":
      case "/monitors":
      case "/quality-profiles":
      case "/anime":
        return empty;
      default:
        return undefined;
    }
  });
}

describe("WelcomePage", () => {
  beforeEach(() => window.localStorage.clear());
  afterEach(() => {
    vi.unstubAllGlobals();
    window.history.replaceState({}, "", "/");
  });

  it("opens on the first step not done, says the download steps are for automatic downloads, and can leave them out", async () => {
    serve();
    const user = userEvent.setup();
    const router = mountApp("/welcome");
    const card = await screen.findByTestId("welcome-indexer");
    expect(within(card).getByText("for automatic downloads")).toBeInTheDocument();
    expect(card).toHaveTextContent("Needed for automatic downloads.");
    const steps = screen.getByRole("list", { name: "Setup steps" });
    expect(within(steps).getAllByRole("button").map((b) => b.textContent)).toEqual([
      expect.stringContaining("Mapping datasets"),
      expect.stringContaining("Storage roots"),
      expect.stringContaining("Indexer"),
      expect.stringContaining("Download backend"),
      expect.stringContaining("Presentation"),
      expect.stringContaining("First scan"),
      expect.stringContaining("First monitor"),
      expect.stringContaining("Media server"),
    ]);
    expect(within(steps).getByRole("button", { name: /Step 1\s*, done/ })).toBeInTheDocument();

    // A library-only setup: the three download steps leave the list, and the wizard moves on.
    await user.click(screen.getByRole("radio", { name: /Only manage the library I have/ }));
    await waitFor(() => expect(within(steps).getAllByRole("button")).toHaveLength(5));
    expect(window.localStorage.getItem(LIBRARY_ONLY_PREF)).toBe("1");
    await waitFor(() => expect(router.state.location.search).toEqual({ step: "presentation" }));
    expect(await screen.findByTestId("welcome-presentation")).toHaveTextContent("required");
  });

  it("says that the profiles could not be loaded, not that none exists", async () => {
    serve({ "/quality-profiles": refusal(500, "internal", "broken") });
    mountApp("/welcome?step=monitor");
    const card = await screen.findByTestId("welcome-monitor");
    expect(await within(card).findByRole("alert")).toHaveTextContent("This could not be loaded");
    expect(within(card).queryByRole("button", { name: "Create the default profile" })).toBeNull();
  });

  it("keeps the shell's navigation to five places on a phone, with More holding the rest", async () => {
    serve();
    mountApp("/welcome?step=media-server");
    await screen.findByTestId("welcome-media-server");
    const bars = screen.getAllByRole("navigation", { name: "Main" });
    // The sidebar (wide screens) and the bottom bar (phones) are both in the document; CSS shows one.
    const bottom = bars.find((n) => n.tagName === "NAV" && within(n).queryByTestId("nav-more")) as HTMLElement;
    expect([...within(bottom).getAllByRole("link"), within(bottom).getByTestId("nav-more")]).toHaveLength(5);
  });
});
