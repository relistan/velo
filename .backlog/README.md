# Backlog pipeline

A [Silkroad](../../attractor) pipeline that fixes the Velo bug and polish backlog
(16 [Beads](https://github.com/steveyegge/beads) issues) in one run. The issues
are grouped into four related phases (`steps/*.md`) rather than one phase per
bead. Each phase runs implement, review, commit; a final whole-branch review
closes the run. It has the same shape as the Meadow pipeline.

```
start -> pre_flight -> router -> route
route --step--> implement -> review -> commit -> router -> route ...
route --final--> final_review -> exit
final_review --blockers--> final_gate (human) -> final_fix -> final_commit -> final_review
```

## Phases

| Phase | Beads | Area |
|-------|-------|------|
| `01-reading` | velo-7a1, velo-a2d, velo-684, velo-8f2, velo-qu8 | Reader: expand older messages, attachment list and download, mark read on open, pinned actions, remove Report spam |
| `02-list-and-nav` | velo-xgl, velo-730, velo-zjd, velo-d1z, velo-flp | List density, label size and position, fixed columns, collapsed-nav padding, collapsible Folders |
| `03-compose-and-delete` | velo-ql7, velo-e1m | Resizable compose, asynchronous deletes |
| `04-sync-and-prefetch` | velo-4og, velo-r7h, velo-c25, velo-qin | IMAP body-structure parse failure, sync status and logging, Drafts and unread prefetch (runs the integration tier) |

Phases run in that order. Phase 1's mark-read-on-open must stay separate from
phase 4's prefetch (prefetch never marks read); the final review checks that.

## Agents

| Stage | Agent | Model |
|-------|-------|-------|
| `implement`, `final_fix` (the worker) | Codex | `deepseek-v4.1-flash-1214` |
| `review`, `final_review` | Claude | `sonnet` (the adapter labels it "Sonnet 5.5"), `reasoning_effort=high` |
| Supervisor | none | run without `--supervisor` |

The `codex` and `claude` profiles come from the global Silkroad config.
`fix-backlog.config.md` points the default agent at `codex`, because
`.silkroad/config.md` defaults to `caravan`, which this pipeline does not use but
preflight would otherwise check.

## Files

| File | Purpose |
|------|---------|
| `../fix-backlog.dot` | The graph (git-ignored, local tooling). |
| `../fix-backlog.config.md` | Pipeline-layer config (git-ignored). |
| `steps/01-*.md` .. `04-*.md` | One file per phase: the beads, what to build, how it is judged. |
| `IMPLEMENTER.md`, `REVIEWER.md` | Role instructions the agents read; edit these to change behaviour without touching the graph. |
| `router.sh` | Seeds `state.json` from the step files, picks the current phase, publishes the routing decision, and marks the phase's beads in progress. |
| `commit.sh` | Commits the phase after review (product paths only; no trailers), closes the phase's beads with `bd close`, marks the phase done. |
| `check.sh` | The gate: gofmt (changed files only), go vet, the Go unit tier (`make test-go`), web typecheck, eslint, vitest, build, the integration tier for phases marked `integration: true`, and hygiene. |

The visual phases reuse the screenshot harness in `../.meadow/` (`shots.sh`).

Git-ignored run state: `state.json`, `STATUS.md`, `base`, `items/<phase>/` (the
agents' `changes.md` and `review.md`), `FINAL_REVIEW.md`.

## Before you run

1. Start from a clean tree on the branch the work should start from (`main`, now
   that it has the Meadow work). Commit the pipeline files first, otherwise the
   first phase's commit sweeps them in. Pre-existing local edits to `.meadow/run.log`
   and `.gitignore` are tolerated by the gate but should be committed or discarded.
2. `web/node_modules` and `e2e/node_modules` must be installed.
3. `../attractor/bin/silkroad validate fix-backlog.dot --preflight`

## Run

```sh
../attractor/bin/silkroad run fix-backlog.dot --workspace . --workspace-kind git
```

`--workspace-kind git` puts the run on a `silkroad/<run-id>` branch with snapshot
commits; the phase commits land on it. Review with `git log`, then merge. Beads
are marked in progress by `router.sh` when their phase starts and closed by `commit.sh` as each phase is committed, so merge or abandon the
branch with that in mind. There is no supervisor: a stage that cannot make
progress becomes a question for you (`unhandled_failure=escalate`), so check
`silkroad status <run>` if the run goes quiet. Resume with `silkroad resume`.
