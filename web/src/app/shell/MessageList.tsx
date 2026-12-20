import type { JSX } from "preact";
import { Icon } from "../../design/IconSprite";
import { useEffect, useRef, useState } from "preact/hooks";
import type {
  MessageSummary,
  Participant,
  ThreadFolderChip,
  ThreadSummary,
  ThreadsResponse,
} from "../api/types";
import type { Clock } from "../clock";
import { formatListDate } from "../format";
import { avatarFor } from "../list/avatar";
import { pageRange } from "../list/pageRange";
import { ConversationView } from "../conversation/ConversationView";
import { strings } from "../strings";
import { Pagination } from "./Pagination";
import { ListToolbar } from "./ListToolbar";
import { useDeps } from "../deps";
import { rowKey } from "../keyboard/selection";
import { clampIndex, isTabbable } from "../keyboard/rovingFocus";
import type { ShellStore } from "./store";


// The message list (014, SPEC §15.3, plan §2.5). The session's conversationView
// setting decides which row component renders; the client never guesses. Text is
// rendered as text (never HTML), so a hostile subject or sender name cannot
// inject markup (plan §3). Hover actions, selection and prefetch are later items.
export interface MessageListProps {
  readonly store: ShellStore;
  readonly clock: Clock;
  readonly locale: string;
  readonly timeZone: string;
}

export function MessageList({ store, clock, locale, timeZone }: MessageListProps): JSX.Element {
  const state = store.listState.value;
  const session = store.session.value;
  const conversationView = session?.settings.conversationView ?? true;

  // A route carrying a thread key shows the conversation instead of the list
  // (018, SPEC §15.3).
  if (store.route.value.threadKey !== undefined) {
    return <ConversationView store={store} clock={clock} locale={locale} timeZone={timeZone} />;
  }

  if (state.kind === "loading") {
    return <p class="list__status">{strings.shell.loading}</p>;
  }

  if (state.kind === "syncing") {
    return (
      <div class="list__status" role="status">
        <p>{state.message}</p>
        <button type="button" class="list__retry" onClick={() => void store.refresh()}>
          {strings.shell.retry}
        </button>
      </div>
    );
  }

  if (state.kind === "error") {
    return (
      <div class="list__status" role="alert">
        <p>{state.message}</p>
      </div>
    );
  }

  return (
    <>
      <SearchingNotice store={store} />
      <ReadyList
        store={store}
        response={state.response}
        conversationView={conversationView}
        me={session?.user.username ?? ""}
        clock={clock}
        locale={locale}
        timeZone={timeZone}
      />
    </>
  );
}

/**
 * SearchingNotice shows "Searching older mail…" while a search's server pass
 * runs (030, SPEC §11.2). It is a polite status region so assistive technology
 * announces it without interrupting; the store bounds its lifetime.
 */
function SearchingNotice({ store }: { readonly store: ShellStore }): JSX.Element | null {
  if (!store.searching.value) {
    return null;
  }

  return (
    <p class="list__notice" role="status" aria-live="polite">
      {strings.search.searching}
    </p>
  );
}

