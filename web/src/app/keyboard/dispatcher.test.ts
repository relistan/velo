import { describe, expect, it } from "vitest";
import { commandId } from "./commands";
import { classifyTyping, dispatch, type DispatchContext } from "./dispatcher";
import type { KeyDescriptor } from "./keymap";

// The pure dispatcher (032, plan §6). Every case drives a key *descriptor*, not
// a DOM event, so no globals are involved (TESTING §12.2). It owns the §15.6
// bindings, two-key prefixes, the typing rule, modifier pass-through and Esc
// precedence.

const ctx = (over: Partial<DispatchContext> = {}): DispatchContext => ({
  enabled: true,
  typing: false,
  dialogOpen: false,
  ...over,
});

function key(k: string, extra: Partial<KeyDescriptor> = {}): KeyDescriptor {
  return { key: k, ...extra };
}

function id(result: ReturnType<typeof dispatch>): string | null {
  return result.command === null ? null : commandId(result.command);
}

describe("dispatcher single keys", () => {
  it("yields the command for every single-key binding", () => {
    const cases: [KeyDescriptor, string][] = [
      [key("c"), "compose"],
      [key("/"), "search"],
      [key("j"), "older"],
      [key("k"), "newer"],
      [key("n"), "nextMessage"],
      [key("p"), "prevMessage"],
      [key("o"), "open"],
      [key("Enter"), "open"],
      [key("u"), "back"],
      [key("e"), "archive"],
      [key("y"), "archive"],
      [key("#"), "delete"],
      [key("s"), "star"],
      [key("x"), "select"],
      [key("z"), "undo"],
      [key("I", { shift: true }), "markRead"],
      [key("U", { shift: true }), "markUnread"],
      [key("v"), "moveTo"],
      [key("l"), "moveTo"],
      [key("r"), "reply"],
      [key("a"), "replyAll"],
      [key("f"), "forward"],
      [key("["), "archiveNewer"],
      [key("]"), "archiveOlder"],
      [key("."), "moreActions"],
      [key("?"), "help"],
    ];

    for (const [pressed, expected] of cases) {
      const result = dispatch(null, pressed, ctx());
      expect(id(result), `${JSON.stringify(pressed)}`).toBe(expected);
      expect(result.preventDefault).toBe(true);
      expect(result.pending).toBeNull();
    }
  });

  it("yields nothing and does not preventDefault for an unbound key", () => {
    const result = dispatch(null, key("q"), ctx());
    expect(result.command).toBeNull();
    expect(result.preventDefault).toBe(false);
  });

  it("leaves the former report-spam shortcut unbound", () => {
    const result = dispatch(null, key("!"), ctx());
    expect(result.command).toBeNull();
    expect(result.preventDefault).toBe(false);
  });

  it("passes ⌘/Ctrl combinations straight through", () => {
    const result = dispatch(null, key("c", { mod: true }), ctx());
    expect(result.command).toBeNull();
    expect(result.preventDefault).toBe(false);
  });
});

describe("dispatcher two-key sequences", () => {
  it("holds a prefix pending, then completes the go-to sequence", () => {
    const first = dispatch(null, key("g"), ctx());
    expect(first.pending).toBe("g");
    expect(first.command).toBeNull();
    expect(first.preventDefault).toBe(true);

    const second = dispatch(first.pending, key("i"), ctx());
    expect(id(second)).toBe("goTo:inbox");
    expect(second.pending).toBeNull();
  });

  it("completes the select filters", () => {
    const first = dispatch(null, key("*"), ctx());
    expect(first.pending).toBe("*");

    expect(id(dispatch("*", key("a"), ctx()))).toBe("selectBy:all");
    expect(id(dispatch("*", key("n"), ctx()))).toBe("selectBy:none");
    expect(id(dispatch("*", key("u"), ctx()))).toBe("selectBy:unread");
    expect(id(dispatch("*", key("t"), ctx()))).toBe("selectBy:unstarred");
  });

  it("cancels a prefix on a key we do not own, passing it through", () => {
    const result = dispatch("g", key("q"), ctx());
    expect(result.command).toBeNull();
    expect(result.pending).toBeNull();
    // An unowned key cancels the prefix but is never swallowed (B1): only a
    // real continuation is consumed.
    expect(result.preventDefault).toBe(false);
  });

  it("lets navigation and modifier keys escape a pending prefix", () => {
    // A stray `g` must not trap Tab, Shift, arrows or function keys (B1).
    for (const pressed of [key("Tab"), key("Shift", { shift: true }), key("ArrowDown"), key("F5")]) {
      const result = dispatch("g", pressed, ctx());
      expect(result.pending, pressed.key).toBeNull();
      expect(result.command, pressed.key).toBeNull();
      expect(result.preventDefault, pressed.key).toBe(false);
    }
  });

  it("does not swallow a key typed into a field while a prefix is pending", () => {
    const result = dispatch("g", key("h"), ctx({ typing: true }));
    expect(result.pending).toBeNull();
    expect(result.command).toBeNull();
    expect(result.preventDefault).toBe(false);
  });

  it("opens the folder picker with g l", () => {
    expect(id(dispatch("g", key("l"), ctx()))).toBe("folderPicker");
  });
});

