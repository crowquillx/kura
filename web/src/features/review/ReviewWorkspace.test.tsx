import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { qk } from "../../api/queries";
import type { Dashboard, IdentificationListItem, IdentificationPage } from "../../api/types";
import { toast, Toaster } from "../../ui/Toast";
import { keyAction } from "./logic";
import { type ReviewFolder, ReviewWorkspace } from "./ReviewWorkspace";
import { reopenedText } from "./undo";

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

/** What the candidates endpoint says about the candidates of item 1, and one more possibility. */
const HELP = {
  anime: [{ aid: 239, title: "Naruto", type: "TV", year: 2002, start_date: "2002-10-03", episode_count: 220, poster_url: null }],
  refs: [
    { aid: 239, kind: "R", number: 103, label: "103", title: "A Made-up Title", air_date: "2004-10-06", length_minutes: 25, anidb_eid: 12345, in_library: true, title_in_name: true },
    { aid: 239, kind: "S", number: 3, label: "S3", title: null, air_date: null, length_minutes: null, anidb_eid: null, in_library: false, title_in_name: false },
  ],
  suggestions: [{ refs: [{ aid: 239, kind: "S", number: 3 }], label: "aid 239 ep S3", reason: "same_number" }],
};

interface Call {
  method: string;
  path: string;
  body: unknown;
  query: Record<string, string>;
}

/** A stand-in server: the queue shrinks when a decision succeeds. */
function server(opts: { failConfirm?: boolean; failReopen?: boolean; pageSize?: number } = {}) {
  let items = [...ITEMS];
  /** New identification ID → the queue item it decided. */
  const decided = new Map<number, number>();
  const calls: Call[] = [];
  const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
  const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
    const url = new URL(String(input), "http://kura.test");
    const path = url.pathname.replace("/api/v1", "");
    const method = init?.method ?? "GET";
    const body: unknown = typeof init?.body === "string" ? JSON.parse(init.body) : undefined;
    calls.push({ method, path, body, query: Object.fromEntries(url.searchParams) });
    const reopen = /^\/identifications\/(\d+)\/reopen$/.exec(path);
    if (method === "POST" && reopen) {
      if (opts.failReopen) return json(409, { error: { code: "not_a_decision", message: "only a decision by a person can be reopened" } });
      // The decided file is back in the queue, as the identifier's own review.
      const back = ITEMS.find((i) => i.id === decided.get(Number(reopen[1])));
      if (back) items = [back, ...items];
      return json(200, { ...back, id: back?.id, status: "review", manual: false, reason: "positional_conflict", reopened_identification_id: Number(reopen[1]), evidence: [], episodes: [] });
    }
    const decision = /^\/identifications\/(\d+)\/(confirm|reject|ignore)$/.exec(path);
    if (method === "POST" && decision) {
      if (opts.failConfirm) return json(409, { error: { code: "superseded", message: "this identification was replaced" } });
      items = items.filter((i) => i.id !== Number(decision[1]));
      // The answer is the asset's new current identification, with an ID of its own.
      const newId = 90 + Number(decision[1]);
      decided.set(newId, Number(decision[1]));
      return json(200, { id: newId, asset_id: Number(decision[1]), status: "confirmed", manual: true, evidence: [], candidates: [], episodes: [], remembered: false });
    }
    if (path === "/identifications") {
      // Cursor pages: the cursor names the last item of the page before.
      const folder = url.searchParams.get("release_folder");
      const all = folder ? items.filter((i) => i.asset.release_folder === folder) : items;
      const size = opts.pageSize ?? 100;
      const after = url.searchParams.get("cursor");
      const from = after ? all.findIndex((i) => String(i.id) === after) + 1 : 0;
      const slice = all.slice(from, from + size);
      const last = slice[slice.length - 1];
      const page: IdentificationPage = {
        items: slice,
        total: all.length,
        limit: size,
        offset: 0,
        review_reasons: all.length ? [{ reason: "positional_conflict", count: all.length }] : [],
        next_cursor: last && from + size < all.length ? String(last.id) : null,
      };
      return json(200, page);
    }
    if (/^\/identifications\/\d+\/candidates$/.test(path)) return json(200, { items: [{ aid: 239, title: "Naruto", titles: [], type: "TV", year: 0, episode_count_known: true, episodes: [], episodes_truncated: false, last: { R: 220 } }], query: "", total: 1, ...HELP });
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
  return { calls, decisions: () => calls.filter((c) => c.method === "POST"), lists: () => calls.filter((c) => c.path === "/identifications").map((c) => c.query) };
}