/** ReadyList renders a loaded page: rows, an empty state, and pagination. */
function ReadyList(props: {
  readonly store: ShellStore;
  readonly response: ThreadsResponse;
  readonly conversationView: boolean;
  readonly me: string;
  readonly clock: Clock;
  readonly locale: string;
  readonly timeZone: string;
}): JSX.Element {
  const { store, response, conversationView, me, clock, locale, timeZone } = props;
  const route = store.route.value;
  const size = store.session.value?.settings.pageSize ?? 50;
  const range = pageRange(response.total, route.page, size);
  const now = clock.now();
  const selection = store.selection.value;
  // Repair a stale index against this page, so exactly one row stays tabbable
  // even right after an action removed rows (SPEC §15.8).
  const activeIndex = clampIndex(store.activeIndex.value, response.items.length);
  const rowRefs = useRef(new Map<string, HTMLElement>());

  // Keyboard focus lands on the roving row the store asked for (032, SPEC
  // §15.8): `j`/`k` and Back to the list both request a row by key.
  const focusRequest = store.focusRequest.value;
  useEffect(() => {
    if (focusRequest === null || focusRequest.target.kind !== "row") {
      return;
    }

    rowRefs.current.get(focusRequest.target.key)?.focus();
  }, [focusRequest]);

  // A page past the end (the server does not clamp the upper bound) still shows
  // the pagination, so the ‹ arrow gives a way back (plan §5).
  if (response.items.length === 0 && response.total === 0) {
    return <p class="list__status">{strings.shell.empty}</p>;
  }

  const registerRow = (key: string, el: HTMLElement | null): void => {
    if (el === null) {
      rowRefs.current.delete(key);
    } else {
      rowRefs.current.set(key, el);
    }
  };

  return (
    <>
      <ListToolbar store={store} items={response.items} locale={locale} />
      {response.items.length === 0 ? (
        <p class="list__status">{strings.shell.empty}</p>
      ) : (
        <table class="list" role="grid" aria-label={strings.shell.listLabel} aria-multiselectable="true">
          <caption class="visually-hidden">{strings.shell.listLabel}</caption>
          <tbody>
            {response.items.map((item, index) => {
              const key = rowKey(item);
              const tabbable = isTabbable(activeIndex, index);
              const selected = selection.has(key);
              return conversationView && isThread(item) ? (
                <ThreadRow
                  key={item.key}
                  thread={item}
                  store={store}
                  me={me}
                  now={now}
                  locale={locale}
                  timeZone={timeZone}
                  tabbable={tabbable}
                  selected={selected}
                  dropActive={store.dragKeys.value?.has(key) === true}
                  selectRow={(range) => store.selectRow(key, range)}
                  registerRef={(el) => registerRow(key, el)}
                />
              ) : isMessage(item) ? (
                <MessageRow
                  key={item.id}
                  message={item}
                  store={store}
                  me={me}
                  now={now}
                  locale={locale}
                  timeZone={timeZone}
                  tabbable={tabbable}
                  selected={selected}
                  dropActive={store.dragKeys.value?.has(key) === true}
                  selectRow={(range) => store.selectRow(key, range)}
                  registerRef={(el) => registerRow(key, el)}
                />
              ) : null;
            })}
          </tbody>
        </table>
      )}
      <Pagination store={store} range={range} locale={locale} />
    </>
  );
}

/** openThread navigates to the conversation, moving focus to its heading (SPEC §15.8). */
function openThread(store: ShellStore, threadKey: string): void {
  void store.showRoute({ ...store.route.value, threadKey }).then(() => {
    store.requestFocus({ kind: "conversationHeading" });
  });
}

/** isThread narrows a list item to a conversation row. */
function isThread(item: ThreadSummary | MessageSummary): item is ThreadSummary {
  return "participants" in item;
}

/** isMessage narrows a list item to a message row. */
function isMessage(item: ThreadSummary | MessageSummary): item is MessageSummary {
  return "from" in item;
}

/** RowProps are the shared row props (grid roving focus + selection, 032). */
interface RowProps {
  readonly store: ShellStore;
  readonly me: string;
  readonly now: Date;
  readonly locale: string;
  readonly timeZone: string;
  /** tabbable is the one row in the tab order (SPEC §15.8 roving focus). */
  readonly tabbable: boolean;
  /** selected mirrors the store selection into `aria-selected`. */
  readonly selected: boolean;
  /** dropActive is true while this row is part of the current drag payload. */
  readonly dropActive: boolean;
  /** selectRow toggles this row, or with `range` selects from the anchor to it. */
  readonly selectRow: (range: boolean) => void;
  readonly registerRef: (el: HTMLElement | null) => void;
}

/** rowAria exposes selection and unread state to assistive technology (SPEC §15.8). */
function rowAria(tabbable: boolean, selected: boolean): { tabIndex: number; "aria-selected": boolean } {
  return { tabIndex: tabbable ? 0 : -1, "aria-selected": selected };
}

