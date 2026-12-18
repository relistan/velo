# Apply the Meadow design to the web app

Date: 2026-12-18

## Reference mockup

Meadow, with sand and soft-orange accents and the search box aligned to the
mail sheet's left edge. These live in a temporary scratchpad, so step 0 copies
them into the repo.

- Inbox view (toggle to the message view): `/private/tmp/claude-501/-Users-kmatthias-dev-velo/9836c689-f005-4847-8042-52ba87929f16/scratchpad/designs/meadow.html`
- Message view: `/private/tmp/claude-501/-Users-kmatthias-dev-velo/9836c689-f005-4847-8042-52ba87929f16/scratchpad/designs/meadow-message.html`
- Compose screen, the docked New message window over the inbox: `/private/tmp/claude-501/-Users-kmatthias-dev-velo/9836c689-f005-4847-8042-52ba87929f16/scratchpad/designs/meadow-compose.html`
- Reply screen, the same editor inline under the last message: `/private/tmp/claude-501/-Users-kmatthias-dev-velo/9836c689-f005-4847-8042-52ba87929f16/scratchpad/designs/meadow-reply.html`
- Stylesheet to port: `/private/tmp/claude-501/-Users-kmatthias-dev-velo/9836c689-f005-4847-8042-52ba87929f16/scratchpad/designs/meadow.css`
- Shared markup generator (uses Velo's real class names): `/private/tmp/claude-501/-Users-kmatthias-dev-velo/9836c689-f005-4847-8042-52ba87929f16/scratchpad/designs/gen.py`

## Steps

### 0. Keep the mockup

Copy the files above into the repo so the target survives the session. Done:
they are in `docs/design/meadow/` (`meadow.html`, `meadow-message.html`,
`meadow-compose.html`, `meadow-reply.html`, `meadow.css`, `gen.py`). Use these
copies, not the scratchpad paths.

### 1. Tokens (`web/src/design/tokens.css`, `tokens.test.ts`)

- Retint the neutral ramp towards sage. The existing test requires
  `--color-surface` to map onto the ramp, so keep that structure instead of
  hard-coding colours.
- Add tokens: `--color-text-soft`, `--color-hover`, `--color-accent-strong`,
  `--color-sand`, `--color-sand-text`, `--color-peach`, `--color-orange`,
  `--color-star`, five avatar tone pairs, a larger radius, and `--nav-w`.
- Put `ui-rounded` first in the system font stack. No third-party fonts.
- Add every new text-on-fill pair, for both themes, to the contrast tests in
  `tokens.test.ts` (the project's rule for new colour pairs). The paperclip
  orange needs a darker shade to reach 3:1 as an icon.

### 2. Markup

- Rows: add a `td.row__avatar` with initials and one of five tones. The tone is
  a stable hash of the sender, computed in a small tested helper
  (`app/list/avatar.ts`). Initials only, with no remote avatar images, which
  respects the no-remote-loads rule.
- Topbar: wrap the menu button and wordmark in `.topbar__brand`, so the left
  block can match the nav width.
- Conversation view: add an avatar and a stacked name, address and "to me"
  header to each message.
- Compose window (`ComposeWindow.tsx`, `RecipientRow.tsx`), small markup
  changes to match the mockup: wrap the Cc and Bcc buttons in
  `.compose__reveals` so they sit at the right of the To row; add
  `.compose__format-sep` dividers and icon glyphs in the formatting toolbar
  (the buttons are text labels today); give recipient chips an initial avatar;
  show an attachment's size in its chip. No behaviour changes.
- Folder chips: hide the chip for the folder being viewed and for
  `[Gmail]/All Mail`, and cap the rest at two plus "+N". Gmail rows currently
  carry up to three chips each, which would crowd two-line rows. This rule is a
  proposal and needs the owner's approval before it is implemented.

### 3. CSS port

- `shell.css`: topbar, nav, Compose button, two-line grid rows, toolbar,
  pagination.
- `conversation.css` and `message.css`: the message view.
- `compose.css`: the Compose launcher button (it lives there today), plus the
  compose window: green title bar, rounded 560px dock, pill recipient chips,
  tinted formatting bar, sand attachment chips, and the pill Send button. The
  inline reply uses the same window with a sand title bar and a peach border.
- Row height becomes `--row-height` plus 26px, so the density setting keeps
  working: 66px default, 74px comfortable, 58px compact.
- Keep the independent pane scrolling and the content-sized message frame.

### 4. Responsive and nav width

- `--nav-w` is a variable on `.shell`: 236px wide, 72px rail below 1280px, 0
  when collapsed or a drawer. Set it with `:has()` on the nav state classes. If
  `:has()` is unsupported, only the search box misaligns.
- The topbar brand block takes `--nav-w` and hides the wordmark in rail mode,
  so the search always starts on the sheet's left edge.
- Below 768px the sheet goes full-bleed, with no rounding or margins.

### 5. Dark theme

The mockup is light only. Either mock a dark Meadow first (deep green-ink with
the sand accents kept), or derive it from the tokens and check it with the
contrast tests. Preferred: mock it first.

### 6. Tests

- Unit: existing tests key off class names, so few changes are expected. Add
  tests for the avatar helper and the new token pairs.
- e2e: Playwright's nav width checks (rail at most 80px, expanded at least
  160px) still hold. The axe accessibility runs at 1440, 1280, 768 and 375px,
  light and dark, need Docker (`make e2e`). Run them if available, otherwise
  report that they were not run.

### 7. Verify

- Unit tests, eslint and typecheck, then the build and the bundle-size budget.
- The fake-API preview harness at 1440, 1280, 1000, 768 and 375px, light and
  dark.
- Then the real Gmail mailbox, since folder chips and a 5,000-message list
  behave differently from the fake data.

### 8. Delivery

One branch, with commits in order: tokens, markup, CSS, dark theme, tests.

## Risks and open decisions

- Not mocked: settings, dialogs, sign-in, the minimized and full-screen compose
  states, the recipient suggestion list, and the narrow layout. They inherit the new tokens, but should be reviewed, not assumed.
- Dark theme approach (step 5).
- `ui-rounded` only renders as a rounded face in Safari; elsewhere it falls
  back to the normal system font.
- The chip-hiding rule (step 2) needs approval.
