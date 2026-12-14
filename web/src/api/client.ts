import type { paths } from "./schema";

/**
 * Typed fetch client for the Kura API.
 *
 * Authentication is the `kura_session` cookie. The server's CSRF rule
 * (internal/api/auth.go, checkCSRF) is not a token: a cookie-authenticated
 * request that changes state must carry `Sec-Fetch-Site: same-origin` or an
 * `Origin` naming the server. Browsers add those headers themselves and a
 * script cannot set them, so the client's part is to never leave the origin:
 * every request is sent with `mode: "same-origin"` and
 * `credentials: "same-origin"`, and bodies are always `application/json`
 * (the only media type the server accepts).
 */

export const API_PREFIX = "/api/v1";

type Method = "get" | "post" | "put" | "patch" | "delete";

/** Paths of the OpenAPI document that define the given method. */
export type PathFor<M extends Method> = {
  [P in keyof paths]: paths[P] extends Record<M, infer Op> ? (Op extends object ? P : never) : never;
}[keyof paths];

export type QueryValue = string | number | boolean | null | undefined;

export interface RequestOptions {
  /** Values for `{name}` placeholders in the path. */
  params?: Record<string, string | number>;
  query?: Record<string, QueryValue>;
  body?: unknown;
  signal?: AbortSignal;
}

export interface ErrorBody {
  error: { code: string; message: string; details?: unknown };
}

/** An error answered by the API, or a failure to reach it (`status` 0). */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly details: unknown;
  /** Seconds, from `Retry-After`, when the server sent one. */
  readonly retryAfter: number | undefined;

  constructor(status: number, code: string, message: string, details?: unknown, retryAfter?: number) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.details = details;
    this.retryAfter = retryAfter;
  }

  /** Field problems of a `validation_failed` error: `{field: problem}`. */
  get fields(): Record<string, string> {
    const d = this.details;
    if (d && typeof d === "object" && "fields" in d) {
      const f = (d as { fields: unknown }).fields;
      if (f && typeof f === "object") return f as Record<string, string>;
    }
    return {};
  }

  get isUnauthenticated(): boolean {
    return this.status === 401;
  }
}

/** A sentence for a person: the message, plus field problems when present. */
export function describeError(err: unknown): string {
  if (err instanceof ApiError) {
    const fields = Object.entries(err.fields);
    if (fields.length > 0) return fields.map(([k, v]) => `${k}: ${v}`).join("; ");
    return err.message;
  }
  if (err instanceof Error) return err.message;
  return "Something went wrong.";
}

let onUnauthenticated: (() => void) | undefined;

/** Registers what happens when an authenticated call answers 401. */
export function setUnauthenticatedHandler(fn: (() => void) | undefined): void {
  onUnauthenticated = fn;
}

export function buildUrl(path: string, opts: Pick<RequestOptions, "params" | "query"> = {}): string {
  let p = path;
  for (const [name, value] of Object.entries(opts.params ?? {})) {
    p = p.replace(`{${name}}`, encodeURIComponent(String(value)));
  }
  const qs = new URLSearchParams();
  for (const [name, value] of Object.entries(opts.query ?? {})) {
    if (value === undefined || value === null || value === "") continue;
    qs.set(name, String(value));
  }
  const s = qs.toString();
  return API_PREFIX + p + (s ? `?${s}` : "");
}

async function toError(res: Response): Promise<ApiError> {
  const retryRaw = res.headers.get("Retry-After");
  const retryAfter = retryRaw && /^\d+$/.test(retryRaw) ? Number(retryRaw) : undefined;
  let body: unknown;
  try {
    body = await res.json();
  } catch {
    body = undefined;
  }
  if (body && typeof body === "object" && "error" in body) {
    const e = (body as ErrorBody).error;
    if (e && typeof e.code === "string") {
      return new ApiError(res.status, e.code, e.message || res.statusText, e.details, retryAfter);
    }
  }
  return new ApiError(res.status, `http_${res.status}`, res.statusText || `HTTP ${res.status}`, undefined, retryAfter);
}

export async function request<T>(method: Method, path: string, opts: RequestOptions = {}): Promise<T> {
  const headers: Record<string, string> = { Accept: "application/json" };
  const init: RequestInit = {
    method: method.toUpperCase(),
    credentials: "same-origin",
    mode: "same-origin",
    cache: "no-store",
    headers,
    signal: opts.signal ?? null,
  };
  if (opts.body !== undefined) {
    headers["Content-Type"] = "application/json";
    init.body = JSON.stringify(opts.body);
  }
  let res: Response;
  try {
    res = await fetch(buildUrl(path, opts), init);
  } catch (cause) {
    if (cause instanceof DOMException && cause.name === "AbortError") throw cause;
    throw new ApiError(0, "network", "The server could not be reached.");
  }
  if (!res.ok) {
    const err = await toError(res);
    // A failed sign-in is a 401 too; it is not a lost session.
    if (err.status === 401 && err.code !== "invalid_credentials") onUnauthenticated?.();
    throw err;
  }
  if (res.status === 204) return undefined as T;
  const type = res.headers.get("Content-Type") ?? "";
  if (!type.includes("json")) return (await res.text()) as T;
  return (await res.json()) as T;
}

export const api = {
  get: <T>(path: PathFor<"get">, opts?: Omit<RequestOptions, "body">) => request<T>("get", path, opts),
  post: <T>(path: PathFor<"post">, opts?: RequestOptions) => request<T>("post", path, opts),
  put: <T>(path: PathFor<"put">, opts?: RequestOptions) => request<T>("put", path, opts),
  patch: <T>(path: PathFor<"patch">, opts?: RequestOptions) => request<T>("patch", path, opts),
  delete: <T = void>(path: PathFor<"delete">, opts?: RequestOptions) => request<T>("delete", path, opts),
};
