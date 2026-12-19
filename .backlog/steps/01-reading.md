---
id: 01-reading
title: Fix older messages, attachments and read state in the reader
why: Reading mail is the core job. Older messages could not be opened, the attachment list showed body parts and its downloads did nothing, opening a message did not mark it read, and the reply controls scrolled out of reach on long messages.
beads: velo-7a1 velo-a2d velo-684 velo-8f2 velo-qu8
visual: true
integration: false
---

Phase 1, the reading view. Web first (`web/src/app/conversation/`,
`web/src/app/message/`, `web/src/app/shell/`), Go only where a fix needs it
(`internal/api/threaddetail.go`, `internal/api/binary.go`, the message and part
endpoints). Five issues; do them in the order below and run the gate after each.
Read each with `bd show <id>` for the original wording.

## velo-7a1: "N older messages" cannot be expanded (P1)

`ConversationItemView` in `ConversationView.tsx` renders the collapsed divider as
a plain `<p role="separator">`; nothing expands it. `collapse.ts` decides what
collapses.

- Make the divider an accessible button ("1 older message" / "N older messages")
  that expands the collapsed messages in place. Keep it keyboard-operable with a
  visible focus ring. Once expanded, the older messages render like any other
  message (collapsed header, expandable body, same actions).
- Keep `role="separator"` semantics only if the control still reads correctly to
  a screen reader; otherwise use a button inside a separator-free wrapper. Tests
  query by role and name, so update the strings and tests together.
- Expanded state is per view, not persisted. Add unit tests (`collapse.test.ts`,
  `ConversationView.test.tsx`).

## velo-a2d: attachments list and Download (P1)

`AttachmentList.tsx` and `attachments.ts` build the list from the part metadata
the API returns (`PartMeta`); `partURL` builds `/api/messages/{id}/parts/{part}`.

- Find why the list includes the body sections (text/plain, text/html, multipart
  containers, other non-attachment parts) and fix it at the right layer. Prefer
  filtering where the part list is built so the API contract says which parts are
  attachments; if you change the API shape, update the golden contract tests.
  Inline parts that are referenced by the HTML body (`cid:`) are not attachments
  to list, but a real inline image the user may want to save still is; decide
  using content-disposition and say what you chose in `changes.md`.
- Find why Download does nothing. Trace the click through the handler, the URL
  (`partURL`), the endpoint in `internal/api/binary.go`, the response headers
  (`Content-Disposition: attachment`, a safe filename, the real content type), and
  how the part is fetched from the cache or the IMAP server (P1: the server is
  the source of truth). Fix the actual cause. SPEC §13.5/§14.2 and INTENT P3
  (mail is hostile) still apply: sanitise the filename, never trust a sender
  content type for inline rendering.
- Add a test at the lowest level that reproduces the bug (a Go API test for the
  endpoint and a web test for the click), and say in `changes.md` what the root
  cause was.

## velo-684: mark read on open; the button should be "Mark unread" (P2)

- Opening a message or conversation marks it read (a normal read action through
  the same path the existing mark-read action uses, so it is queued to the server
  the same way, with the same optimistic update and undo behaviour). Do not mark
  read on a hover prefetch, on a list refresh, or when the open fails to load.
- In the conversation action toolbar the read control becomes "Mark unread"
  (since the message is read after opening). Keep the keyboard shortcut and the
  list toolbar's mark read/unread working. Mark-unread on a message must not be
  immediately undone by re-opening the same view: opening happens once per
  navigation.
- Add tests for both: opening an unread message issues the read action; the
  toolbar offers Mark unread; unread then stays unread until opened again.

## velo-8f2: keep the message controls in place while scrolling (P2)

The action toolbar at the top of the conversation view scrolls away with a long
message. Make it sticky within the conversation pane (`conversation.css` /
`shell.css`; the panes scroll independently, keep that). It must not cover
content: give it a solid background token, a subtle divider when stuck, and keep
the message header, anchors, and focus scrolling working. Check both themes and
narrow widths (the toolbar may wrap; if it wraps, only the primary row sticks).

## velo-qu8: remove the non-functional "Report spam" button (P3)

`reportSpamLabel` / `report_spam` appear in `ListToolbar.tsx` and
`ActionToolbar.tsx`, plus the `!` shortcut in `keyboard/keymap.ts`,
`commands.ts`, the help dialog and strings. Remove the Report spam control
everywhere it is offered (both toolbars, the shortcut, help text, dead command
plumbing and tests). Do NOT remove the "Not spam" action in the Spam folder
unless you first verify it also does nothing; if it does nothing too, report it
in `changes.md` and leave it, do not widen scope. Do not remove server-side
action code that other features use; remove only what becomes dead because of
this change.

## Judged by

- Each of the five issues is fixed as described, with tests that fail without
  the fix. `bash .backlog/check.sh` is green.
- For the visual changes run `bash .meadow/shots.sh` and look at the conversation
  screenshots (light and dark, narrow and wide): the toolbar stays pinned and
  readable, the older-messages control looks like a control.
- Behaviour elsewhere is unchanged: every other control keeps its `aria-label`,
  role and string; tests are updated, not deleted.
