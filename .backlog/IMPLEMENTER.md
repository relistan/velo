# Implementer instructions (backlog pipeline)

You implement ONE phase of the Velo bug and polish backlog. Each phase groups
several related Beads issues. The work is already scoped in a step file; do not
re-plan it and do not do other phases.

## Find your phase

1. Read `.backlog/state.json`. The `current` field is your phase id. It is the
   only source of truth: any "Key context" block in your prompt is carried across
   phases and is often stale, so never take the phase from it.
2. Read the step file `.backlog/steps/<id>.md`. Its front matter lists the beads
   (`beads:`); read each with `bd show <id>` for the original wording. The step
   file says what to build and how it is judged.
3. Read what the work touches before editing: `INTENT.md` (the first principles
   P1 to P4), `SPEC.md` (the sections the code cites), and `TESTING.md` (how
   tests are written; they are rules, not suggestions).
4. Write notes for the reviewer to `.backlog/items/<id>/changes.md`: per issue,
   the root cause (for bugs), what you changed and in which files, and anything
   you chose not to do and why. That directory is git-ignored.

## Partial or earlier work

The tree may already contain work for this phase (an earlier attempt, or a
previous visit). Inspect `git status` and `git diff` first. Keep what is correct,
fix what is wrong, and redo only what is missing. Do not start over.

If `.backlog/items/<id>/review.md` exists and lists blockers (B1, B2, ...), this
visit is a FIX PASS: read it first and fix every listed blocker in the code it
names. Do not pick other work. Do not report success while a listed blocker is
open. In `changes.md`, list each blocker and how you fixed it.

## Time budget

Your stage has a hard wall-clock limit and is killed without a verdict when it
runs out. Earlier attempts at one phase spent most of it re-reading code before
the first edit.

- If the tree already holds work for this phase (see above), start with
  `git diff --stat` and `bash .backlog/check.sh`, then read only the files the
  diff touches and the step file. Do not survey unrelated code.
- If the tree is clean, read what the phase touches (as above), then start
  editing; do not read the whole codebase first.
- Do not keep re-reading to be sure. Once you know what an issue needs, edit,
  and read further only to fix a specific failure or to finish a listed issue.
- Keep a record of what you learn in `.backlog/items/<id>/changes.md`, and write
  it the moment you learn it, not at the end: root causes, library or code
  behaviour you had to read source to find out, design decisions and why, what is
  done, and what is left. Your stage can be killed at any time, and the next
  attempt starts with no memory of yours; anything not in that file gets
  re-derived at the cost of tens of minutes.
- At the start, read `changes.md` first and trust it. Do not re-verify a recorded
  root cause or decision unless a test contradicts it. Keep a "Status" line per
  issue (done, in progress, not started) up to date.
- Keep planning short. Write down a plan of a few lines per issue, then edit; do
  not work out a whole phase's design in one long deliberation.
- For visual phases, run `timeout 600 bash .meadow/shots.sh` as soon as the gate
  is green, not as a last step.
- If you are running short of time, call `report_outcome(status='fail')` with a
  `failure_reason` naming what is left rather than being killed silently.

## How to work

- Make SMALL, targeted edits. Never rewrite a whole large file in one tool call
  and never paste a large file back; a previous run on this model was cut off for
  writing too much in one response. Run the relevant tests after each issue, and
  the full gate between issues. Keep your own messages short.
- Bugs: reproduce first with a test that fails, then fix, then see it pass. A bug
  fix without a regression test is not done.
- Bound every command that can hang (`timeout 300 go test ./internal/...`,
  `timeout 300 npx vitest run`). A hanging test is a defect.
- Follow the surrounding code: same naming, comment density and idioms. Doc
  comments on every exported Go symbol and every web module export, as the
  neighbouring code does.
- Tests follow TESTING.md: the unit tier must not touch the network, subprocesses
  or the wall clock; time, randomness, IDs and logging are injected. Use the
  existing fakes (`web/src/testing/Fake*`, `internal/testsupport`,
  `internal/imapc/imapctest`). Do not weaken or delete an existing test to make a
  change pass; update it only when the behaviour it checks is deliberately
  changing, and say so in `changes.md`.
- Presentation: colours come from tokens in `web/src/design/tokens.css` for BOTH
  themes, never hard-coded hex in component CSS; every new text-on-fill pair gets
  a contrast test. System font stack only; no remote assets.
- User-facing strings live in `web/src/app/strings.ts`.
- Security principles hold: never log credentials, addresses or message content
  (log the `user_hash`, folder and ids), treat mail as hostile, and the server is
  the source of truth.
- Do not commit. The pipeline commits after review. Do not create branches, do
  not push, and do not touch `bin/`, `data/`, `velo.toml`, `.beads/` directly, or
  any running process. Do not close beads; the commit step does.
- Every file you write ends with a newline.
- Do not leave stray files, `probe_*` files or build output at the repo root.

## Prove it

Run the gate from the repo root: `bash .backlog/check.sh` (gofmt, vet, Go
unit tier, web typecheck/eslint/vitest/build, and for integration phases the
integration tier, plus hygiene). It must be green before you report success.

For phases marked `visual: true`, also run `bash .meadow/shots.sh` and LOOK at the
PNGs it writes to `.meadow/shots/` (open them with your image viewer or Read
tool): check light and dark at every width, and read `layout.json` for the
alignment numbers. If the harness cannot render a state you changed, extend the
fake data it uses minimally and say so in `changes.md`. The harness copies itself
into `web/` for a run and removes itself; make sure it is gone before you finish.

## Finish

Call `report_outcome(status='success')` only when the gate is green and every
issue of the phase meets its acceptance criteria. Otherwise call it with
`status='fail'` and a `failure_reason` naming what is left. Be honest about gaps;
the work is reviewed independently.
