// The viewport seam (033, SPEC.md §15.9, plan §3.4). Breakpoint *layout* is
// CSS-first; this seam exists only so the menu button knows which shape a press
// drives — a drawer (below 768 px), an expand/collapse of the icon rail (768 to
// 1279 px), or a collapse of the full nav (1280 px and up) — and so the drawer
// can render a backdrop and restore focus. It is injected at the app root from
// `matchMedia` and never read below it (TESTING §4.5), exactly like the system
// theme seam.
//
// It is deliberately tolerant: a browser without `matchMedia` reports "wide"
// (no drawer, no rail) and never notifies.
export interface Viewport {
  /** narrow is true below the 768 px single-column breakpoint. */
  narrow(): boolean;
  /** rail is true below the 1280 px icon-rail breakpoint (and not narrow). */
  rail(): boolean;
  /** width returns the usable viewport width in CSS pixels. */
  width(): number;
  /** height returns the usable viewport height in CSS pixels. */
  height(): number;
  /**
   * subscribe calls onChange with both breakpoint values whenever either
   * crossing happens; returns an unsubscribe.
   */
  subscribe(onChange: (state: ViewportState) => void): () => void;
}

/** ViewportState is the pair the store needs to keep the menu button in step. */
export interface ViewportState {
  readonly narrow: boolean;
  readonly rail: boolean;
}

/** The 768 px breakpoint in `matchMedia` syntax (SPEC.md §15.9). */
export const narrowQuery = "(max-width: 767.98px)";

/** The 1280 px icon-rail breakpoint in `matchMedia` syntax (SPEC.md §15.9). */
export const railQuery = "(max-width: 1279.98px)";

/** browserViewport is the real seam, built from `matchMedia`. */
export function browserViewport(): Viewport {
  if (typeof window.matchMedia !== "function") {
    return {
      narrow: () => false,
      rail: () => false,
      width: () => (typeof window.innerWidth === "number" ? window.innerWidth : 1024),
      height: () => (typeof window.innerHeight === "number" ? window.innerHeight : 768),
      subscribe: () => () => undefined,
    };
  }

  const narrow = window.matchMedia(narrowQuery);
  const rail = window.matchMedia(railQuery);
  const state = (): ViewportState => ({ narrow: narrow.matches, rail: rail.matches && !narrow.matches });

  return {
    narrow: () => narrow.matches,
    rail: () => state().rail,
    width: () => window.innerWidth,
    height: () => window.innerHeight,
    subscribe: (onChange) => {
      // Both queries drive the same state: a window resized across either
      // crossing must update the JS rail/drawer choice (033 B4).
      const listener = (): void => onChange(state());
      narrow.addEventListener("change", listener);
      rail.addEventListener("change", listener);
      return () => {
        narrow.removeEventListener("change", listener);
        rail.removeEventListener("change", listener);
      };
    },
  };
}
