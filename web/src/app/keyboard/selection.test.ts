import { describe, expect, it } from "vitest";
import type { MessageSummary, ThreadSummary } from "../api/types";
import { matchesFilter, rowKey, selectBy, targetsFor, toggle } from "./selection";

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