describe("dispatcher typing rule", () => {
  it("suppresses single keys while typing", () => {
    const result = dispatch(null, key("e"), ctx({ typing: true }));
    expect(result.command).toBeNull();
    expect(result.preventDefault).toBe(false);
  });

  it("never swallows a printable key typed into a field", () => {
    for (const k of ["e", "s", "#", "x"]) {
      expect(dispatch(null, key(k), ctx({ typing: true })).preventDefault).toBe(false);
    }
  });

  it("still passes ⌘/Ctrl combos while typing", () => {
    const result = dispatch(null, key("Enter", { mod: true }), ctx({ typing: true }));
    expect(result.command).toBeNull();
    expect(result.preventDefault).toBe(false);
  });
});

describe("dispatcher Esc precedence", () => {
  it("closes an open dialog first", () => {
    const result = dispatch(null, key("Escape"), ctx({ dialogOpen: true }));
    expect(id(result)).toBe("escape");
    expect(result.preventDefault).toBe(true);
  });

  it("leaves a field when typing", () => {
    const result = dispatch(null, key("Escape"), ctx({ typing: true }));
    expect(id(result)).toBe("escape");
    expect(result.preventDefault).toBe(true);
  });

  it("does nothing when there is no dialog or field", () => {
    const result = dispatch(null, key("Escape"), ctx());
    expect(result.command).toBeNull();
    expect(result.preventDefault).toBe(false);
  });

  it("suppresses every other shortcut while a dialog is open", () => {
    for (const k of ["c", "e", "s", "?"]) {
      const result = dispatch(null, key(k), ctx({ dialogOpen: true }));
      expect(result.command, k).toBeNull();
      expect(result.preventDefault).toBe(false);
    }
  });
});

describe("dispatcher shortcuts-off", () => {
  it("dispatches nothing with shortcuts off, single or modified", () => {
    expect(dispatch(null, key("e"), ctx({ enabled: false })).command).toBeNull();
    expect(dispatch(null, key("c", { mod: true }), ctx({ enabled: false })).command).toBeNull();
    // Nothing typed into a field is swallowed either way.
    expect(dispatch(null, key("e"), ctx({ enabled: false, typing: true })).preventDefault).toBe(false);
  });

  it("still lets Esc leave a field when shortcuts are off", () => {
    expect(id(dispatch(null, key("Escape"), ctx({ enabled: false, typing: true })))).toBe("escape");
  });
});

describe("classifyTyping", () => {
  it("recognises input, textarea, select and contenteditable", () => {
    expect(classifyTyping({ tagName: "INPUT" })).toBe(true);
    expect(classifyTyping({ tagName: "TEXTAREA" })).toBe(true);
    expect(classifyTyping({ tagName: "SELECT" })).toBe(true);
    expect(classifyTyping({ tagName: "DIV", isContentEditable: true })).toBe(true);
    expect(classifyTyping({ tagName: "DIV", getAttribute: (n) => (n === "contenteditable" ? "true" : null) })).toBe(true);
  });

  it("does not treat a plain element or null as typing", () => {
    expect(classifyTyping({ tagName: "DIV" })).toBe(false);
    expect(classifyTyping(null)).toBe(false);
  });
});
