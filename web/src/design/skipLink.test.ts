import { describe, expect, it } from "vitest";
import baseCss from "./base.css?raw";

// The skip link must never show above the logo (velo-npy). It is the accent
// coloured "Skip to content" pill (SPEC.md §15.8). It used to rest at a fixed
// `top: -32px`, but the link is taller than that (two spacing steps of padding
// plus a line of text, ~36px), so its bottom few pixels peeked in above the
// logo as a stray green bar.
//
// happy-dom computes no layout, so the real geometry is checked in a browser
// (the link's bounding box sits entirely above y=0 at rest, and moves to
// y=8px on focus). What is testable here is the rule that guarantees it: the
// resting offset derives from the link's own height, never from a fixed length.

/** ruleBody returns the declarations of the first rule with this exact selector. */
function ruleBody(css: string, selector: string): string {
  const stripped = css.replace(/\/\*[\s\S]*?\*\//g, "");
  const escaped = selector.replace(/[.*+?^${}()|[\]\\:-]/g, "\\$&");
  const match = new RegExp(`(?:^|})\\s*${escaped}\\s*\\{([^}]*)\\}`).exec(stripped);
  return match?.[1] ?? "";
}

describe("skip link styles", () => {
  const rest = ruleBody(baseCss, ".skip-link");
  const focused = ruleBody(baseCss, ".skip-link:focus-visible");

  it("rests fully above the viewport using its own height, not a fixed offset", () => {
    expect(rest).not.toBe("");
    // A percentage of the element's own height cannot leave a sliver showing.
    expect(rest).toMatch(/transform:\s*translateY\(calc\(-100%\s*-\s*var\(--space-\d+\)\)\)/);
    // Positioned at the revealed spot, so only the transform moves it.
    expect(rest).toMatch(/top:\s*var\(--space-\d+\)/);
    // No negative fixed `top`, which is the regression that exposed the bar.
    expect(rest).not.toMatch(/top:\s*(?:calc\(\s*-|-)/);
  });

  it("stays focusable and is revealed on keyboard focus only", () => {
    // Hiding by display/visibility would remove it from the tab order.
    expect(rest).not.toMatch(/display:\s*none|visibility:\s*hidden/);
    expect(focused).toMatch(/transform:\s*translateY\(0\)/);
    expect(ruleBody(baseCss, ".skip-link:focus")).toBe("");
  });
});
