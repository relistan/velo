// The list selection model (032, SPEC §15.6, plan §1). It is a pure set of row
// keys: `x` toggles the active row, `* a` selects the whole page, `* n` clears,
// and the four filters select by state. It is deliberately minimal — the
// checkbox column, select toolbar and drag-and-drop are 034 — but it is a real
// selection the actions can act on and `aria-selected` can expose (SPEC §15.8).

import type { MessageSummary, ThreadSummary } from "../api/types";
import type { SelectFilter } from "./commands";

/** isThreadRow narrows a list item to a conversation row. */
export function isThreadRow(item: ThreadSummary | MessageSummary): item is ThreadSummary {
  return "participants" in item;
}

/** rowKey is the stable identity of a list row (thread key or message id). */
export function rowKey(item: ThreadSummary | MessageSummary): string {
  return isThreadRow(item) ? item.key : String(item.id);
}

/** toggle returns a new selection with the key added or removed. */
export function toggle(selection: ReadonlySet<string>, key: string): Set<string> {
  const next = new Set(selection);
  if (next.has(key)) {
    next.delete(key);
  } else {
    next.add(key);
  }

  return next;
}

/** allOnPage returns every row key on the page, in render order. */
export function allOnPage(items: readonly (ThreadSummary | MessageSummary)[]): Set<string> {
  return new Set(items.map(rowKey));
}

/** matchesFilter reports whether a row answers a `*` filter. */
export function matchesFilter(item: ThreadSummary | MessageSummary, filter: SelectFilter): boolean {
  switch (filter) {
    case "all":
      return true;
    case "none":
      return false;
    case "read":
      return !item.unread;
    case "unread":
      return item.unread;
    case "starred":
      return item.starred;
    case "unstarred":
      return !item.starred;
  }
}

/** selectBy applies a `*` filter to the page, returning the new selection. */
export function selectBy(
  items: readonly (ThreadSummary | MessageSummary)[],
  filter: SelectFilter,
): Set<string> {
  if (filter === "none") {
    return new Set();
  }

  return new Set(items.filter((item) => matchesFilter(item, filter)).map(rowKey));
}

/**
 * selectionTargets splits a selection into the thread keys and the message ids
 * the action API wants. A page of conversation rows yields thread keys; a page
 * of message rows (conversation view off) yields message ids.
 */
export interface SelectionTargets {
  readonly threads: string[];
  readonly messages: number[];
}

/** targetsFor turns selected row keys into the action request's target lists. */
export function targetsFor(
  items: readonly (ThreadSummary | MessageSummary)[],
  selection: ReadonlySet<string>,
): SelectionTargets {
  const threads: string[] = [];
  const messages: number[] = [];
  for (const item of items) {
    if (!selection.has(rowKey(item))) {
      continue;
    }

    if (isThreadRow(item)) {
      threads.push(item.key);
    } else {
      messages.push(item.id);
    }
  }

  return { threads, messages };
}
