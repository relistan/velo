import { describe, expect, it } from "vitest";
import { applyTheme, resolveTheme } from "./theme";

// The theme resolver (033, SPEC.md §15.7, plan §3.2/§6). It is pure, so the rules
// are proven directly: `system` follows the injected OS preference both ways,
// and an explicit light/dark ignores it.
describe("resolveTheme", () => {
  it("follows the OS preference when the setting is system", () => {
    expect(resolveTheme("system", true)).toBe("dark");
    expect(resolveTheme("system", false)).toBe("light");
  });

  it("ignores the OS preference when the setting is explicit", () => {
    expect(resolveTheme("light", true)).toBe("light");
    expect(resolveTheme("light", false)).toBe("light");
    expect(resolveTheme("dark", true)).toBe("dark");
    expect(resolveTheme("dark", false)).toBe("dark");
  });
});

describe("applyTheme", () => {
  it("sets the theme attribute and color-scheme on the element", () => {
    const el = document.createElement("div");
    const restore = applyTheme(el, "dark");

    expect(el.getAttribute("data-theme")).toBe("dark");
    expect(el.style.colorScheme).toBe("dark");

    restore();
    expect(el.getAttribute("data-theme")).toBeNull();
    expect(el.style.colorScheme).toBe("");
  });

  it("restores a previous theme on cleanup, so one test cannot theme another", () => {
    const el = document.createElement("div");
    el.setAttribute("data-theme", "light");
    el.style.colorScheme = "light";

    const restore = applyTheme(el, "dark");
    expect(el.getAttribute("data-theme")).toBe("dark");

    restore();
    expect(el.getAttribute("data-theme")).toBe("light");
    expect(el.style.colorScheme).toBe("light");
  });
});