/** ThreadRow renders one conversation row. */
function ThreadRow(props: {
  readonly thread: ThreadSummary;
} & RowProps): JSX.Element {
  const { thread, store, me, now, locale, timeZone, tabbable, selected } = props;
  const avatarSource = thread.participants.find((p) => !isMe(p.addr, me)) ?? thread.participants[0];
  const avatar = avatarFor(avatarSource?.name ?? "", avatarSource?.addr ?? "");
  return (
    <RowShell
      item={thread}
      store={store}
      tabbable={tabbable}
      selected={selected}
      dropActive={props.dropActive}
      selectRow={props.selectRow}
      registerRef={props.registerRef}
      openKey={thread.key}
      unread={thread.unread}
      starred={thread.starred}
      subject={thread.subject}
      hasAttachment={thread.hasAttachment}
      date={thread.date}
      participants={participantLabel(thread.participants, me)}
      count={thread.messageCount}
      avatar={avatar}
      chips={<FolderChips folders={thread.folders} />}
      now={now}
      locale={locale}
      timeZone={timeZone}
    />
  );
}

/** MessageRow renders one message row (conversation view off). */
function MessageRow(props: {
  readonly message: MessageSummary;
} & RowProps): JSX.Element {
  const { message, store, me, now, locale, timeZone, tabbable, selected } = props;
  const avatar = avatarFor(message.from.name, message.from.addr);
  return (
    <RowShell
      item={message}
      store={store}
      tabbable={tabbable}
      selected={selected}
      dropActive={props.dropActive}
      selectRow={props.selectRow}
      registerRef={props.registerRef}
      openKey={message.threadKey}
      unread={message.unread}
      starred={message.starred}
      subject={message.subject}
      hasAttachment={message.hasAttachment}
      date={message.date}
      participants={senderLabel(message.from, me)}
      count={0}
      avatar={avatar}
      chips={<FolderChips folders={[message.folder]} />}
      now={now}
      locale={locale}
      timeZone={timeZone}
    />
  );
}

/**
 * RowShell is the one row body both shapes share (034, SPEC §15.3): a leading
 * checkbox and star outside the open target, then participants, subject and
 * date. Pointer hover (or focus) reveals Archive/Delete/Mark read-unread in
 * place of the date; below 768 px those live in the toolbar instead (SPEC
 * §15.9). The row is draggable and every inner control stops propagation, so
 * none of them opens the conversation.
 */
