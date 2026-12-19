import type { Plugin } from "vite";
import type { OutputAsset, OutputChunk } from "rollup";
import { APP_SHELL_BUDGET_BYTES, formatSize, measure, type Asset } from "./size";

// bundleSizeCheck is the build hook half of the §15.10 budget (TESTING.md §10):
// after Vite writes its bundles it measures the gzipped app-shell JavaScript
// and fails the build when it exceeds 150 KB. `make web` and `make lint` both
// run a build, so both enforce it.
//
// The budget is "without the editor" (SPEC.md §15.10): the TipTap editor is a
// dynamic import so it lands in its own lazily-loaded chunk. Those dynamic
// chunks are excluded from the app-shell measurement, matching how the shell
// loads and how TESTING §12.3 describes the editor's cost.
export function bundleSizeCheck(budgetBytes: number = APP_SHELL_BUDGET_BYTES): Plugin {
  return {
    name: "velo:bundle-size",
    apply: "build",
    generateBundle(_options, bundle) {
      const assets: Asset[] = Object.values(bundle)
        // A dynamic-entry chunk is a lazy import (the editor and its quote
        // helper); the app-shell budget excludes it.
        .filter((output) => !isDynamicChunk(output))
        .map((output) => ({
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

/** isDynamicChunk reports whether output is a lazily-imported entry chunk. */
function isDynamicChunk(output: OutputAsset | OutputChunk): boolean {
  return output.type === "chunk" && output.isDynamicEntry === true;
}
