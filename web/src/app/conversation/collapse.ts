import type { DetailMessage } from "../api/types";

// The conversation collapse helper (018, plan §2.4). It is pure and
// presentational: the server already de-duplicated the messages, so this never
// regroups by Message-ID. The newest message and every unread message stay
// expanded; a run of collapsed read messages folds into one divider item.

/** One rendered conversation item: an expanded message or a run of collapsed messages. */
export type ConversationItem =
  | { readonly kind: "message"; readonly message: DetailMessage }
  | { readonly kind: "divider"; readonly messages: readonly DetailMessage[] };

/**
 * collapseMessages turns an oldest-first message list into render items. The
 * last message (the newest) is always expanded; any unread message is expanded;
 * every other message is collapsed and consecutive collapsed messages fold into
 * one divider carrying the run's messages so the view can expand them in place.
 */
export function collapseMessages(messages: readonly DetailMessage[]): ConversationItem[] {
  const items: ConversationItem[] = [];
  let collapsed: DetailMessage[] = [];

  messages.forEach((message, index) => {
    const expanded = index === messages.length - 1 || message.unread;
    if (expanded) {
      if (collapsed.length > 0) {
        items.push({ kind: "divider", messages: collapsed });
        collapsed = [];
      }

      items.push({ kind: "message", message });
    } else {
      collapsed.push(message);
    }
  });

  if (collapsed.length > 0) {
    items.push({ kind: "divider", messages: collapsed });
  }

  return items;
}
