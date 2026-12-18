# Meadow pipeline

A [Silkroad](../../attractor) pipeline that applies the approved "Meadow" design
to the Velo web app, following
[agent/plans/IMPLEMENTATION_PLAN_2026-12-18.md](../agent/plans/IMPLEMENTATION_PLAN_2026-12-18.md)
and the mockups in [docs/design/meadow/](../docs/design/meadow/).

It is shaped to that plan, not to a roadmap. The plan is already decomposed into
seven ordered steps (`steps/*.md`), so there is no roadmap, plan, or plan-verify
stage. Each step runs implement, review, commit; a final whole-branch review
closes the run.

```
start -> pre_flight -> router -> route
route --step--> implement -> review -> commit -> router -> route ...
route --final--> final_review -> exit
final_review --blockers--> final_gate (human) -> final_fix -> final_commit -> final_review
```

## Agents

| Stage | Agent | Model |
|-------|-------|-------|
| `implement`, `final_fix` (the worker) | Codex | `deepseek-v4.1-flash-1214` |
| `review`, `final_review` | Claude | `sonnet` (the adapter labels it "Sonnet 5.5"), `reasoning_effort=high` |
| Supervisor | none | run without `--supervisor` |

The `codex` and `claude` profiles come from the global Silkroad config. The
adapter offers no `claude-sonnet-5-5` id: `sonnet` is Sonnet 5.5 and
`claude-sonnet-5` is the older Sonnet 5. `implement-meadow.config.md` points the
default agent at `codex`, because `.silkroad/config.md` defaults to `caravan`,
which this pipeline does not use but preflight would otherwise check.

## Files

| File | Purpose |
|------|---------|
| `../implement-meadow.dot` | The graph. |
| `../implement-meadow.config.md` | Pipeline-layer config (default agent; room for supervisor rules later). |
| `steps/01-tokens.md` .. `07-dark.md` | One file per plan step: what to build and how it is judged. |
| `IMPLEMENTER.md`, `REVIEWER.md` | Role instructions the agents read; edit these to change behaviour without touching the graph. |
| `router.sh` | Seeds `state.json` from the step files, picks the current step, publishes the routing decision. |
| `commit.sh` | Commits the step after review (stages `web/ docs/ agent/ .meadow/` only; no trailers). |
| `check.sh` | The gate: typecheck, eslint, vitest, build, hygiene (trailing newlines, no stray paths or harness files). |
| `shots.sh`, `shots.mjs`, `preview/` | Screenshot harness: the real app on fake data in Chromium at five widths, light and dark, plus the mockups as `ref-*.png`, plus `layout.json` alignment numbers. Copies itself into `web/` for a run and always removes itself. |

Git-ignored run state: `state.json`, `STATUS.md`, `base`, `items/<step>/` (the
agents' `changes.md` and `review.md`), `shots/`.

## Before you run

1. Start from a clean tree on the branch that carries the plan and mockups
   (`relistan/meadow-design`). Commit these pipeline files first, otherwise the
   first step's commit sweeps them in.
2. A failed earlier attempt left uncommitted partial work in `web/src/` (tokens,
   avatar helper, markup). Either stash it (`git stash -u`) for a clean run, or
   commit it as a baseline. The step prompts tell the agents to keep correct
   partial work, but then step commits no longer line up with plan steps.
3. `web/node_modules` and `e2e/node_modules` must be installed (the harness
   uses Playwright from `e2e/`).
4. `../attractor/bin/silkroad validate implement-meadow.dot --preflight`

## Run

```sh
../attractor/bin/silkroad run implement-meadow.dot --workspace . --workspace-kind git
```

`--workspace-kind git` puts the run on a `silkroad/<run-id>` branch with snapshot
commits (as earlier runs in this repo did); the step commits land on it. Review
with `git log`, then merge or cherry-pick. There is no supervisor: a stage that
cannot make progress becomes a question for you (`unhandled_failure=escalate`),
so check `silkroad status <run>` if the run goes quiet. Resume with
`silkroad resume`.

## What to expect

Seven step commits in plan order (tokens, markup, chrome, list, message,
compose, dark), each reviewed by Claude with screenshots for the visual steps,
then the final review. If the final review finds blockers, a human gate asks
whether to run one fix pass.
