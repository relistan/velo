import type { JSX } from "preact";
import { useEffect, useRef, useState } from "preact/hooks";
import type { ApiClient, DetailMessage, Participant, ThreadDetail, ThreadFolderChip, ViewKind } from "../api/types";
import { useDeps } from "../deps";
import { avatarFor } from "../list/avatar";
import { isThreadRow } from "../keyboard/selection";
import { DelayedSpinner } from "../loading/DelayedSpinner";
import { formatListDate } from "../format";
import { labelsWithSelf, selfAddresses, type SelfAddresses } from "../identity";
import type { Clock } from "../clock";
import { AttachmentList } from "../message/AttachmentList";
import { RawLinks } from "../message/RawLinks";
import { MessageBody } from "../message/MessageBody";
import { prepareFrameForPrint, printHeaderRows } from "../message/print";
import { ComposeWindow } from "../../compose/ComposeWindow";
import type { ComposeStore } from "../../compose/state";
import { Icon } from "../../design/IconSprite";
import { strings } from "../strings";
import type { ShellStore } from "../shell/store";
import { ActionToolbar } from "./ActionToolbar";
import { collapseMessages, identityOf } from "./collapse";
import "./conversation.css";
import "./print.css";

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
  const deps = useDeps();
  const headingRef = useRef<HTMLHeadingElement | null>(null);
  const toolbarRef = useRef<HTMLDivElement | null>(null);
  const messageRefs = useRef<(HTMLElement | null)[]>([]);
  const visitRef = useRef<Visit | null>(null);
  const [expandedRuns, setExpandedRuns] = useState<ReadonlySet<number>>(new Set());
  const [expandedBodies, setExpandedBodies] = useState<ReadonlySet<number>>(new Set());

  // Opening asks for the heading only after the server answers, and a cached
  // conversation can be replied to before then.
  const focusHeading = (): void => {
    if (document.activeElement?.closest(".compose") == null) {
      headingRef.current?.focus();
    }
  };

  // Focus follows the keyboard (032, SPEC §15.8): opening a conversation moves
  // focus to the heading, `.`/`v` land on the toolbar, and `n`/`p` step messages.
  const focusRequest = store.focusRequest.value;
  useEffect(() => {
    if (focusRequest === null) {
      return;
    }

    const target = focusRequest.target;
    if (target.kind === "conversationHeading") {
      focusHeading();
    } else if (target.kind === "conversationToolbar") {
      toolbarRef.current?.querySelector<HTMLElement>("button, select, [tabindex]")?.focus();
    } else if (target.kind === "message") {
      const refs = messageRefs.current.filter((el): el is HTMLElement => el !== null);
      const currentIndex = refs.findIndex((el) => el === document.activeElement);
      const nextIndex = currentIndex < 0 ? 0 : currentIndex + target.direction;
      const bounded = Math.max(0, Math.min(refs.length - 1, nextIndex));
      refs[bounded]?.focus();
    }
  }, [focusRequest]);

  // On open, focus the conversation heading (SPEC §15.8): the effect runs when
  // the detail becomes ready and the heading exists.
  const threadKey = store.route.value.threadKey;
  useEffect(() => {
    if (state.kind === "ready" && threadKey !== undefined) {
      focusHeading();
    }
  }, [threadKey, state.kind]);

  // Expanded older messages are view state only: opening another conversation
  // starts with every older run folded again (SPEC §15.4).
  useEffect(() => {
    setExpandedRuns(new Set());
    setExpandedBodies(new Set());
    messageRefs.current = [];
  }, [threadKey]);

  // Anything but a shown conversation ends the visit, so coming back folds it.
  if (state.kind !== "ready") {
    visitRef.current = null;
  }

  if (state.kind === "loading") {
    return <ConversationLoading key={threadKey} store={store} clock={clock} threadKey={threadKey} />;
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
        <button type="button" class="list__retry" onClick={() => void store.refresh()}>
          {strings.conversation.retry}
        </button>
      </div>
    );
  }

  const { detail } = state;
  const imagesSetting = store.session.value?.settings.images ?? "ask";
  const self = selfAddresses(store.session.value);
  let messageIndex = 0;
  messageRefs.current = [];

  const toggleRun = (runKey: number): void => {
    setExpandedRuns((current) => {
      const next = new Set(current);
      if (next.has(runKey)) {
        next.delete(runKey);
      } else {
        next.add(runKey);
      }
      return next;
    });
  };

  const toggleBody = (messageId: number): void => {
    setExpandedBodies((current) => {
      const next = new Set(current);
      if (next.has(messageId)) {
        next.delete(messageId);
      } else {
        next.add(messageId);
      }
      return next;
    });
  };

  visitRef.current = continueVisit(visitRef.current, detail);

  const rendered = collapseMessages(detail.messages, visitRef.current.keep).flatMap((item, itemIndex) => {
    if (item.kind === "message") {
      const index = messageIndex++;
      return [
        <MessageView
          key={`m-${item.message.id}`}
          message={item.message}
          imagesSetting={imagesSetting}
          clock={clock}
          locale={locale}
          timeZone={timeZone}
          self={self}
          messageRef={(el) => {
            messageRefs.current[index] = el;
          }}
        />,
      ];
    }

    const runKey = itemIndex;
    const expanded = expandedRuns.has(runKey);
    const count = item.messages.length;
    const label =
      count === 1
        ? `1 ${strings.conversation.oneOlderMessage}`
        : `${count} ${strings.conversation.olderMessages}`;

    const messages = expanded
      ? item.messages.map((message) => {
          const index = messageIndex++;
          return (
            <MessageView
              key={`m-${message.id}`}
              message={message}
              imagesSetting={imagesSetting}
              clock={clock}
              locale={locale}
              timeZone={timeZone}
              self={self}
              collapsed
              bodyExpanded={expandedBodies.has(message.id)}
              onToggleBody={() => toggleBody(message.id)}
              messageRef={(el) => {
                messageRefs.current[index] = el;
              }}
            />
          );
        })
      : [];

    return [
      <div key={`d-${runKey}`} class="conversation__older">
        <button
          type="button"
          class="conversation__divider"
          aria-expanded={expanded}
          onClick={() => toggleRun(runKey)}
        >
          <Icon name="caret" size={18} />
          {label}
        </button>
      </div>,
      ...messages,
    ];
  });

  return (
    <article class="conversation" aria-label={detail.subject || strings.conversation.noSubject}>
      <header class="conversation__header">
        <button type="button" class="conversation__back" onClick={() => store.backToList()}>
          <Icon name="back" size={18} />
          {strings.conversation.back}
        </button>
        <h1 ref={headingRef} class="conversation__subject" tabIndex={-1}>
          {detail.subject || strings.conversation.noSubject}
        </h1>
        <ConversationFolderChips folders={detail.folders} />
      </header>
      <div ref={toolbarRef} class="conversation__toolbar">
        <ActionToolbar store={store} detail={detail} view={store.route.value.view as ViewKind} folders={store.folders.value} />
      </div>
      <div class="conversation__thread">
        <div class="conversation__messages">
          {rendered}
        </div>
        <ReplyButtons store={store} messages={detail.messages} />
      </div>
      <InlineReply store={store} api={deps.api} clock={clock} threadKey={threadKey} />
    </article>
  );
}

