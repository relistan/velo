// The one keyboard key map (032, SPEC §15.6, plan §3.1). Every binding in the
// §15.6 table lives here once, as data: the dispatcher matches against it, the
// help dialog renders from it, and icon buttons take their `aria-keyshortcuts`
// and tooltips from it. Adding a shortcut anywhere else would let the help text
// drift from the behaviour, so there is no other list.
//
// A binding is matched against a *key descriptor* (what the key produced plus
// the modifiers), never a live DOM event, so the pure dispatcher needs no
// globals (plan §3.2, TESTING §12.2).
//
// Matching rule: a single letter is case-sensitive on the map side, so `i` means
// the plain key and `I` means Shift+i; every other key (`#`, `?`, `Enter`) is
// matched on the character the layout produced, ignoring Shift (so `?` works
// whether or not the layout needs Shift for it).

import type { RoleView } from "../router/routes";
import { strings } from "../strings";
import type { Command } from "./commands";

/** KeyDescriptor is one key press: the produced key plus the modifiers we care about. */
export interface KeyDescriptor {
  /** The key the layout produced (`c`, `I`, `#`, `?`, `Enter`, `Escape`). */
  readonly key: string;
  /** mod is ⌘ on macOS or Ctrl elsewhere (one binding, both hosts). */
  readonly mod?: boolean;
  readonly alt?: boolean;
  readonly shift?: boolean;
}

/** KeySequence is the one or two keys that make up a binding. */
export type KeySequence = readonly KeyDescriptor[];

/**
 * DispatchPath says who acts on a row:
 * - `binding`: the plain single-key path in the dispatcher;
 * - `context`: the dispatcher decides from context (Esc: dialog > field > nothing);
 * - `component`: a component owns it (the compose window owns ⌘/Ctrl+Enter).
 * All three still appear in the help dialog and `aria-keyshortcuts`.
 */
export type DispatchPath = "binding" | "context" | "component";

/** KeyRow is one line of SPEC §15.6. */
export interface KeyRow {
  readonly command: Command;
  /** keys holds the alternative sequences; `o` and `Enter` are two rows' worth. */
  readonly keys: readonly KeySequence[];
  /** display is the help-dialog key column ("o, Enter", "Shift+i", "g i"). */
  readonly display: string;
  /**
   * aria is the `aria-keyshortcuts` value. The ARIA syntax cannot express a
   * two-key sequence, so a sequence carries its first key (the prefix the user
   * can perceive) rather than a false single-key claim.
   */
  readonly aria: string;
  readonly label: string;
  readonly dispatch: DispatchPath;
}

/** key builds one descriptor. */
function key(k: string, extra: Partial<KeyDescriptor> = {}): KeyDescriptor {
  return { key: k, ...extra };
}

const kb = strings.keyboard;

const roleGo: readonly { readonly view: RoleView; readonly label: string; readonly second: string }[] = [
  { view: "inbox", label: kb.labels.goInbox, second: "i" },
  { view: "starred", label: kb.labels.goStarred, second: "s" },
  { view: "sent", label: kb.labels.goSent, second: "t" },
  { view: "drafts", label: kb.labels.goDrafts, second: "d" },
  { view: "all", label: kb.labels.goAll, second: "a" },
];

const selectGo: readonly { readonly filter: "all" | "none" | "read" | "unread" | "starred" | "unstarred"; readonly label: string; readonly second: string }[] = [
  { filter: "all", label: kb.labels.selectAll, second: "a" },
  { filter: "none", label: kb.labels.selectNone, second: "n" },
  { filter: "read", label: kb.labels.selectRead, second: "r" },
  { filter: "unread", label: kb.labels.selectUnread, second: "u" },
  { filter: "starred", label: kb.labels.selectStarred, second: "s" },
  { filter: "unstarred", label: kb.labels.selectUnstarred, second: "t" },
];

