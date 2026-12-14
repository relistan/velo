#!/usr/bin/env bash
# roadmap-verify.sh -- the main (unit) test tier for Velo, per TESTING.md.
# Used as the implement and review node `verify` command.
#
# TESTING.md makes `make test` the stable entry point for the unit tier
# (Go half + web half), so prefer it when a Makefile provides it. Otherwise run
# the two halves directly. Nothing slow runs here: no integration, interop, e2e,
# or perf tiers. The repository starts greenfield, so each half is skipped
# cleanly until it exists; once it does, a failing test fails this script.
set -euo pipefail

has_make_test() {
  [ -f Makefile ] || return 1
  grep -Eq '^test[[:space:]]*:' Makefile
}

# speed_gate_only reports whether a failed `make test` log shows only the
# per-test speed gate (testbudget's "test over ..." line) with no failing test,
# build failure, lint error, or missing test events. Host CPU load flips that
# gate without any code defect, so it is worth a bounded retry; anything else is
# a real failure and is never retried.
speed_gate_only() {
  grep -q '^test over ' "$1" || return 1
  if grep -Eq '^(failing tests:|build failed in |testbudget: no test events|--- FAIL|FAIL[[:space:]]|tier exceeded budget)' "$1"; then
    return 1
  fi
  return 0
}

if has_make_test; then
  log="$(mktemp)"
  trap 'rm -f "$log"' EXIT
  retries="${VERIFY_SPEED_RETRIES:-2}"
  n=0
  while :; do
    n=$((n + 1))
    echo "==> make test (attempt $n)"
    rc=0
    make test 2>&1 | tee "$log" || rc=$?
    [ "$rc" -eq 0 ] && exit 0
    if [ "$n" -le "$retries" ] && speed_gate_only "$log"; then
      echo "roadmap-verify: only the speed gate failed (host load: $(uptime | sed 's/.*load averages*: //')); retrying after a pause" >&2
      sleep 20
      continue
    fi
    exit "$rc"
  done
fi

ran=0

# Go half of the unit tier. Plain `go test ./...` is exactly that tier because
# slower Go tiers are behind build tags (TESTING.md section 2).
if [ -f go.mod ]; then
  echo "==> go test ./..."
  go test ./...
  ran=1
fi

# Web half of the unit tier: `vitest run` in web/ (TESTING.md section 2).
if [ -f web/package.json ]; then
  echo "==> web: npm test"
  ( cd web && npm test --silent )
  ran=1
fi

if [ "$ran" -eq 0 ]; then
  echo "roadmap-verify: no Makefile test target, go.mod, or web/package.json yet; nothing to verify" >&2
fi

exit 0
