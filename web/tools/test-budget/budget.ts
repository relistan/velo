import { writeFileSync } from "node:fs";

// The aggregation, exit-policy, and marker half of the test-budget reporter
// (TESTING.md §7, §12.3): given the per-test timings, report the total, the
// slowest tests, the ones over the slow threshold, the ones that must fail the
// run, and whether the tier overran its budget. Kept free of Vitest types so it
// is unit-tested directly.

/** One finished test's timing. */
export interface TestTiming {
  readonly name: string;
  readonly durationMs: number;
}

/** Thresholds for one tier run. */
export interface BudgetOptions {
  /** Tests at or above this are listed as slow. */
  readonly slowMs: number;
  /** Tests above this fail the run. */
  readonly failMs: number;
  /** The tier fails when its total exceeds this. */
  readonly budgetMs: number;
  /** How many slow tests to report. */
  readonly slowest: number;
}

/** SPEC §7/§12.3 defaults: 100 ms is slow, 1 s fails, 10 slowest reported. */
export const defaultBudget: BudgetOptions = {
  slowMs: 100,
  failMs: 1000,
  budgetMs: 30_000,
  slowest: 10,
};

/** The computed report. */
export interface BudgetReport {
  readonly totalMs: number;
  readonly count: number;
  readonly slowest: readonly TestTiming[];
  readonly flagged: readonly TestTiming[];
  readonly overFail: readonly TestTiming[];
  readonly overBudget: boolean;
  readonly ok: boolean;
}

/** The process exit code that tells CI a run only exceeded its speed budget. */
export const budgetExitCode = 2;

/**
 * summarize turns timings into a report. The slowest list is ordered
 * slowest-first and truncated; flagged lists include every entry over its
 * threshold, slowest-first, so the failure names are stable.
 */
export function summarize(timings: readonly TestTiming[], opts: BudgetOptions = defaultBudget): BudgetReport {
  const sorted = [...timings].sort((a, b) => b.durationMs - a.durationMs);
  const totalMs = timings.reduce((sum, t) => sum + t.durationMs, 0);
  const flagged = sorted.filter((t) => t.durationMs >= opts.slowMs);
  const overFail = sorted.filter((t) => t.durationMs > opts.failMs);
  const overBudget = totalMs > opts.budgetMs;

  return {
    totalMs,
    count: timings.length,
    slowest: sorted.slice(0, opts.slowest),
    flagged,
    overFail,
    overBudget,
    ok: overFail.length === 0 && !overBudget,
  };
}

/** exitCodeForRun returns the budget-only exit code when every test passed but
 * the run exceeded a speed budget. A real test failure returns undefined so
 * Vitest keeps its own failure exit code. */
export function exitCodeForRun(report: BudgetReport, failed: boolean): number | undefined {
  if (failed) {
    return undefined;
  }

  return report.overFail.length > 0 || report.overBudget ? budgetExitCode : undefined;
}

/** writeBudgetMarker records the report in the marker file make test-web uses
 * to distinguish a classified budget exit from an unrelated exit 2. */
export function writeBudgetMarker(path: string | undefined, text: string): void {
  if (path !== undefined && path !== "") {
    writeFileSync(path, text + "\n");
  }
}

/** formatReport renders a human summary; it never decides pass/fail. */
export function formatReport(report: BudgetReport): string {
  const lines: string[] = [];
  lines.push(`web unit tier: ${report.count} tests in ${report.totalMs.toFixed(0)} ms`);

  if (report.slowest.length > 0) {
    lines.push("slowest tests:");
    for (const t of report.slowest) {
      lines.push(`  ${t.durationMs.toFixed(1).padStart(8)} ms  ${t.name}`);
    }
  }

  for (const t of report.flagged) {
    lines.push(`  SLOW (>100 ms): ${t.name} took ${t.durationMs.toFixed(1)} ms`);
  }

  for (const t of report.overFail) {
    lines.push(`  FAIL (>1 s): ${t.name} took ${t.durationMs.toFixed(1)} ms`);
  }

  if (report.overBudget) {
    lines.push(`  FAIL: tier total ${report.totalMs.toFixed(0)} ms exceeds its budget`);
  }

  return lines.join("\n");
}
