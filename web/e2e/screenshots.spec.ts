import { mkdirSync } from "node:fs";
import { join } from "node:path";
import type { Page } from "@playwright/test";
import { allowLoopback, expect, signInByApi, test } from "./fixtures";
import { realSeedAvailable, SCREENSHOTS } from "./harness";
import { FAKE_KEY } from "./torznab-fake";

/**
 * Screenshots for a person to look at: dark and light, desktop (1440) and
 * phone (390), of the five main screens. They are written to
 * local/screenshots/, which Git ignores. Taken from the real seed when
 * local/ holds it, from the synthetic one otherwise.
 */
const VIEWPORTS = { desktop: { width: 1440, height: 900 }, phone: { width: 390, height: 844 } } as const;
const THEMES = ["dark", "light"] as const;

async function noHorizontalScroll(page: Page, what: string): Promise<void> {
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(overflow, `${what}: the page must not scroll sideways`).toBeLessThanOrEqual(0);
}

test("screenshots @screenshots", async ({ browser, server, seedName }) => {
  test.skip(seedName === "synthetic" && realSeedAvailable(), "taken from the real seed instead");
  test.setTimeout(180_000);
  mkdirSync(SCREENSHOTS, { recursive: true });
  const baseURL = server.baseURL;

  const setup = await browser.newContext({ baseURL });
  const first = await setup.newPage();
  await signInByApi(first, baseURL);
  const headers = { Origin: baseURL };
  const list = (await (await first.request.get("/api/v1/presentations")).json()) as { items: { id: number }[] };
  if (list.items.length === 0) {
    const made = await first.request.post("/api/v1/presentations", { data: { name: "anidb", root_path: server.seeded.presentationDir }, headers });
    expect(made.status()).toBe(201);
  }
  const anime = (await (await first.request.get("/api/v1/anime?q=Naruto&sort=title")).json()) as { items: { id: number; title: string }[] };
  const animeId = (anime.items.find((a) => a.title === "Naruto") ?? anime.items[0])?.id ?? 1;
  const storageState = await setup.storageState();
  await setup.close();

  for (const theme of THEMES) {
    for (const [device, viewport] of Object.entries(VIEWPORTS)) {
      const context = await browser.newContext({ baseURL, viewport, colorScheme: theme, storageState, deviceScaleFactor: 1 });
      const page = await context.newPage();
      const shot = async (name: string, fullPage = false) => {
        await noHorizontalScroll(page, `${name} ${theme} ${device}`);
        await page.screenshot({ path: join(SCREENSHOTS, `${name}-${theme}-${device}.png`), fullPage, animations: "disabled" });
      };

      await page.goto("/");
      await expect(page.getByTestId("stat-anime")).toBeVisible();
      await expect(page.getByTestId("connection-state").first()).toHaveAttribute("data-state", "open");
      await shot("dashboard", true);

      await page.goto("/library");
      await expect(page.getByTestId("anime-card").first()).toBeVisible();
      await shot("library-grid", true);

      await page.goto(`/anime/${animeId}`);
      await expect(page.getByTestId("episode-row").first()).toBeVisible();
      await shot("anime-detail");

      await page.goto("/review");
      await expect(page.getByTestId("review-list")).toBeAttached();
      if (device === "phone") {
        await shot("review-queue-list");
        await page.getByTestId("review-list").locator("[data-review-id]").first().click();
      }
      await expect(page.getByTestId("review-detail").getByTestId("candidate").first()).toBeVisible();
      await expect(page.getByTestId("review-detail").locator(".tok").first()).toBeVisible();
      await shot("review-queue", device === "phone");

      await page.goto("/settings/presentations");
      await page.getByRole("button", { name: "Preview plan" }).first().click();
      await expect(page.getByTestId("plan-preview")).toBeVisible();
      await shot("plan-preview");

      await context.close();
    }
  }
});

/**
 * The acquisition screens, dark theme, desktop and phone. Always from the
 * synthetic seed: the releases come from the stand-in indexer of
 * torznab-fake.ts either way, and the acquisition shown is one that failed
 * because no backend takes torrents. Nothing in these pictures comes from a
 * live indexer or download client.
 */
