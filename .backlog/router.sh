#!/usr/bin/env bash
# router.sh -- mechanical bookkeeping for the backlog pipeline (a tool node).
#
# The work is already decomposed: the phases are the files in .backlog/steps/,
# in filename order. This script never decides what the work is. It only:
#   - seeds .backlog/state.json from the step files (keeping statuses it knows),
#   - keeps an in-progress step, else picks the first pending one,
#   - sets decision=final when no pending step remains,
#   - publishes the decision for the `route` node's edge conditions,
#   - marks the current phase's beads in progress (idempotent, best effort; the
#     commit step closes them).
# Always exits 0.
set -euo pipefail
cd "$(dirname "$0")/.."

python3 - <<'PY'
import glob, json, os, re

root = ".backlog"
state_path = f"{root}/state.json"
status_path = f"{root}/STATUS.md"


def parse(path):
    text = open(path).read()
    m = re.match(r"^---\n(.*?)\n---\n", text, re.S)
    meta = {}
    if m:
        for line in m.group(1).splitlines():
            k, _, v = line.partition(":")
            meta[k.strip()] = v.strip()
    sid = meta.get("id") or os.path.basename(path)[:-3]
    return {
        "id": sid,
        "title": meta.get("title", sid),
        "why": meta.get("why", ""),
        "beads": meta.get("beads", "").split(),
        "visual": meta.get("visual", "false") == "true",
        "integration": meta.get("integration", "false") == "true",
        "file": path,
    }


steps = [parse(p) for p in sorted(glob.glob(f"{root}/steps/*.md"))]
try:
    state = json.load(open(state_path))
except (OSError, ValueError):
    state = {"items": [], "current": None, "decision": "implement", "iteration": 0}

known = {it["id"]: it for it in state.get("items", [])}
items = []
for s in steps:
    old = known.get(s["id"], {})
    s["status"] = old.get("status", "pending")
    s["iteration"] = old.get("iteration", 0)
    items.append(s)
state["items"] = items

cur = next((it for it in items if it["id"] == state.get("current")), None)
if cur is not None and cur["status"] == "in_progress":
    cur["iteration"] += 1
    state["decision"] = "implement"
else:
    nxt = next((it for it in items if it["status"] == "pending"), None)
    if nxt is None:
        state["current"], state["iteration"], state["decision"] = None, 0, "final"
    else:
        nxt["status"] = "in_progress"
        nxt["iteration"] += 1
        state["current"], state["iteration"], state["decision"] = nxt["id"], nxt["iteration"], "implement"
if state["decision"] == "implement":
    state["iteration"] = next(it for it in items if it["id"] == state["current"])["iteration"]

json.dump(state, open(state_path, "w"), indent=2)
open(state_path, "a").write("\n")

mark = {"pending": "todo", "in_progress": "doing", "done": "done"}
lines = ["# Backlog status", ""]
lines += [f"- [{mark.get(it['status'], it['status'])}] {it['id']} -- {it['title']} ({' '.join(it['beads'])})" for it in items]
lines += ["", f"Decision: {state['decision']} | current: {state['current']} | iteration: {state['iteration']}"]
open(status_path, "w").write("\n".join(lines) + "\n")

# Publish the decision for edge conditions (the engine merges
# {stage}/context_updates.json into run context). Per-step keys are overwritten
# so a finished step's id never survives into the next one.
stage_dir = os.environ.get("SILKROAD_STAGE_DIR") or root
cur_id = state["current"] or ""
json.dump(
    {
        "backlog_decision": state["decision"],
        "backlog_current": cur_id,
        "backlog.step": cur_id,
        "review.step": cur_id,
        "implement.step": cur_id,
        "backlog_iteration": state["iteration"],
    },
    open(os.path.join(stage_dir, "context_updates.json"), "w"),
)
print(f"backlog-router: decision={state['decision']} current={state['current']} iteration={state['iteration']}")
PY

# Mark the current phase's beads in progress. A bd failure never fails the router.
if command -v bd >/dev/null 2>&1 && [ -f .backlog/state.json ]; then
  beads=$(python3 -c 'import json;s=json.load(open(".backlog/state.json"));c=s.get("current");print(" ".join(next((it.get("beads",[]) for it in s["items"] if it["id"]==c),[])))')
  for b in $beads; do
    bd update "$b" --status in_progress >/dev/null 2>&1 \
      && echo "backlog-router: $b in progress" \
      || echo "backlog-router: could not mark $b in progress (ignored)"
  done
fi
exit 0
