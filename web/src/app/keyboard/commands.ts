// The tagged union every key binding resolves to (032, SPEC §15.6, plan §2).
// It is data, not behaviour: the pure dispatcher yields one of these and the one
// `keydown` seam (useShortcuts) runs it against the shell store. Keeping it a
// closed union means the key map, the help dialog and the seam cannot drift:
// adding a row without handling it is a type error.

import type { RoleView } from "../router/routes";

/** The `*` sequence's filters (SPEC §15.6). */
export type SelectFilter = "all" | "none" | "read" | "unread" | "starred" | "unstarred";

/** Command is one keyboard action (§15.6). */
export type Command =
  | { readonly kind: "compose" }
  | { readonly kind: "search" }
  | { readonly kind: "open" }
  | { readonly kind: "back" }
  | { readonly kind: "older" }
  | { readonly kind: "newer" }
  | { readonly kind: "nextMessage" }
  | { readonly kind: "prevMessage" }
  | { readonly kind: "archive" }
  | { readonly kind: "delete" }
  | { readonly kind: "reportSpam" }
  | { readonly kind: "star" }
  | { readonly kind: "select" }
  | { readonly kind: "undo" }
  | { readonly kind: "markRead" }
  | { readonly kind: "markUnread" }
  | { readonly kind: "moveTo" }
  | { readonly kind: "folderPicker" }
  | { readonly kind: "reply" }
  | { readonly kind: "replyAll" }
  | { readonly kind: "forward" }
  | { readonly kind: "archiveNewer" }
  | { readonly kind: "archiveOlder" }
  | { readonly kind: "goTo"; readonly view: RoleView }
  | { readonly kind: "selectBy"; readonly filter: SelectFilter }
  | { readonly kind: "moreActions" }
  | { readonly kind: "send" }
  | { readonly kind: "escape" }
  | { readonly kind: "help" };

/**
 * commandId returns a stable string id for a command, so a test can assert which
 * binding a key produced without depending on object identity.
 */
export function commandId(command: Command): string {
  switch (command.kind) {
    case "goTo":
      return `goTo:${command.view}`;
    case "selectBy":
      return `selectBy:${command.filter}`;
    default:
      return command.kind;
  }
}
