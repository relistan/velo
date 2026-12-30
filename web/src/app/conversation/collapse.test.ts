import { describe, expect, it } from "vitest";
import type { DetailMessage } from "../api/types";
import { collapseMessages } from "./collapse";

// The pure collapse helper (018, plan §2.4, §5): the newest and every unread
// message stay expanded, a run of collapsed read messages folds into one divider.

function message(id: number, unread = false): DetailMessage {
  return {
    id,
    from: { name: "Ann", addr: "ann@example.test" },
    to: [],
    cc: [],
    replyTo: "",
    subject: "S",
    snippet: "",
    date: "2024-03-04T14:14:00Z",
    folders: [],
    unread,
    starred: false,
    hasAttachment: false,
    parts: [],
  };
}

describe("collapseMessages", () => {
  it("expands the newest message and collapses older read ones", () => {
    const items = collapseMessages([message(1), message(2), message(3)]);

    expect(items).toEqual([
      { kind: "divider", messages: [message(1), message(2)] },
      { kind: "message", message: message(3) },
    ]);
  });

  it("expands every unread message and folds only the read runs", () => {
    const items = collapseMessages([message(1), message(2, true), message(3), message(4, true), message(5)]);

    expect(items.map((i) => i.kind)).toEqual(["divider", "message", "divider", "message", "message"]);
    expect(items[0]).toEqual({ kind: "divider", messages: [message(1)] });
    expect(items[2]).toEqual({ kind: "divider", messages: [message(3)] });
  });

  it("leaves a single newest message expanded", () => {
    expect(collapseMessages([message(1)])).toEqual([{ kind: "message", message: message(1) }]);
  });

  it("keeps a named message expanded although it is read", () => {
    const messages = [{ ...message(1), messageId: "a@test" }, message(2), message(3)];

    const items = collapseMessages(messages, new Set(["a@test", "#2"]));

    expect(items.map((i) => i.kind)).toEqual(["message", "message", "message"]);
  });

  it("returns nothing for an empty conversation", () => {
    expect(collapseMessages([])).toEqual([]);
  });
});