/** keyRows is SPEC §15.6, row for row. */
export const keyRows: readonly KeyRow[] = [
  { command: { kind: "compose" }, keys: [[key("c")]], display: "c", aria: "c", label: kb.labels.compose, dispatch: "binding" },
  { command: { kind: "search" }, keys: [[key("/")]], display: "/", aria: "/", label: kb.labels.search, dispatch: "binding" },
  { command: { kind: "older" }, keys: [[key("j")]], display: "j", aria: "j", label: kb.labels.older, dispatch: "binding" },
  { command: { kind: "newer" }, keys: [[key("k")]], display: "k", aria: "k", label: kb.labels.newer, dispatch: "binding" },
  { command: { kind: "nextMessage" }, keys: [[key("n")]], display: "n", aria: "n", label: kb.labels.nextMessage, dispatch: "binding" },
  { command: { kind: "prevMessage" }, keys: [[key("p")]], display: "p", aria: "p", label: kb.labels.prevMessage, dispatch: "binding" },
  {
    command: { kind: "open" },
    keys: [[key("o")], [key("Enter")]],
    display: "o, Enter",
    aria: "o Enter",
    label: kb.labels.open,
    dispatch: "binding",
  },
  { command: { kind: "back" }, keys: [[key("u")]], display: "u", aria: "u", label: kb.labels.back, dispatch: "binding" },
  {
    command: { kind: "archive" },
    keys: [[key("e")], [key("y")]],
    display: "e, y",
    aria: "e y",
    label: kb.labels.archive,
    dispatch: "binding",
  },
  { command: { kind: "delete" }, keys: [[key("#")]], display: "#", aria: "#", label: kb.labels.delete, dispatch: "binding" },
  { command: { kind: "reportSpam" }, keys: [[key("!")]], display: "!", aria: "!", label: kb.labels.reportSpam, dispatch: "binding" },
  { command: { kind: "star" }, keys: [[key("s")]], display: "s", aria: "s", label: kb.labels.star, dispatch: "binding" },
  { command: { kind: "select" }, keys: [[key("x")]], display: "x", aria: "x", label: kb.labels.select, dispatch: "binding" },
  { command: { kind: "undo" }, keys: [[key("z")]], display: "z", aria: "z", label: kb.labels.undo, dispatch: "binding" },
  {
    command: { kind: "markRead" },
    keys: [[key("I", { shift: true })]],
    display: "Shift+i",
    aria: "Shift+I",
    label: kb.labels.markRead,
    dispatch: "binding",
  },
  {
    command: { kind: "markUnread" },
    keys: [[key("U", { shift: true })]],
    display: "Shift+u",
    aria: "Shift+U",
    label: kb.labels.markUnread,
    dispatch: "binding",
  },
  {
    command: { kind: "moveTo" },
    keys: [[key("v")], [key("l")]],
    display: "v, l",
    aria: "v l",
    label: kb.labels.moveTo,
    dispatch: "binding",
  },
  { command: { kind: "folderPicker" }, keys: [[key("g"), key("l")]], display: "g l", aria: "g", label: kb.labels.folderPicker, dispatch: "binding" },
  { command: { kind: "reply" }, keys: [[key("r")]], display: "r", aria: "r", label: kb.labels.reply, dispatch: "binding" },
  { command: { kind: "replyAll" }, keys: [[key("a")]], display: "a", aria: "a", label: kb.labels.replyAll, dispatch: "binding" },
  { command: { kind: "forward" }, keys: [[key("f")]], display: "f", aria: "f", label: kb.labels.forward, dispatch: "binding" },
  {
    command: { kind: "archiveNewer" },
    keys: [[key("[")]],
    display: "[",
    aria: "[",
    label: kb.labels.archiveNewer,
    dispatch: "binding",
  },
  {
    command: { kind: "archiveOlder" },
    keys: [[key("]")]],
    display: "]",
    aria: "]",
    label: kb.labels.archiveOlder,
    dispatch: "binding",
  },
  ...roleGo.map(
    (r): KeyRow => ({
      command: { kind: "goTo", view: r.view },
      keys: [[key("g"), key(r.second)]],
      display: `g ${r.second}`,
      aria: "g",
      label: r.label,
      dispatch: "binding",
    }),
  ),
  ...selectGo.map(
    (s): KeyRow => ({
      command: { kind: "selectBy", filter: s.filter },
      keys: [[key("*"), key(s.second)]],
      display: `* ${s.second}`,
      aria: "*",
      label: s.label,
      dispatch: "binding",
    }),
  ),
  { command: { kind: "moreActions" }, keys: [[key(".")]], display: ".", aria: ".", label: kb.labels.moreActions, dispatch: "binding" },
  {
    command: { kind: "send" },
    keys: [[key("Enter", { mod: true })]],
    display: "⌘/Ctrl+Enter",
    aria: "Control+Enter Meta+Enter",
    label: kb.labels.send,
    dispatch: "component",
  },
  {
    command: { kind: "escape" },
    keys: [[key("Escape")]],
    display: "Esc",
    aria: "Escape",
    label: kb.labels.escape,
    dispatch: "context",
  },
  { command: { kind: "help" }, keys: [[key("?")]], display: "?", aria: "?", label: kb.labels.help, dispatch: "binding" },
];

