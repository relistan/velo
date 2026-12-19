// The roving-focus model (032, SPEC §15.8, plan §1). The list is a `grid` with
// exactly one tabbable row; `j`/`k` move the active row, `o`/`Enter` open it,
// and focus returns to that row on Back. This module is pure additions over an
// index: it clamps into range, repairs a stale index (a page shrunk under it),
// and answers "which row is tabbable". No DOM, so it is unit-tested directly.

/** clampIndex repairs an active index into [0, length); -1 when the page is empty. */
export function clampIndex(index: number, length: number): number {
  if (length <= 0) {
    return -1;
  }

  if (index < 0) {
    return 0;
  }

  if (index >= length) {
    return length - 1;
  }

  return index;
}

/**
 * step moves the active index by ±1 within the page. An empty page stays at -1;
 * an out-of-range index is first repaired, so a stale value never sticks.
 */
export function step(index: number, length: number, delta: 1 | -1): number {
  if (length <= 0) {
    return -1;
  }

  const base = clampIndex(index, length);
  return clampIndex(base + delta, length);
}

/** reset is the index for a freshly loaded page: the first row is active. */
export function reset(length: number): number {
  return length > 0 ? 0 : -1;
}

/** isTabbable reports whether the row at `index` is the one in the tab order. */
export function isTabbable(index: number, row: number): boolean {
  return index === row;
}
