import type { JSX } from "preact";
import type {
  MessageSummary,
  Participant,
  ThreadFolderChip,
  ThreadSummary,
  ThreadsResponse,
} from "../api/types";
import type { Clock } from "../clock";
import { formatListDate } from "../format";
import { pageRange } from "../list/pageRange";
import { strings } from "../strings";
import { Pagination } from "./Pagination";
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
    <ReadyList
      store={store}
      response={state.response}
      conversationView={conversationView}
      me={session?.user.username ?? ""}
      clock={clock}
      locale={locale}
      timeZone={timeZone}
    />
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

  // A page past the end (the server does not clamp the upper bound) still shows
  // the pagination, so the ‹ arrow gives a way back (plan §5).
  if (response.items.length === 0 && response.total === 0) {
    return <p class="list__status">{strings.shell.empty}</p>;
  }

  return (
    <>
      {response.items.length === 0 ? (
        <p class="list__status">{strings.shell.empty}</p>
      ) : (
        <table class="list" aria-label={strings.shell.listLabel}>
          <caption class="visually-hidden">{strings.shell.listLabel}</caption>
          <tbody>
            {response.items.map((item) =>
              conversationView && isThread(item) ? (
                <ThreadRow key={item.key} thread={item} me={me} now={now} locale={locale} timeZone={timeZone} />
              ) : isMessage(item) ? (
                <MessageRow key={item.id} message={item} me={me} now={now} locale={locale} timeZone={timeZone} />
              ) : null,
            )}
          </tbody>
        </table>
      )}
      <Pagination store={store} range={range} locale={locale} />
    </>
  );
}

/** isThread narrows a list item to a conversation row. */
function isThread(item: ThreadSummary | MessageSummary): item is ThreadSummary {
  return "participants" in item;
}

/** isMessage narrows a list item to a message row. */
function isMessage(item: ThreadSummary | MessageSummary): item is MessageSummary {
  return "from" in item;
}

/** ThreadRow renders one conversation row. */
function ThreadRow(props: {
  readonly thread: ThreadSummary;
  readonly me: string;
  readonly now: Date;
  readonly locale: string;
  readonly timeZone: string;
}): JSX.Element {
  const { thread, me, now, locale, timeZone } = props;
  const className = thread.unread ? "row row--unread" : "row";

  return (
    <tr class={className} data-unread={thread.unread ? "true" : "false"}>
      <td class="row__participants">
        {thread.unread ? <span class="visually-hidden">{strings.shell.unreadLabel}: </span> : null}
        {participantLabel(thread.participants, thread.messageCount, me)}
      </td>
      <td class="row__subject">
        <span class="row__subject-text">{thread.subject}</span>
        <span class="row__snippet"> — {thread.snippet}</span>
        {thread.hasAttachment ? (
          <span class="row__attachment" aria-label={strings.shell.attachmentLabel} title={strings.shell.attachmentLabel}>
            <span aria-hidden="true">@</span>
          </span>
        ) : null}
        <FolderChips folders={thread.folders} />
      </td>
      <td class="row__date">{formatListDate(thread.date, { now, locale, timeZone })}</td>
    </tr>
  );
}

/** MessageRow renders one message row (conversation view off). */
function MessageRow(props: {
  readonly message: MessageSummary;
  readonly me: string;
  readonly now: Date;
  readonly locale: string;
  readonly timeZone: string;
}): JSX.Element {
  const { message, me, now, locale, timeZone } = props;
  const className = message.unread ? "row row--unread" : "row";

  return (
    <tr class={className} data-unread={message.unread ? "true" : "false"}>
      <td class="row__participants">
        {message.unread ? <span class="visually-hidden">{strings.shell.unreadLabel}: </span> : null}
        {senderLabel(message.from, me)}
      </td>
      <td class="row__subject">
        <span class="row__subject-text">{message.subject}</span>
        <span class="row__snippet"> — {message.snippet}</span>
        {message.hasAttachment ? (
          <span class="row__attachment" aria-label={strings.shell.attachmentLabel} title={strings.shell.attachmentLabel}>
            <span aria-hidden="true">@</span>
          </span>
        ) : null}
        <FolderChips folders={[message.folder]} />
      </td>
      <td class="row__date">{formatListDate(message.date, { now, locale, timeZone })}</td>
    </tr>
  );
}

/** FolderChips renders the folder markers on a row. */
function FolderChips({ folders }: { readonly folders: readonly ThreadFolderChip[] }): JSX.Element | null {
  if (folders.length === 0) {
    return null;
  }

  return (
    <span class="row__folders">
      {folders.map((folder) => (
        <span key={folder.id} class="row__folder" title={`${strings.shell.folderMarker}: ${folder.name}`}>
          {folder.name}
        </span>
      ))}
    </span>
  );
}

/**
 * participantLabel renders "Ann Lee, me 3" with "me" for the signed-in user.
 * A participant whose address is the signed-in `me` username is shown as "me",
 * every other participant by their display name (falling back to their address).
 */
export function participantLabel(
  participants: readonly Participant[],
  messageCount: number,
  me = "",
): string {
  const names = participants.map((p) => (isMe(p.addr, me) ? strings.shell.me : labelFor(p)));
  const rendered = names.length > 0 ? names.join(", ") : "";
  if (messageCount > 1) {
    return `${rendered} ${messageCount}`;
  }

  return rendered;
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
