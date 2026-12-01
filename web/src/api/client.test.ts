import { afterEach, describe, expect, it, vi } from "vitest";
import { api, ApiError, buildUrl, describeError, setUnauthenticatedHandler } from "./client";

function respond(status: number, body?: unknown, headers: Record<string, string> = {}) {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json", ...headers },
  });
}

function mockFetch(res: Response | (() => Promise<Response>)) {
  const fn = vi.fn<typeof fetch>(typeof res === "function" ? res : () => Promise.resolve(res));
  vi.stubGlobal("fetch", fn);
  return fn;
}

afterEach(() => {
  vi.unstubAllGlobals();
  setUnauthenticatedHandler(undefined);
});

describe("request shape (the server's CSRF rule)", () => {
  it("never leaves the origin and sends the session cookie", async () => {
    const fetchMock = mockFetch(respond(200, { ok: true }));
    await api.post("/identifications/{id}/confirm", { params: { id: 7 }, body: { episodes: [] } });
    const [url, init] = fetchMock.mock.calls[0] ?? [];
    expect(url).toBe("/api/v1/identifications/7/confirm");
    expect(init?.method).toBe("POST");
    // Sec-Fetch-Site and Origin are set by the browser; same-origin mode is what guarantees their value.
    expect(init?.mode).toBe("same-origin");
    expect(init?.credentials).toBe("same-origin");
    const headers = init?.headers as Record<string, string>;
    expect(headers["Content-Type"]).toBe("application/json");
    expect(init?.body).toBe(JSON.stringify({ episodes: [] }));
    // The rule is not a token: no CSRF or API-key header is invented.
    expect(Object.keys(headers).map((h) => h.toLowerCase()).sort()).toEqual(["accept", "content-type"]);
  });

  it("sends no Content-Type without a body", async () => {
    const fetchMock = mockFetch(respond(200, {}));
    await api.post("/presentations/{id}/plan", { params: { id: 1 } });
    const init = fetchMock.mock.calls[0]?.[1];
    expect(init?.body).toBeUndefined();
    expect(init?.headers).toEqual({ Accept: "application/json" });
  });

  it("builds query strings without empty values", () => {
    expect(buildUrl("/anime", { query: { q: "naruto", has_review: true, incomplete: undefined, sort: "", offset: 0 } })).toBe(
      "/api/v1/anime?q=naruto&has_review=true&offset=0",
    );
    expect(buildUrl("/jobs/{id}", { params: { id: "a/b" } })).toBe("/api/v1/jobs/a%2Fb");
  });

  it("answers undefined for 204", async () => {
    mockFetch(new Response(null, { status: 204 }));
    await expect(api.delete("/auth/api-keys/{id}", { params: { id: 1 } })).resolves.toBeUndefined();
  });
});

describe("error mapping", () => {
  it("turns {error:{code,message,details}} into a typed error with fields", async () => {
    mockFetch(respond(422, { error: { code: "validation_failed", message: "the request is not valid", details: { fields: { path: "must be absolute" } } } }));
    const err = await api.post("/storage/roots", { body: {} }).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    const e = err as ApiError;
    expect(e.status).toBe(422);
    expect(e.code).toBe("validation_failed");
    expect(e.fields).toEqual({ path: "must be absolute" });
    expect(describeError(e)).toBe("path: must be absolute");
  });

  it("keeps Retry-After of a rate limit", async () => {
    mockFetch(respond(429, { error: { code: "rate_limited", message: "slow down" } }, { "Retry-After": "120" }));
    const e = (await api.post("/auth/login", { body: {} }).catch((x: unknown) => x)) as ApiError;
    expect(e.code).toBe("rate_limited");
    expect(e.retryAfter).toBe(120);
  });

  it("maps a csrf refusal and a non-JSON failure", async () => {
    mockFetch(respond(403, { error: { code: "csrf", message: "cross-site request refused" } }));
    expect(((await api.post("/auth/logout").catch((x: unknown) => x)) as ApiError).code).toBe("csrf");
    mockFetch(new Response("<html>bad gateway</html>", { status: 502, statusText: "Bad Gateway" }));
    const e = (await api.get("/dashboard").catch((x: unknown) => x)) as ApiError;
    expect(e.status).toBe(502);
    expect(e.code).toBe("http_502");
  });

  it("reports an unreachable server as status 0", async () => {
    mockFetch(() => Promise.reject(new TypeError("Failed to fetch")));
    const e = (await api.get("/dashboard").catch((x: unknown) => x)) as ApiError;
    expect(e.status).toBe(0);
    expect(e.code).toBe("network");
  });

  it("signals a lost session on 401, but not a wrong password", async () => {
    const lost = vi.fn();
    setUnauthenticatedHandler(lost);
    mockFetch(respond(401, { error: { code: "invalid_credentials", message: "no" } }));
    await api.post("/auth/login", { body: {} }).catch(() => undefined);
    expect(lost).not.toHaveBeenCalled();
    mockFetch(respond(401, { error: { code: "unauthenticated", message: "sign in" } }));
    const e = (await api.get("/dashboard").catch((x: unknown) => x)) as ApiError;
    expect(e.isUnauthenticated).toBe(true);
    expect(lost).toHaveBeenCalledTimes(1);
  });
});
