---
id: 04-list
title: Restyle the message list as two-line Meadow rows
why: Two-line rows with avatars make senders and subjects scannable, and the green selection toolbar makes bulk actions unmistakable.
visual: true
---

Plan step 3 (list part). Files: `web/src/app/shell/shell.css` (toolbar, rows,
pagination), `ListToolbar.tsx` / `MessageList.tsx` only for class hooks.
Reference: `meadow.css` ("One big sheet", toolbar, "Rows: two lines") and
`ref-meadow.png`.

## Build

1. Toolbar: a 56px pill inside the sheet. Unselected: hover-tinted background,
   select-all checkbox with its filter caret, refresh. With a selection
   (`count > 0`): solid accent background, white icons and text, "N selected",
   dividers, then the icon actions. Keep sticky positioning.
2. Rows are two lines. Make the `tr.row` a CSS grid: columns check | star |
   avatar | content | date; line 1 is the sender and the date, line 2 the subject
   with the snippet. Show `.row__avatar` (remove the step-02 stopgap). Unread:
   bold sender and subject, peach ring on the avatar, sand-deep bold date. Read:
   normal weight. Selected: accent-muted background. Hover: `--color-hover`, and
   the hover actions replace the date as a small floating pill (same behaviour as
   today). Folder chips are sand pills; the count after the sender is a small sand
   pill; the paperclip uses `--color-orange`.
3. Density: row height is `var(--row-height) + 26px` (so 66px default, 74px
   comfortable, 58px compact); keep the `data-density` behaviour.
4. Pagination: quiet, right-aligned, round 34px buttons.
5. Below 768px: the hover actions stay hidden (the toolbar already carries them);
   rows still fit on two lines without horizontal overflow.

## Judged by

- Shots `inbox-*`, `selection-1440-*` look like `ref-meadow.png` (rows, selection
  pill, chips, avatars) in light and dark; the selection shot shows the green
  toolbar with "2 selected".
- Drag handles, row click, checkbox, star, and hover actions all still work (look
  at the DOM/diff; existing tests pass).
- No hard-coded colours; `bash .meadow/check.sh` green.
