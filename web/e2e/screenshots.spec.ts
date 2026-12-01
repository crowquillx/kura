import { mkdirSync } from "node:fs";
import { join } from "node:path";
import type { Page } from "@playwright/test";
import { expect, signInByApi, test } from "./fixtures";
import { realSeedAvailable, SCREENSHOTS } from "./harness";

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
