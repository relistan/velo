#!/usr/bin/env bash
# check.sh -- the backlog verification gate (the implement `verify` command):
# Go format (changed files), vet and the unit tier; web typecheck, lint, unit tier and
# build; for a phase marked `integration: true`, the Go integration tier; and
# repo hygiene. Prints one line per section, and the failing section's tail on
# failure.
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

# gofmt_clean fails (and lists the files) when a Go file this run changed or added
# is not gofmt-clean. Files the run did not touch are not judged: a couple of
# existing files were already unformatted when the pipeline was written.
gofmt_clean() {
  local files out
  files=$(git ls-files -m -o --exclude-standard -- '*.go' | while IFS= read -r f; do [ -f "$f" ] && echo "$f"; done)
  [ -z "$files" ] && return 0
  # shellcheck disable=SC2086
  out=$(gofmt -l $files 2>&1)
  [ -z "$out" ] || { echo "$out"; return 1; }
}

want_integration=$(python3 - <<'PY' 2>/dev/null
import json
try:
    s = json.load(open(".backlog/state.json"))
    print("yes" if any(it["id"] == s.get("current") and it.get("integration") for it in s["items"]) else "no")
except Exception:
    print("no")
PY
)

# Go ---------------------------------------------------------------------------
run gofmt     . gofmt_clean
run go-vet    . timeout 300 go vet ./...
# The unit tier through the budget checker (whole tier < 60s, each test < 1s).
run go-unit   . timeout 600 make test-go
if [ "$want_integration" = "yes" ]; then
  run go-integration . timeout 900 make test-integration
fi

# Web --------------------------------------------------------------------------
run typecheck web timeout 300 npx tsc --noEmit -p .
run eslint    web timeout 300 npx eslint src
run vitest    web timeout 600 npx vitest run
run build     web sh -c 'timeout 300 npx vite build && touch dist/.gitkeep'

# Hygiene ----------------------------------------------------------------------
for f in web/preview.html web/src/preview.tsx web/vite.preview.config.ts; do
  if [ -e "$f" ]; then
    echo "FAIL hygiene: stray screenshot-harness file $f (remove it)"
    fail=1
  fi
done

# Every changed or new text file ends with a newline.
list=$(mktemp)
git ls-files -m -o --exclude-standard -- web internal cmd docs agent test e2e tools .backlog >"$list"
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
# .meadow, .gitignore and .beads are tolerated: earlier local edits live there.
stray=$(git status --porcelain | awk '{print $2}' \
  | grep -Ev '^(web|internal|cmd|docs|agent|test|testdata|e2e|tools|deploy|\.backlog|\.meadow|\.beads|\.gitignore|go\.mod|go\.sum)(/|$)' || true)
if [ -n "$stray" ]; then
  echo "FAIL hygiene: changes outside the product paths: $stray"
  fail=1
else
  echo "ok   no stray paths"
fi

exit "$fail"
