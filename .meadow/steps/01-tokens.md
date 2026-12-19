---
id: 01-tokens
title: Add Meadow design tokens and contrast checks
why: The redesign needs a sage, sand and peach palette that holds up in both themes. Tokens keep it in one place and the contrast tests keep it accessible.
visual: false
---

Plan step 1. Files: `web/src/design/tokens.css`, `web/src/design/tokens.test.ts`.

## Build

1. Retint the neutral ramp (`--neutral-*`) towards sage in the light theme and
   towards deep green-ink in the dark theme. Keep the existing structure that
   `tokens.test.ts` enforces: `--color-surface` maps to `var(--neutral-0)` (light)
   and `var(--neutral-50)` (dark); `--color-text` maps to `var(--neutral-900)`.
   Do not rename any existing semantic token; other CSS uses them.
2. Add these tokens (light and dark), taking the light values from the `.stage`
   block at the top of `docs/design/meadow/meadow.css`:
   - `--color-text-soft` (mockup `--soft`), `--color-divider` (`--line`),
     `--color-hover` (`--hover`), `--color-accent-strong` (`--green-deep`)
   - `--color-sand`, `--color-sand-text` (`--sand-deep`), `--color-peach`,
     `--color-orange` (the paperclip icon colour), `--color-star`
   - five avatar tone pairs `--avatar-1-bg` / `--avatar-1-ink` to
     `--avatar-5-bg` / `--avatar-5-ink` (the `.av-1`..`.av-5` rules)
   - `--radius-xl: 24px` and `--nav-w: 236px` (the per-mode `--nav-w` overrides
     come in step 03)
3. Map the existing tokens onto the Meadow values: `--color-bg` (`--bg`),
   `--color-surface` (`--sheet`), `--color-text` (`--ink`), `--color-text-muted`
   (`--mute`), `--color-accent` (`--green`), `--color-accent-muted`
   (`--green-wash`), `--color-chip-bg` / `--color-chip-text` (sand pair).
4. Put `ui-rounded` first in `--font-ui` (system stack, no web fonts).
5. Dark theme: define every new token in dark too. Dark is deep green-ink with the
   sand and peach accents still readable. It only has to be sound here; step 07
   refines it visually.

## Judged by

- Every new text-on-fill pair is listed in the contrast checks in
  `tokens.test.ts` and passes in BOTH themes (WCAG AA 4.5:1 for text, 3:1 for
  icons/borders): sand text on sand, accent-strong on accent-muted, each avatar
  ink on its background, white on accent (the selection toolbar), text-muted on
  bg and on surface, orange on surface (darken the icon orange until it passes;
  note the final value), text-soft on surface.
- The test "no stylesheet references an undefined custom property" still passes.
- `bash .meadow/check.sh` is green. Existing behaviour and strings unchanged.
- No component CSS changes except where a token rename forces one.
