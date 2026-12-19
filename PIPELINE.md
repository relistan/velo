# implement-velo Silkroad pipeline

A [Silkroad](../attractor) pipeline that implements Velo from
[INTENT.md](INTENT.md), [SPEC.md](SPEC.md), and [TESTING.md](TESTING.md). It is
derived from attractor's `examples/roadmap-implementation.dot` and the pipeline
used in `../cathedral`, with three deliberate differences:

1. **Batches sized for 30–45 minutes.** Items are coherent slices (a package or
   feature end to end, with its tests), targeted at roughly 30–45 minutes of
   agent work each — not single functions, not test-only follow-ups.
2. **Codex + DeepSeek V4.1 Flash stage agents.** Every stage node except
   `roadmap` runs `agent="codex"`, `model="deepseek-v4.1-flash-1017"`;
   `roadmap` runs on Caravan with `architect/glm-5.3`.
3. **A Codex/DeepSeek supervisor that keeps the run alive.** It may retry,
   rewind, patch the graph, pause, and resume, but is instructed never to start
   a new pipeline or a second run. See
   [implement-velo.config.md](implement-velo.config.md).

## Agents

| Role | Agent | Model | Configured in |
|------|-------|-------|---------------|
| Stage nodes (`plan`, `plan_verify`, `implement`, `review`) | Codex (`codex-acp`) | `deepseek-v4.1-flash-1017` | node attributes + global Silkroad config |
| Stage node (`roadmap`) | Caravan | `architect/glm-5.3` | node attributes + `.silkroad/config.md` |
| Supervisor | Codex (`codex-acp`) | `deepseek-v4.1-flash-1017` | graph attributes + global Silkroad config |

Both reach the provider through the same Codex profile,
`~/.codex-profiles/architect`; the credential is `ARCHITECT_API_KEY` in the
environment.

Caravan's ACP surface only offers `reasoning_effort` values of `off` for these
models, so the pipeline never sets `reasoning_effort` on any node or on the
supervisor (preflight would reject a higher level).

## Files

| File | Purpose |
|------|---------|
| `implement-velo.dot` | The pipeline graph. |
| `implement-velo.config.md` | Supervisor standing rules (pipeline layer). |
| `.silkroad/config.md` | Defines the `caravan` profile and default agent. |
| `.roadmap/router.sh` | Mechanical bookkeeping: merge roadmap, pick item, publish decision. |
| `.roadmap/commit.sh` | Commit one item after review passes. |
| `.roadmap/verify.sh` | Unit-tier test command used by `implement` and `review`. |
| `INTENT.md`, `SPEC.md`, `TESTING.md` | Authority documents the stages read. |

## Flow

```
start -> pre_flight -> roadmap -> router -> route
route --exit--> exit
route --plan (new epoch)--> plan -> plan_verify -> implement -> review -> commit -> route
```

State lives in `.roadmap/`:

| File | Written by | Purpose |
|------|-----------|---------|
| `roadmap.md` | `roadmap` agent | Batched, ordered work items. |
| `state.json` | `router.sh` / `commit.sh` | Canonical progress. |
| `STATUS.md` | `router.sh` | Readable status. |
| `items/<id>/` | stage agents | `plan.md`, `plan-review.md`, `changes.md`, `review.md`. |

## Running

Build Caravan first (the profile points at its binary):

```sh
cd ~/dev/caravan && go build -o bin/caravan ./cmd/caravan
```

Run on a branch with git snapshots so supervisor rewind and `run_check` work:

```sh
../attractor/bin/silkroad run implement-velo.dot --workspace . \
    --workspace-kind git --supervisor codex
```

Check the setup without running anything:

```sh
../attractor/bin/silkroad validate --preflight implement-velo.dot
```

Monitor from another terminal:

```sh
RUN=$(ls -dt .silkroad/runs/* | head -1)
../attractor/bin/silkroad status "$RUN"
../attractor/bin/silkroad report "$RUN"
cat .roadmap/STATUS.md
```

Pause / resume / abort:

```sh
../attractor/bin/silkroad pause "$RUN"
touch "$RUN/control.resume"      # unpause a live process
../attractor/bin/silkroad abort "$RUN"
```

Validate the graph after editing:

```sh
../attractor/bin/silkroad validate implement-velo.dot
```

## Sizing guidance

The roadmap agent aims for roughly 3–6 items per build step and about 15–30
items overall, each a slice one implementation pass can finish in about 30–45
minutes. Tests are folded into the item that implements the behavior, never
split into their own item unless a real architectural seam requires it.
