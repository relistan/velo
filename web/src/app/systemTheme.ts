import type { SystemTheme } from "../design/theme";

// The real system-theme seam (033, SPEC.md §15.7, plan §3.2). It is the one
// place the SPA reads `matchMedia`; `main.tsx` passes it into `App` as a
// dependency, so components and tests never touch the global (TESTING §4.5).
//
// It is deliberately tolerant: a browser without `matchMedia` (or one that
// throws) reports "light" and never notifies, since the theme is a preference,
// not behaviour anything depends on.
export function browserSystemTheme(): SystemTheme {
  if (typeof window.matchMedia !== "function") {
    return { prefersDark: () => false, subscribe: () => () => undefined };
  }

  const query = window.matchMedia("(prefers-color-scheme: dark)");

  return {
    prefersDark: () => query.matches,
    subscribe: (onChange) => {
      const listener = (event: MediaQueryListEvent): void => onChange(event.matches);
      query.addEventListener("change", listener);
      return () => query.removeEventListener("change", listener);
    },
  };
}