function RowShell(props: {
  readonly item: ThreadSummary | MessageSummary;
  readonly store: ShellStore;
  readonly tabbable: boolean;
  readonly selected: boolean;
  readonly dropActive: boolean;
  readonly selectRow: (range: boolean) => void;
  readonly registerRef: (el: HTMLElement | null) => void;
  readonly openKey: string;
  readonly unread: boolean;
  readonly starred: boolean;
  readonly subject: string;
  readonly hasAttachment: boolean;
  readonly date: string;
  readonly participants: string;
  readonly count: number;
  readonly avatar: { readonly initials: string; readonly tone: 1 | 2 | 3 | 4 | 5 };
  readonly chips: JSX.Element | null;
  readonly now: Date;
  readonly locale: string;
  readonly timeZone: string;
}): JSX.Element {
  const {
    item,
    store,
    tabbable,
    selected,
    dropActive,
    selectRow,
    registerRef,
    openKey,
    unread,
    starred,
    subject,
    hasAttachment,
    date,
    participants,
    count,
    avatar,
    chips,
    now,
    locale,
    timeZone,
  } = props;
  const [hovered, setHovered] = useState(false);
  const deps = useDeps();
  const narrow = store.narrow.value;
  const className = [
    "row",
    unread ? "row--unread" : "",
    selected ? "row--selected" : "",
    dropActive ? "row--dragging" : "",
    hovered ? "row--hover" : "",
  ]
    .filter((c) => c !== "")
    .join(" ");

  const key = rowKey(item);
  const markOp = unread ? "mark_read" : "mark_unread";
  const starOp = starred ? "unstar" : "star";
  // In Trash/Spam Delete is permanent, exactly as the keyboard and narrow
  // toolbar already treat it (034 review B6, SPEC §8.4/§15.4).
  const destructive = store.route.value.view === "trash" || store.route.value.view === "spam";
  const deleteOp = destructive ? "delete_forever" : "delete";
  const deleteLabel = destructive ? strings.actions.deleteForever : strings.actions.delete;
  const dragKeysForRow = (): Set<string> => {
    // A selected row drags the whole selection; an unselected row drags itself.
    return selected ? new Set(store.selection.value) : new Set([key]);
  };

  return (
    <tr
      ref={registerRef}
      class={className}
      role="row"
      tabIndex={rowAria(tabbable, selected).tabIndex}
      aria-selected={rowAria(tabbable, selected)["aria-selected"]}
      data-unread={unread ? "true" : "false"}
      onMouseDown={(ev: MouseEvent) => {
        // A shift-press would start a browser text selection across the rows
        // the click is about to range-select. Preventing it also suppresses the
        // native focus move, so focus the row ourselves to keep the keyboard
        // cursor on the clicked row.
        if (ev.shiftKey) {
          ev.preventDefault();
          if (ev.currentTarget instanceof HTMLElement) {
            ev.currentTarget.focus();
          }
        }
      }}
      onClick={(ev: MouseEvent) => {
        // Shift-click anywhere on a row range-selects instead of opening it
        // (SPEC §15.3); the star and hover controls stop propagation and
        // never get here.
        if (ev.shiftKey) {
          selectRow(true);
          return;
        }

        // A Drafts row reopens compose instead of a read-only conversation
        // (SPEC §12.1): the message id is the parse-back key.
        if (store.route.value.view === "drafts" && isMessage(item)) {
          void store.openDraft(item.id);
          return;
        }

        openThread(store, openKey);
      }}
      onFocus={() => store.setActiveRow(key)}
      onMouseOver={(ev: MouseEvent) => {
        // Preact has no synthetic mouseenter; a relatedTarget inside the row
        // means a child-to-child move, not a fresh enter (034).
        if (ev.relatedTarget !== null && ev.currentTarget instanceof Node && ev.currentTarget.contains(ev.relatedTarget as Node)) {
          return;
        }

        setHovered(true);
        store.prefetch(openKey);
      }}
      onMouseOut={(ev: MouseEvent) => {
        if (ev.relatedTarget !== null && ev.currentTarget instanceof Node && ev.currentTarget.contains(ev.relatedTarget as Node)) {
          return;
        }

        setHovered(false);
        store.cancelPrefetch();
      }}
      onBlur={() => setHovered(false)}
      draggable
      onDragStart={(ev: DragEvent) => {
        const keys = dragKeysForRow();
        if (ev.dataTransfer != null) {
          ev.dataTransfer.effectAllowed = "move";
          ev.dataTransfer.setData("application/x-velo-rows", JSON.stringify([...keys]));
        }

        store.beginDrag(keys);
      }}
      onDragEnd={() => store.endDrag()}
      onKeyDown={(ev: KeyboardEvent) => {
        // Esc clears an in-progress drag (034 plan §5).
        if (ev.key === "Escape") {
          store.endDrag();
        }
      }}
    >
      <td role="gridcell" class="row__check">
        <input
          type="checkbox"
          checked={selected}
          aria-label={strings.shell.rowCheckbox.replace("{subject}", subject)}
          onClick={(ev: MouseEvent) => {
            // The click carries the shift state; a keyboard Space press is a
            // plain click, so it toggles. The checkbox never opens the row.
            ev.stopPropagation();
            selectRow(ev.shiftKey);
          }}
        />
      </td>
      <td role="gridcell" class="row__star">
        <button
          type="button"
          class={starred ? "row__star-button row__star-button--on" : "row__star-button"}
          aria-label={starred ? strings.shell.unstarRow : strings.shell.starRow}
          aria-pressed={starred}
          onClick={(ev) => {
            ev.stopPropagation();
            void store.actOnRow(item, starOp);
          }}
        >
          <Icon name={starred ? "star" : "starOutline"} />
        </button>
      </td>
      <td role="gridcell" class="row__avatar">
        <span class={`avatar av-${avatar.tone}`} aria-hidden="true">
          {avatar.initials}
        </span>
      </td>
      <td role="gridcell" class="row__participants">
        <span class="row__participants-text" title={participants}>
          {unread ? <span class="visually-hidden">{strings.shell.unreadLabel}: </span> : null}
          {participants}
        </span>
        {count > 1 ? (
          <>
            {" "}
            <span class="row__count">{count}</span>
          </>
        ) : null}
      </td>
      <td role="gridcell" class="row__subject">
        <span class="row__line">
          <span class="row__subject-text" title={subject}>{subject}</span>
          <span class="row__snippet"> — {item.snippet}</span>
        </span>
        {chips}
        {hasAttachment ? (
          <span class="row__attachment" aria-label={strings.shell.attachmentLabel} title={strings.shell.attachmentLabel}>
            <Icon name="attach" size={16} />
          </span>
        ) : null}
      </td>
      <td role="gridcell" class="row__date">
        <span class="row__date-text">{formatListDate(date, { now, locale, timeZone })}</span>
        {!narrow ? (
          <span class="row__hover-actions">
            <button
              type="button"
              class="row__hover-action"
              aria-label={strings.actions.archive}
              title={strings.actions.archive}
              onClick={(ev) => {
                ev.stopPropagation();
                void store.actOnRow(item, "archive");
              }}
            >
              <Icon name="archive" size={18} />
            </button>
            <button
              type="button"
              class="row__hover-action"
              aria-label={deleteLabel}
              title={deleteLabel}
              onClick={(ev) => {
                ev.stopPropagation();
                if (destructive && !deps.confirm(strings.actions.confirmDelete)) {
                  return;
                }

                void store.actOnRow(item, deleteOp);
              }}
            >
              <Icon name="delete" size={18} />
            </button>
            <button
              type="button"
              class="row__hover-action"
              aria-label={unread ? strings.actions.markRead : strings.actions.markUnread}
              title={unread ? strings.actions.markRead : strings.actions.markUnread}
              onClick={(ev) => {
                ev.stopPropagation();
                void store.actOnRow(item, markOp);
              }}
            >
              <Icon name={unread ? "mailOpen" : "mail"} size={18} />
            </button>
          </span>
        ) : null}
      </td>
    </tr>
  );
}

