import { describe, expect, it } from "vitest";
import shellCss from "../app/shell/shell.css?raw";

// Pointer targets must be at least 24x24 CSS px (WCAG 2.5.8, axe `target-size`;
// velo-9md). The list toolbar's select-all checkbox and the per-row checkbox
// were 18 px, flagged on every e2e axe scan. happy-dom computes no layout, so
// the real geometry is checked by e2e/specs/axe.spec.ts; this pins the rule.

/** minTarget is the smallest accepted pointer target, in CSS px. */
const minTarget = 24;

/** declarations returns the declarations of every rule whose selector list contains this selector. */
function declarations(css: string, selector: string): string[] {
  const stripped = css.replace(/\/\*[\s\S]*?\*\//g, "");
  const bodies: string[] = [];
  for (const match of stripped.matchAll(/([^{}]+)\{([^}]*)\}/g)) {
    const selectors = (match[1] ?? "").split(",").map((s) => s.trim());
    if (selectors.includes(selector)) {
      bodies.push(match[2] ?? "");
    }
  }
  return bodies;
}

/** px returns the last pixel value the rules give this property, or 0. */
function px(bodies: readonly string[], property: string): number {
  let value = 0;
  for (const body of bodies) {
    const match = new RegExp(`(?:^|[;\\s])${property}:\\s*(\\d+(?:\\.\\d+)?)px`).exec(body);
    if (match !== null) {
      value = Number(match[1]);
    }
  }
  return value;
}

describe("minimum target size", () => {
  it.each([".list-toolbar__check", ".row__check input"])("%s is at least 24x24 px", (selector) => {
    const bodies = declarations(shellCss, selector);
    expect(bodies.length).toBeGreaterThan(0);
    expect(px(bodies, "width")).toBeGreaterThanOrEqual(minTarget);
    expect(px(bodies, "height")).toBeGreaterThanOrEqual(minTarget);
  });

  it("keeps the toolbar icon buttons at least 24 px", () => {
    const bodies = declarations(shellCss, ".list-toolbar__icon");
    expect(px(bodies, "width")).toBeGreaterThanOrEqual(minTarget);
    expect(px(bodies, "height")).toBeGreaterThanOrEqual(minTarget);
    // The select toggle narrows the width only; it must stay a target too.
    expect(px(declarations(shellCss, ".list-toolbar__select-toggle"), "width")).toBeGreaterThanOrEqual(minTarget);
  });
});
