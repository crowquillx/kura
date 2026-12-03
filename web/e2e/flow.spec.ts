import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { allowLoopback, count, expect, signInByApi, test } from "./fixtures";
import { ADMIN } from "./harness";
import { FAKE_ITEMS, FAKE_KEY } from "./torznab-fake";

const FRIEREN = "[SubsPlease] Sousou no Frieren - 03 (1080p) [8C5B2A1F].mkv";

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
      // The remote I/O counters are on the System page, with the scheduled tasks.
      await page.goto("/system");
      await expect(page.getByTestId("system-tasks")).toBeVisible();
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

    /*
     * The acquisition screens. internal/testfakes is a Go test package with no
     * command to run it, so nothing here talks to the Go fakes. The indexer is
     * the small Torznab stand-in of torznab-fake.ts; the backend is a manual
     * directory, which needs no service at all. No Decypharr, qBittorrent or
     * SABnzbd form is driven past the server's validation, and no download
     * completes: the grabbed release ends in "failed" for want of a backend
     * that takes torrents, which is what the real server answers.
     */
    test("indexer, backend, profile, explain, monitor, wanted, interactive search, acquisition", async ({ page, server, indexer, seedName, violations }) => {
      test.skip(seedName !== "synthetic", "written against the synthetic seed, where episode 5 of the one show is missing");
      await signInByApi(page, server.baseURL);
      await allowLoopback(page, server.baseURL);

      // Indexer: the empty state, the server's validation, then one that works.
      await page.goto("/settings/indexers");
      await expect(page.getByText("No indexers")).toBeVisible();
      await page.getByRole("button", { name: "Add indexer" }).click();
      const addIndexer = page.getByRole("dialog", { name: "Add indexer" });
      await expect(addIndexer.getByTestId("api-key-state")).toHaveText("No key is set.");
      await addIndexer.getByLabel("Kind").selectOption("torznab");
      await addIndexer.getByLabel("Name").fill("Fake indexer");
      await addIndexer.getByLabel("Torznab URL").fill("ftp://indexer.invalid/api");
      await addIndexer.getByRole("button", { name: "Add indexer" }).click();
      await expect(addIndexer.getByText("base_url must use http or https")).toBeVisible();
      await addIndexer.getByLabel("Torznab URL").fill(indexer.url);
      await addIndexer.getByLabel("API key").fill(FAKE_KEY);
      await addIndexer.getByRole("button", { name: "Add indexer" }).click();
      const indexerRow = page.getByTestId("indexer-Fake indexer");
      await expect(indexerRow.getByText("API key set")).toBeVisible();
      await indexerRow.getByRole("button", { name: "Test" }).click();
      await expect(indexerRow.getByTestId("indexer-test")).toContainText("The indexer answered");
      await expect(indexerRow.getByTestId("indexer-capabilities")).toContainText("q, season, ep");
      // The key is write-only: the edit form says one is set and shows nothing.
      await indexerRow.getByRole("button", { name: "Edit" }).click();
      const editIndexer = page.getByRole("dialog", { name: "Edit Fake indexer" });
      await expect(editIndexer.getByTestId("api-key-state")).toHaveText("A key is set. Leave empty to keep it.");
      await expect(editIndexer.getByLabel("API key")).toHaveValue("");
      expect(await page.content()).not.toContain(FAKE_KEY);
      await page.keyboard.press("Escape");

      // Backend: validation of a Decypharr form, then a manual directory.
      await page.goto("/settings/backends");
      await expect(page.getByText("No download backends")).toBeVisible();
      await expect(page.getByText("No destructive call has been made")).toBeVisible();
      await page.getByRole("button", { name: "Add backend" }).click();
      const addBackend = page.getByRole("dialog", { name: "Add backend" });
      await expect(addBackend.getByText("Used only when the cached-only backend says a release is not cached and the profile allows downloading.")).toBeVisible();
      await expect(addBackend.getByTestId("secret-state")).toHaveText("No secret is set.");
      await addBackend.getByLabel("Name").fill("Manual");
      await addBackend.getByLabel("Server URL").fill("http://decypharr.invalid:8282");
      await addBackend.getByLabel("API token").fill("not-a-real-token");
      await addBackend.getByLabel("Download folder as Kura sees it").fill("relative/path");
      await addBackend.getByRole("button", { name: "Add backend" }).click();
      await expect(addBackend.getByText("download_dir must be an absolute path")).toBeVisible();
      await addBackend.getByLabel("Kind").selectOption("manual");
      await expect(addBackend.getByLabel("Server URL")).toHaveCount(0);
      await addBackend.getByLabel("Directory").fill(server.seeded.presentationDir);
      await addBackend.getByRole("button", { name: "Add backend" }).click();
      const backendRow = page.getByTestId("backend-Manual");
      await expect(backendRow).toBeVisible();
      await backendRow.getByRole("button", { name: "Test" }).click();
      await expect(backendRow.getByTestId("backend-test")).toContainText("The backend answered");
      await expect(page.getByTestId("capability-matrix").locator("td[data-cap='Kura can submit']")).toHaveText("no");
      await expect(page.getByTestId("capability-matrix").locator("td[data-cap='Takes']")).toHaveText("manual");

      // Quality profile: from the default, reordered by keyboard, checked by the server.
      await page.goto("/settings/quality");
      await expect(page.getByText("No quality profiles")).toBeVisible();
      await page.getByRole("button", { name: "New profile from the default" }).click();
      const validity = page.getByTestId("profile-validity");
      await expect(validity).toHaveAttribute("data-valid", "true");
      await page.getByLabel("Profile name").fill("Default");
      const tiers = page.getByTestId("source-tiers").locator("li code");
      await expect(tiers).toHaveText(["bd_remux", "bd", "web_dl", "webrip", "dvd", "tv"]);
      await page.getByRole("button", { name: "Move WEB-DL up" }).focus();
      await page.keyboard.press("Enter");
      await expect(tiers).toHaveText(["bd_remux", "web_dl", "bd", "webrip", "dvd", "tv"]);
      await expect(page.getByRole("button", { name: "Move WEB-DL up" })).toBeFocused();
      await page.keyboard.press("Alt+ArrowDown");
      await expect(tiers).toHaveText(["bd_remux", "bd", "web_dl", "webrip", "dvd", "tv"]);
      await page.getByLabel("Minimum", { exact: true }).fill("2160");
      await expect(validity).toHaveAttribute("data-valid", "false");
      await expect(page.getByTestId("profile-problems")).toContainText("min is above max");
      await expect(page.getByRole("button", { name: "Create profile" })).toBeDisabled();
      await page.getByLabel("Minimum", { exact: true }).fill("480");
      await expect(validity).toHaveAttribute("data-valid", "true");
      await page.getByRole("button", { name: "Create profile" }).click();
      await expect(page).toHaveURL(/\/settings\/quality\?profile=\d+$/);
      await expect(page.getByRole("button", { name: "Save profile" })).toBeVisible();

      // Explain a release.
      await page.getByRole("tab", { name: "Explain a release" }).click();
      await page.getByLabel("Release title").fill(FRIEREN);
      await page.getByLabel("Size", { exact: true }).fill("1380");
      await page.getByRole("button", { name: "Explain" }).click();
      const attrs = page.getByTestId("attr-table");
      await expect(attrs.locator("tr[data-attr='group']")).toContainText("SubsPlease");
      await expect(attrs.locator("tr[data-attr='group']")).toHaveAttribute("data-provenance", "parsed");
      await expect(attrs.locator("tr[data-attr='resolution']")).toContainText("1080");
      await expect(attrs.locator("tr[data-attr='audio_languages']")).toHaveAttribute("data-provenance", "inferred");
      await expect(attrs.locator("tr[data-attr='source']")).toHaveAttribute("data-provenance", "unknown");
      await expect(page.getByTestId("decision")).toContainText("accepted");
      await expect(page.getByTestId("score-breakdown").locator("tr[data-rule='resolution_preferred']")).toContainText("+100,000");
      expect(count(await page.getByTestId("score-total").textContent())).toBeGreaterThan(0);

      // Monitor, on the anime's own page.
      await page.goto("/library");
      await page.getByTestId("anime-card").filter({ has: page.getByText(/^Naruto/) }).first().click();
      const monitor = page.getByTestId("monitor-card");
      await expect(monitor.getByText("not monitored")).toBeVisible();
      await monitor.getByLabel("Monitor", { exact: true }).selectOption("missing");
      await expect(monitor.getByLabel("Quality profile")).toContainText("Default");
      await monitor.getByRole("button", { name: "Start monitoring" }).click();
      await expect(monitor.getByText("monitored", { exact: true })).toBeVisible();
      await expect(monitor.getByTestId("wanted-list")).toBeVisible();

      // Wanted, across monitored anime.
      await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Wanted" }).click();
      await expect(page).toHaveURL(/\/wanted$/);
      const wanted = page.getByTestId("wanted-monitor");
      await expect(wanted).toHaveCount(1);
      await expect(wanted.getByRole("link", { name: "Naruto", exact: true })).toBeVisible();
      await expect(wanted.getByTestId("wanted-episode").first()).toBeVisible();
      await expect.poll(async () => count(await page.getByTestId("wanted-total").textContent())).toBeGreaterThan(0);

      // Interactive search for one wanted episode, answered by the stand-in indexer.
      await wanted.getByTestId("wanted-episode").filter({ hasText: /^5 · missing$/ }).click();
      await expect(page).toHaveURL(/\/search\/239\?kind=R&number=5$/);
      const rows = page.getByTestId("candidate-row");
      // Six queries at the indexer's request rate take a few seconds.
      await expect(rows).toHaveCount(FAKE_ITEMS.length, { timeout: 45_000 });
      expect(indexer.requests.some((r) => r.includes("t=search"))).toBe(true);
      await page.getByTestId("query-plan").locator("summary").click();
      await expect(page.getByTestId("query-plan").locator("tbody tr").first()).toBeVisible();
      const offTarget = rows.filter({ hasText: "Naruto Shippuuden" });
      await expect(offTarget).toHaveAttribute("data-off-target", "true");
      await expect(offTarget.getByText(/off target · AniDB \d+/)).toBeVisible();
      await offTarget.getByRole("button", { name: /^Grab / }).click();
      const confirm = page.getByRole("dialog", { name: "Grab a release for another anime?" });
      await expect(confirm.getByRole("alert")).toContainText("Off target");
      await confirm.getByRole("button", { name: "Cancel" }).click();
      const rejected = rows.filter({ hasText: "[DeadFish]" });
      await expect(rejected.getByTestId("candidate-rejections").getByRole("button", { name: "Group rejected" })).toBeVisible();
      await rejected.getByRole("button", { name: /show the breakdown/ }).click();
      await expect(page.getByTestId("candidate-detail").getByTestId("score-breakdown")).toBeVisible();

      // Grab the plan's choice and follow it to its history.
      const chosen = rows.filter({ hasText: "Plan's choice" });
      await expect(chosen).toHaveCount(1);
      await chosen.getByRole("button", { name: /^Grab / }).click();
      await chosen.getByRole("link", { name: "Grabbed · open" }).click();
      await expect(page).toHaveURL(/\/acquisitions\/\d+$/);
      const detail = page.getByTestId("acquisition-detail");
      await expect(detail.getByTestId("acquisition-timeline").locator("li").first()).toContainText("Grabbed by a person");
      // No backend takes torrents here, and the page says exactly that.
      await expect(detail.getByTestId("acquisition-state").first()).toHaveAttribute("data-state", "failed");
      await expect(detail.getByTestId("acquisition-timeline").locator("li[data-to='failed']")).toContainText("No backend");
      await expect(detail.getByTestId("candidates-tried").locator("li").first()).toContainText("current");
      await expect(detail.getByRole("button", { name: "Retry" })).toBeVisible();

      // Activity lists it, and the dashboard counts it.
      await page.goto("/activity");
      await expect(page.getByTestId("queue-row").first()).toHaveAttribute("data-state", "failed");
      await page.goto("/activity?tab=blocklist");
      await expect(page.getByText("The blocklist is empty").or(page.getByTestId("blocklist-table"))).toBeVisible();
      await page.goto("/activity?tab=rss");
      await expect(page.getByTestId("rss-status")).toContainText("Fake indexer");
      await page.goto("/");
      expect(count(await page.getByTestId("stat-acq-failed").textContent())).toBeGreaterThanOrEqual(1);
      await expect(page.getByTestId("stat-acq-in-flight")).toHaveText("0");

      // The wizard has the three steps for automatic downloads early, and reads them as done.
      await page.goto("/welcome?step=indexer");
      await expect(page.getByTestId("welcome-indexer")).toContainText("for automatic downloads");
      await expect(page.getByRole("list", { name: "Setup steps" }).getByRole("button", { name: /Step 3\s*, done/ })).toBeVisible();
      await expect(page.getByRole("list", { name: "Setup steps" }).getByRole("button", { name: /Step 7\s*, done/ })).toBeVisible();

      expect(violations, "no Content-Security-Policy violation and no page error").toEqual([]);
    });

    /*
     * The screens for what the back end gained on 2026-12-01. Nothing here
     * leaves the machine: "Refresh now" and "Refresh metadata" are not
     * pressed, because they would ask AniList and ani.zip, and AniDB stays
     * unconfigured. No reference root exists in this seed, so the ownership
     * list is driven in its empty state only.
     */
    test("metadata and AniDB settings, ownership conflicts, backups, undo, shows of a presentation", async ({ page, server, seedName, violations }) => {
      test.skip(seedName !== "synthetic", "written against the synthetic seed: one show, two review items");
      const { report, reviewCount, dir } = server.seeded;
      await signInByApi(page, server.baseURL);

      // Settings → Metadata: the status, both sources with their switches, the language order.
      await page.goto("/settings/metadata");
      await expect(page.getByTestId("metadata-status")).toBeVisible();
      await expect(page.getByTestId("metadata-library")).toHaveText(String(report.anime));
      await expect(page.getByTestId("metadata-with")).toHaveText("0"); // KURA_OFFLINE: a queued refresh reaches no service
      await expect(page.getByRole("checkbox", { name: "Use AniList" })).toBeChecked();
      await expect(page.getByRole("checkbox", { name: "Use ani.zip" })).toBeChecked();
      await expect(page.getByText(/unofficial, undocumented community service with no published terms/)).toBeVisible();
      const languages = page.getByRole("list", { name: "Title language order" }).locator("code");
      await expect(languages).toHaveText(["en", "x-jat", "ja"]);
      await page.getByRole("button", { name: "Move x-jat up" }).click();
      await expect(languages).toHaveText(["x-jat", "en", "ja"]);
      const titles = page.getByRole("form", { name: "Titles and franchises" });
      await expect(titles.getByText("1 unsaved change")).toBeVisible();
      await titles.getByRole("button", { name: "Save changes" }).click();
      await expect(page.getByRole("status").filter({ hasText: "Settings saved" })).toBeVisible();
      await page.reload();
      await expect(languages).toHaveText(["x-jat", "en", "ja"]);
      await titles.getByRole("button", { name: "Reset to default" }).click();
      await titles.getByRole("button", { name: "Save changes" }).click();
      await expect(languages).toHaveText(["en", "x-jat", "ja"]);
      // General no longer repeats what has a screen of its own.
      await page.goto("/settings/general");
      await expect(page.locator("[data-setting='acquire.owned_elsewhere']")).toBeVisible();
      await expect(page.locator("[data-setting^='metadata.']")).toHaveCount(0);

      // Settings → AniDB: off, with the guidance and a write-only password.
      await page.goto("/settings/anidb");
      await expect(page.getByTestId("anidb-status")).toHaveAttribute("data-state", "disabled");
      await expect(page.getByTestId("anidb-warning")).toHaveCount(0);
      await expect(page.getByTestId("anidb-guidance").getByRole("link", { name: /docs\/anidb\.md/ })).toHaveAttribute("href", /docs\/anidb\.md$/);
      await expect(page.getByTestId("anidb-password-state")).toHaveText("No password is stored.");
      await expect(page.getByRole("checkbox", { name: "Use AniDB" })).not.toBeChecked();

      // Ownership conflicts, from the dashboard card: nothing is owned elsewhere here.
      await page.goto("/");
      await expect(page.getByTestId("stat-ownership-conflicts")).toHaveText("0");
      await page.getByTestId("ownership-card").getByRole("link", { name: "Open the list" }).click();
      await expect(page).toHaveURL(/\/ownership$/);
      await expect(page.getByText("No ownership conflicts")).toBeVisible();
      await expect(page.getByTestId("ownership-total")).toHaveText("0 conflicts");
      await expect(page.getByTestId("owned-policy")).toHaveValue("refuse");
      // A reference root can be chosen, and the form says what one is.
      await page.goto("/settings/storage");
      await page.getByRole("button", { name: "Add storage root" }).click();
      const addRoot = page.getByRole("dialog", { name: "Add storage root" });
      await addRoot.getByLabel("Kind").selectOption("reference");
      await expect(addRoot.getByText(/A library another tool owns/)).toBeVisible();
      await expect(addRoot.getByLabel("Path as the media server sees it")).toHaveCount(0);
      await page.keyboard.press("Escape");

      // Backups: none, then one made now. The list follows the job through the event stream.
      await page.goto("/settings/backups");
      await expect(page.getByText("No backups yet")).toBeVisible();
      await expect(page.getByTestId("backup-key-statement")).toContainText("never contains the secret key file");
      await expect(page.getByTestId("secrets-locked")).toHaveCount(0);
      await page.getByTestId("backup-create").click();
      await expect(page.getByRole("status").filter({ hasText: "Backup queued" })).toBeVisible();
      const backup = page.getByTestId("backup-row");
      await expect(backup).toHaveCount(1, { timeout: 30_000 });
      const href = await backup.getByRole("link", { name: /^Download kura-/ }).getAttribute("href");
      expect(href).toMatch(/^\/api\/v1\/backups\/kura-.+\.tar$/);
      const archive = await page.request.get(href ?? "");
      expect(archive.status()).toBe(200);
      expect(archive.headers()["content-type"]).toContain("application/x-tar");

      // Undo. The first journey confirmed one file: it is listed as decided.
      await page.goto("/review?view=decided");
      await expect(page.getByTestId("decided-row")).toHaveCount(1);
      // A second decision in the queue, taken back from its notification.
      await page.goto("/review");
      await expect(page.getByTestId("review-total")).toHaveText(String(reviewCount - 1));
      await expect(page.getByTestId("review-detail").getByTestId("candidate").first()).toBeVisible();
      await page.keyboard.press("1");
      const confirmed = page.getByRole("status").filter({ hasText: /Confirmed as/ });
      await expect(confirmed).toBeVisible();
      await expect(page.getByTestId("review-total")).toHaveText(String(reviewCount - 2));
      await confirmed.getByRole("button", { name: "Undo" }).click();
      await expect(page.getByRole("status").filter({ hasText: "Decision undone" })).toBeVisible();
      await expect(page.getByTestId("review-total")).toHaveText(String(reviewCount - 1));
      // And the earlier one, from the list of decisions.
      await page.goto("/review?view=decided");
      await expect(page.getByTestId("decided-row")).toHaveCount(1);
      await page.getByTestId("decided-row").getByRole("button", { name: /^Undo the decision on/ }).click();
      await expect(page.getByRole("status").filter({ hasText: "Decision undone" })).toBeVisible();
      await expect(page.getByText("Nothing is confirmed")).toBeVisible();
      await page.getByRole("tab", { name: /Queue/ }).click();
      await expect(page.getByTestId("review-total")).toHaveText(String(reviewCount));

      // Settings → AniList: nothing is connected, Connect is not on offer yet, and outbound is off with the server's reason.
      await page.goto("/settings/anilist");
      const anilist = page.getByTestId("anilist-settings");
      await expect(anilist.getByTestId("anilist-connection")).toHaveAttribute("data-connected", "false");
      await expect(anilist.getByTestId("anilist-not-connected")).toContainText("No AniList account is connected.");
      await expect(anilist.getByTestId("anilist-connect")).toBeDisabled();
      await expect(anilist.getByTestId("anilist-list").first()).toBeVisible();
      await expect(anilist.getByRole("button", { name: "Dry run" })).toBeDisabled();
      await expect(anilist.getByRole("checkbox", { name: "Write watch progress and status back to AniList" })).toBeDisabled();
      await expect(anilist.getByTestId("anilist-outbound-reason")).toHaveText(/\S.{20,}/);
      await expect(anilist.getByTestId("anilist-auto-sequels")).toContainText("Nothing here is monitored automatically.");
      // The outcome of an OAuth callback is shown once and leaves the address.
      await page.goto("/settings/anilist?anilist=denied");
      await expect(page.getByTestId("anilist-outcome")).toHaveAttribute("data-outcome", "denied");
      await expect(page).toHaveURL(/\/settings\/anilist$/);
      await page.goto("/settings/general");
      await expect(page.locator("[data-setting^='anilist.']")).toHaveCount(0);

      // Settings → Notifications: a Discord webhook to an address nothing listens on. Host only, a failed test, gone again.
      await page.goto("/settings/notifications");
      await expect(page.getByText("No webhooks")).toBeVisible();
      await expect(page.getByTestId("webhook-facts")).toContainText("arrive as one message with a count");
      await page.getByRole("button", { name: "Add webhook" }).click();
      const hookForm = page.getByRole("form", { name: "Add webhook" });
      await hookForm.getByLabel("Name").fill("unreachable");
      await hookForm.getByLabel("Format").selectOption("discord");
      await expect(hookForm.getByTestId("webhook-secret-fields")).toHaveCount(0);
      await hookForm.getByLabel("URL").fill("http://127.0.0.1:9/hook-path-token");
      await hookForm.getByRole("button", { name: "Add webhook" }).click();
      const hookRow = page.getByTestId("webhook-unreachable");
      await expect(hookRow.getByTestId("webhook-host")).toHaveText(/^127\.0\.0\.1/);
      await expect(page.getByTestId("webhook-manager")).not.toContainText("hook-path-token");
      await expect(page.getByTestId("webhook-secret-once")).toHaveCount(0);
      await hookRow.getByRole("button", { name: "Test unreachable" }).click();
      await expect(hookRow.getByTestId("webhook-test")).toHaveAttribute("data-ok", "false", { timeout: 30_000 });
      await hookRow.getByRole("button", { name: "Deliveries of unreachable" }).click();
      await expect(page.getByRole("dialog", { name: "Deliveries of unreachable" }).getByTestId("webhook-deliveries")).toBeVisible();
      await page.keyboard.press("Escape");
      await hookRow.getByRole("button", { name: "Delete unreachable" }).click();
      await page.getByRole("dialog", { name: "Delete unreachable?" }).getByRole("button", { name: "Delete webhook" }).click();
      await expect(page.getByText("No webhooks")).toBeVisible();

      // Shows of the franchise presentation: none are stored before the first publish.
      await page.goto("/settings/presentations");
      const presentation = page.getByTestId("presentation-anidb");
      await expect(presentation.getByText("Franchise mode")).toBeVisible();
      await presentation.getByRole("button", { name: "Shows" }).click();
      await expect(page).toHaveURL(/\/settings\/presentations\?shows=\d+$/);
      const shows = page.getByTestId("shows-view");
      await expect(shows.getByText("No shows are stored yet")).toBeVisible();
      await shows.getByRole("button", { name: "Preview plan" }).click();
      const plan = page.getByRole("dialog", { name: /Publish plan: anidb/ });
      await expect(plan.getByTestId("plan-new-layout")).toContainText("1 new show");
      await plan.getByRole("button", { name: "Publish", exact: true }).click();
      await expect(page.getByRole("status").filter({ hasText: "Publish queued" })).toBeVisible();
      // The publish stores the layout; the view follows the job.
      const stored = shows.getByTestId("stored-show");
      await expect(stored).toHaveCount(1, { timeout: 30_000 });
      await expect(stored.getByText("frozen")).toBeVisible();
      await expect(stored.getByTestId("stored-season")).toHaveCount(1);
      await expect(stored.getByRole("button", { name: "Renumber Naruto" })).toBeDisabled();
      // An explicit rename, behind its preview.
      await stored.getByRole("button", { name: "Rename Naruto", exact: true }).click();
      const rename = page.getByRole("dialog", { name: "Rename Naruto" });
      await expect(rename).toContainText("Nothing moves on disk now");
      // The preview is the server's dry run: it is there when the dialog opens, and again for what was typed.
      await expect(rename.getByTestId("layout-preview")).toBeVisible();
      await rename.getByLabel("Show title").fill("Naruto Classic");
      await rename.getByLabel("Year").fill("2002");
      await expect(rename.getByTestId("layout-preview-show")).toContainText("Naruto Classic (2002)");
      await expect(rename.getByTestId("layout-preview")).toContainText("What the next publish would do");
      await rename.getByRole("button", { name: "Rename show" }).click();
      await expect(page.getByRole("status").filter({ hasText: "Show renamed" })).toBeVisible();
      // The title and, in this seed, the folder derived from it.
      await expect(stored.getByText("Naruto Classic (2002)", { exact: true }).first()).toBeVisible();
      await expect(shows.getByTestId("layout-changed")).toBeVisible();
      await shows.getByTestId("layout-changed").getByRole("button", { name: "Preview plan" }).click();
      await expect(page.getByRole("dialog", { name: /Publish plan: anidb/ }).getByTestId("plan-preview")).toBeVisible();
      await page.keyboard.press("Escape");
      await shows.getByRole("button", { name: "Presentations" }).click();
      await expect(page).toHaveURL(/\/settings\/presentations$/);

      // Convert: the dialog plans the conversion on the server first; cancelling changes nothing.
      await presentation.getByRole("button", { name: "Convert to AniDB…" }).click();
      const convert = page.getByRole("dialog", { name: "Convert anidb to AniDB mode" });
      await expect(convert.getByTestId("conversion-plan")).toContainText("A dry run: nothing was changed.");
      await expect(convert.getByRole("button", { name: "Convert", exact: true })).toBeEnabled();
      await convert.getByRole("button", { name: "Cancel" }).click();
      await expect(presentation.getByText("Franchise mode")).toBeVisible();

      // Delete: a presentation that owns nothing goes at once; one that owns links is refused first.
      const scratch = join(dir, "scratch-presentation");
      mkdirSync(scratch);
      const made = await page.request.post("/api/v1/presentations", { data: { name: "scratch", root_path: scratch, mode: "anidb" }, headers: { Origin: server.baseURL } });
      expect(made.status()).toBe(201);
      await page.reload();
      await page.getByTestId("presentation-scratch").getByRole("button", { name: "Delete" }).click();
      await page.getByRole("dialog", { name: "Delete scratch?" }).getByRole("button", { name: "Delete presentation" }).click();
      await expect(page.getByTestId("presentation-scratch")).toHaveCount(0);
      await presentation.getByRole("button", { name: "Delete" }).click();
      const del = page.getByRole("dialog", { name: "Delete anidb?" });
      await del.getByRole("button", { name: "Delete presentation" }).click();
      await expect(del.getByTestId("in-use-counts")).toContainText("links");
      await expect(del.getByRole("button", { name: "Unpublish and delete" })).toBeDisabled();
      await del.getByRole("button", { name: "Cancel" }).click();
      await expect(presentation).toBeVisible();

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
