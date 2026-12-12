import { gzipSync, constants } from "node:zlib";

// The §15.10 app-shell budget, checked on every build (TESTING.md §10):
// "App shell JavaScript, gzipped, without the editor ≤ 150 KB". The check is a
// pure function so it has its own test; the Vite plugin in plugin.ts wires it
// to the build output.

/** The app-shell JavaScript budget, in gzipped bytes (150 KB = 150 * 1024). */
export const APP_SHELL_BUDGET_BYTES = 150 * 1024;

/** One emitted asset to measure. */
export interface Asset {
  readonly fileName: string;
  readonly source: string | Uint8Array;
}

/** The measurement result. */
export interface SizeReport {
  readonly totalBytes: number;
  readonly assets: readonly { readonly fileName: string; readonly gzipBytes: number }[];
  readonly overBudget: boolean;
}

/**
 * gzipBytes returns the gzipped size of source. It uses the maximum compression
 * level so the number matches what a static server would send and is stable
 * across machines, matching the "≤ 150 KB" budget's intent.
 */
export function gzipBytes(source: string | Uint8Array): number {
  const buffer = typeof source === "string" ? Buffer.from(source) : Buffer.from(source);
  return gzipSync(buffer, { level: constants.Z_BEST_COMPRESSION }).length;
}

/**
 * measure sums the gzipped size of the JavaScript assets and reports whether
 * the app shell is over budget. Assets that are not JavaScript are ignored:
 * the budget is specifically for the app-shell JavaScript (CSS and fonts are
 * counted elsewhere, if at all).
 */
export function measure(assets: readonly Asset[], budgetBytes: number = APP_SHELL_BUDGET_BYTES): SizeReport {
  const measured = assets
    .filter((a) => a.fileName.endsWith(".js"))
    .map((a) => ({ fileName: a.fileName, gzipBytes: gzipBytes(a.source) }));

  const totalBytes = measured.reduce((sum, a) => sum + a.gzipBytes, 0);

  return { totalBytes, assets: measured, overBudget: totalBytes > budgetBytes };
}

/** formatSize renders a report line, in KB, for the build log. */
export function formatSize(report: SizeReport, budgetBytes: number = APP_SHELL_BUDGET_BYTES): string {
  const totalKb = (report.totalBytes / 1024).toFixed(1);
  const budgetKb = (budgetBytes / 1024).toFixed(0);
  return `app-shell JS: ${totalKb} KB gzipped (budget ${budgetKb} KB)`;
}
