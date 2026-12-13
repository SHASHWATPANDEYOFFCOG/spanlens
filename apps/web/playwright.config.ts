import { defineConfig, devices } from "@playwright/test";

/**
 * UI tests run against the production build with the API mocked at the
 * network layer (e2e/fixtures.ts), so they need no backend. The full-stack
 * end-to-end run (demo shop → ingest → ClickHouse → UI) is the CI `e2e` job.
 */
export default defineConfig({
  testDir: "./e2e",
  outputDir: "./e2e/.results",
  fullyParallel: true,
  workers: 2,
  reporter: [["list"]],
  use: {
    baseURL: "http://localhost:3100",
    ...devices["Desktop Chrome"],
    viewport: { width: 1440, height: 900 },
    timezoneId: "UTC",
    locale: "en-GB",
  },
  webServer: {
    command: "npx next start -p 3100",
    url: "http://localhost:3100/login",
    reuseExistingServer: true,
    timeout: 120_000,
  },
});
