import { describe, expect, it } from "vitest";
import { APP_SHELL_BUDGET_BYTES, formatSize, gzipBytes, measure, type Asset } from "./size";

// The gzip size check is a pure function with its own test (TESTING.md §10,
// plan §5): a small bundle passes, a bundle over the budget fails, and only
// JavaScript assets count toward the app-shell budget.

describe("gzipBytes", () => {
  it("returns a positive size for a string and for bytes", () => {
    expect(gzipBytes("console.log('hi')")).toBeGreaterThan(0);
    expect(gzipBytes(new TextEncoder().encode("console.log('hi')"))).toBeGreaterThan(0);
  });

  it("compresses repetitive input far below its raw size", () => {
    const raw = "a".repeat(10_000);
    expect(gzipBytes(raw)).toBeLessThan(raw.length / 10);
  });
});

describe("measure", () => {
  it("sums only JavaScript assets", () => {
    const assets: Asset[] = [
      { fileName: "app.js", source: "console.log('app')" },
      { fileName: "app.css", source: "body { colour: red }".repeat(1000) },
    ];

    const report = measure(assets);
    expect(report.assets.map((a) => a.fileName)).toEqual(["app.js"]);
    expect(report.overBudget).toBe(false);
  });

  it("ignores non-JavaScript assets entirely", () => {
    const report = measure([{ fileName: "styles.css", source: "x".repeat(500_000) }]);
    expect(report.totalBytes).toBe(0);
    expect(report.assets).toHaveLength(0);
  });

  it("reports a bundle over the budget as over budget", () => {
    // Random-looking bytes do not compress, so a large enough source trips the
    // budget deterministically.
    const source = pseudoRandom(200_000);
    const report = measure([{ fileName: "app.js", source }], 1024);

    expect(report.overBudget).toBe(true);
  });
});

describe("formatSize", () => {
  it("renders the total in KB against the budget", () => {
    const report = measure([{ fileName: "app.js", source: "x" }]);
    const text = formatSize(report);
    expect(text).toContain("app-shell JS");
    expect(text).toContain(`${(APP_SHELL_BUDGET_BYTES / 1024).toFixed(0)} KB`);
  });
});

// pseudoRandom builds a byte string with little redundancy so gzip cannot shrink
// it much, giving a deterministic over-budget measurement.
function pseudoRandom(length: number): string {
  const bytes = new Uint8Array(length);
  let state = 1;
  for (let i = 0; i < length; i++) {
    state = (state * 1_103_515_245 + 12_345) & 0x7fffffff;
    bytes[i] = state & 0xff;
  }

  return new TextDecoder("latin1").decode(bytes);
}
