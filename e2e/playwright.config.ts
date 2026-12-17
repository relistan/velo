import { defineConfig } from "@playwright/test";

// The e2e tier (TESTING §12.6, SPEC §19): fully parallel, no retries, one
// browser context, account, server and clock per test. Desktop Chromium is the
// browser; breakpoint journeys drive viewports within it.
export default defineConfig({
  testDir: "./specs",
  fullyParallel: true,
  retries: 0,
  workers: Number(process.env.PW_WORKERS ?? 4),
  timeout: 90_000,
  expect: { timeout: 10_000 },
  globalSetup: "./global-setup.ts",
  globalTeardown: "./global-teardown.ts",
  reporter: [["list"]],
  use: {
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
    browserName: "chromium",
    viewport: { width: 1440, height: 900 },
  },
  projects: [{ name: "chromium" }],
});