/** Visit is one stay on a conversation: what it held at first and what stays open. */
interface Visit {
  readonly key: string;
  readonly opened: ReadonlySet<string>;
  readonly keep: Set<string>;
}

/**
 * continueVisit keeps open, for as long as the reader stays, every message that
 * was unread at any point (opening marks them all read at once) or that arrived
 * meanwhile. A merge renames the conversation mid-visit, so a new key starts a
 * new visit only when none of the messages are the same.
 */
function continueVisit(previous: Visit | null, detail: ThreadDetail): Visit {
  const ids = detail.messages.map(identityOf);
  const same = previous !== null && (previous.key === detail.key || ids.some((id) => previous.opened.has(id)));
  const visit = same ? { ...previous, key: detail.key } : { key: detail.key, opened: new Set(ids), keep: new Set<string>() };

  for (const message of detail.messages) {
    const id = identityOf(message);
    if (message.unread || !visit.opened.has(id)) {
      visit.keep.add(id);
    }
  }

  return visit;
}

/**
 * ConversationLoading is the conversation while its detail is still in flight
 * (velo-3xm). The header paints at once with the subject the list already
 * holds; the body area carries a spinner that appears only if the load outlasts
 * the spinner delay on the injected clock, so a cached or fast open never
 * flashes one. Success replaces this with the full view; failure replaces it
 * with the error and its retry button.
 */
