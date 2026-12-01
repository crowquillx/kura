import { test as base, expect, type Page } from "@playwright/test";
import { ADMIN, realSeedAvailable, type Running, seed, type SeedName, start } from "./harness";

export interface Options {
  seedName: SeedName;
}

/**
 * `server` is one seeded Kura process per worker and seed. Tests that ask
 * for the real seed are skipped when local/ is absent.
 */
export const test = base.extend<{ violations: string[]; server: Running }, Options & { maybeServer: Running | null }>({
  seedName: ["synthetic", { option: true, scope: "worker" }],
  maybeServer: [
    async ({ seedName }, use) => {
      if (seedName === "real" && !realSeedAvailable()) {
        await use(null);
        return;
      }
      const running = await start(seed(seedName));
      await use(running);
      await running.stop();
    },
    { scope: "worker", timeout: 120_000 },
  ],
  server: async ({ maybeServer }, use) => {
    test.skip(maybeServer === null, "the private manifest under local/ is absent");
    await use(maybeServer as Running);
  },
  baseURL: async ({ maybeServer }, use) => {
    await use(maybeServer?.baseURL);
  },
  // Every Content-Security-Policy refusal the page reports, from the
  // browser's own event and from the console.
  violations: async ({ page }, use) => {
    const seen: string[] = [];
    await page.exposeFunction("__kuraCsp", (text: string) => {
      seen.push(text);
    });
    await page.addInitScript(() => {
      document.addEventListener("securitypolicyviolation", (e) => {
        (window as unknown as { __kuraCsp: (s: string) => void }).__kuraCsp(`${e.violatedDirective} blocked ${e.blockedURI || "inline"}`);
      });
    });
    page.on("console", (m) => {
      if (/content security policy|refused to (load|execute|apply|connect)/i.test(m.text())) seen.push(m.text());
    });
    page.on("pageerror", (e) => seen.push(`pageerror: ${e.message}`));
    await use(seen);
  },
});

export { expect };

/** Creates the administrator and signs in through the API, for tests that are not about that. */
export async function signInByApi(page: Page, baseURL: string): Promise<void> {
  const headers = { Origin: baseURL };
  const status = await page.request.get("/api/v1/setup/status");
  if (((await status.json()) as { needs_setup: boolean }).needs_setup) {
    expect((await page.request.post("/api/v1/setup", { data: ADMIN, headers })).status()).toBe(201);
  }
  expect((await page.request.post("/api/v1/auth/login", { data: ADMIN, headers })).ok()).toBe(true);
}

export function count(text: string | null): number {
  return Number((text ?? "").replace(/[^\d.-]/g, ""));
}
