import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { qk } from "../../api/queries";
import type { Dashboard, IdentificationListItem, IdentificationPage } from "../../api/types";
import { toast, Toaster } from "../../ui/Toast";
import { keyAction } from "./logic";
import { ReviewWorkspace } from "./ReviewWorkspace";

function item(id: number, folder: string, file: string, numbers: number[]): IdentificationListItem {
  return {
    id,
    asset_id: id,
    asset: { id, rel_path: `__all__/${folder}/${file}`, release_folder: folder, size: 1000, state: "available", storage_root: "mount", storage_root_id: 2 },
    status: "review",
    tier: "weak",
    confidence: 0,
    manual: false,
    reason: "positional_conflict",
    summary: `names disagree about ${file}`,
    candidates: numbers.map((n) => ({ refs: [{ aid: 239, kind: "R" as const, number: n }], label: `aid 239 ep ${n}`, via: ["library_numbering:provider_season_episode"] })),
    created_at: "2026-01-01T00:00:00Z",
    decided_at: null,
  };
}

const ITEMS = [item(1, "Folder A", "a-103.mkv", [3, 103]), item(2, "Folder A", "a-104.mkv", [4, 104]), item(3, "Folder B", "b-01.mkv", [1])];

interface Call {
  method: string;
  path: string;
  body: unknown;
}

/** A stand-in server: the queue shrinks when a decision succeeds. */
function server(opts: { failConfirm?: boolean } = {}) {
  let items = [...ITEMS];
  const calls: Call[] = [];
  const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
  const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
    const url = new URL(String(input), "http://kura.test");
    const path = url.pathname.replace("/api/v1", "");
    const method = init?.method ?? "GET";
    const body: unknown = typeof init?.body === "string" ? JSON.parse(init.body) : undefined;
    calls.push({ method, path, body });
    const decision = /^\/identifications\/(\d+)\/(confirm|reject|ignore)$/.exec(path);
    if (method === "POST" && decision) {
      if (opts.failConfirm) return json(409, { error: { code: "superseded", message: "this identification was replaced" } });
      items = items.filter((i) => i.id !== Number(decision[1]));
      return json(200, { id: 99, asset_id: Number(decision[1]), status: "confirmed", evidence: [], candidates: [], episodes: [], remembered: false });
    }
    if (path === "/identifications") {
      const page: IdentificationPage = { items, total: items.length, limit: 500, offset: 0, review_reasons: items.length ? [{ reason: "positional_conflict", count: items.length }] : [] };
      return json(200, page);
    }
    if (/^\/identifications\/\d+\/candidates$/.test(path)) return json(200, { items: [{ aid: 239, title: "Naruto", titles: [], type: "TV", year: 0, episode_count_known: true, episodes: [], episodes_truncated: false, last: { R: 220 } }], query: "", total: 1 });
    const one = /^\/identifications\/(\d+)$/.exec(path);
    if (one) {
      const it = ITEMS.find((i) => i.id === Number(one[1]));
      return json(200, { ...it, content_verified: false, current: true, superseded_by: null, evidence: [], episodes: [] });
    }
    const asset = /^\/assets\/(\d+)$/.exec(path);
    if (asset) {
      const it = ITEMS.find((i) => i.id === Number(asset[1]));
      const name = it?.asset.rel_path.replace("__all__/", "") ?? "";
      return json(200, { id: it?.id, rel_path: it?.asset.rel_path, sources: [], release: { name, parsed: { tokens: [] } }, identification: null });
    }
    return json(404, { error: { code: "not_found", message: path } });
  });
  vi.stubGlobal("fetch", fetchMock);
  return { calls, decisions: () => calls.filter((c) => c.method === "POST") };
}

function Harness({ client }: { client: QueryClient }) {
  const [selected, setSelected] = useState<number | undefined>(undefined);
  return (
    <QueryClientProvider client={client}>
      <ReviewWorkspace reason={undefined} selectedId={selected} onSelect={setSelected} onReason={() => undefined} />
      <Toaster />
    </QueryClientProvider>
  );
}

function setup() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 0 } } });
  const dashboard = { review: { count: 3, by_reason: [{ reason: "positional_conflict", count: 3 }] } } as Dashboard;
  client.setQueryData(qk.dashboard, dashboard);
  // The dashboard is seeded, not served: keep it from refetching into the fake server.
  client.setQueryDefaults(qk.dashboard, { queryFn: () => client.getQueryData<Dashboard>(qk.dashboard) ?? dashboard, staleTime: Infinity });
  render(<Harness client={client} />);
  return { client, user: userEvent.setup() };
}

