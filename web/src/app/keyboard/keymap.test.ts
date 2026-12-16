import { describe, expect, it } from "vitest";
import { commandId } from "./commands";
import {
  ariaKeyshortcuts,
  helpRows,
  isPrefix,
  keyRows,
  matches,
  shortcutTooltip,
  type KeyDescriptor,
} from "./keymap";

// The key map is the single source for bindings, help rows and
// aria-keyshortcuts (032, plan §3.1/§6). These tests prove it is complete and
// consistent: no duplicate binding, every command bound and labelled, and the
// help table is exactly the map.

function k(key: string, extra: Partial<KeyDescriptor> = {}): KeyDescriptor {
  return { key, ...extra };
}

describe("keymap", () => {
  it("binds and labels every command in the §15.6 table", () => {
    const ids = keyRows.map((row) => commandId(row.command));
    // The whole §15.6 command set is present.
    for (const expected of [
      "compose",
      "search",
      "open",
      "back",
      "older",
      "newer",
      "nextMessage",
      "prevMessage",
      "archive",
      "delete",
      "reportSpam",
      "star",
      "select",
      "undo",
      "markRead",
      "markUnread",
      "moveTo",
      "folderPicker",
      "reply",
      "replyAll",
      "forward",
      "archiveNewer",
      "archiveOlder",
      "goTo:inbox",
      "goTo:starred",
      "goTo:sent",
      "goTo:drafts",
      "goTo:all",
      "selectBy:all",
      "selectBy:none",
      "selectBy:read",
      "selectBy:unread",
      "selectBy:starred",
      "selectBy:unstarred",
      "moreActions",
      "send",
      "escape",
      "help",
    ]) {
      expect(ids, `missing binding for ${expected}`).toContain(expected);
    }

    for (const row of keyRows) {
      expect(row.label.length, `${row.display} has no label`).toBeGreaterThan(0);
      expect(row.keys.length).toBeGreaterThan(0);
    }
  });

  it("binds no key twice", () => {
    const seen = new Set<string>();
    for (const row of keyRows) {
      for (const seq of row.keys) {
        const sig = seq
          .map((key) => `${key.key.toLowerCase()}${key.mod ? "+mod" : ""}${key.shift ? "+shift" : ""}`)
          .join(" ");
        expect(seen.has(sig), `duplicate binding ${sig}`).toBe(false);
        seen.add(sig);
      }
    }
  });

  it("derives the help rows from the same table", () => {
    expect(helpRows()).toBe(keyRows);
    // `?` and the help label are present so the dialog can list them.
    expect(keyRows.find((row) => row.command.kind === "help")?.display).toBe("?");
  });

  it("gives icon buttons their aria-keyshortcuts and shortcut-inclusive tooltips", () => {
    expect(ariaKeyshortcuts("archive")).toBe("e y");
    expect(ariaKeyshortcuts("star")).toBe("s");
    // A two-key sequence carries its prefix, since ARIA cannot express a chord.
    expect(keyRows.find((row) => row.command.kind === "goTo")?.aria).toBe("g");
    expect(shortcutTooltip("Archive", "archive")).toBe("Archive (e, y)");
    expect(shortcutTooltip("Star", "star")).toBe("Star (s)");
  });

  it("matches letters case-sensitively (the map's case encodes Shift)", () => {
    expect(matches(k("I", { shift: true }), k("I"))).toBe(true);
    expect(matches(k("i"), k("I"))).toBe(false);
    expect(matches(k("i"), k("i"))).toBe(true);
    // Non-letters ignore Shift (a layout may need Shift for `?`).
    expect(matches(k("?", { shift: true }), k("?"))).toBe(true);
    // A modified press never matches a bare binding.
    expect(matches(k("c", { mod: true }), k("c"))).toBe(false);
  });

  it("names the two-key prefixes", () => {
    expect(isPrefix(k("g"))).toBe("g");
    expect(isPrefix(k("*"))).toBe("*");
    expect(isPrefix(k("c"))).toBeNull();
  });
});
