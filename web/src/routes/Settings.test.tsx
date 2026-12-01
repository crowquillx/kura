import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { Toaster } from "../ui/Toast";
import { ApiKeys } from "./Settings";

interface Call {
  method: string;
  path: string;
  body: unknown;
}

function server() {
  const calls: Call[] = [];
  const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
  const keys = [{ id: 1, name: "script", prefix: "kura_abcdef", scopes: [] as string[], created_at: "2026-11-01T00:00:00Z", last_used_at: null, revoked_at: null }];
  vi.stubGlobal(
    "fetch",
    vi.fn<typeof fetch>(async (input, init) => {
      const path = new URL(String(input), "http://kura.test").pathname.replace("/api/v1", "");
      const method = init?.method ?? "GET";
      const body: unknown = typeof init?.body === "string" ? JSON.parse(init.body) : undefined;
      if (method !== "GET") calls.push({ method, path, body });
      if (method === "GET" && path === "/auth/api-keys") return json(200, { items: keys, total: keys.length, available_scopes: ["read:mapping"] });
      if (method === "POST" && path === "/auth/api-keys") {
        const b = body as { name: string; scopes?: string[] };
        const key = { id: keys.length + 1, name: b.name, prefix: "kura_zzzzzz", scopes: b.scopes ?? [], created_at: "2026-12-01T00:00:00Z", last_used_at: null, revoked_at: null };
        keys.push(key);
        return json(201, { ...key, key: "kura_zzzzzz-the-rest" });
      }
      return json(404, { error: { code: "not_found", message: path } });
    }),
  );
  return calls;
}

function wrap(ui: React.ReactNode) {
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      {ui}
      <Toaster />
    </QueryClientProvider>,
  );
}

afterEach(() => vi.unstubAllGlobals());

describe("ApiKeys", () => {
  it("creates a key without limits unless a scope is chosen, and says what each choice allows", async () => {
    const calls = server();
    const user = userEvent.setup();
    wrap(<ApiKeys />);
    const table = await screen.findByTestId("api-keys-table");
    expect(within(table).getByText("Full access")).toBeInTheDocument();
    const access = screen.getByLabelText("Access");
    expect(access).toHaveValue("");
    expect(screen.getByTestId("key-access-explanation")).toHaveTextContent("everything you may");

    await user.type(screen.getByLabelText("Name"), "plain");
    await user.click(screen.getByRole("button", { name: "Create key" }));
    await waitFor(() => expect(calls).toEqual([{ method: "POST", path: "/auth/api-keys", body: { name: "plain" } }]));
    await user.click(await screen.findByRole("button", { name: "I have copied it" }));

    await user.selectOptions(access, "read:mapping");
    expect(screen.getByTestId("key-access-explanation")).toHaveTextContent("cannot change Kura");
    await user.type(screen.getByLabelText("Name"), "silo-kura-plugin");
    await user.click(screen.getByRole("button", { name: "Create key" }));
    await waitFor(() => expect(calls[1]).toEqual({ method: "POST", path: "/auth/api-keys", body: { name: "silo-kura-plugin", scopes: ["read:mapping"] } }));
    // The list says which key is limited.
    await waitFor(() => expect(within(screen.getByTestId("api-keys-table")).getByText("Mapping lookups only")).toBeInTheDocument());
  });
});