const detailId = () => screen.getByTestId("review-detail").getAttribute("data-id");

beforeEach(() => {
  toast.clear();
});
afterEach(() => {
  vi.unstubAllGlobals();
});

describe("keyAction", () => {
  it("maps keys and leaves modifier chords alone", () => {
    expect(keyAction({ key: "j" })).toEqual({ type: "next" });
    expect(keyAction({ key: "k" })).toEqual({ type: "previous" });
    expect(keyAction({ key: "2" })).toEqual({ type: "confirm", index: 1 });
    expect(keyAction({ key: "x" })).toEqual({ type: "reject" });
    expect(keyAction({ key: "i" })).toEqual({ type: "ignore" });
    expect(keyAction({ key: "r", ctrlKey: true })).toBeNull();
    expect(keyAction({ key: "0" })).toBeNull();
  });
});

describe("review keyboard flow", () => {
  it("groups by release folder and walks the queue with j and k", async () => {
    server();
    const { user } = setup();
    const list = await screen.findByTestId("review-list");
    expect(within(list).getByRole("region", { name: "Folder A" })).toBeInTheDocument();
    expect(within(list).getByRole("region", { name: "Folder B" })).toBeInTheDocument();
    expect(screen.getByTestId("review-total")).toHaveTextContent("3");
    expect(detailId()).toBe("1");
    await user.keyboard("j");
    expect(detailId()).toBe("2");
    await user.keyboard("jj");
    expect(detailId()).toBe("3"); // stops at the end
    await user.keyboard("k");
    expect(detailId()).toBe("2");
  });

  it("confirms candidate 2 with one key, optimistically, and moves on", async () => {
    const api = server();
    const { user, client } = setup();
    await screen.findByTestId("review-list");
    await user.keyboard("2");
    // Before the server has answered: the item is gone and the next is selected.
    expect(screen.getByTestId("review-total")).toHaveTextContent("2");
    expect(detailId()).toBe("2");
    expect(client.getQueryData<Dashboard>(qk.dashboard)?.review.count).toBe(2);
    await waitFor(() => expect(api.decisions()).toHaveLength(1));
    expect(api.decisions()[0]).toEqual({
      method: "POST",
      path: "/identifications/1/confirm",
      body: { episodes: [{ aid: 239, kind: "R", number: 103 }], remember: false },
    });
    expect(await screen.findByText("Confirmed as aid 239 ep 103")).toBeInTheDocument();
  });

  it("sends remember after r, and rejects with x", async () => {
    const api = server();
    const { user } = setup();
    await screen.findByTestId("review-list");
    await user.keyboard("r");
    expect(screen.getByRole("checkbox", { name: /Remember for this release folder/ })).toBeChecked();
    await user.keyboard("1");
    await waitFor(() => expect(api.decisions()).toHaveLength(1));
    expect(api.decisions()[0]?.body).toEqual({ episodes: [{ aid: 239, kind: "R", number: 3 }], remember: true });
    await waitFor(() => expect(detailId()).toBe("2"));
    await user.keyboard("x");
    await waitFor(() => expect(api.decisions()).toHaveLength(2));
    expect(api.decisions()[1]).toMatchObject({ path: "/identifications/2/reject", body: {} });
  });

  it("puts the item back when the server refuses", async () => {
    const api = server({ failConfirm: true });
    const { user, client } = setup();
    await screen.findByTestId("review-list");
    await user.keyboard("1");
    await waitFor(() => expect(api.decisions()).toHaveLength(1));
    expect(await screen.findByRole("alert")).toHaveTextContent("this identification was replaced");
    await waitFor(() => expect(screen.getByTestId("review-total")).toHaveTextContent("3"));
    expect(detailId()).toBe("1");
    expect(client.getQueryData<Dashboard>(qk.dashboard)?.review.count).toBe(3);
  });

  it("does nothing for a candidate number that does not exist, or while typing", async () => {
    const api = server();
    const { user } = setup();
    await screen.findByTestId("review-list");
    await user.keyboard("9");
    await user.keyboard("m");
    const dialog = await screen.findByRole("dialog", { name: "Assign manually" });
    await user.type(within(dialog).getByRole("searchbox"), "x1j");
    expect(api.decisions()).toHaveLength(0);
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(detailId()).toBe("1");
  });
});
