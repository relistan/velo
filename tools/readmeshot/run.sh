#!/usr/bin/env bash
# Regenerates docs/images/inbox.png and message.png from invented example mail, so the README
# screenshot never shows a real mailbox. It needs the deploy/ containers and
# harness certs and accounts that `make e2e` mints:
#
#   go run ./tools/interopcerts deploy/.certs
#   go run ./tools/interopaccts deploy/.accounts
#   docker compose -f deploy/docker-compose.yml up -d --wait
#   tools/readmeshot/run.sh
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$root"

outdir="${1:-docs/images}"
port=18080
work="$(mktemp -d)"
pids=()

cleanup() {
	for pid in "${pids[@]}"; do kill "$pid" 2>/dev/null || true; done
	rm -rf "$work"
}
trap cleanup EXIT

username="$(grep -v '^#' deploy/.accounts/accounts.txt | head -n 1)"

(cd web && npm ci >/dev/null && npx vite build >/dev/null)
mkdir -p web/dist && : > web/dist/.gitkeep
go build -o "$work/velo" ./cmd/velo
go build -o "$work/readmeshot" ./tools/readmeshot

# The relay lets `localhost` (::1 first) reach the IPv4-only containers.
node e2e/relay.mjs >/dev/null 2>&1 &
pids+=("$!")
sleep 1

"$work/readmeshot" -ca deploy/.certs/ca.pem -username "$username"

cat >"$work/velo.toml" <<TOML
listen = "127.0.0.1:$port"
data_dir = "$work/data"
public_url = "http://127.0.0.1:$port"

[imap]
host = "localhost"
port = 1993
security = "tls"

[smtp]
host = "localhost"
port = 2587
security = "starttls"
auth = true

[tls_trust]
ca_file = "$root/deploy/.certs/ca.pem"

[custom_servers]
allow = true
allowed_hosts = ["localhost"]
allowed_ports = [1993, 2587]
allow_private_networks = true
TOML
mkdir -p "$work/data"

"$work/velo" -config "$work/velo.toml" >"$work/velo.log" 2>&1 &
pids+=("$!")
until curl -fsS "http://127.0.0.1:$port/healthz" >/dev/null 2>&1; do sleep 0.2; done

mkdir -p "$outdir"
node tools/readmeshot/shoot.mjs "http://127.0.0.1:$port" "$username" canary-password "$outdir/inbox.png" "$outdir/message.png"
echo "wrote $outdir/inbox.png and $outdir/message.png"
