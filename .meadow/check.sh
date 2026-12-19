#!/usr/bin/env bash
# check.sh -- the Meadow verification gate (the implement/review `verify`
# command): typecheck, lint, the web unit tier, the production build, and repo
# hygiene. Prints one line per section, and the failing section's tail on
# failure. Slow tiers (e2e) are not run here.
set -uo pipefail
cd "$(dirname "$0")/.."

log=$(mktemp)
trap 'rm -f "$log"' EXIT
fail=0

# run NAME DIR COMMAND... : run COMMAND in DIR, remember a failure.
run() {
  local name="$1" dir="$2"
  shift 2
  if ( cd "$dir" && "$@" ) >"$log" 2>&1; then
    echo "ok   $name"
  else
    echo "FAIL $name"
    tail -60 "$log"
    fail=1
  fi
}

run typecheck web timeout 300 npx tsc --noEmit -p .
run eslint    web timeout 300 npx eslint src
run vitest    web timeout 600 npx vitest run
run build     web sh -c 'timeout 300 npx vite build && touch dist/.gitkeep'

# Hygiene --------------------------------------------------------------------
for f in web/preview.html web/src/preview.tsx web/vite.preview.config.ts; do
  if [ -e "$f" ]; then
    echo "FAIL hygiene: stray screenshot-harness file $f (remove it)"
    fail=1
  fi
done

# Every changed or new text file ends with a newline.
list=$(mktemp)
git ls-files -m -o --exclude-standard -- web docs agent .meadow >"$list"
missing=""
while IFS= read -r f; do
  [ -f "$f" ] || continue
  grep -Iq . "$f" 2>/dev/null || continue
  [ -n "$(tail -c1 "$f")" ] && missing="$missing $f"
done <"$list"
rm -f "$list"
if [ -n "$missing" ]; then
  echo "FAIL hygiene: files without a trailing newline:$missing"
  fail=1
else
  echo "ok   trailing newlines"
fi

# Nothing outside the product paths changed (no stray files at the repo root).
stray=$(git status --porcelain | awk '{print $2}' | grep -Ev '^(web|docs|agent|\.meadow|\.gitignore)(/|$)' || true)
if [ -n "$stray" ]; then
  echo "FAIL hygiene: changes outside web/ docs/ agent/ .meadow/: $stray"
  fail=1
else
  echo "ok   no stray paths"
fi

exit "$fail"
