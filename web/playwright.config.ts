import { defineConfig, devices } from "@playwright/test";
import type { Options } from "./e2e/fixtures";

/**
 * End-to-end tests drive the real server: the Go binary with this build of
 * the interface embedded, started on a free port over a seeded temporary
 * data directory (see e2e/harness.ts). There is no dev server and no mock.
 */
export default defineConfig<object, Options>({
  testDir: "./e2e",
  globalSetup: "./e2e/global-setup.ts",
  fullyParallel: false,
  workers: 1,
  retries: 0,
  timeout: 90_000,
  expect: { timeout: 10_000 },
  reporter: [["list"]],
  outputDir: "test-results",
  // One project per seed. "synthetic" always runs; "real" needs the private
  // manifest under local/ and reports its tests as skipped without it.
  projects: [
    { name: "synthetic", use: { seedName: "synthetic" } },
    { name: "real", use: { seedName: "real" } },
  ],
  use: {
    ...devices["Desktop Chrome"],
    viewport: { width: 1440, height: 900 },
    trace: "retain-on-failure",
    // A system Chrome can stand in when the bundled browser cannot run.
    ...(process.env.KURA_E2E_CHROME ? { launchOptions: { executablePath: process.env.KURA_E2E_CHROME } } : {}),
  },
});
