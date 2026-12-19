import { defineConfig } from "vitest/config";
import preact from "@preact/preset-vite";
import { TestBudgetReporter } from "./tools/test-budget/reporter";

// Web half of the unit tier (TESTING.md §12.1–§12.3):
// - happy-dom, no browser, no network.
// - files in parallel workers, tests within a file concurrent where safe.
// - shuffled order with a printed seed; retries are always 0.
// - a 1 s per-test cap so a hang is a failure, and a budget reporter that
//   prints totals and the slowest tests, flags >100 ms, and fails the tier
//   when it overruns its share of the 60 s budget.
export default defineConfig({
  plugins: [preact()],
  test: {
    environment: "happy-dom",
    globals: true,
    setupFiles: ["./src/testing/setup.ts"],
    include: ["src/**/*.test.{ts,tsx}", "tools/**/*.test.ts"],
    // CSS is processed so a `?raw` import returns the stylesheet text: the token
    // tests compute WCAG contrast from the real palette (033, plan §6).
    css: true,
    sequence: { shuffle: true },
    retry: 0,
    testTimeout: 1000,
    hookTimeout: 1000,
    reporters: ["default", new TestBudgetReporter()],
  },
});
