---
id: 05-message
title: Restyle the conversation view as Meadow
why: Reading a message should feel like part of the same design, with clear message cards, readable headers and pill actions.
visual: true
---

Plan step 3 (message part). Files: `web/src/app/conversation/conversation.css`,
`web/src/app/message/message.css`, `ConversationView.tsx` / `ActionToolbar.tsx` /
`AttachmentList.tsx` only for class hooks. Reference: `meadow.css` ("Message"
section) and `ref-meadow-message.png`.

## Build

1. Header: a pill Back button, a 26px bold subject, folder chips as sand pills.
2. Action toolbar: pill buttons (Archive, Delete, Report spam, Star, Mark
   read/unread) and the Move to control styled to match (it is a labelled select
   today: restyle the select, do not replace it).
3. Messages: "N older messages" divider; a collapsed message is a soft hover-tinted
   rounded row with a small avatar, sender, snippet and date; the expanded/unread
   message is a rounded card with a sand border, the avatar, the stacked
   name/address/"to me" header, and the date. The older-messages divider, the
   per-message actions menu and unread marking keep working.
4. Body: the message body iframe stays on its white "paper" surface in both
   themes (see the comment at the top of `message.css`) and stays content-sized
   (`fitFrame`). The attachments list becomes sand chips; "Show original" and
   "Download message" become quiet text links.
5. Reply row: Reply, Reply all, Forward as outlined pills with their icons.
6. The pane still scrolls independently of the topbar and nav.

## Judged by

- `message-1440-*` and `message-375-light` look like `ref-meadow-message.png`
  (light and dark); the body text is readable and the frame is not clipped or
  scrolling inside itself.
- All existing controls and labels are still present; tests pass.
- Tokens only; `bash .meadow/check.sh` green.
