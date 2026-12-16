// The pure keyboard dispatcher (032, SPEC §15.6, plan §1/§3.2). It turns a
// *key descriptor* plus a small context into {state, command, preventDefault}.
// It owns the two-key prefixes (`g …`, `* …`), the ignore-while-typing rule,
// `Esc` precedence and the shortcuts-off rule, and it touches no DOM: the one
// `keydown` seam (useShortcuts) builds the descriptor and runs the command.
//
// Rules (plan §4):
// - a key we do not own is never prevented and never becomes a command;
// - while typing, single-key shortcuts are suppressed, `⌘/Ctrl` combos and Esc
//   still work;
// - with shortcuts off, no single-key or modified command dispatches (WCAG
//   2.1.4), and field editing is never swallowed;
// - Esc closes an open dialog first, then leaves a field, else does nothing;
// - a sequence prefix is shown as pending; only a key the map knows continues
//   it. Any other key cancels the prefix and then passes straight through, so
//   Tab, Shift, arrows and function keys keep working; a prefix never eats
//   input (no prefix timer, plan §3.3, B1).

import type { Command } from "./commands";
import { isPrefix, lookupSequence, lookupSingle, type KeyDescriptor } from "./keymap";

/** DispatchContext is everything the pure layer needs to know about the screen. */
export interface DispatchContext {
  /** enabled mirrors the `shortcuts` setting (SPEC §15.6, §15.8). */
  readonly enabled: boolean;
  /**
   * typing is true when focus is in a text field, a textarea, a select, a
   * contenteditable region or the compose window: single-key shortcuts must be
   * ignored there (the classic bug, plan §4).
   */
  readonly typing: boolean;
  /** dialogOpen is true while the shortcut help dialog is up. */
  readonly dialogOpen: boolean;
}

/** DispatchResult is the next state plus what the seam should do. */
export interface DispatchResult {
  /** pending is the prefix awaiting its second key ("g"/"*"), or null. */
  readonly pending: string | null;
  /** command is the action to run, or null when the key is not ours. */
  readonly command: Command | null;
  /** preventDefault is true only for a key we actively consumed. */
  readonly preventDefault: boolean;
}

/** idle is the neutral result (no command, nothing consumed, prefix cleared). */
function idle(pending: string | null = null): DispatchResult {
  return { pending, command: null, preventDefault: false };
}

/** isModKey reports a modified key press we never claim as a bare shortcut. */
function isModified(key: KeyDescriptor): boolean {
  return key.mod === true || key.alt === true;
}

/**
 * dispatch advances the keyboard state machine by one key press. `pending` is
 * the prefix left from the previous press (null when none).
 */
export function dispatch(pending: string | null, key: KeyDescriptor, ctx: DispatchContext): DispatchResult {
  // Esc precedence: an open dialog, then a field, then nothing. This works with
  // shortcuts off too, so a keyboard user is never trapped (plan §4).
  if (key.key === "Escape") {
    if (ctx.dialogOpen || ctx.typing) {
      return { pending: null, command: { kind: "escape" }, preventDefault: true };
    }

    return idle();
  }

  // A modifier combo is never a bare shortcut; it passes straight through. The
  // one modified binding (⌘/Ctrl+Enter) belongs to the compose window.
  if (isModified(key)) {
    return idle();
  }

  // With a modal open, only Esc (handled above) and the dialog's own controls
  // act; no other shortcut fires behind a dialog (plan §4).
  if (ctx.dialogOpen) {
    return idle();
  }

  // Off means off (WCAG 2.1.4): no single-key command, and nothing is swallowed.
  if (!ctx.enabled) {
    return idle();
  }

  // A pending prefix never swallows input (B1). A key typed into a field
  // cancels it and reaches the field; a key we do not own cancels it and passes
  // through (Tab must move focus, Shift/F-keys must reach the browser); only a
  // real continuation is consumed.
  if (pending !== null) {
    if (ctx.typing) {
      return idle();
    }

    const row = lookupSequence(pending, key);
    if (row !== null) {
      return { pending: null, command: row.command, preventDefault: true };
    }

    return idle();
  }

  // While typing, nothing single-key fires (Esc and modifiers were handled).
  if (ctx.typing) {
    return idle();
  }

  // A prefix starts a two-key sequence and shows as pending.
  const prefix = isPrefix(key);
  if (prefix !== null) {
    return { pending: prefix, command: null, preventDefault: true };
  }

  const row = lookupSingle(key);
  if (row === null) {
    // Not ours: never preventDefault an unbound key (plan §4).
    return idle();
  }

  return { pending: null, command: row.command, preventDefault: true };
}

/**
 * classifyTyping says whether a focused element suppresses single-key shortcuts
 * (plan §4). It reads only tag names, roles and the contenteditable attribute,
 * so it works identically in happy-dom and a real browser.
 */
export function classifyTyping(target: {
  readonly tagName?: string;
  readonly getAttribute?: (name: string) => string | null;
  readonly isContentEditable?: boolean;
  readonly contentEditable?: string;
} | null): boolean {
  if (target === null) {
    return false;
  }

  const tag = (target.tagName ?? "").toUpperCase();
  if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") {
    return true;
  }

  if (target.isContentEditable === true) {
    return true;
  }

  const editable = target.getAttribute?.("contenteditable") ?? target.contentEditable;
  return editable === "" || editable === "true" || editable === "plaintext-only";
}
