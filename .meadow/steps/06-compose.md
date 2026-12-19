---
id: 06-compose
title: Restyle the compose window and inline reply as Meadow
why: Writing mail is half of a mail client, so the compose window and the inline reply need the same look and clearer recipient and formatting controls.
visual: true
---

Plan steps 2 (compose markup) and 3 (compose CSS). Files:
`web/src/compose/ComposeWindow.tsx`, `RecipientRow.tsx`, `compose.css`,
`web/src/design/IconSprite.tsx` (icons). Reference: `meadow.css` ("Compose"
section), `ref-meadow-compose.png`, `ref-meadow-reply.png`.

## Build

1. Markup tweaks, no behaviour change:
   - wrap the Cc and Bcc reveal buttons in `<div class="compose__reveals">`
   - add `<span class="compose__format-sep">` dividers and icon glyphs to the
     formatting toolbar buttons (bulleted list, numbered list, quote, indent,
     outdent, remove link, clear formatting, insert link, bold/italic/underline
     as styled letters). Each button keeps its exact current accessible name via
     `aria-label`; the font size select and colour input stay
   - recipient chips show an initial avatar (use `avatarFor` from step 02)
   - attachment chips show the file size
2. CSS: the docked window (560px wide, `--radius-xl` top corners, accent-strong
   title bar with minimize / full screen / close, soft large shadow), recipient
   row, subject row, tinted formatting bar, editor, attachment chips (sand),
   status line, and the bottom bar (pill Send, Attach, Plain text toggle, Discard
   draft in a muted red). The inline reply is the same window in the flow with a
   sand title bar and peach border and pop-out / close controls.
3. Keep the full-screen, minimized and small-screen (below 768px) rules working
   and the stacking of several docked windows.

## Judged by

- `compose-1440-*`, `compose-375-light`, `reply-1440-light` look like
  `ref-meadow-compose.png` / `ref-meadow-reply.png`; no control lost; each
  formatting button still has its original accessible name (tests pass).
- The recipient suggestion list, autosave status and discard confirmation still
  work (diff review; tests pass).
- Tokens only; `bash .meadow/check.sh` green.
