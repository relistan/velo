#!/usr/bin/env bash
# roadmap-commit.sh -- commit a work item only after review passed and the Go
# suite was green (the review node's verify ran before this node).
#
# Reads .roadmap/state.json for the current item, commits all changes with a
# message of "<id>: <title>", then marks that item done so the router advances
# to the next one. Safe to run when there is nothing to commit.
set -euo pipefail

root=".roadmap"
state="$root/state.json"

if [ ! -f "$state" ]; then
  echo "roadmap-commit: missing $state" >&2
  exit 1
fi

id=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1])).get("current") or "")' "$state")
title=$(python3 -c '
import json,sys
s=json.load(open(sys.argv[1]))
cur=s.get("current")
for it in s.get("items",[]):
    if it.get("id")==cur:
        print(it.get("title","")); break
' "$state")

if [ -z "$id" ]; then
  echo "roadmap-commit: no current item; nothing to commit" >&2
  exit 0
fi

# Stage tracked and untracked work. `git add -A` skips ignored paths on its
# own; never name run state with an explicit pathspec, because `git add` errors
# when a pathspec names an ignored file. The roadmap's state.json, STATUS.md,
# and items/ (and .silkroad/runs/) belong in .gitignore, not here.
git add -A
if git diff --cached --quiet; then
  echo "roadmap-commit: no changes to commit for $id"
else
  msg="$id: ${title:-work item}"
  git commit --no-verify -q -m "$msg"
  echo "roadmap-commit: committed $msg"
fi

# Mark the item done so the router moves to the next pending item.
python3 - "$state" <<'PY'
import json, sys
path = sys.argv[1]
s = json.load(open(path))
cur = s.get("current")
for it in s.get("items", []):
    if it.get("id") == cur:
        it["status"] = "done"
        break
json.dump(s, open(path, "w"), indent=2)
open(path, "a").write("\n")
PY

exit 0
