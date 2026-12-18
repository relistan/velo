---
id: 02-markup
title: Add row and message avatars and the topbar brand wrapper
why: Meadow's rows and messages lead with a sender avatar and its topbar lines up with the nav column. Both need small structural hooks before the styling can land.
visual: false
---

Plan step 2 (markup only; the compose window is step 06). Files:
`web/src/app/list/avatar.ts` (+ `avatar.test.ts`), `web/src/app/shell/MessageList.tsx`,
`TopBar.tsx`, `web/src/app/conversation/ConversationView.tsx`, and the minimum CSS
stopgap below.

## Build

1. `web/src/app/list/avatar.ts`: a small PURE helper. `avatarFor(name, addr)`
   returns `{ initials, tone }`: up to two initials (first letters of the first
   and last word of the display name; fall back to the first character of the
   address local part; `?` if nothing), and `tone` an integer 1..5 that is a
   stable hash of the lowercased address (so the same sender always gets the same
   colour). Unit-test it (initials rules, stability, range, empty input).
2. Rows (`RowShell` in `MessageList.tsx`): add a `<td role="gridcell"
   class="row__avatar">` between the star cell and the participants cell holding
   `<span class="avatar av-N" aria-hidden="true">INITIALS</span>`. Thread rows use
   the first participant who is not the signed-in user (fall back to the first);
   message rows use the sender. The avatar is decorative: it adds no accessible
   name and the row's accessible name must not change.
3. Topbar: wrap the menu button and the wordmark in
   `<div class="topbar__brand">`.
4. Conversation view: each expanded message header gets the avatar and a stacked
   block: sender name and address on the first line, "to me, ..." recipients on the
   second, date on the right. Collapsed messages get a small avatar. Keep every
   existing control and label.
5. CSS stopgap so this commit is not visually broken before steps 03 and 04, in
   `web/src/app/shell/shell.css`: `.row__avatar { display: none; }` and
   `.topbar__brand { display: contents; }`. Nothing else in CSS.

## Judged by

- Avatar helper tests cover the rules above and pass.
- Rows, topbar and conversation render the new elements; every existing
  `aria-label`, role and string is unchanged; existing tests pass unmodified
  (adjust a test only if it asserted the exact cell count, and say so in
  `changes.md`).
- `bash .meadow/check.sh` is green.
