#!/usr/bin/env bash
# commit.sh -- commit the current backlog phase after review passed (a tool node).
#
# Stages everything not ignored (run state is git-ignored), refuses to commit the
# screenshot harness if it was left behind, and commits with the phase's title as
# the subject and its `why` plus the bead ids as the body. No trailers and no tool
# attribution. Marks the phase done so the router advances, and closes the
# phase's beads (best effort: a bd failure never fails the commit). Safe to run
# when there is nothing to commit.
set -euo pipefail
cd "$(dirname "$0")/.."

state=".backlog/state.json"
[ -f "$state" ] || { echo "backlog-commit: missing $state" >&2; exit 1; }

read_field() { python3 -c 'import json,sys;s=json.load(open(sys.argv[1]));c=s.get("current");v=next((it.get(sys.argv[2],"") for it in s["items"] if it["id"]==c),"");print(" ".join(v) if isinstance(v,list) else v)' "$state" "$1"; }
id=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1])).get("current") or "")' "$state")
title=$(read_field title)
why=$(read_field why)
beads=$(read_field beads)
# With no current step, an explicit title (final fixes) is committed instead.
if [ -z "$id" ]; then
  [ -n "${1:-}" ] || { echo "backlog-commit: no current step and no title; nothing to commit"; exit 0; }
  title="$1"
  why="${2:-}"
  beads=""
fi

for f in web/preview.html web/src/preview.tsx web/vite.preview.config.ts; do
  [ -e "$f" ] && { echo "backlog-commit: stray $f; remove it" >&2; exit 1; }
done

# Stage the product and docs, never the unrelated pre-existing local edits.
git add -A -- web internal cmd docs agent test e2e tools go.mod go.sum .backlog
if git diff --cached --quiet; then
  echo "backlog-commit: no changes to commit for $id"
else
  body="$why"
  [ -n "$beads" ] && body="$body

Beads: $beads"
  if [ -n "$body" ]; then
    git commit --no-verify -q -m "$title" -m "$body"
  else
    git commit --no-verify -q -m "$title"
  fi
  echo "backlog-commit: committed $title"
fi

if [ -n "$beads" ] && command -v bd >/dev/null 2>&1; then
  sha=$(git rev-parse --short HEAD)
  for b in $beads; do
    bd close "$b" --reason "Fixed in $sha (backlog pipeline, $id)" >/dev/null 2>&1 \
      && echo "backlog-commit: closed $b" \
      || echo "backlog-commit: could not close $b (ignored)"
  done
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
