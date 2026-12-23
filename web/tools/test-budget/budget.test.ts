import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import {
  budgetExitCode,
  defaultBudget,
  exitCodeForRun,
  formatReport,
  summarize,
  writeBudgetMarker,
  type TestTiming,
} from "./budget";

// The budget aggregation is a pure function with its own tests (TESTING.md §12.3,
// plan §5): totals, slowest-first, >100 ms flagged, >1 s fails, tier budget.

describe("summarize", () => {
  it("totals every test's duration", () => {
    const timings: TestTiming[] = [
      { name: "a", durationMs: 10 },
      { name: "b", durationMs: 20 },
      { name: "c", durationMs: 30 },
    ];

    expect(summarize(timings).totalMs).toBe(60);
    expect(summarize(timings).count).toBe(3);
  });

  it("orders the slowest list slowest-first and truncates to the limit", () => {
    const timings: TestTiming[] = Array.from({ length: 15 }, (_, i) => ({
      name: `t${i}`,
      durationMs: i * 5,
    }));

    const report = summarize(timings, defaultBudget);
    expect(report.slowest).toHaveLength(10);
    expect(report.slowest[0]?.name).toBe("t14");
    expect(report.slowest[9]?.name).toBe("t5");
  });

  it("flags tests at or over the slow threshold", () => {
    const timings: TestTiming[] = [
      { name: "fast", durationMs: 50 },
      { name: "slow", durationMs: 150 },
    ];

    const report = summarize(timings, defaultBudget);
    expect(report.flagged.map((t) => t.name)).toEqual(["slow"]);
    expect(report.overFail).toHaveLength(0);
    expect(report.ok).toBe(true);
  });

  it("fails when a test exceeds the fail threshold", () => {
    const timings: TestTiming[] = [{ name: "hang", durationMs: 1001 }];

    const report = summarize(timings, defaultBudget);
    expect(report.overFail.map((t) => t.name)).toEqual(["hang"]);
    expect(report.ok).toBe(false);
    expect(exitCodeForRun(report, false)).toBe(budgetExitCode);
  });

  it("fails when the tier exceeds its total budget", () => {
    const timings: TestTiming[] = [
      { name: "a", durationMs: 500 },
      { name: "b", durationMs: 500 },
    ];

    const report = summarize(timings, { ...defaultBudget, budgetMs: 900 });
    expect(report.overBudget).toBe(true);
    expect(report.ok).toBe(false);
    expect(exitCodeForRun(report, false)).toBe(budgetExitCode);
  });

  it("treats exactly the fail threshold as not-yet-failing", () => {
    const report = summarize([{ name: "edge", durationMs: 1000 }], defaultBudget);
    expect(report.overFail).toHaveLength(0);
    expect(exitCodeForRun(report, false)).toBeUndefined();
  });

  it("leaves a real test failure's exit code alone", () => {
    const report = summarize([{ name: "hang", durationMs: 2000 }], defaultBudget);
    expect(exitCodeForRun(report, true)).toBeUndefined();
  });
});

describe("formatReport", () => {
  it("includes the total, count and slowest tests", () => {
    const report = summarize(
      [
        { name: "slow one", durationMs: 120 },
        { name: "quick", durationMs: 5 },
      ],
      defaultBudget,
    );

    const text = formatReport(report);
    expect(text).toContain("2 tests");
    expect(text).toContain("slow one");
    expect(text).toContain("SLOW (>100 ms)");
  });
});

describe("writeBudgetMarker", () => {
  it("writes the report to the marker path when present", () => {
    const dir = mkdtempSync(join(tmpdir(), "velo-test-budget-"));
    const path = join(dir, "budget");

    try {
      writeBudgetMarker(path, "web unit tier over budget");
      expect(readFileSync(path, "utf8")).toBe("web unit tier over budget\n");
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });

  it("does nothing when no marker path is configured", () => {
    expect(() => writeBudgetMarker(undefined, "ignored")).not.toThrow();
    expect(() => writeBudgetMarker("", "ignored")).not.toThrow();
  });
});