function ConversationLoading({ store, clock, threadKey }: { readonly store: ShellStore; readonly clock: Clock; readonly threadKey: string | undefined }): JSX.Element {
  const row = store.listItems().find((item) => (isThreadRow(item) ? item.key : item.threadKey) === threadKey);
  const subject = row === undefined ? "" : row.subject || strings.conversation.noSubject;

  return (
    <article class="conversation" aria-label={subject || strings.conversation.loading} aria-busy="true">
      <header class="conversation__header">
        <button type="button" class="conversation__back" onClick={() => store.backToList()}>
          <Icon name="back" size={18} />
          {strings.conversation.back}
        </button>
        {subject !== "" ? <h1 class="conversation__subject">{subject}</h1> : null}
      </header>
      <div class="conversation__messages">
        <DelayedSpinner clock={clock} label={strings.conversation.loading} />
      </div>
    </article>
  );
}

/**
 * InlineReply is the reply/compose editor directly under the last message
 * (038, SPEC §15.4). It is the same ComposeWindow in inline mode; "Pop out"
 * moves the draft into the docked collection with its content and identity
 * intact, never a duplicate.
 */
function InlineReply({ store, api, clock, threadKey }: { readonly store: ShellStore; readonly api: ApiClient; readonly clock: Clock; readonly threadKey: string | undefined }): JSX.Element | null {
  const reply = store.inlineReply.value;
  // The draft belongs to the conversation it was started in (038 review B3):
  // navigating to another thread must not paint it under that thread's last
  // message. The store keeps it until a newer reply, send, popout or close.
  if (reply === null || !reply.open.value || store.inlineReplyThread.value !== (threadKey ?? null)) {
    return null;
  }

  return (
    <InlineComposer key={reply.draftKey} store={store} draft={reply} api={api} clock={clock} />
  );
}

function InlineComposer({ store, draft, api, clock }: { readonly store: ShellStore; readonly draft: ComposeStore; readonly api: ApiClient; readonly clock: Clock }): JSX.Element {
  const [autoFocus] = useState(() => store.claimInlineFocus(draft));

  return (
    <div class="conversation__inline-compose">
      <ComposeWindow
        store={draft}
        api={api}
        clock={clock}
        inline
        autoFocus={autoFocus}
        onPopOut={() => store.popOutInline()}
        onCloseInline={() => store.closeInline()}
      />
    </div>
  );
}

/**
 * ReplyButtons opens reply/reply-all/forward on the newest message (026). The
 * conversation view seeds from the last message, which is the one a reply
 * targets; a forward from the whole conversation uses the newest too. The bar
 * pins to the bottom of the scrolling pane (velo-dvf) while the end of the
 * conversation is out of view; it renders only for a loaded conversation, so
 * the loading and error states never show it.
 */
function ReplyButtons({ store, messages }: { readonly store: ShellStore; readonly messages: readonly DetailMessage[] }): JSX.Element | null {
  const newest = messages[messages.length - 1];

  if (newest === undefined) {
    return null;
  }

  return (
    <div class="conversation__reply" role="group" aria-label={strings.conversation.replyActions}>
      <button type="button" class="conversation__reply-button" onClick={() => store.replyTo(newest, "reply")}>
        <Icon name="reply" size={18} />
        {strings.compose.reply}
      </button>
      <button type="button" class="conversation__reply-button" onClick={() => store.replyTo(newest, "reply_all")}>
        <Icon name="replyAll" size={18} />
        {strings.compose.replyAll}
      </button>
      <button type="button" class="conversation__reply-button" onClick={() => store.replyTo(newest, "forward")}>
        <Icon name="forward" size={18} />
        {strings.compose.forward}
      </button>
    </div>
  );
}

/**
 * MessageView renders one conversation message. The newest and unread messages
 * render expanded; older read messages render as a one-line collapsed header
 * whose button expands the body in place (SPEC §15.4).
 */
