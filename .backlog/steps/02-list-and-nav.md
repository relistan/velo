---
id: 02-list-and-nav
title: Tighten the message list and make Folders collapsible
why: The list is the screen people scan hundreds of times a day. Rows were too tall, labels shouted, sender and subject did not line up, the collapsed sidebar left the list against the window edge, and the Folders section looked unstyled.
beads: velo-xgl velo-730 velo-zjd velo-d1z velo-flp
visual: true
integration: false
---

Phase 2, list and navigation presentation. Files: `web/src/app/shell/shell.css`
(rows, toolbar, nav), `MessageList.tsx`, `Navigation.tsx`, `ShellBody.tsx`, and
`web/src/design/tokens.css` for any new token (both themes). The row design is
the Meadow two-line row built in the earlier redesign; this phase refines it.
Read each issue with `bd show <id>`.

## velo-xgl: compress rows vertically (P3)

Reduce the row height (currently `var(--row-height) + 26px`: 66px default, 74px
comfortable, 58px compact). Take roughly a quarter off each density (about 50px
default) by tightening padding and line height, without clipping the avatar ring,
focus ring or text descenders. Keep the `data-density` behaviour and the
density tests/tokens consistent.

## velo-zjd: fixed-width sender and subject columns (P3)

Today row content is two lines (sender+date, then subject+snippet). Make the row
scannable with fixed-width columns: a sender column of a fixed width (truncate
with an ellipsis, with a `title` carrying the full text) and a subject column
that takes the rest, with the snippet trailing in the muted colour. Decide the
layout that satisfies both this and velo-xgl: a single line per row at wide
widths (check | star | avatar | sender | subject+snippet … labels | attachment |
date), falling back to two lines below the existing narrow breakpoint (768px).
Column widths use tokens or clamp(), so they scale with the viewport; the sender
column must line up exactly across rows (verify in `layout.json`).

## velo-730: smaller labels, at the end of the line (P3)

Folder/label chips are too prominent and sit at the front. Make them small
(smaller font, tighter padding, quieter colours from tokens, both themes) and
place them at the end of the row, just before the attachment icon and date. Keep
the "+N" overflow behaviour and the accessible names. Update the contrast tests
in `tokens.test.ts` if a text/fill pair changes.

## velo-d1z: padding when the left column is collapsed (P3)

When the navigation column is collapsed the list sits against the browser edge.
Add left padding to the main sheet in the collapsed state (match the gutter used
on the right and between panes, via the existing spacing tokens) so the sheet
looks identical in the expanded and collapsed states apart from the nav. Check
the collapsed state at every width the screenshot harness produces.

## velo-flp: Folders section styling, collapsed by default (P3)

The Folders section in `Navigation.tsx` is almost unstyled. Style it like the
rest of the navigation (same row height, icon, hover, selected state, unread
counts), then make it collapsible: collapsed by default, with a header button
(`aria-expanded`, `aria-controls`, keyboard operable) that toggles it, and
collapsible sub-sections for the folder hierarchy (parents with children expand
and collapse independently, with a chevron). Rules:

- The folder containing the currently open view is always visible: if the route
  points into a collapsed section, expand it (a derived "effectively open" state),
  so the user never loses where they are.
- Expansion state is UI state kept in the shell store; persist it per user only
  if the store already persists comparable preferences, otherwise do not.
- The special folders (Inbox, Sent, Drafts, Trash, Spam, ...) stay where they are
  and are not affected.
- Add tests for default-collapsed, toggle, keyboard, and the route-forces-open
  rule.

## Judged by

- All five issues done, each with a test where logic is involved and a
  screenshot comparison where it is visual. `bash .backlog/check.sh` is green.
- Run `bash .meadow/shots.sh` and LOOK at the inbox screenshots (light and dark,
  every width, nav expanded and collapsed) and `layout.json`: the column
  alignment numbers must show the sender/subject columns aligned across rows.
- No behaviour changes beyond what is named; strings, roles and aria-labels are
  preserved unless the issue requires a change (update tests when so).
