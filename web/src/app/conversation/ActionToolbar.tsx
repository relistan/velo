import type { JSX } from "preact";
import type { ActionKind, ActionRequest, FoldersResponse, ThreadDetail, ViewKind } from "../api/types";
import { useDeps } from "../deps";
import { strings } from "../strings";
import { baseRequest } from "../shell/actionRequest";
import { ariaKeyshortcuts, shortcutTooltip } from "../keyboard/keymap";
import type { ShellStore } from "../shell/store";
import { Icon } from "../../design/IconSprite";

// The conversation toolbar (021, SPEC §8.4, §15.4): Back already lives in the
// header, so this row carries the conversation actions — archive, delete,
// spam/not-spam, star/unstar, mark read/unread and move-to. In Trash and Spam it
// also offers the destructive "Delete forever" and (for the whole folder) Empty.
// Every button dispatches one §8.4 op; the store applies it optimistically and
// reconciles on the HTTP outcome.
export interface ActionToolbarProps {
  readonly store: ShellStore;
  readonly detail: ThreadDetail;
  readonly view: ViewKind;
  readonly folders: FoldersResponse | null;
}

/** id returns the current conversation's key. */
function detailKey(detail: ThreadDetail): string {
  return detail.key;
}

/** req builds the action request for one op against the open conversation. */
function req(store: ShellStore, detail: ThreadDetail, op: ActionKind, target?: string): ActionRequest {
  const base = baseRequest(store.route.value, store.folders.value, [detailKey(detail)]);
  return { op, ...base, ...(target !== undefined ? { target } : {}) };
}

/** run dispatches one op through the store. */
function run(store: ShellStore, detail: ThreadDetail, op: ActionKind, target?: string): void {
  void store.performAction(req(store, detail, op, target));
}

/** isTrashOrSpam reports whether the current view offers destructive actions. */
function isTrashOrSpam(view: ViewKind): boolean {
  return view === "trash" || view === "spam";
}

/** moveTargets returns the folders a move-to menu offers (not the current one). */
function moveTargets(folders: FoldersResponse | null, detail: ThreadDetail): { id: number; name: string }[] {
  if (folders === null) {
    return [];
  }

  const currentNames = new Set(detail.folders.map((f) => f.name));

  return folders.folders
    .filter((f) => f.role !== "trash" && f.role !== "drafts" && !currentNames.has(f.name))
    .map((f) => ({ id: f.id, name: f.name }));
}

export function ActionToolbar({ store, detail, view, folders }: ActionToolbarProps): JSX.Element {
  // Destructive actions confirm through the injected seam, never window.confirm
  // (031 review B1, TESTING §4.5/§12.5).
  const { confirm } = useDeps();
  const confirmThen = (action: () => void): void => {
    if (confirm(strings.actions.confirmDelete)) {
      action();
    }
  };
  const spam = view === "spam";
  const destructive = isTrashOrSpam(view);

  return (
    <div class="conversation__actions" role="toolbar" aria-label={strings.actions.toolbarLabel}>
      <button
        type="button"
        class="conversation__action"
        aria-keyshortcuts={ariaKeyshortcuts("archive")}
        title={shortcutTooltip(strings.actions.archive, "archive")}
        onClick={() => run(store, detail, "archive")}
      >
        <Icon name="archive" size={18} />
        {strings.actions.archive}
      </button>

      {destructive ? (
        <button
          type="button"
          class="conversation__action conversation__action--danger"
          onClick={() => confirmThen(() => run(store, detail, "delete_forever"))}
        >
          {strings.actions.deleteForever}
        </button>
      ) : (
        <button
          type="button"
          class="conversation__action"
          aria-keyshortcuts={ariaKeyshortcuts("delete")}
          title={shortcutTooltip(strings.actions.delete, "delete")}
          onClick={() => run(store, detail, "delete")}
        >
          <Icon name="delete" size={18} />
          {strings.actions.delete}
        </button>
      )}

      <button
        type="button"
        class="conversation__action"
        aria-keyshortcuts={ariaKeyshortcuts("reportSpam")}
        title={shortcutTooltip(
          spam ? strings.actions.notSpamLabel : strings.actions.reportSpamLabel,
          "reportSpam",
        )}
        onClick={() => run(store, detail, spam ? "not_spam" : "report_spam")}
      >
        <Icon name="spam" size={18} />
        {spam ? strings.actions.notSpamLabel : strings.actions.reportSpamLabel}
      </button>

      <button
        type="button"
        class="conversation__action"
        aria-keyshortcuts={ariaKeyshortcuts("star")}
        title={shortcutTooltip(detail.starred ? strings.actions.unstar : strings.actions.star, "star")}
        onClick={() => run(store, detail, detail.starred ? "unstar" : "star")}
      >
        <Icon name={detail.starred ? "star" : "starOutline"} size={18} />
        {detail.starred ? strings.actions.unstar : strings.actions.star}
      </button>

      <button
        type="button"
        class="conversation__action"
        aria-keyshortcuts={ariaKeyshortcuts(detail.unread ? "markRead" : "markUnread")}
        title={shortcutTooltip(detail.unread ? strings.actions.markRead : strings.actions.markUnread, detail.unread ? "markRead" : "markUnread")}
        onClick={() => run(store, detail, detail.unread ? "mark_read" : "mark_unread")}
      >
        <Icon name={detail.unread ? "mailOpen" : "mail"} size={18} />
        {detail.unread ? strings.actions.markRead : strings.actions.markUnread}
      </button>

      <MoveMenu store={store} detail={detail} folders={folders} />

      {destructive ? (
        <button
          type="button"
          class="conversation__action conversation__action--danger"
          onClick={() =>
            confirmThen(() =>
              void store.performAction({
                op: view === "trash" ? "empty_trash" : "empty_junk",
                view,
              }),
            )
          }
        >
          {view === "trash" ? strings.actions.emptyTrash : strings.actions.emptySpam}
        </button>
      ) : null}
    </div>
  );
}

/** MoveMenu renders a native select that dispatches a move on change. */
function MoveMenu({
  store,
  detail,
  folders,
}: {
  readonly store: ShellStore;
  readonly detail: ThreadDetail;
  readonly folders: FoldersResponse | null;
}): JSX.Element {
  const targets = moveTargets(folders, detail);

  return (
    <label class="conversation__move">
      <span class="conversation__move-label">{strings.actions.moveTo}</span>
      <select
        class="conversation__move-select"
        aria-label={strings.actions.moveTo}
        aria-keyshortcuts={ariaKeyshortcuts("moveTo")}
        title={shortcutTooltip(strings.actions.moveTo, "moveTo")}
        value=""
        onChange={(ev) => {
          const target = (ev.currentTarget as HTMLSelectElement).value;
          if (target !== "") {
            run(store, detail, "move", target);
          }
        }}
      >
        <option value="">{strings.actions.moveTo}</option>
        {targets.map((t) => (
          <option key={t.id} value={t.name}>
            {t.name}
          </option>
        ))}
      </select>
    </label>
  );
}
