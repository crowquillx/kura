import { count, expect, test } from "./fixtures";
import { ADMIN } from "./harness";

/**
 * The main journey against a real server, run once per seed (a Playwright project each): the small synthetic
 * one that always runs, and the private real-library manifest when local/
 * holds it (6 anime, 18 review items).
 */
{
  test.describe("journey", () => {
    test.describe.configure({ mode: "serial" });

    test("setup, sign in, dashboard, library, review by keyboard, live update, plan preview", async ({ page, context, server, seedName, violations }) => {
      const { report, reviewCount, assetTotal, presentationDir } = server.seeded;
      // Expected numbers come from `kura report` on the same data directory,
      // so the test follows the identifier as it changes. The real library
      // has 6 anime; how many of its files need review depends on the rules.
      if (seedName === "real") expect(report.anime).toBe(6);
      expect(reviewCount, "the seed must leave something to review").toBeGreaterThan(0);

      // First run: no account exists, so every address leads to setup.
      await page.goto("/");
      await expect(page).toHaveURL(/\/setup$/);
      await page.getByLabel("Username").fill(ADMIN.username);
      await page.getByLabel("Password", { exact: true }).fill(ADMIN.password);
      await page.getByLabel("Password again").fill(ADMIN.password);
      await page.getByRole("button", { name: "Create account" }).click();
      await expect(page).toHaveURL(/\/welcome/);
      await expect(page.getByRole("heading", { name: "Welcome to Kura" })).toBeVisible();
      // The wizard reads progress from the server: the seed loaded datasets and scanned.
      await expect(page.getByRole("list", { name: "Setup steps" }).getByRole("button", { name: /Step 1\s*, done/ })).toBeVisible();

      // Sign out, then in again.
      await page.getByRole("button", { name: "Sign out" }).click();
      await expect(page).toHaveURL(/\/login/);
      await page.getByLabel("Username").fill(ADMIN.username);
      await page.getByLabel("Password").fill("wrong-password-123");
      await page.getByRole("button", { name: "Sign in" }).click();
      await expect(page.getByRole("alert")).toContainText("do not match");
      await page.getByLabel("Password").fill(ADMIN.password);
      await page.getByRole("button", { name: "Sign in" }).click();
      await expect(page.getByRole("heading", { name: "Dashboard" })).toBeVisible();

      // Dashboard totals equal `kura report`.
      await expect(page.getByTestId("stat-anime")).toHaveText(String(report.anime));
      expect(count(await page.getByTestId("stat-episodes").textContent())).toBe(report.episodes);
      expect(count(await page.getByTestId("stat-assets").textContent())).toBe(assetTotal);
      expect(count(await page.getByTestId("stat-review").textContent())).toBe(reviewCount);
      await expect(page.getByTestId("stat-content-opens")).toHaveText("0");
      await expect(page.getByTestId("stat-content-bytes")).toHaveText("0 B");
      // Serving the dashboard probes the roots, so the live counter can only have grown.
      expect(count(await page.getByTestId("stat-metadata-calls").textContent())).toBeGreaterThanOrEqual(report.io_total.metadata_calls);

      // Library.
      await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Library" }).click();
      await expect(page.getByTestId("anime-card")).toHaveCount(report.anime);
      await page.getByRole("button", { name: "Table" }).click();
      await expect(page.getByTestId("library-table").locator("tbody tr")).toHaveCount(report.anime);
      await page.reload();
      await expect(page.getByTestId("library-table")).toBeVisible(); // the view choice persisted
      await page.getByRole("button", { name: "Poster grid" }).click();

      // Anime detail, and the "why" drawer of a file.
      await page.getByTestId("anime-card").filter({ has: page.getByText(/^Naruto/) }).first().click();
      await expect(page.getByRole("heading", { level: 1, name: /Naruto/ })).toBeVisible();
      await expect(page.getByTestId("anidb-id")).toHaveText("AniDB 239");
      await expect(page.getByTestId("episode-group-R")).toBeVisible();
      await page.getByRole("button", { name: /^Why:/ }).first().click();
      const drawer = page.getByRole("dialog", { name: "Why this file is this episode" });
      await expect(drawer.getByTestId("evidence-table")).toBeVisible();
      await expect(drawer.locator(".tok").first()).toBeVisible();
      await page.keyboard.press("Escape");
      await expect(drawer).toBeHidden();

      // A second tab stays on the dashboard, to watch it change without a reload.
      const watcher = await context.newPage();
      await watcher.goto("/");
      await expect(watcher.getByTestId("stat-review")).toHaveText(String(reviewCount));
      await expect(watcher.getByTestId("connection-state").first()).toHaveAttribute("data-state", "open");

      // Review queue, by keyboard.
      await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: /Review/ }).click();
      await expect(page.getByTestId("review-total")).toHaveText(String(reviewCount));
      await expect(page.getByTestId("review-list").locator("[data-review-id]")).toHaveCount(reviewCount);
      const detail = page.getByTestId("review-detail");
      await expect(detail.getByTestId("candidate").first()).toBeVisible();
      await expect(detail.locator(".tok[data-family='episode']").first()).toBeVisible();
      const firstId = await detail.getAttribute("data-id");
      if (reviewCount > 1) {
        await page.keyboard.press("j");
        await expect(detail).not.toHaveAttribute("data-id", firstId ?? "");
        await page.keyboard.press("k");
        await expect(detail).toHaveAttribute("data-id", firstId ?? "");
      }
      await page.keyboard.press("1");
      await expect(page.getByRole("status").filter({ hasText: /Confirmed as/ })).toBeVisible();
      if (reviewCount > 1) {
        await expect(page.getByTestId("review-total")).toHaveText(String(reviewCount - 1));
        await expect(detail).not.toHaveAttribute("data-id", firstId ?? "");
      } else {
        await expect(page.getByText("The queue is empty")).toBeVisible();
      }

      // The other tab follows through the event stream.
      await expect(watcher.getByTestId("stat-review")).toHaveText(String(reviewCount - 1));
      await expect(watcher.getByTestId("recent-activity").locator("[data-kind='identification.decided']").first()).toBeVisible();
      await watcher.close();

      // Presentation and its plan preview.
      await page.goto("/settings/presentations");
      await page.getByRole("button", { name: "Add presentation" }).click();
      const form = page.getByRole("dialog", { name: "Add presentation" });
      await form.getByLabel("Name").fill("anidb");
      await form.getByLabel("Root path").fill(presentationDir);
      await form.getByRole("button", { name: "Create presentation" }).click();
      await page.getByTestId("presentation-anidb").getByRole("button", { name: "Preview plan" }).click();
      const plan = page.getByRole("dialog", { name: /Publish plan: anidb/ });
      await expect(plan.getByTestId("plan-preview")).toBeVisible();
      expect(count(await plan.locator("[data-op='create_link']").textContent())).toBeGreaterThan(0);
      await expect(plan.getByTestId("plan-ops-sample").locator("li").first()).toBeVisible();
      await expect(plan.getByRole("button", { name: "Publish", exact: true })).toBeEnabled();

      expect(violations, "no Content-Security-Policy violation and no page error").toEqual([]);
    });

    test("the served interface carries the strict policy and only external scripts", async ({ page, server }) => {
      const res = await page.request.get(`${server.baseURL}/login`);
      const csp = res.headers()["content-security-policy"] ?? "";
      expect(csp).toContain("script-src 'self'");
      const html = await res.text();
      expect(html).not.toMatch(/<script(?![^>]*\ssrc=)[^>]*>/);
      expect(html).not.toMatch(/<style/);
      expect(html).not.toMatch(/https?:\/\//);
    });
  });
}