/** isLetter reports whether a map key is a bare letter (case encodes Shift). */
function isLetter(k: string): boolean {
  return /^[A-Za-z]$/.test(k);
}

/**
 * matches reports whether a pressed descriptor satisfies one binding key.
 * Letters compare case-insensitively with Shift derived from the map's case;
 * every other key compares on the produced character and ignores Shift.
 */
export function matches(pressed: KeyDescriptor, want: KeyDescriptor): boolean {
  if ((pressed.mod ?? false) !== (want.mod ?? false) || (pressed.alt ?? false) !== (want.alt ?? false)) {
    return false;
  }

  if (isLetter(want.key)) {
    if (pressed.key.toLowerCase() !== want.key.toLowerCase()) {
      return false;
    }

    // The map's case encodes Shift: `i` is the plain key, `I` is Shift+i.
    const wantShift = want.key !== want.key.toLowerCase();
    return (pressed.shift ?? false) === wantShift;
  }

  return pressed.key === want.key || pressed.key.toLowerCase() === want.key.toLowerCase();
}

/** pendingPrefixes returns the first keys of every two-key sequence (`g`, `*`). */
export function pendingPrefixes(): readonly string[] {
  const seen = new Set<string>();
  for (const row of keyRows) {
    for (const seq of row.keys) {
      const first = seq[0];
      if (seq.length > 1 && first !== undefined) {
        seen.add(first.key);
      }
    }
  }

  return [...seen];
}

/** lookupSingle finds a one-key binding, or null. */
export function lookupSingle(pressed: KeyDescriptor): KeyRow | null {
  for (const row of keyRows) {
    for (const seq of row.keys) {
      if (seq.length === 1 && seq[0] !== undefined && matches(pressed, seq[0])) {
        return row;
      }
    }
  }

  return null;
}

/** lookupSequence finds the second key of `prefix <key>`, or null. */
export function lookupSequence(prefix: string, pressed: KeyDescriptor): KeyRow | null {
  for (const row of keyRows) {
    for (const seq of row.keys) {
      const first = seq[0];
      const second = seq[1];
      if (seq.length === 2 && first !== undefined && second !== undefined) {
        if (first.key === prefix && matches(pressed, second)) {
          return row;
        }
      }
    }
  }

  return null;
}

/** isPrefix reports whether a pressed descriptor starts a two-key sequence. */
export function isPrefix(pressed: KeyDescriptor): string | null {
  for (const row of keyRows) {
    for (const seq of row.keys) {
      const first = seq[0];
      if (seq.length > 1 && first !== undefined && matches(pressed, first)) {
        return first.key;
      }
    }
  }

  return null;
}

/** ariaKeyshortcuts returns the `aria-keyshortcuts` value for a command, or undefined. */
export function ariaKeyshortcuts(kind: Command["kind"]): string | undefined {
  return keyRows.find((row) => row.command.kind === kind)?.aria;
}

/** shortcutTooltip appends a binding to a control's tooltip (SPEC §15.8). */
export function shortcutTooltip(label: string, kind: Command["kind"]): string {
  const display = keyRows.find((row) => row.command.kind === kind)?.display;

  return display === undefined ? label : `${label} (${display})`;
}

/** helpRows is what the help dialog renders: the §15.6 table, in order. */
export function helpRows(): readonly KeyRow[] {
  return keyRows;
}