function MessageView(props: {
  readonly message: DetailMessage;
  readonly imagesSetting: "ask" | "always";
  readonly clock: Clock;
  readonly locale: string;
  readonly timeZone: string;
  readonly self: SelfAddresses;
  readonly collapsed?: boolean;
  readonly bodyExpanded?: boolean;
  readonly onToggleBody?: () => void;
  readonly messageRef: (el: HTMLElement | null) => void;
}): JSX.Element {
  const { message, imagesSetting, clock, locale, timeZone, self, collapsed = false, bodyExpanded = false, onToggleBody, messageRef } = props;
  const deps = useDeps();
  const frameRef = useRef<HTMLIFrameElement | null>(null);
  const printButtonRef = useRef<HTMLButtonElement | null>(null);
  // refocusPrint asks the next idle render to return focus to the Print button.
  const refocusPrint = useRef(false);
  // printable: the body frame holds the finished message. printing: this message
  // was chosen for the print dialog, which marks it the one thing print.css keeps.
  const [printable, setPrintable] = useState(false);
  const [printing, setPrinting] = useState(false);
  // A background refresh may hand this component a new message object while the
  // dialog is open; the print effect must not restart for it, so it reads the
  // latest header inputs from here instead of depending on them.
  const headerInputs = useRef({ message, locale, timeZone });
  headerInputs.current = { message, locale, timeZone };

  // The print dialog shows the page as it is when it opens, so this runs after
  // the "printing" class is on the section. The live frame is laid out for paper
  // first and put back once the dialog closes (velo-92s).
  useEffect(() => {
    if (!printing) {
      return undefined;
    }

    const inputs = headerInputs.current;
    const restore = prepareFrameForPrint(frameRef.current, printHeaderRows(inputs.message, inputs));
    // A print that fails to open is the same as one that was cancelled: the page
    // goes back to normal either way.
    void deps
      .print()
      .catch(() => undefined)
      .then(() => {
        restore();
        refocusPrint.current = true;
        setPrinting(false);
      });

    return restore;
  }, [printing, deps]);

  // The button is disabled while the dialog is open, which drops focus from it;
  // once it is enabled again focus goes back, whether the dialog printed, was
  // cancelled or failed to open.
  useEffect(() => {
    if (!printing && refocusPrint.current) {
      refocusPrint.current = false;
      printButtonRef.current?.focus();
    }
  }, [printing]);

  const className = [
    "conversation-message",
    message.unread ? "conversation-message--unread" : "",
    collapsed && !bodyExpanded ? "conversation-message--collapsed" : "",
    printing ? "conversation-message--printing" : "",
  ]
    .filter((part) => part !== "")
    .join(" ");
  const avatar = avatarFor(message.from.name, message.from.addr);
  const toLabel = labelsWithSelf(message.to, self, labelFor).join(", ");
  const date = <time dateTime={message.date}>{formatListDate(message.date, { now: clock.now(), locale, timeZone })}</time>;

  if (collapsed && !bodyExpanded) {
    return (
      <section ref={messageRef} class={className} tabIndex={-1} data-unread={message.unread ? "true" : "false"}>
        <header class="conversation-message__header">
          <button
            type="button"
            class="conversation-message__toggle"
            aria-expanded={false}
            onClick={onToggleBody}
          >
            <span class={`avatar av-${avatar.tone}`} aria-hidden="true">
              {avatar.initials}
            </span>
            <span class="conversation-message__from">{labelFor(message.from)}</span>
            <span class="conversation-message__snippet">{message.snippet}</span>
            <span class="conversation-message__date">{date}</span>
          </button>
        </header>
      </section>
    );
  }

  return (
    <section ref={messageRef} class={className} tabIndex={-1} data-unread={message.unread ? "true" : "false"}>
      <header class="conversation-message__header">
        <span class={`avatar av-${avatar.tone}`} aria-hidden="true">
          {avatar.initials}
        </span>
        <span class="conversation-message__who">
          <span class="conversation-message__from">
            {labelFor(message.from)}
            {message.from.addr !== "" ? (
              <span class="conversation-message__addr"> &lt;{message.from.addr}&gt;</span>
            ) : null}
          </span>
          {toLabel !== "" ? (
            <span class="conversation-message__to">
              {strings.conversation.to} {toLabel}
            </span>
          ) : null}
        </span>
        <span class="conversation-message__date">
          {date}
        </span>
        <button
          ref={printButtonRef}
          type="button"
          class="conversation-message__print"
          aria-label={strings.conversation.print}
          title={printable ? strings.conversation.print : strings.conversation.printWaiting}
          disabled={!printable || printing}
          onClick={() => setPrinting(true)}
        >
          <Icon name="print" size={18} />
        </button>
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
        clock={clock}
        imagesSetting={imagesSetting}
        messageId={message.id}
        sender={message.from.addr}
        frameRef={frameRef}
        onPrintable={setPrintable}
      />
      {message.parts.length > 0 ? <AttachmentList messageId={message.id} parts={message.parts} /> : null}
      <RawLinks messageId={message.id} />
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
