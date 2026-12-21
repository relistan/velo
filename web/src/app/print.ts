// The print seam (TESTING.md §4.5, velo-92s). Printing a message hands control to
// the browser's print dialog through this injected function instead of calling
// `window.print` directly, so tests record the call (and inspect the page as the
// browser would print it) without ever opening a dialog or touching a global.

/**
 * PrintFn prints the page as it is now and resolves once printing is over (the
 * dialog was closed, whether or not anything was printed), so the caller can put
 * the page back the way it was.
 */
export type PrintFn = () => Promise<void>;

/**
 * browserPrint is the production seam: `window.print()`. It resolves on the
 * browser's `afterprint` event. A browser without that event gets the resolution
 * as soon as `print()` returns, which is when its dialog closes. Where a host
 * has no `print` (or this module runs outside a window) it resolves at once.
 */
export const browserPrint: PrintFn = () =>
  new Promise<void>((resolve) => {
    if (typeof window === "undefined" || typeof window.print !== "function") {
      resolve();
      return;
    }

    const supportsAfterPrint = "onafterprint" in window;
    const done = (): void => {
      window.removeEventListener("afterprint", done);
      resolve();
    };

    if (supportsAfterPrint) {
      window.addEventListener("afterprint", done);
    }

    window.print();

    if (!supportsAfterPrint) {
      resolve();
    }
  });
