// The pure pagination arithmetic for the list (014, plan §3, SPEC §15.2). The
// range label and the ‹ › disabled states derive from {total, page, size} in one
// place, so an empty list, a page past the end and an exact boundary are all
// handled consistently.

/** PageRange is the rendered "1–50 of 2,345" and the arrow states. */
export interface PageRange {
  /** The first item number shown (0 when the page is empty). */
  readonly from: number;
  /** The last item number shown (0 when the page is empty). */
  readonly to: number;
  /** The total number of items. */
  readonly total: number;
  /** Whether a previous page exists. */
  readonly hasPrev: boolean;
  /** Whether a next page exists. */
  readonly hasNext: boolean;
  /** Whether there is nothing to show at all. */
  readonly empty: boolean;
}

/** pageRange computes the range for one page of a total with a page size. */
export function pageRange(total: number, page: number, size: number): PageRange {
  const safeTotal = Math.max(0, total);
  const safeSize = Math.max(1, size);
  const safePage = Math.max(1, page);

  if (safeTotal === 0) {
    return { from: 0, to: 0, total: 0, hasPrev: false, hasNext: false, empty: true };
  }

  const from = (safePage - 1) * safeSize + 1;

  // A page past the end shows nothing for its range, but still reports the total
  // and a way back.
  if (from > safeTotal) {
    return { from: 0, to: 0, total: safeTotal, hasPrev: safePage > 1, hasNext: false, empty: false };
  }

  const to = Math.min(safeTotal, from + safeSize - 1);

  return {
    from,
    to,
    total: safeTotal,
    hasPrev: safePage > 1,
    hasNext: to < safeTotal,
    empty: false,
  };
}
