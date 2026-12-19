import { useEffect, useRef } from "preact/hooks";
import type { ShellStore } from "../shell/store";
import { useDeps } from "../deps";
import { strings } from "../strings";
import type { Command } from "./commands";
import { classifyTyping, dispatch, type DispatchContext } from "./dispatcher";

// The one `keydown` seam (032, plan §1/§3.2). It turns a native key event into
// the pure dispatcher's key descriptor, then runs the resulting command against
// the shell store. It is mounted once by the shell; components keep only their
// own handlers (the compose window owns ⌘/Ctrl+Enter), so there is no second
// source of truth for bindings.
//
// The dispatcher owns every rule (typing, prefixes, Esc precedence, shortcuts
// off); this hook only bridges DOM → descriptor → store. Nothing here runs at
// module scope; the listener is attached on mount and removed on unmount.
export function useShortcuts(store: ShellStore): void {
  const deps = useDeps();
  // pending lives in a ref so a keystroke's prefix survives re-renders without
  // re-subscribing the listener. The visible pending state is mirrored into the
  // store for a perceptible cue (plan §4).
  const pending = useRef<string | null>(null);

  useEffect(() => {
    const onKeyDown = (ev: KeyboardEvent): void => {
      const target = ev.target as HTMLElement | null;

      // Enter/Space on a focused control (a button, link or menu item) is that
      // control's own native activation, not the list's Open: let it through so
      // a keyboard user can press the Next-page or toolbar button they tabbed
      // to (SPEC §15.8, plan §4). This is a DOM concern, so it lives here rather
      // than in the pure dispatcher.
      if ((ev.key === "Enter" || ev.key === " ") && isControl(target)) {
        return;
      }

      // A field, a select, a contenteditable, or anything inside the docked
      // compose window suppresses single-key shortcuts (plan §4: compose is a
      // typing context). The window keeps its own ⌘/Ctrl+Enter handler.
      const inCompose = typeof target?.closest === "function" && target.closest(".compose") !== null;
      const typing = classifyTyping(target) || inCompose;

      const ctx: DispatchContext = {
        enabled: store.session.value?.settings.shortcuts ?? true,
        typing,
        dialogOpen: store.helpOpen.value || store.pickerOpen.value,
      };

      const result = dispatch(pending.current, toDescriptor(ev), ctx);
      pending.current = result.pending;
      store.setPendingPrefix(result.pending);

      if (result.command !== null) {
        runCommand(store, deps, result.command);
      }

      if (result.preventDefault) {
        ev.preventDefault();
      }
    };

    document.addEventListener("keydown", onKeyDown);

    // A pending prefix must not outlive the sequence (B1): moving focus or
    // pointing anywhere cancels it, so the "waiting for the next key" cue and
    // the swappable state cannot survive a click into a field.
    const clearPending = (): void => {
      if (pending.current !== null) {
        pending.current = null;
        store.setPendingPrefix(null);
      }
    };

    document.addEventListener("pointerdown", clearPending, true);
    document.addEventListener("focusin", clearPending, true);
    // A blur of the whole window (switching apps, a native dialog) must also
    // cancel a prefix, so the "waiting for the next key" cue never survives the
    // window (032 note 8, closed by 033).
    window.addEventListener("blur", clearPending);
    return () => {
      document.removeEventListener("keydown", onKeyDown);
      document.removeEventListener("pointerdown", clearPending, true);
      document.removeEventListener("focusin", clearPending, true);
      window.removeEventListener("blur", clearPending);
    };
  }, [store, deps]);
}

/** isControl reports whether focus is on an element that owns Enter/Space. */
function isControl(target: HTMLElement | null): boolean {
  if (target === null || typeof target.closest !== "function") {
    return false;
  }

  return target.closest("button, a[href], [role=\"menuitem\"], [role=\"button\"]") !== null;
}

/** toDescriptor turns a native event into the pure layer's key descriptor. */
function toDescriptor(ev: KeyboardEvent): {
  readonly key: string;
  readonly mod: boolean;
  readonly alt: boolean;
  readonly shift: boolean;
} {
  return { key: ev.key, mod: ev.metaKey || ev.ctrlKey, alt: ev.altKey, shift: ev.shiftKey };
}

