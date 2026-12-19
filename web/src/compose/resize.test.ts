import { describe, expect, it } from "vitest";
import {
  clampComposeSize,
  clampComposeSizeToViewport,
  composeKeyboardDelta,
  composeMinSize,
  resizeComposeSize,
} from "./resize";

describe("compose resize geometry", () => {
  const viewport = { width: 1440, height: 900 };

  it("clamps a requested size to the viewport and minimum", () => {
    expect(clampComposeSize({ width: 900, height: 500 }, viewport)).toEqual({ width: 900, height: 500 });
    expect(clampComposeSize({ width: 10, height: 20 }, viewport)).toEqual(composeMinSize);
    expect(clampComposeSize({ width: 5000, height: 5000 }, viewport)).toEqual({ width: 1408, height: 720 });
  });

  it("applies a drag delta from the gesture start and clamps it", () => {
    expect(resizeComposeSize({ width: 560, height: 640 }, 100, -20, viewport)).toEqual({ width: 660, height: 620 });
    expect(resizeComposeSize({ width: 560, height: 640 }, -500, 0, viewport)).toEqual({ width: 360, height: 640 });
    expect(resizeComposeSize({ width: 560, height: 640 }, 10000, 10000, viewport)).toEqual({ width: 1408, height: 720 });
  });

  it("clamps a remembered size when opening in a smaller viewport", () => {
    expect(clampComposeSizeToViewport({ width: 900, height: 700 }, { width: 600, height: 500 })).toEqual({
      width: 568,
      height: 400,
    });
  });

  it("maps arrow keys onto the top-left handle deltas", () => {
    expect(composeKeyboardDelta("ArrowLeft")).toEqual({ dx: 16, dy: 0 });
    expect(composeKeyboardDelta("ArrowRight")).toEqual({ dx: -16, dy: 0 });
    expect(composeKeyboardDelta("ArrowUp")).toEqual({ dx: 0, dy: 16 });
    expect(composeKeyboardDelta("ArrowDown")).toEqual({ dx: 0, dy: -16 });
    expect(composeKeyboardDelta("Enter")).toBeNull();
  });
});
