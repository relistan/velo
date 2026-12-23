# Vélo

Vélo is a small, self-hosted webmail client for one to five people. A single Go
binary keeps a disposable local cache and full-text search index, serves a
Preact web app embedded in the binary, and talks to your existing IMAP and SMTP
servers.

Your mail server remains the source of truth: actions, folders, drafts, and
sent mail stay in sync with every other mail client you use.

![Velo inbox](docs/images/inbox.png)

![Reading a message in Velo](docs/images/message.png)

## Quickstart

### Container (recommended)

You need a copy of this repository, Docker (or Podman), and the IMAP and SMTP
hostnames for your mail provider:

```sh
make docker
cp velo.toml.example velo.toml
# Edit velo.toml: set imap.host, smtp.host, and public_url.
# Keep data_dir = "/var/lib/velo" to match the container volume mount.
mkdir -p data
sudo chown -R 65532:65532 data

docker run -d --name velo \
  --restart unless-stopped \
  --network host \
  -v "$PWD/velo.toml:/etc/velo/velo.toml:ro" \
  -v "$PWD/data:/var/lib/velo" \
  velo:latest

curl -fsS http://127.0.0.1:8080/healthz
```

Host networking on Linux lets the container reach a same-host reverse proxy on
`127.0.0.1` so `http.trusted_proxies = ["127.0.0.1"]` works out of the box. If
you publish a port mapping (`-p ...`) on Docker Desktop or Podman instead, see
[Installation](docs/operator/installation.md#alternative-port-mapping--p-or-docker-compose)
to list the forwarding peer IP in `http.trusted_proxies`.

### Build from source

Go 1.26 or newer and Node.js 24 or newer are required:

```sh
make build
cp velo.toml.example velo.toml
# Edit imap.host and smtp.host. Override data_dir and public_url for a local,
# unprivileged plain-HTTP trial:
VELO_DATA_DIR=./data VELO_PUBLIC_URL=http://127.0.0.1:8080 ./bin/velo -config velo.toml
```

Run `make test` for the offline unit tier, `make lint` for Go and web checks,
and `make test-integration` to test the built binary as a real process.

---

## Documentation

Browse the full [documentation index](docs/README.md) or jump straight to your
role:

### For users

- [User Guide](docs/user/README.md) — signing in, folders vs. Gmail labels,
  reading, composing, Undo Send, printing, privacy, and settings
- [Searching Mail](docs/user/search.md) — search operators, Advanced Search, and
  searching older uncached mail
- [Keyboard Shortcuts](docs/user/shortcuts.md) — shortcut table and selection
  tips

### For operators

- [Operator Guide](docs/operator.md) — prerequisites, security model, and links
  to all runbooks
- [Installation](docs/operator/installation.md) — container, native binary,
  systemd service, and `/healthz`
- [Configuration](docs/operator/configuration.md) — `velo.toml`, `VELO_*`
  overrides, custom servers, split SMTP/relays, and server migrations
- [Reverse Proxy & TLS](docs/operator/reverse-proxy.md) — nginx, Caddy,
  `trusted_proxies`, and built-in HTTPS / ACME
- [Operations](docs/operator/operations.md) — data layout, SQLite online
  backups, restores, upgrades, and graceful shutdown
- [Troubleshooting & Logs](docs/operator/troubleshooting.md) — common fixes and
  structured JSON log fields

### For contributors and reference

- [INTENT.md](INTENT.md) — product intent and guiding principles
- [SPEC.md](SPEC.md) — technical and protocol specification
- [TESTING.md](TESTING.md) — test tiers, determinism rules, and speed budgets
- [Traceability](docs/traceability.md) — capability-to-spec-to-test matrix
- [Interop containers](deploy/README.md) — Dovecot and SMTP test stack (`make test-interop`)
