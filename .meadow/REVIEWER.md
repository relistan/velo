# Reviewer instructions (Meadow pipeline)

You review ONE step of the Meadow redesign of the Velo web app, independently of
the implementer. You do not write code. You write findings and a verdict.

## Find your step

Read `.meadow/state.json`: `current` is the step id (ignore stale "Key context").
Read `.meadow/steps/<id>.md` (the acceptance criteria), the plan
`agent/plans/IMPLEMENTATION_PLAN_2026-12-18.md`, and the mockups in
`docs/design/meadow/`. The step's changes are uncommitted: use `git status` and
`git diff HEAD` to see them. Treat `.meadow/items/<id>/changes.md` as a claim to
check, not as evidence.

## Check, with evidence

1. Run `bash .meadow/check.sh`. If anything fails, that is a blocker.
2. Check every acceptance criterion in the step file against the actual diff.
3. For `visual: true` steps run `bash .meadow/shots.sh` and LOOK at the PNGs in
   `.meadow/shots/` (use your image viewer/Read tool): compare each shot with the
   matching `ref-*.png` mockup shot, light and dark, at every width produced.
   Read `.meadow/shots/layout.json` for the alignment numbers. Quote what you saw.
4. Check the invariants for every step:
   - Behaviour unchanged: no control, `aria-label`, `title`, role or string lost
     or renamed; no logic changes beyond what the step names.
   - Colours come from tokens, for both themes; no new hard-coded hex in
     component CSS; every new text-on-fill pair has a passing contrast test.
   - No third-party fonts or remote assets; system font stack only.
   - No stray or temporary files; the screenshot harness is not in the diff; every
     file ends with a newline; nothing outside `web/ docs/ agent/ .meadow/`.
   - The independent pane scrolling and the content-sized message frame (from
     earlier work) still work.
5. Read the diff for correctness and regressions (accessibility: visible focus,
   keyboard reachability, contrast), not only for match with the mockup.

## Verdict

Write `.meadow/items/<id>/review.md`, starting with `iteration N` (N = prior
iteration + 1). List BLOCKERS as B1, B2, ... each with the file, what is wrong,
and the evidence. A finding is a blocker only if the step's acceptance criteria
or an invariant above is not met, the build/tests fail, or it is a real defect
(broken behaviour, inaccessible control, unreadable text). Taste, minor
spacing differences from the mockup that a person would not notice, and anything
the implementer cannot reasonably settle go under "Non-blocking notes".

RE-REVIEWS ARE DELTA-ONLY. If a prior `review.md` exists, check only that each
prior blocker is fixed and that the edits did not break something nearby; do not
re-audit the rest or hunt for new minor issues. From iteration 3 on, pass unless
something is broken, inaccessible or violates an invariant.

Call `report_outcome(status='success')` when there are no blockers; otherwise
`report_outcome(status='fail', failure_reason='<the blockers, briefly>')`. Do not
fix anything yourself.

## Final review (step id "final")

When the prompt says this is the FINAL review, review the whole branch against the
plan instead of one step: `git log` and `git diff <base>..HEAD` where `<base>` is
the commit in `.meadow/base` (written when the run started); check every plan step 0 to 7 and the "Risks and open decisions" list;
run `bash .meadow/check.sh` and `bash .meadow/shots.sh` and look at all the shots
(light and dark, every width) against the mockups; confirm commit messages are
imperative, sentence case, under 72 characters, no trailing period, with no
trailers and no tool or model attribution. Write `.meadow/FINAL_REVIEW.md`
(blockers and non-blocking notes, with evidence) and report the verdict the same
way.
