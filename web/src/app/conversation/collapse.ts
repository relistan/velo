import type { DetailMessage } from "../api/types";

// The conversation collapse helper (018, plan §2.4). It is pure and
// presentational: the server already de-duplicated the messages, so this never
// regroups by Message-ID. The newest message and every unread message stay
// expanded; a run of collapsed read messages folds into one divider item.

/** One rendered conversation item: an expanded message or a divider count. */
export type ConversationItem =
  | { readonly kind: "message"; readonly message: DetailMessage }
  | { readonly kind: "divider"; readonly count: number };

/**
 * collapseMessages turns an oldest-first message list into render items. The
 * last message (the newest) is always expanded; any unread message is expanded;
 * every other message is collapsed and consecutive collapsed messages fold into
 * one divider carrying the run's count.
 */
export function collapseMessages(messages: readonly DetailMessage[]): ConversationItem[] {
  const items: ConversationItem[] = [];
  let collapsed = 0;

  messages.forEach((message, index) => {
    const expanded = index === messages.length - 1 || message.unread;
    if (expanded) {
      if (collapsed > 0) {
        items.push({ kind: "divider", count: collapsed });
        collapsed = 0;
      }

      items.push({ kind: "message", message });
    } else {
      collapsed++;
    }
  });

  if (collapsed > 0) {
    items.push({ kind: "divider", count: collapsed });
  }

  return items;
}