/** runCommand runs one command against the store (plan §1: it lands on behaviour that exists). */
function runCommand(store: ShellStore, deps: { readonly confirm: (message: string) => boolean }, command: Command): void {
  switch (command.kind) {
    case "compose":
      store.openCompose();
      return;
    case "search":
      store.requestFocus({ kind: "search" });
      return;
    case "open":
      if (store.route.value.threadKey !== undefined) {
        // Already open: opening again is a no-op.
        return;
      }

      store.openActive();
      return;
    case "back":
      store.backToList();
      return;
    case "older":
      if (store.route.value.threadKey !== undefined) {
        store.stepConversation(-1);
      } else {
        store.moveActive(1);
      }

      return;
    case "newer":
      if (store.route.value.threadKey !== undefined) {
        store.stepConversation(1);
      } else {
        store.moveActive(-1);
      }

      return;
    case "nextMessage":
      store.requestFocus({ kind: "message", direction: 1 });
      return;
    case "prevMessage":
      store.requestFocus({ kind: "message", direction: -1 });
      return;
    case "archive":
      void store.actOnCurrentOrSelection("archive");
      return;
    case "delete":
      // In Trash and Spam, delete is permanent and confirms first; elsewhere it
      // moves to Trash and stays undoable, so it does not prompt (SPEC §15.4).
      if (store.route.value.view === "trash" || store.route.value.view === "spam") {
        confirmIfDestructive(store, deps, () => void store.actOnCurrentOrSelection("delete_forever"));
      } else {
        void store.actOnCurrentOrSelection("delete");
      }

      return;
    case "reportSpam":
      void store.actOnCurrentOrSelection("report_spam");
      return;
    case "star":
      starCurrentOrSelection(store);
      return;
    case "select":
      store.selectActive();
      return;
    case "undo":
      store.undoNewest();
      return;
    case "markRead":
      void store.actOnCurrentOrSelection("mark_read");
      return;
    case "markUnread":
      void store.actOnCurrentOrSelection("mark_unread");
      return;
    case "moveTo":
      // `v`/`l` open the picker in move mode: the same control the toolbar's
      // Move-to select drives, keyboard-first (plan §3.5).
      store.openPicker("move");
      return;
    case "folderPicker":
      store.openPicker("go");
      return;
    case "reply":
      void reply(store, "reply");
      return;
    case "replyAll":
      void reply(store, "reply_all");
      return;
    case "forward":
      void reply(store, "forward");
      return;
    case "archiveNewer":
      void store.archiveAndStep(1);
      return;
    case "archiveOlder":
      void store.archiveAndStep(-1);
      return;
    case "goTo":
      void store.showRoute({ view: command.view, page: 1 });
      return;
    case "selectBy":
      store.selectFilter(command.filter);
      return;
    case "moreActions":
      store.requestFocus({ kind: "conversationToolbar" });
      return;
    case "send":
      // Owned by the compose window's own handler (§15.6, plan §1).
      return;
    case "escape":
      // Esc closes the dialog first, then leaves a field (dispatcher decides).
      if (store.helpOpen.value) {
        store.closeHelp();
      } else if (store.pickerOpen.value) {
        store.closePicker();
      } else if (typeof (document.activeElement as HTMLElement | null)?.blur === "function") {
        (document.activeElement as HTMLElement).blur();
      }

      return;
    case "help":
      store.openHelp();
      return;
  }
}

/** confirmIfDestructive asks before a destructive list action (SPEC §15.4, TESTING §4.5). */
function confirmIfDestructive(
  store: ShellStore,
  deps: { readonly confirm: (message: string) => boolean },
  action: () => void,
): void {
  // Deleting from Trash is permanent; elsewhere delete moves to Trash and is
  // undoable, so it does not prompt (only delete-forever does).
  const view = store.route.value.view;
  if ((view === "trash" || view === "spam") && !deps.confirm(strings.actions.confirmDelete)) {
    return;
  }

  action();
}

/** starCurrentOrSelection stars the selection (any unstarred) or toggles the target. */
function starCurrentOrSelection(store: ShellStore): void {
  // With a selection, star every selected row that is not starred yet. Without
  // one, toggle the open conversation or the active row on its current state.
  if (store.selection.value.size > 0) {
    void store.actOnCurrentOrSelection("star");
    return;
  }

  const item = store.activeItem();
  const detail = store.detailState.value;
  const starred =
    store.route.value.threadKey !== undefined && detail.kind === "ready"
      ? detail.detail.starred
      : item?.starred ?? false;
  void store.actOnCurrentOrSelection(starred ? "unstar" : "star");
}

/** reply opens a reply/reply-all/forward compose from the open conversation. */
async function reply(store: ShellStore, mode: "reply" | "reply_all" | "forward"): Promise<void> {
  const detail = store.detailState.value;
  if (detail.kind !== "ready") {
    return;
  }

  const newest = detail.detail.messages[detail.detail.messages.length - 1];
  if (newest === undefined) {
    return;
  }

  store.replyTo(newest, mode);
}
