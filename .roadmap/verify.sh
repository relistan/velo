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

if has_make_test; then
  echo "==> make test"
  make test
  exit $?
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
