import { describe, expect, it } from "vitest";
import { clampIndex, isTabbable, reset, step } from "./rovingFocus";

// The roving-focus model (032, SPEC §15.8, plan §6). Pure index arithmetic, so
// j/k movement, clamping and stale-index repair are unit-tested directly.

describe("rovingFocus", () => {
  it("clamps into range and reports -1 for an empty page", () => {
    expect(clampIndex(0, 0)).toBe(-1);
    expect(clampIndex(-3, 5)).toBe(0);
    expect(clampIndex(9, 5)).toBe(4);
    expect(clampIndex(2, 5)).toBe(2);
  });

  it("steps by ±1 within the page", () => {
    expect(step(0, 3, 1)).toBe(1);
    expect(step(2, 3, 1)).toBe(2); // clamped at the end
    expect(step(0, 3, -1)).toBe(0); // clamped at the start
    expect(step(1, 3, -1)).toBe(0);
  });

  it("repairs a stale index before stepping", () => {
    expect(step(99, 3, 1)).toBe(2);
    expect(step(-5, 3, -1)).toBe(0);
  });

  it("keeps an empty page at -1", () => {
    expect(step(2, 0, 1)).toBe(-1);
  });

  it("resets to the first row, or -1 when empty", () => {
    expect(reset(4)).toBe(0);
    expect(reset(0)).toBe(-1);
  });

  it("has exactly one tabbable row", () => {
    expect(isTabbable(1, 1)).toBe(true);
    expect(isTabbable(1, 0)).toBe(false);
  });
});