/** FolderChips renders the folder markers on a row. */
function FolderChips({ folders }: { readonly folders: readonly ThreadFolderChip[] }): JSX.Element | null {
  if (folders.length === 0) {
    return null;
  }

  const visible = folders.slice(0, 2);
  const overflow = folders.slice(2);
  const overflowTitle = overflow.map((folder) => folder.name).join(", ");

  return (
    <span class="row__folders">
      {visible.map((folder) => (
        <span key={folder.id} class="row__folder" title={`${strings.shell.folderMarker}: ${folder.name}`}>
          {folder.name}
        </span>
      ))}
      {overflow.length > 0 ? (
        <span class="row__folder row__folder--more" title={`${strings.shell.folderMarker}: ${overflowTitle}`}>
          +{overflow.length}
        </span>
      ) : null}
    </span>
  );
}

/**
 * participantLabel renders "Ann Lee, me" with "me" for the signed-in user.
 * A participant whose address is the signed-in `me` username is shown as "me",
 * every other participant by their display name (falling back to their address).
 */
export function participantLabel(participants: readonly Participant[], me = ""): string {
  const names = participants.map((p) => (isMe(p.addr, me) ? strings.shell.me : labelFor(p)));
  return names.length > 0 ? names.join(", ") : "";
}

/** senderLabel renders one sender, substituting "me" for the signed-in user. */
function senderLabel(from: Participant, me: string): string {
  return isMe(from.addr, me) ? strings.shell.me : labelFor(from);
}

/** labelFor is the display name, or the address when no name is present. */
function labelFor(p: Participant): string {
  return p.name !== "" ? p.name : p.addr;
}

/** isMe reports whether an address is the signed-in user's own address. */
function isMe(addr: string, me: string): boolean {
  return me !== "" && addr.toLowerCase() === me.toLowerCase();
}
