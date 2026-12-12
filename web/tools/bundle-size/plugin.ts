import type { Plugin } from "vite";
import { APP_SHELL_BUDGET_BYTES, formatSize, measure, type Asset } from "./size";

// bundleSizeCheck is the build hook half of the §15.10 budget (TESTING.md §10):
// after Vite writes its bundles it measures the gzipped app-shell JavaScript
// and fails the build when it exceeds 150 KB. `make web` and `make lint` both
// run a build, so both enforce it.
export function bundleSizeCheck(budgetBytes: number = APP_SHELL_BUDGET_BYTES): Plugin {
  return {
    name: "velo:bundle-size",
    apply: "build",
    generateBundle(_options, bundle) {
      const assets: Asset[] = Object.values(bundle).map((output) => ({
        fileName: output.fileName,
        // A chunk carries `code`; a plain asset carries `source`.
        source: "code" in output ? output.code : "source" in output ? output.source : "",
      }));

      const report = measure(assets, budgetBytes);
      this.info(formatSize(report, budgetBytes));

      if (report.overBudget) {
        this.error(
          `app-shell JavaScript is ${(report.totalBytes / 1024).toFixed(1)} KB gzipped, ` +
            `over the ${(budgetBytes / 1024).toFixed(0)} KB budget (SPEC.md §15.10)`,
        );
      }
    },
  };
}
