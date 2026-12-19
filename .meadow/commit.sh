#!/usr/bin/env bash
# commit.sh -- commit the current Meadow step after review passed (a tool node).
#
# Stages only the product paths (never run state, never the screenshot harness)
# and commits with the step's own title as the subject and its `why` line as the
# body. Commit messages carry no trailers and no tool attribution. Marks the step
# done so the router advances. Safe to run when there is nothing to commit.
set -euo pipefail
cd "$(dirname "$0")/.."

state=".meadow/state.json"
[ -f "$state" ] || { echo "meadow-commit: missing $state" >&2; exit 1; }

read_field() { python3 -c 'import json,sys;s=json.load(open(sys.argv[1]));c=s.get("current");print(next((it.get(sys.argv[2],"") for it in s["items"] if it["id"]==c),""))' "$state" "$1"; }
id=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1])).get("current") or "")' "$state")
title=$(read_field title)
why=$(read_field why)
# With no current step, an explicit title (final fixes) is committed instead.
if [ -z "$id" ]; then
  [ -n "${1:-}" ] || { echo "meadow-commit: no current step and no title; nothing to commit"; exit 0; }
  title="$1"
  why="${2:-}"
fi

# The screenshot harness is temporary; refuse to commit it if it was left behind.
for f in web/preview.html web/src/preview.tsx web/vite.preview.config.ts; do
  [ -e "$f" ] && { echo "meadow-commit: stray $f; remove it" >&2; exit 1; }
done

git add -A -- web docs agent .meadow
if git diff --cached --quiet; then
  echo "meadow-commit: no changes to commit for $id"
else
  if [ -n "$why" ]; then
    git commit --no-verify -q -m "$title" -m "$why"
  else
    git commit --no-verify -q -m "$title"
  fi
  echo "meadow-commit: committed $title"
fi

python3 - "$state" <<'PY'
import json, sys
p = sys.argv[1]
s = json.load(open(p))
for it in s["items"]:
    if it["id"] == s.get("current"):
        it["status"] = "done"
json.dump(s, open(p, "w"), indent=2)
open(p, "a").write("\n")
PY
exit 0
