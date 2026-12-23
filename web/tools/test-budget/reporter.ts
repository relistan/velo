import type { Reporter, SerializedError, TestModule, TestRunEndReason } from "vitest/node";
import { defaultBudget, exitCodeForRun, formatReport, summarize, writeBudgetMarker, type TestTiming } from "./budget";

// The Vitest half of the speed budget (TESTING.md §7, §12.3). It collects each
// test's duration, prints the totals and the 10 slowest tests, and fails the run
// when any test exceeds 1 s or the tier exceeds its budget. The aggregation is a
// pure function in budget.ts, tested separately.
export class TestBudgetReporter implements Reporter {
  private readonly timings: TestTiming[] = [];

  onTestModuleEnd(module: TestModule): void {
    for (const test of module.children.allTests()) {
      const diagnostic = test.diagnostic();
      this.timings.push({ name: test.fullName, durationMs: diagnostic?.duration ?? 0 });
    }
  }

  onTestRunEnd(
    testModules: ReadonlyArray<TestModule>,
    unhandledErrors: ReadonlyArray<SerializedError>,
    reason: TestRunEndReason,
  ): void {
    const report = summarize(this.timings, defaultBudget);
    const text = formatReport(report);
    process.stdout.write(text + "\n");

    // Tests that actually failed always keep Vitest's own failure exit. A
    // budget-only failure is reported with the distinct exit code 2 and, when
    // make test-web supplies a marker path, recorded so CI can classify it
    // without hiding a failing assertion (TESTING.md §7).
    const failed =
      reason !== "passed" || unhandledErrors.length > 0 || testModules.some((module) => !module.ok());
    const code = exitCodeForRun(report, failed);
    if (code !== undefined) {
      writeBudgetMarker(process.env.VELO_WEB_BUDGET_FILE, text);
      process.exitCode = code;
    }
  }
}
