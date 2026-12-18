---
id: 03-chrome
title: Restyle the topbar, navigation and sheet as Meadow
why: The sage chrome, rounded sheet and nav-aligned search box are Meadow's frame. Doing the frame first makes the list and message styling land on the right canvas.
visual: true
---

Plan steps 3 and 4 (chrome part). Files: `web/src/app/shell/shell.css`,
`web/src/compose/compose.css` (the `.nav__compose` launcher only), the shell
components if a class hook is missing. Reference: `docs/design/meadow/meadow.css`
(topbar, nav, `.shell__main` sections) and `ref-meadow.png`.

## Build

1. Topbar: 64px tall, sage background, 42px round icon buttons, the search field a
   46px pill. `.topbar__brand` (menu button + wordmark) is exactly as wide as the
   nav column, using `--nav-w`, so the search box starts on the sheet's left
   edge. Remove the step-02 stopgap `.topbar__brand { display: contents; }`.
2. `--nav-w` per mode, set on `.shell` with `:has()` on the existing nav state
   classes: 236px when expanded (wide screens), 72px in the icon-rail band
   (below 1280px), 0 when the nav is collapsed or is the drawer (below 768px).
   The brand block takes `max(var(--nav-w), 66px)` and hides the wordmark when too
   narrow (rail). The nav itself also uses `--nav-w` for its width.
3. Nav: pill links (38px, current = accent-muted with accent-strong text), glyphs
   always visible, unread count as a peach pill on Inbox, folder tree smaller. The
   Compose launcher (`.nav__compose`, in `compose.css`) becomes a 54px rounded
   accent button with a soft shadow. The existing rail/drawer/collapsed rules must
   keep working.
4. Sheet: `.shell__main` is one rounded (`--radius-xl`) surface on the sage page
   with a small right/bottom margin; below 768px it is full-bleed (no margin, no
   rounding). The shell is still exactly one viewport tall with the nav and the
   sheet scrolling independently.

## Judged by

- `bash .meadow/shots.sh`, then `layout.json`: for every `inbox-*` shot at 768px
  and wider, `searchLeft` equals `mainLeft` (within 1px) and `brandWidth` equals
  `navWidth` (within 1px); `scrollsWholePage` is false for all.
- At 375px nothing overflows horizontally and the drawer/menu still works.
- Shots at 1440/1280/1000/768/375, light and dark, look like `ref-meadow.png` in
  the frame (topbar, nav, sheet). The list rows and toolbar are still the old
  style at this step; do not judge those.
- Tokens only for colour; `bash .meadow/check.sh` green; responsive e2e
  expectations hold (rail nav at most 80px wide, expanded at least 160px).
