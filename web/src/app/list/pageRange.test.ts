import { describe, expect, it } from "vitest";
import { pageRange } from "./pageRange";

// The pure pagination arithmetic (014, plan §3): empty, exact boundary and
// past-end are all handled in one tested helper.
describe("pageRange", () => {
  it("is empty at zero total", () => {
    const range = pageRange(0, 1, 50);
    expect(range).toEqual({ from: 0, to: 0, total: 0, hasPrev: false, hasNext: false, empty: true });
  });

  it("computes the first page", () => {
    expect(pageRange(2345, 1, 50)).toEqual({
      from: 1,
      to: 50,
      total: 2345,
      hasPrev: false,
      hasNext: true,
      empty: false,
    });
  });

  it("computes a middle page with both arrows", () => {
    expect(pageRange(2345, 2, 50)).toEqual({
      from: 51,
      to: 100,
      total: 2345,
      hasPrev: true,
      hasNext: true,
      empty: false,
    });
  });

  it("clamps the last partial page and disables next", () => {
    // 2345 items / 50 = 47 pages; the last page holds 45.
    expect(pageRange(2345, 47, 50)).toEqual({
      from: 2301,
      to: 2345,
      total: 2345,
      hasPrev: true,
      hasNext: false,
      empty: false,
    });
  });

  it("handles a total exactly on a page boundary", () => {
    expect(pageRange(100, 2, 50)).toEqual({
      from: 51,
      to: 100,
      total: 100,
      hasPrev: true,
      hasNext: false,
      empty: false,
    });
  });

  it("reports a page past the end with a way back", () => {
    expect(pageRange(100, 5, 50)).toEqual({
      from: 0,
      to: 0,
      total: 100,
      hasPrev: true,
      hasNext: false,
      empty: false,
    });
  });
});
