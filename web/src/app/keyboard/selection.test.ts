import { describe, expect, it } from "vitest";
import type { MessageSummary, ThreadSummary } from "../api/types";
import { matchesFilter, rowKey, selectBy, selectRange, targetsFor, toggle } from "./selection";

// The list selection model (032, plan §6). Pure set operations over row keys, so
// `x` and `*` selection are unit-tested without rendering.

function thread(key: string, over: Partial<ThreadSummary> = {}): ThreadSummary {
  return {
    key,
    subject: "s",
    participants: [{ name: "Ann", addr: "ann@example.test" }],
    messageCount: 1,
    snippet: "x",
    date: "2024-03-04T14:14:00Z",
    folders: [],
    unread: false,
    starred: false,
    hasAttachment: false,
    ...over,
  };
}

function message(id: number, over: Partial<MessageSummary> = {}): MessageSummary {
  return {
    id,
    threadKey: `k${id}`,
    from: { name: "Bo", addr: "bo@example.test" },
    subject: "s",
    snippet: "x",
    date: "2024-03-04T14:14:00Z",
    folder: { id: 1, name: "INBOX", role: "inbox" },
    unread: false,
    starred: false,
    hasAttachment: false,
    ...over,
  };
}

describe("selection", () => {
  it("toggles a key on and off", () => {
    const empty = new Set<string>();
    const one = toggle(empty, "a");
    expect([...one]).toEqual(["a"]);
    const none = toggle(one, "a");
    expect(none.size).toBe(0);
    // The original set is never mutated.
    expect(empty.size).toBe(0);
  });

  it("selects by each `*` filter", () => {
    const items = [
      thread("a", { unread: true, starred: true }),
      thread("b", { unread: false, starred: false }),
      thread("c", { unread: true, starred: false }),
    ];

    expect([...selectBy(items, "all")]).toEqual(["a", "b", "c"]);
    expect([...selectBy(items, "none")]).toEqual([]);
    expect([...selectBy(items, "read")]).toEqual(["b"]);
    expect([...selectBy(items, "unread")]).toEqual(["a", "c"]);
    expect([...selectBy(items, "starred")]).toEqual(["a"]);
    expect([...selectBy(items, "unstarred")]).toEqual(["b", "c"]);
  });

  it("matchesFilter reports the row's state", () => {
    expect(matchesFilter(thread("a", { unread: true }), "unread")).toBe(true);
    expect(matchesFilter(thread("a", { starred: true }), "starred")).toBe(true);
    expect(matchesFilter(thread("a"), "none")).toBe(false);
  });

  it("splits a selection into thread keys and message ids", () => {
    const items = [thread("a"), message(7), message(8)];
    const selection = new Set([rowKey(items[0]!), rowKey(items[1]!)]);
    expect(targetsFor(items, selection)).toEqual({ threads: ["a"], messages: [7] });
  });
});

describe("selectRange (shift-click, SPEC §15.3)", () => {
  const items = [thread("a"), thread("b"), thread("c"), thread("d"), thread("e")];

  it("selects the rows between a selected anchor and the target, inclusive", () => {
    expect([...selectRange(items, new Set(["b"]), "b", "d")].sort()).toEqual(["b", "c", "d"]);
  });

  it("ranges upward as well as downward", () => {
    expect([...selectRange(items, new Set(["d"]), "d", "b")].sort()).toEqual(["b", "c", "d"]);
  });

  it("keeps selections outside the range", () => {
    const next = selectRange(items, new Set(["a", "c"]), "c", "e");
    expect([...next].sort()).toEqual(["a", "c", "d", "e"]);
  });

  it("deselects the range when the anchor is unselected", () => {
    const next = selectRange(items, new Set(["a", "c", "d", "e"]), "b", "d");
    expect([...next].sort()).toEqual(["a", "e"]);
  });

  it("is a single-row range when the anchor is the target", () => {
    expect([...selectRange(items, new Set(["c"]), "c", "c")]).toEqual(["c"]);
  });

  it("toggles the target when there is no anchor", () => {
    expect([...selectRange(items, new Set(), null, "c")]).toEqual(["c"]);
    expect(selectRange(items, new Set(["c"]), null, "c").size).toBe(0);
  });

  it("toggles the target when the anchor is no longer on the page", () => {
    expect([...selectRange(items, new Set(), "gone", "c")]).toEqual(["c"]);
  });

  it("does not mutate the original selection", () => {
    const original = new Set(["a"]);
    selectRange(items, original, "a", "c");
    expect([...original]).toEqual(["a"]);
  });

  it("ranges over message rows in displayed order", () => {
    const rows = [message(9), message(3), message(7)];
    expect([...selectRange(rows, new Set(["9"]), "9", "7")].sort()).toEqual(["3", "7", "9"]);
  });
});