function Harness({ client }: { client: QueryClient }) {
  const [selected, setSelected] = useState<number | undefined>(undefined);
  const [folder, setFolder] = useState<ReviewFolder | undefined>(undefined);
  return (
    <QueryClientProvider client={client}>
      <ReviewWorkspace reason={undefined} selectedId={selected} onSelect={setSelected} onReason={() => undefined} folder={folder} onFolder={setFolder} />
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

  it("walks on while a key is held, and decides once", () => {
    expect(keyAction({ key: "j", repeat: true })).toEqual({ type: "next" });
    expect(keyAction({ key: "k", repeat: true })).toEqual({ type: "previous" });
    expect(keyAction({ key: "1", repeat: true })).toBeNull();
    expect(keyAction({ key: "x", repeat: true })).toBeNull();
    expect(keyAction({ key: "i", repeat: true })).toBeNull();
  });
});

describe("review reasons in words", () => {
  it("labels the filter chips, the list and the detail with the reason's plain words and sentence", async () => {
    server();
    setup();
    const list = await screen.findByTestId("review-list");
    const chip = within(screen.getByRole("group", { name: "Filter by reason" })).getByRole("button", { name: /Names disagree/ });
    expect(chip).toHaveAccessibleDescription(/point at different real episodes/);
    expect(within(list).getAllByText("Names disagree").length).toBeGreaterThan(0);
    expect(screen.queryByText("positional conflict")).toBeNull();
    const detail = screen.getByTestId("review-detail");
    expect(within(detail).getByRole("button", { name: "Names disagree" })).toHaveAccessibleDescription(/Kura never picks between two real episodes/);
    expect(within(detail).getByTestId("review-reason-text")).toHaveTextContent("Two names of this file");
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
    expect(api.decisions()[0]).toMatchObject({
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

  it("decides one file while a key is held", async () => {
    const api = server();
    const { user } = setup();
    await screen.findByTestId("review-list");
    await user.keyboard("{x>3/}");
    await waitFor(() => expect(api.decisions()).toHaveLength(1));
    await waitFor(() => expect(detailId()).toBe("2"));
    expect(api.decisions()).toHaveLength(1);
  });

  it("takes a negative offset for a whole folder, also with the minus sign of a text", async () => {
    server();
    const { user } = setup();
    await screen.findByTestId("review-list");
    await user.keyboard("b");
    const field = within(await screen.findByRole("dialog")).getByLabelText("Offset");
    expect(field).not.toHaveAttribute("inputmode", "numeric");
    await user.clear(field);
    await user.type(field, "\u221212");
    expect(field).not.toBeInvalid();
    await user.type(field, "x");
    expect(field).toBeInvalid();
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

describe("verifying a candidate", () => {
  it("shows what the episode is and links to its pages at AniDB", async () => {
    server();
    setup();
    await screen.findByTestId("review-list");
    await screen.findByText("A Made-up Title");
    const second = screen.getAllByTestId("candidate")[1] as HTMLElement;
    expect(second).toHaveTextContent("TV · 2002 · 220 episodes");
    expect(second).toHaveTextContent("aired 2004-10-06");
    expect(second).toHaveTextContent("title in the file name");
    expect(second).toHaveTextContent("already in the library");
    expect(within(second).getByRole("link", { name: /Episode on AniDB/ })).toHaveAttribute("href", "https://anidb.net/episode/12345");
    expect(within(second).getByRole("link", { name: /AniDB 239/ })).toHaveAttribute("href", "https://anidb.net/anime/239");
    // Nothing is known about the other: the anime's page still opens.
    const first = screen.getAllByTestId("candidate")[0] as HTMLElement;
    expect(within(first).queryByRole("link", { name: /Episode on AniDB/ })).toBeNull();
    expect(within(first).getByRole("link", { name: /AniDB 239/ })).toBeInTheDocument();
  });

  it("offers other possibilities, which a person confirms and no key does", async () => {
    const api = server();
    const { user } = setup();
    await screen.findByTestId("review-list");
    const other = await screen.findByTestId("suggestion");
    await user.keyboard("3");
    expect(api.decisions()).toHaveLength(0);
    await user.click(within(other).getByRole("button", { name: "Confirm other possibility: aid 239 ep S3" }));
    await waitFor(() => expect(api.decisions()).toHaveLength(1));
    expect(api.decisions()[0]).toMatchObject({ path: "/identifications/1/confirm", body: { episodes: [{ aid: 239, kind: "S", number: 3 }], remember: false } });
  });
});

describe("undo", () => {
  it("offers Undo on the notification of a decision and reopens the new identification", async () => {
    const api = server();
    const { user } = setup();
    await screen.findByTestId("review-list");
    await user.keyboard("1");
    const note = (await screen.findByText("Confirmed as aid 239 ep 3")).closest("li") as HTMLElement;
    await waitFor(() => expect(screen.getByTestId("review-total")).toHaveTextContent("2"));
    await user.click(within(note).getByRole("button", { name: "Undo" }));
    await waitFor(() => expect(api.decisions()).toHaveLength(2));
    // Item 1 was decided as identification 91: that is the one reopened, with an empty body.
    expect(api.decisions()[1]).toMatchObject({ method: "POST", path: "/identifications/91/reopen", body: {} });
    expect(await screen.findByText("Decision undone")).toBeInTheDocument();
    expect(screen.getByText(/a-103\.mkv · Back in the review queue\./)).toBeInTheDocument();
    // The notification that offered it is gone, and the file is back in the queue.
    expect(screen.queryByText("Confirmed as aid 239 ep 3")).not.toBeInTheDocument();
    await waitFor(() => expect(screen.getByTestId("review-total")).toHaveTextContent("3"));
  });

  it("offers Undo after a reject too", async () => {
    const api = server();
    const { user } = setup();
    await screen.findByTestId("review-list");
    await user.keyboard("x");
    const note = (await screen.findByText("Rejected")).closest("li") as HTMLElement;
    await user.click(within(note).getByRole("button", { name: "Undo" }));
    await waitFor(() => expect(api.decisions()).toHaveLength(2));
    expect(api.decisions()[1]?.path).toBe("/identifications/91/reopen");
  });

  it("says so when there is nothing to undo any more", async () => {
    const api = server({ failReopen: true });
    const { user } = setup();
    await screen.findByTestId("review-list");
    await user.keyboard("1");
    const note = (await screen.findByText("Confirmed as aid 239 ep 3")).closest("li") as HTMLElement;
    await user.click(within(note).getByRole("button", { name: "Undo" }));
    await waitFor(() => expect(api.decisions()).toHaveLength(2));
    expect(await screen.findByRole("alert")).toHaveTextContent("Nothing to undo for a-103.mkv");
    expect(screen.getByTestId("review-total")).toHaveTextContent("2");
  });

  it("describes where the file went", () => {
    expect(reopenedText({ status: "review", manual: false, reason: "positional_conflict" })).toBe("Back in the review queue.");
    expect(reopenedText({ status: "review", manual: true, reason: "reopened" })).toBe("Back in the review queue, held for a person.");
    expect(reopenedText({ status: "auto", manual: false, reason: "" })).toBe("It is auto again by the names alone.");
  });
});

describe("the queue by cursor and by folder", () => {
  it("reads the next page from the cursor of the one before, with no offset", async () => {
    const api = server({ pageSize: 2 });
    const { user } = setup();
    const list = await screen.findByTestId("review-list");
    expect(within(list).getAllByRole("button", { name: /\.mkv/ })).toHaveLength(2);
    expect(screen.getByTestId("review-total")).toHaveTextContent("3");
    expect(screen.getByTestId("review-more")).toHaveTextContent("2 of 3 loaded");
    await user.click(screen.getByRole("button", { name: "Load more" }));
    await waitFor(() => expect(within(list).getAllByRole("button", { name: /\.mkv/ })).toHaveLength(3));
    expect(screen.queryByTestId("review-more")).not.toBeInTheDocument();
    const [first, second] = api.lists();
    expect(first).toEqual({ status: "review", limit: "100" });
    expect(second).toEqual({ status: "review", limit: "100", cursor: "2" });
  });

  it("filters to one release folder with its storage root, and back", async () => {
    const api = server();
    const { user } = setup();
    await screen.findByTestId("review-list");
    await user.click(screen.getByRole("button", { name: "Show only Folder B" }));
    await waitFor(() => expect(screen.getByTestId("review-total")).toHaveTextContent("1"));
    expect(api.lists().at(-1)).toEqual({ status: "review", limit: "100", release_folder: "Folder B", root_id: "2" });
    expect(screen.getByTestId("review-folder-filter")).toHaveTextContent("Folder B");
    expect(detailId()).toBe("3");
    await user.click(screen.getByRole("button", { name: "Show every folder" }));
    await waitFor(() => expect(screen.getByTestId("review-total")).toHaveTextContent("3"));
  });
});
