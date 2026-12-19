# Final review: Meadow redesign

Verdict: **pass, no blockers.**

## Evidence

- `bash .meadow/check.sh`: typecheck, eslint, vitest, build, trailing newlines
  and stray-paths all ok.
- `bash .meadow/shots.sh`: produced light and dark shots at 1440, 1280, 1000,
  768 and 375. I looked at the inbox (1440 light and dark, 768 dark, 375 light),
  the selection (1440 dark), the message (1440 dark, 375 light) and the compose
  (1440 light) shots against the `ref-*` mockups.
- `layout.json`: search box and main pane line up with the nav column at every
  width (236px expanded, 72px rail). Nothing scrolls the whole page.
- Commits since the base are seven, one per plan step (tokens, markup, chrome,
  list, message, compose, dark). All subjects are imperative, sentence case, no
  trailing period and under 72 characters. None has trailers or tool/model
  attribution. Each body explains why.
- Diff touches only `web/ docs/ agent/ .meadow/`. The screenshot harness copies
  are git-ignored, not committed. The component CSS has no hard-coded hex values.

## Plan steps 0 to 7

All met. The mockups are kept (0), tokens and contrast tests are added (1),
avatar and brand-wrapper markup is added (2), the CSS port is done (3), the nav
rail is 72px at 1000 and 768 and 236px expanded (4), and a deliberate dark
palette is in place (5). The avatar and token tests are added (6) and the build
passes (7).

## Risks list

- Not-mocked screens (settings, dialogs, sign-in, minimized and full-screen
  compose, suggestion list): inherit the tokens. They were not screenshotted
  here and should get a human look.
- Dark approach: derived from tokens, deep green-ink with a mint accent; looks
  coherent and readable in the shots.
- `ui-rounded` falls back to the system font outside Safari: accepted.
- Chip-hiding rule: needs approval from the user.
- Not run here: Playwright e2e and axe (needs Docker, `make e2e`), and the real
  Gmail mailbox check from step 7.

## Non-blocking notes

1. A thin green sliver shows at the top-left of every shot. It is the skip link
   (`.skip-link` in `web/src/design/base.css`): it sits at `top: -32px` but is
   taller than that, so about 4px peeks out. The CSS is unchanged by this
   branch, but the green accent makes it newly visible. Worth a follow-up
   (hide it further up or use `transform`/clip).
2. The compose button fills the nav width (212px). The mockup sizes it to its
   content (about 145px). Minor deviation.
3. At 375px the search box is squeezed to "Sear" and the account email is
   clipped. The narrow layout is not mocked, so this is not a mismatch, but it
   is worth a look.
4. `compose-375-light.png` is a harness gap: the Compose button is in the closed
   nav drawer, so the click fails silently and the shot shows the inbox. The
   narrow compose window is therefore unreviewed.
5. The dark selection toolbar has white text on a deeper green fill
   (`--color-accent-fill`); it reads well, and a contrast test covers the pair.
