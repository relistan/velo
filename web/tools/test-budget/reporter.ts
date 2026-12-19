import type { Reporter, TestModule } from "vitest/node";
import { defaultBudget, formatReport, summarize, type TestTiming } from "./budget";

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

  onTestRunEnd(): void {
    const report = summarize(this.timings, defaultBudget);
    process.stdout.write(formatReport(report) + "\n");

    // Throwing from a reporter aborts the run with a non-zero exit, which is
    // what makes the budget a gate rather than a report (TESTING.md §7).
    if (report.overFail.length > 0) {
      throw new Error(`web unit tier: ${report.overFail.length} test(s) over 1 s`);
    }

    if (report.overBudget) {
      throw new Error(`web unit tier: exceeded ${defaultBudget.budgetMs} ms budget`);
    }
  }
}
