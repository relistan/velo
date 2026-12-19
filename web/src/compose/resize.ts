// Resize geometry for the docked compose window (velo-ql7). The maths lives in
// one pure module so component tests and pointer/keyboard handlers share the
// same clamp rules without reading the DOM or the viewport directly.

/** ComposeSize is a window's width and height in CSS pixels. */
export interface ComposeSize {
  readonly width: number;
  readonly height: number;
}

/** ComposeViewport is the usable viewport geometry a resize must stay inside. */
export interface ComposeViewport {
  readonly width: number;
  readonly height: number;
}

/** composeMinSize keeps the titlebar, recipients, subject and toolbar usable. */
export const composeMinSize: ComposeSize = { width: 360, height: 320 };

/** composeDefaultSize matches the docked window's original 560 px by 80vh cap. */
export const composeDefaultSize: ComposeSize = { width: 560, height: 640 };

/** composeDefaultMaxHeight is the 80vh cap used when no viewport is supplied. */
export const composeDefaultMaxHeight = 0.8;

/** composeMaxWidth is the window's right and left gutter in the viewport. */
export const composeViewportMargin = 32;

/** maxComposeSize returns the largest size that fits inside the viewport. */
function maxComposeSize(viewport: ComposeViewport): ComposeSize {
  return {
    width: Math.max(composeMinSize.width, Math.floor(viewport.width) - composeViewportMargin),
    height: Math.max(composeMinSize.height, Math.floor(viewport.height * composeDefaultMaxHeight)),
  };
}

/**
 * clampComposeSize clamps a requested width and height between the minimum
 * usable compose size and the viewport-bounded maximum. A viewport smaller
 * than the minimum returns the minimum rather than a broken zero-size window;
 * CSS max-width/max-height keep it on screen.
 */
export function clampComposeSize(size: Partial<ComposeSize>, viewport: ComposeViewport): ComposeSize {
  const max = maxComposeSize(viewport);
  const width = Math.max(composeMinSize.width, Math.min(size.width ?? composeDefaultSize.width, max.width));
  const height = Math.max(composeMinSize.height, Math.min(size.height ?? composeDefaultSize.height, max.height));

  return { width: Math.round(width), height: Math.round(height) };
}

/**
 * resizeComposeSize applies a pointer or keyboard delta to the size in effect
 * when a gesture began, then clamps it to the viewport. The top-left handle
 * grows the window by dragging up or left, so both deltas add to the size.
 */
export function resizeComposeSize(
  start: ComposeSize,
  dx: number,
  dy: number,
  viewport: ComposeViewport,
): ComposeSize {
  return clampComposeSize({ width: start.width + dx, height: start.height + dy }, viewport);
}

/** clampComposeSizeToViewport clamps a remembered size for the current viewport. */
export function clampComposeSizeToViewport(size: ComposeSize, viewport: ComposeViewport): ComposeSize {
  return clampComposeSize(size, viewport);
}

/** composeKeyboardDelta returns the resize delta for an arrow key, or null. */
export function composeKeyboardDelta(key: string, step = 16): { readonly dx: number; readonly dy: number } | null {
  switch (key) {
    case "ArrowLeft":
      return { dx: step, dy: 0 };
    case "ArrowRight":
      return { dx: -step, dy: 0 };
    case "ArrowUp":
      return { dx: 0, dy: step };
    case "ArrowDown":
      return { dx: 0, dy: -step };
    default:
      return null;
  }
}
