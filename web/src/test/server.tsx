import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { render } from "@testing-library/react";
import type { ReactNode } from "react";
import { vi } from "vitest";
import { Toaster } from "../ui/Toast";

export interface Call {
  method: string;
  /** The path under the API prefix, without the query. */
  path: string;
  /** The query parameters; not enumerable, so `toEqual` on a call ignores it. */
  readonly query: URLSearchParams;
  body: unknown;
}

export type Answer = { status: number; body?: unknown };

/** An API error answer as the server writes it. */
export function refusal(status: number, code: string, message: string, fields?: Record<string, string>): Answer {
  return { status, body: { error: { code, message, ...(fields ? { details: { fields } } : {}) } } };
}

/**
 * Replaces `fetch` with a stand-in for the API. `handler` answers a call or
 * returns undefined for a 404. Every call is recorded, reads included.
 * Undo with `vi.unstubAllGlobals()`.
 */
export function stubApi(handler: (call: Call) => Answer | undefined | Promise<Answer>): Call[] {
  const calls: Call[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn<typeof fetch>(async (input, init) => {
      const url = new URL(String(input), "http://kura.test");
      const path = url.pathname.replace("/api/v1", "");
      const call = { method: init?.method ?? "GET", path, body: typeof init?.body === "string" ? JSON.parse(init.body) : undefined } as Call;
      Object.defineProperty(call, "query", { value: url.searchParams, enumerable: false });
      calls.push(call);
      const a = (await handler(call)) ?? refusal(404, "not_found", path);
      return new Response(a.body === undefined ? null : JSON.stringify(a.body), { status: a.status, headers: { "Content-Type": "application/json" } });
    }),
  );
  return calls;
}

/** Renders under a fresh query client (no retries) with the toaster; `rerender` keeps both. */
export function renderWithQuery(ui: ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>
      {children}
      <Toaster />
    </QueryClientProvider>
  );
  return { client, ...render(ui, { wrapper }) };
}

/**
 * Renders a component that uses links under a memory router whose only
 * route is the root, with a fresh query client (no retries) and the
 * toaster. A link to a page renders its address; following one goes
 * nowhere. `router.state.location` is where a navigation went.
 */
export function renderRouted(ui: ReactNode, url = "/") {
  const root = createRootRoute({ component: () => <>{ui}</> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: [url] }) });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const out = render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
      <Toaster />
    </QueryClientProvider>,
  );
  return { client, router, ...out };
}
