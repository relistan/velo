import { useEffect, useState } from "preact/hooks";

// The theme resolver and applier (033, SPEC.md §15.7/§15.8). It turns the
// session's `system|light|dark` setting plus the OS preference into a concrete
// `light|dark`, and applies it to the document root so the page background, the
// sign-in screen and native controls (`color-scheme`) follow the theme — not
// just the shell's own scope.
//
// Two rules worth stating (plan §3.1/§3.2):
// - the OS preference is an injected value, never a direct `matchMedia` read
//   below the root (TESTING §4.5); `main.tsx` supplies the real one;
// - an explicit light/dark ignores the OS; only `system` follows it, and it
//   re-resolves when the OS preference changes.

/** ThemeSetting is the setting the user chooses (SPEC.md §15.7). */
export type ThemeSetting = "system" | "light" | "dark";

/** ResolvedTheme is what the document actually gets. */
export type ResolvedTheme = "light" | "dark";

/**
 * resolveTheme resolves a setting to a concrete theme. `system` follows the
 * injected OS preference; `light`/`dark` ignore it.
 */
export function resolveTheme(setting: ThemeSetting, prefersDark: boolean): ResolvedTheme {
  switch (setting) {
    case "light":
      return "light";
    case "dark":
      return "dark";
    case "system":
      return prefersDark ? "dark" : "light";
  }
}

/**
 * SystemTheme is the injected OS-preference seam (TESTING §4.5, plan §3.2).
 * `main.tsx` supplies the real `matchMedia`; tests supply a fake. Nothing below
 * the app root reads `matchMedia` directly.
 */
export interface SystemTheme {
  /** prefersDark reports the OS preference now. */
  prefersDark(): boolean;
  /** subscribe calls onChange with the new preference; returns an unsubscribe. */
  subscribe(onChange: (prefersDark: boolean) => void): () => void;
}

/** The root attribute and property the theme lives in (SPEC.md §15.7). */
export const themeAttribute = "data-theme";

/**
 * applyTheme writes the resolved theme (and `color-scheme`) onto an element —
 * the document root in production — and returns a function that restores what
 * was there before, so a test unmount cannot leak a theme into the next one
 * (TESTING §12.2).
 */
export function applyTheme(element: HTMLElement, theme: ResolvedTheme): () => void {
  const previousTheme = element.getAttribute(themeAttribute);
  const previousScheme = element.style.colorScheme;

  element.setAttribute(themeAttribute, theme);
  element.style.colorScheme = theme;

  return () => {
    if (previousTheme === null) {
      element.removeAttribute(themeAttribute);
    } else {
      element.setAttribute(themeAttribute, previousTheme);
    }

    element.style.colorScheme = previousScheme;
  };
}

/**
 * useThemeRoot resolves and applies the theme to the document root and returns
 * the concrete value, so a component can keep its own scoped attribute in step.
 *
 * A `system` setting re-resolves when the OS preference changes (the injected
 * seam calls back); an explicit light/dark ignores it (plan §3.2). A `null`
 * setting is "someone else owns the root" — used by the app root while the shell
 * is up — and applies nothing. The applied attribute and `color-scheme` are
 * restored on unmount, so no test can theme another (TESTING §12.2).
 */
export function useThemeRoot(setting: ThemeSetting | null, systemTheme: SystemTheme): ResolvedTheme | null {
  const [prefersDark, setPrefersDark] = useState<boolean>(() => systemTheme.prefersDark());

  useEffect(() => systemTheme.subscribe(setPrefersDark), [systemTheme]);

  const resolved = setting === null ? null : resolveTheme(setting, prefersDark);

  useEffect(() => {
    if (resolved === null) {
      return undefined;
    }

    return applyTheme(document.documentElement, resolved);
  }, [resolved]);

  return resolved;
}