test("acquisition screenshots @screenshots", async ({ browser, server, indexer, seedName }) => {
  test.skip(seedName !== "synthetic", "taken from the synthetic seed");
  test.setTimeout(180_000);
  mkdirSync(SCREENSHOTS, { recursive: true });
  const baseURL = server.baseURL;
  const headers = { Origin: baseURL };

  const setup = await browser.newContext({ baseURL });
  const first = await setup.newPage();
  await signInByApi(first, baseURL);
  await allowLoopback(first, baseURL);
  const api = first.request;
  const get = async <T>(path: string) => (await (await api.get(`/api/v1${path}`)).json()) as T;
  const post = async <T>(path: string, data: unknown) => {
    const res = await api.post(`/api/v1${path}`, { data, headers });
    expect(res.ok(), `${path}: ${await res.text()}`).toBe(true);
    return (await res.json()) as T;
  };

  // The earlier journey may have made all of this already; make only what is missing.
  if ((await get<{ total: number }>("/indexers")).total === 0) await post("/indexers", { name: "Fake indexer", kind: "torznab", base_url: indexer.url, api_key: FAKE_KEY });
  if ((await get<{ total: number }>("/backends")).total === 0) await post("/backends", { name: "Manual", kind: "manual", download_dir: server.seeded.presentationDir });
  let profiles = (await get<{ items: { id: number }[] }>("/quality-profiles")).items;
  if (profiles.length === 0) {
    const def = await get<{ document: unknown }>("/quality-profiles/default");
    await post("/quality-profiles", { name: "Default", document: def.document });
    profiles = (await get<{ items: { id: number }[] }>("/quality-profiles")).items;
  }
  const profileId = profiles[0]?.id ?? 1;
  if ((await get<{ total: number }>("/monitors")).total === 0) await post("/monitors", { aid: 239, mode: "missing", profile_id: profileId });
  let acquisitions = (await get<{ items: { id: number }[] }>("/acquisitions?limit=1")).items;
  if (acquisitions.length === 0) {
    const found = await post<{ search_id: string; candidates: { key: string; chosen: boolean }[] }>("/search", { aid: 239, episodes: [{ aid: 239, kind: "R", number: 5 }] });
    const pick = found.candidates.find((c) => c.chosen) ?? found.candidates[0];
    expect(pick, "the stand-in indexer answered with a release").toBeTruthy();
    await post("/search/grab", { search_id: found.search_id, key: pick?.key });
    acquisitions = (await get<{ items: { id: number }[] }>("/acquisitions?limit=1")).items;
  }
  const acquisitionId = acquisitions[0]?.id ?? 1;
  const anime = await get<{ items: { id: number; title: string }[] }>("/anime?q=Naruto&sort=title");
  const animeId = (anime.items.find((a) => a.title === "Naruto") ?? anime.items[0])?.id ?? 1;
  const storageState = await setup.storageState();
  await setup.close();

  const violations: string[] = [];
  for (const [device, viewport] of Object.entries(VIEWPORTS)) {
    const context = await browser.newContext({ baseURL, viewport, colorScheme: "dark", storageState, deviceScaleFactor: 1 });
    const page = await context.newPage();
    page.on("console", (m) => {
      if (/content security policy|refused to (load|execute|apply|connect)/i.test(m.text())) violations.push(m.text());
    });
    page.on("pageerror", (e) => violations.push(`pageerror: ${e.message}`));
    const shot = async (name: string, fullPage = true) => {
      await noHorizontalScroll(page, `${name} dark ${device}`);
      await page.screenshot({ path: join(SCREENSHOTS, `${name}-dark-${device}.png`), fullPage, animations: "disabled" });
    };

    await page.goto(`/settings/quality?profile=${profileId}`);
    await expect(page.getByTestId("profile-editor")).toBeVisible();
    await expect(page.getByTestId("profile-validity")).toHaveAttribute("data-valid", "true");
    await shot("profile-editor");

    await page.goto(`/settings/quality?profile=${profileId}&view=explain`);
    await page.getByLabel("Release title").fill("[SubsPlease] Sousou no Frieren - 03 (1080p) [8C5B2A1F].mkv");
    await page.getByLabel("Size", { exact: true }).fill("1380");
    await page.getByRole("button", { name: "Explain" }).click();
    await expect(page.getByTestId("score-breakdown")).toBeVisible();
    await shot("explain-panel");

    await page.goto("/search/239?kind=R&number=5");
    await expect(page.getByTestId("candidate-row").first()).toBeVisible({ timeout: 45_000 });
    await page.getByTestId("candidate-row").filter({ hasText: "[DeadFish]" }).getByRole("button", { name: /show the breakdown/ }).click();
    await expect(page.getByTestId("candidate-detail")).toBeVisible();
    await shot("search-results");

    await page.goto(`/acquisitions/${acquisitionId}`);
    await expect(page.getByTestId("acquisition-timeline")).toBeVisible();
    await shot("acquisition-detail");

    // The rest of the new screens, for the same look.
    await page.goto("/settings/indexers");
    await expect(page.getByTestId("indexer-Fake indexer")).toBeVisible();
    await shot("indexers");
    await page.goto("/settings/backends");
    await expect(page.getByTestId("capability-matrix")).toBeVisible();
    await shot("backends");
    await page.goto("/wanted");
    await expect(page.getByTestId("wanted-episode").first()).toBeVisible();
    await shot("wanted");
    await page.goto("/activity?tab=acquisitions");
    await expect(page.getByTestId("acquisition-row").first()).toBeVisible();
    await shot("acquisitions");
    await page.goto(`/anime/${animeId}`);
    await expect(page.getByTestId("monitor-control")).toBeVisible();
    await shot("anime-monitor");
    await page.goto("/");
    await expect(page.getByTestId("acquisitions-card")).toBeVisible();
    await shot("dashboard-acquisitions");
    await page.goto("/welcome?step=backend");
    await expect(page.getByTestId("welcome-backend")).toBeVisible();
    await shot("welcome-backend");

    await context.close();
  }
  expect(violations, "no Content-Security-Policy violation and no page error").toEqual([]);
});
