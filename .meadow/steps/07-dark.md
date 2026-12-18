---
id: 07-dark
title: Refine the dark theme for Meadow
why: Dark mode is a first-class setting, so Meadow needs a deliberate dark palette and no leftover hard-coded colours, not just passing contrast numbers.
visual: true
---

Plan step 5 (derive dark from the tokens). Files: `web/src/design/tokens.css`,
`tokens.test.ts`, and any CSS that still hard-codes a colour.

## Build

1. Look at every `*-dark.png` shot (inbox at all widths, selection, message,
   compose) next to its light twin. Dark is a deep green-ink page with a slightly
   lighter sheet, accent green kept readable, sand and peach used for labels and
   unread cues, white-on-accent selection toolbar. Fix tokens until dark looks
   deliberate: hierarchy preserved (page < sheet < hover), selection obvious,
   chips legible, avatars legible, focus rings visible.
2. Find hard-coded colours: `grep -rnE '#[0-9a-fA-F]{3,8}\b|rgb\(' web/src --include=*.css`
   (excluding `tokens.css`). Replace each with a token, except the intentional
   white "paper" surface of the message body frame. List any you keep in
   `changes.md` with the reason.
3. Make sure the screens the harness does not show (sign-in, settings, dialogs,
   toasts, the folder picker) use tokens only, so they follow the theme.

## Judged by

- Dark shots are legible and consistent with light; a person would not call any
  region "broken" (white flashes, invisible text, lost borders).
- Contrast tests pass in both themes; no new hard-coded colours; `check.sh` green.
