import type { JSX } from "preact";
import type { DetailMessage, Participant, ThreadFolderChip, ViewKind } from "../api/types";
import { useDeps } from "../deps";
import { formatListDate } from "../format";
import type { Clock } from "../clock";
import { AttachmentList } from "../message/AttachmentList";
import { MessageBody } from "../message/MessageBody";
import { strings } from "../strings";
import type { ShellStore } from "../shell/store";
import { ActionToolbar } from "./ActionToolbar";
import { collapseMessages, type ConversationItem } from "./collapse";
import "./conversation.css";

// ConversationView renders one opened conversation (018, SPEC §15.3). The server
// already de-duplicated the messages, so this only collapses read older messages
// and expands the newest and every unread one; bodies use the existing sandboxed
// MessageBody and AttachmentList.
export interface ConversationViewProps {
  readonly store: ShellStore;
  readonly clock: Clock;
  readonly locale: string;
  readonly timeZone: string;
}

export function ConversationView({ store, clock, locale, timeZone }: ConversationViewProps): JSX.Element {
  const state = store.detailState.value;

  if (state.kind === "loading") {
    return <p class="list__status">{strings.conversation.loading}</p>;
  }

  if (state.kind === "syncing") {
    return (
      <div class="list__status" role="status">
        <p>{state.message}</p>
      </div>
    );
  }

  if (state.kind === "error") {
    return (
      <div class="list__status" role="alert">
        <p>{state.message || strings.conversation.error}</p>
      </div>
    );
  }

  const { detail } = state;
  const imagesSetting = store.session.value?.settings.images ?? "ask";

  return (
    <article class="conversation" aria-label={detail.subject || strings.conversation.noSubject}>
      <header class="conversation__header">
        <button type="button" class="conversation__back" onClick={() => void backToList(store)}>
          {strings.conversation.back}
        </button>
        <h1 class="conversation__subject">{detail.subject || strings.conversation.noSubject}</h1>
        <ConversationFolderChips folders={detail.folders} />
        <ReplyButtons store={store} messages={detail.messages} />
      </header>
      <ActionToolbar store={store} detail={detail} view={store.route.value.view as ViewKind} folders={store.folders.value} />
      <div class="conversation__messages">
        {collapseMessages(detail.messages).map((item) => (
          <ConversationItemView
            key={item.kind === "message" ? `m-${item.message.id}` : `d-${item.count}`}
            item={item}
            imagesSetting={imagesSetting}
            clock={clock}
            locale={locale}
            timeZone={timeZone}
          />
        ))}
      </div>
    </article>
  );
}

/** backToList returns to the list view while keeping the current view/page. */
function backToList(store: ShellStore): Promise<void> {
  const { threadKey: _threadKey, ...rest } = store.route.value;

  return store.showRoute(rest);
}

/**
 * ReplyButtons opens reply/reply-all/forward on the newest message (026). The
 * conversation view seeds from the last message, which is the one a reply
 * targets; a forward from the whole conversation uses the newest too.
 */
function ReplyButtons({ store, messages }: { readonly store: ShellStore; readonly messages: readonly DetailMessage[] }): JSX.Element {
  const newest = messages[messages.length - 1];

  if (newest === undefined) {
    return <div class="conversation__reply" />;
  }

  return (
    <div class="conversation__reply" role="group" aria-label={strings.compose.title}>
      <button type="button" class="conversation__reply-button" onClick={() => store.replyTo(newest, "reply")}>
        {strings.compose.reply}
      </button>
      <button type="button" class="conversation__reply-button" onClick={() => store.replyTo(newest, "reply_all")}>
        {strings.compose.replyAll}
      </button>
      <button type="button" class="conversation__reply-button" onClick={() => store.replyTo(newest, "forward")}>
        {strings.compose.forward}
      </button>
    </div>
  );
}

/** ConversationItemView renders one expanded message or the collapsed divider. */
function ConversationItemView(props: {
  readonly item: ConversationItem;
  readonly imagesSetting: "ask" | "always";
  readonly clock: Clock;
  readonly locale: string;
  readonly timeZone: string;
}): JSX.Element {
  const { item, imagesSetting, clock, locale, timeZone } = props;

  if (item.kind === "divider") {
    const label =
      item.count === 1
        ? `1 ${strings.conversation.oneOlderMessage}`
        : `${item.count} ${strings.conversation.olderMessages}`;

    return (
      <p class="conversation__divider" role="separator">
        {label}
      </p>
    );
  }

  return (
    <MessageView
      message={item.message}
      imagesSetting={imagesSetting}
      clock={clock}
      locale={locale}
      timeZone={timeZone}
    />
  );
}

/** MessageView renders one expanded conversation message. */
function MessageView(props: {
  readonly message: DetailMessage;
  readonly imagesSetting: "ask" | "always";
  readonly clock: Clock;
  readonly locale: string;
  readonly timeZone: string;
}): JSX.Element {
  const { message, imagesSetting, clock, locale, timeZone } = props;
  const deps = useDeps();
  const className = message.unread ? "conversation-message conversation-message--unread" : "conversation-message";

  return (
    <section class={className} data-unread={message.unread ? "true" : "false"}>
      <header class="conversation-message__header">
        <span class="conversation-message__from">
          <span class="conversation-message__label">{strings.conversation.from}</span>{" "}
          {labelFor(message.from)}
        </span>
        <span class="conversation-message__date">
          <time dateTime={message.date}>{formatListDate(message.date, { now: clock.now(), locale, timeZone })}</time>
        </span>
        <DetailField label={strings.conversation.to} participants={message.to} />
        <DetailField label={strings.conversation.cc} participants={message.cc} />
        {message.replyTo !== "" ? (
          <span class="conversation-message__field">
            <span class="conversation-message__label">{strings.conversation.replyTo}</span> {message.replyTo}
          </span>
        ) : null}
        <ConversationFolderChips folders={message.folders} />
      </header>
      <MessageBody
        api={deps.api}
        imagesSetting={imagesSetting}
        messageId={message.id}
        sender={message.from.addr}
      />
      {message.parts.length > 0 ? <AttachmentList messageId={message.id} parts={message.parts} /> : null}
    </section>
  );
}

/** DetailField renders a To/Cc recipient line when it has recipients. */
function DetailField(props: { readonly label: string; readonly participants: readonly Participant[] }): JSX.Element | null {
  const { label, participants } = props;
  if (participants.length === 0) {
    return null;
  }

  return (
    <span class="conversation-message__field">
      <span class="conversation-message__label">{label}</span>{" "}
      {participants.map((p) => labelFor(p)).join(", ")}
    </span>
  );
}

/** ConversationFolderChips renders folder chips on the conversation or message. */
function ConversationFolderChips({ folders }: { readonly folders: readonly ThreadFolderChip[] }): JSX.Element | null {
  if (folders.length === 0) {
    return null;
  }

  return (
    <span class="conversation__folders">
      {folders.map((folder) => (
        <span key={folder.id} class="conversation__folder" title={`${strings.conversation.folderMarker}: ${folder.name}`}>
          {folder.name}
        </span>
      ))}
    </span>
  );
}

/** labelFor is the participant's display name, or their address. */
function labelFor(p: Participant): string {
  return p.name !== "" ? p.name : p.addr;
}
