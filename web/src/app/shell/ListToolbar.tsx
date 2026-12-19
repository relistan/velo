import type { JSX } from "preact";
import { useState } from "preact/hooks";
import type { MessageSummary, ThreadSummary } from "../api/types";
import { useDeps } from "../deps";
import { formatCount } from "../format";
import { strings } from "../strings";
import { Icon, type IconName } from "../../design/IconSprite";
import { rowKey } from "../keyboard/selection";
import type { SelectFilter } from "../keyboard/commands";
import type { ShellStore } from "./store";

// The list toolbar (034, SPEC §15.2). Without a selection it offers the select
// menu, Refresh and the range; with one, the action buttons replace Refresh and
// carry the selected count. Below 768 px the row hover actions live here (SPEC
// §15.9). Menu filters and the `*` shortcuts share the store's one selection.
export interface ListToolbarProps {
  readonly store: ShellStore;
  readonly items: readonly (ThreadSummary | MessageSummary)[];
  readonly locale: string;
}

/** selectFilters is the menu's order, matching the `*` filters. */
const selectFilters: readonly { filter: SelectFilter; label: string }[] = [
  { filter: "all", label: strings.shell.selectAll },
  { filter: "none", label: strings.shell.selectNone },
  { filter: "read", label: strings.shell.selectRead },
  { filter: "unread", label: strings.shell.selectUnread },
  { filter: "starred", label: strings.shell.selectStarred },
  { filter: "unstarred", label: strings.shell.selectUnstarred },
];

export function ListToolbar({ store, items, locale }: ListToolbarProps): JSX.Element {
  const { confirm } = useDeps();
  const [menuOpen, setMenuOpen] = useState(false);
  const selection = store.selection.value;
  const count = selection.size;
  const view = store.route.value.view;
  const destructive = view === "trash" || view === "spam";
  const narrow = store.narrow.value;

  // The selection's mark toggle follows the active row when it is selected,
  // else the first selected row (034 plan §4.2). It never guesses with none.
  const active = store.activeItem();
  const activeSelected = active !== null && selection.has(rowKey(active));
  const markTarget = activeSelected ? active : items.find((item) => selection.has(rowKey(item))) ?? null;
  const markOp = markTarget?.unread === true ? "mark_read" : "mark_unread";
  const markLabel = markOp === "mark_read" ? strings.actions.markRead : strings.actions.markUnread;
  // Below 768 px the row hover control is replaced by this toolbar button, so it
  // must derive its op from the active row it acts on, never from a selection
  // that may be empty or mixed (034 review B4, SPEC §15.9).
  const rowMarkOp = active?.unread === true ? "mark_read" : "mark_unread";
  const rowMarkLabel = rowMarkOp === "mark_read" ? strings.actions.markRead : strings.actions.markUnread;

  const run = (op: Parameters<ShellStore["actOnCurrentOrSelection"]>[0], target?: string): void => {
    void store.actOnCurrentOrSelection(op, target);
  };

  const onDelete = (): void => {
    if (destructive) {
      if (confirm(strings.actions.confirmDelete)) {
        run("delete_forever");
      }
      return;
    }

    run("delete");
  };

  const actOnHovered = (op: Parameters<ShellStore["actOnRow"]>[1], target?: string): void => {
    const item = store.activeItem();
    if (item !== null) {
      void store.actOnRow(item, op, target);
    }
  };

  const allSelected = items.length > 0 && items.every((item) => selection.has(rowKey(item)));

  /** iconButton is one toolbar action: icon only, named by aria-label and tooltip. */
  const iconButton = (icon: IconName, label: string, onClick: () => void): JSX.Element => (
    <button type="button" class="list-toolbar__icon" aria-label={label} title={label} onClick={onClick}>
      <Icon name={icon} />
    </button>
  );

  return (
    <div class={count > 0 ? "list-toolbar list-toolbar--selected" : "list-toolbar"} role="toolbar" aria-label={strings.shell.listLabel}>
      <div class="list-toolbar__select">
        <input
          type="checkbox"
          class="list-toolbar__check"
          aria-label={strings.shell.selectAllCheckbox}
          checked={allSelected}
          ref={(el) => {
            if (el !== null) {
              el.indeterminate = count > 0 && !allSelected;
            }
          }}
          onChange={() => store.selectFilter(count > 0 ? "none" : "all")}
        />
        <button
          type="button"
          class="list-toolbar__icon list-toolbar__select-toggle"
          aria-label={strings.shell.selectLabel}
          title={strings.shell.selectMenuLabel}
          aria-haspopup="menu"
          aria-expanded={menuOpen}
          onClick={() => setMenuOpen(!menuOpen)}
        >
          <Icon name="caret" />
        </button>
        {menuOpen ? (
          <ul class="list-toolbar__menu" role="menu" aria-label={strings.shell.selectMenuLabel}>
            {selectFilters.map(({ filter, label }) => (
              <li key={filter} role="none">
                <button
                  type="button"
                  role="menuitem"
                  class="list-toolbar__menuitem"
                  onClick={() => {
                    store.selectFilter(filter);
                    setMenuOpen(false);
                  }}
                >
                  {label}
                </button>
              </li>
            ))}
          </ul>
        ) : null}
      </div>
      {count > 0 ? (
        <>
          <span class="list-toolbar__count" aria-live="polite">
            {strings.shell.selectionCount.replace("{count}", formatCount(count, locale))}
          </span>
          <span class="list-toolbar__divider" aria-hidden="true" />
          {iconButton("archive", strings.actions.archive, () => run("archive"))}
          {iconButton("spam", strings.actions.reportSpamLabel, () => run("report_spam"))}
          {iconButton("delete", destructive ? strings.actions.deleteForever : strings.actions.delete, onDelete)}
          <span class="list-toolbar__divider" aria-hidden="true" />
          {iconButton(markOp === "mark_read" ? "mailOpen" : "mail", markLabel, () => run(markOp))}
          {iconButton("move", strings.actions.moveTo, () => store.openPicker("move"))}
          <span class="list-toolbar__spacer" />
          {iconButton("close", strings.shell.clearSelection, () => store.clearSelection())}
        </>
      ) : (
        <>
          {iconButton("refresh", strings.shell.refresh, () => void store.refresh())}
          {narrow ? (
            <div class="list-toolbar__hover-actions" role="group" aria-label={strings.actions.toolbarLabel}>
              {iconButton("archive", strings.actions.archive, () => actOnHovered("archive"))}
              {iconButton("delete", destructive ? strings.actions.deleteForever : strings.actions.delete, onDelete)}
              {iconButton(rowMarkOp === "mark_read" ? "mailOpen" : "mail", rowMarkLabel, () => actOnHovered(rowMarkOp))}
            </div>
          ) : null}
        </>
      )}
    </div>
  );
}
