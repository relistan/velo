// The confirmation seam (TESTING.md §4.5, §5.2, 031 review B1). Destructive
// actions ask the user first through this injected function instead of calling
// `window.confirm` directly, so tests drive both branches with a fake and never
// mutate a global (TESTING §12.5).

/** ConfirmFn asks the user a yes/no question and reports their answer. */
export type ConfirmFn = (message: string) => boolean;

/**
 * browserConfirm is the production seam: the browser's blocking confirm dialog.
 * Where a host has no `confirm` (or this module runs outside a window) it
 * answers yes, so an action never becomes silently impossible.
 */
export const browserConfirm: ConfirmFn = (message) => {
  if (typeof window === "undefined" || typeof window.confirm !== "function") {
    return true;
  }

  return window.confirm(message);
};
