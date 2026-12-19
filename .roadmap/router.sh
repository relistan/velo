#!/usr/bin/env bash
# roadmap-router.sh -- mechanical bookkeeping for the roadmap-implementation
# pipeline. Run as a tool node (cwd = workspace) between the `roadmap` agent and
# the `route` agent.
#
# It never re-decomposes the spec. It only advances state:
#   - seed state.json from roadmap.md when state.json is absent,
#   - keep an in-progress current item (bumping its iteration), else pick the
#     first pending item,
#   - set decision=exit when no pending items remain,
#   - rewrite state.json and the readable STATUS.md.
#
# Expects (in the workspace):
#   .roadmap/roadmap.md   # produced by the `roadmap` agent: batches + items
#   .roadmap/state.json   # optional; seeded from roadmap.md when missing
# Writes:
#   .roadmap/state.json
#   .roadmap/STATUS.md
# Always exits 0; the next node (`route`) decides plan vs exit from state.json.
set -euo pipefail

root=".roadmap"
state="$root/state.json"
statusf="$root/STATUS.md"
roadmap="$root/roadmap.md"

if [ ! -d "$root" ]; then
  echo "roadmap-router: missing $root directory" >&2
  exit 0
fi

if [ ! -f "$roadmap" ]; then
  echo "roadmap-router: missing $roadmap (did the roadmap node run?)" >&2
  exit 0
fi

python3 - "$root" "$state" "$statusf" "$roadmap" <<'PY'
import json, os, re, sys

root, state_path, status_path, roadmap_path = sys.argv[1:5]

EMOJI = {"pending": "⬜", "in_progress": "🟡", "done": "✅", "blocked": "❌"}
ORDER = {"pending": 0, "in_progress": 1, "blocked": 2, "done": 3}


def load_state():
    if os.path.exists(state_path):
        try:
            with open(state_path) as f:
                return json.load(f)
        except (OSError, ValueError):
            pass
    return None


def parse_roadmap(path):
    """Parse batched markdown into items.

    Accepts lines like:
      ## batch-01 · Foundation
      - [ ] 001-config-loader — Load TOML config
      - [x] 002-wire-cli — Expose via CLI
    Batch headings are anything starting with '#'; the batch id is the first
    token of the heading, or the heading text when it has no separator.
    """
    items, batch = [], "batch-01"
    with open(path) as f:
        for line in f:
            line = line.rstrip("\n")
            h = re.match(r"^\s*#{1,6}\s+(.*\S)\s*$", line)
            if h:
                head = h.group(1).strip()
                batch = re.split(r"\s*[·:]\s*|\s+[–—]\s+", head, maxsplit=1)[0].strip() or batch
                continue
            m = re.match(r"^\s*[-*]\s*\[([ xX])\]\s*(.+?)\s*$", line)
            if not m:
                continue
            checked = m.group(1).lower() == "x"
            body = m.group(2).strip()
            item_id, title = body, body
            sep = re.split(r"\s+[—–-]\s+|\s*·\s*", body, maxsplit=1)
            if len(sep) == 2:
                item_id, title = sep[0].strip(), sep[1].strip()
            items.append({
                "batch": batch,
                "id": item_id,
                "title": title,
                "status": "done" if checked else "pending",
                "iteration": 0,
            })
    return items


state = load_state()
if state is None:
    state = {"items": parse_roadmap(roadmap_path), "current": None,
             "iteration": 0, "decision": "plan"}
    # If state was seeded from an already-completed roadmap, honor it.
else:
    # Merge the roadmap into existing state: keep statuses for known items,
    # add new ones as pending. Decomposition is stable; only status advances.
    by_id = {it["id"]: it for it in state.get("items", [])}
    for it in parse_roadmap(roadmap_path):
        if it["id"] in by_id:
            it["status"] = by_id[it["id"]]["status"]
            it["iteration"] = by_id[it["id"]].get("iteration", 0)
        by_id[it["id"]] = it
    state["items"] = list(by_id.values())

items = state.get("items", [])
current = state.get("current")

# Keep an in-progress current item; otherwise pick the first pending item.
cur = next((it for it in items if it["id"] == current), None)
if cur is not None and cur["status"] == "in_progress":
    cur["iteration"] = int(cur.get("iteration", 0)) + 1
    state["iteration"] = cur["iteration"]
    state["decision"] = "plan"
else:
    nxt = next((it for it in items if it["status"] == "pending"), None)
    if nxt is None:
        state["current"] = None
        state["iteration"] = 0
        state["decision"] = "exit"
    else:
        nxt["status"] = "in_progress"
        nxt["iteration"] = int(nxt.get("iteration", 0)) + 1
        state["current"] = nxt["id"]
        state["iteration"] = nxt["iteration"]
        state["decision"] = "plan"

with open(state_path, "w") as f:
    json.dump(state, f, indent=2)
    f.write("\n")

# Render the readable status: one line per item, batch-prefixed, emoji status.
lines = ["# Roadmap status", ""]
for it in items:
    e = EMOJI.get(it["status"], "⬜")
    lines.append(f"- {e} {it['batch']} · {it['id']} — {it['title']}")
lines.append("")
lines.append(f"Decision: {state.get('decision')} · current: {state.get('current')} · iteration: {state.get('iteration')}")
with open(status_path, "w") as f:
    f.write("\n".join(lines) + "\n")

# Publish the decision for edge conditions so routing is mechanical. The engine
# merges {stage}/context_updates.json into run context; SILKROAD_STAGE_DIR is
# set by the tool handler, so write there and never into the workspace. The
# next `route` node (a conditional, not an agent) reads this value.
stage_dir = os.environ.get("SILKROAD_STAGE_DIR") or root
with open(os.path.join(stage_dir, "context_updates.json"), "w") as f:
    json.dump({"roadmap_decision": state.get("decision", "plan"),
               "roadmap_current": state.get("current") or "",
               # Overwrite the per-item keys stages publish, so a finished
               # item's id never survives into the next item's context.
               "roadmap.item": state.get("current") or "",
               "plan_review.item": state.get("current") or "",
               "review.item": state.get("current") or "",
               "roadmap_iteration": state.get("iteration", 0)}, f)
    f.write("\n")

print(f"roadmap-router: decision={state.get('decision')} current={state.get('current')} iteration={state.get('iteration')}")
PY

exit 0
