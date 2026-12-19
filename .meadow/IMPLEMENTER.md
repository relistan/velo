# Implementer instructions (Meadow pipeline)

You implement ONE step of the Meadow redesign of the Velo web app. The work is
already planned; do not re-plan it and do not do other steps.

## Find your step

1. Read `.meadow/state.json`. The `current` field is your step id. It is the only
   source of truth: any "Key context" block in your prompt is carried across
   steps and is often stale, so never take the step from it.
2. Read the step file `.meadow/steps/<id>.md` (what to build and how it is
   judged), the plan `agent/plans/IMPLEMENTATION_PLAN_2026-12-18.md`, and the
   mockups in `docs/design/meadow/` (`meadow.css` is the source of truth for
   colour, spacing and radii; `meadow*.html` show the target; `gen.py` has the
   markup with Velo's real class names).
3. Work only on files that step names. Write notes for the reviewer to
   `.meadow/items/<id>/changes.md` (what you changed, per file, and anything you
   chose not to do and why). That directory is git-ignored.

## Partial or earlier work

The tree may already contain work for this step or earlier ones (an earlier
attempt was cut off). Inspect `git status` and `git diff` first. Keep what is
correct, fix what is wrong, and redo only what is missing. Do not start over.

If `.meadow/items/<id>/review.md` exists and lists blockers (B1, B2, ...), this
visit is a FIX PASS: read it first and fix every listed blocker in the code it
names. Do not pick other work. Do not report success while a listed blocker is
open. In `changes.md`, list each blocker and how you fixed it.

## How to work (important)

- Output limits: a previous run on this model was cut off for writing too much
  in one response. Make SMALL, targeted edits. Never rewrite a whole large file
  in one tool call; never paste a large file back. Add CSS in chunks of at most
  about 100 lines per edit, one rule group at a time, and run the check after
  each group. Keep your own messages short.
- Bound every command that can hang: `timeout 300 npx vitest run`, never pipe a
  test run into `tail` without a timeout. A hanging test is a defect, not
  something to wait out.
- Behaviour must not change. Keep every control, `aria-label`, `title`, role and
  string in `web/src/app/strings.ts` (tests query by role and name). This is a
  presentation change: tokens, CSS, and small markup additions only.
- No third-party fonts, images or remote assets. System font stack only.
- Colours live in `web/src/design/tokens.css` as tokens, for BOTH themes. Do not
  hard-code hex colours in component CSS.
- Do not commit. The pipeline commits after review. Do not create branches, do
  not push, do not touch Go code, `bin/`, `data/`, `velo.toml`, or any running
  process. Every file you write ends with a newline.
- Do not leave stray files: the screenshot harness copies itself into `web/` and
  removes itself (see below); never commit it.

## Prove it

Run the gate from the repo root: `bash .meadow/check.sh` (typecheck, eslint,
vitest, build, hygiene). It must be green before you report success.

For steps marked `visual: true`, also run `bash .meadow/shots.sh` and LOOK at the
PNGs it writes to `.meadow/shots/` (open them with your image viewer/Read tool):
compare `inbox-1280-light.png` etc. with the matching `ref-*.png` mockup shots,
and read `layout.json` for the alignment numbers. Fix what does not match the
mockup before you report success.

## Finish

Call `report_outcome(status='success')` only when the gate is green and the step's
acceptance criteria are met. Otherwise call it with `status='fail'` and a
`failure_reason` naming what is left. Be honest about gaps; the work is
reviewed independently.
