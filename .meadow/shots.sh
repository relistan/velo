#!/usr/bin/env bash
# shots.sh -- render the real app on fake data in Chromium and write PNGs to
# .meadow/shots/ (git-ignored): inbox at five widths, selection, message,
# compose and reply, in light and dark, plus ref-*.png of the Meadow mockups.
# The harness files are copied into web/ for the run and always removed.
set -euo pipefail
cd "$(dirname "$0")/.."

port="${SHOTS_PORT:-5217}"
vitelog=$(mktemp)
out=".meadow/shots"
server=""

cleanup() {
  [ -n "$server" ] && kill "$server" 2>/dev/null || true
  rm -f web/preview.html web/src/preview.tsx web/vite.preview.config.ts "$vitelog"
}
trap cleanup EXIT

[ -d web/node_modules ] || { echo "shots: web/node_modules missing (run npm ci in web/)" >&2; exit 1; }
[ -d e2e/node_modules/playwright ] || { echo "shots: e2e/node_modules/playwright missing (run npm ci in e2e/)" >&2; exit 1; }

cp .meadow/preview/preview.html web/preview.html
cp .meadow/preview/preview.tsx web/src/preview.tsx
cp .meadow/preview/vite.config.ts web/vite.preview.config.ts

( cd web && exec npx vite --config vite.preview.config.ts --host 127.0.0.1 --port "$port" --strictPort >"$vitelog" 2>&1 ) &
server=$!

for _ in $(seq 1 60); do
  curl -fsS "http://127.0.0.1:$port/preview.html" >/dev/null 2>&1 && break
  sleep 0.5
done
curl -fsS "http://127.0.0.1:$port/preview.html" >/dev/null 2>&1 || { echo "shots: preview server did not start; see $vitelog" >&2; exit 1; }

timeout 240 node .meadow/shots.mjs "http://127.0.0.1:$port" "$out"
echo "shots: wrote $out/"
