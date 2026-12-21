# Velo Documentation

Documentation is organized by audience.

## For users

- [User Guide](user/README.md) — signing in, how Velo compares to Gmail, reading
  and managing mail, remote images and privacy, printing, composing, Drafts,
  Undo Send, and Settings
- [Searching Mail](user/search.md) — query syntax, Advanced Search form, and
  transparent IMAP fallback for older mail
- [Keyboard Shortcuts](user/shortcuts.md) — navigation, actions, two-key `g`/`*`
  sequences, and Shift-click selection

## For operators

- [Operator Guide](operator.md) — prerequisites and security/architecture model
- [Installation](operator/installation.md) — Docker/Podman container, native
  binary, systemd unit, and `/healthz`
- [Configuration](operator/configuration.md) — `velo.toml` keys, `VELO_*`
  environment variables, custom servers, split SMTP/SES relays, and
  `[[user_migration]]`
- [Reverse Proxy & TLS](operator/reverse-proxy.md) — nginx, Caddy,
  `trusted_proxies`, SSE streaming, and built-in HTTPS / ACME
- [Operations](operator/operations.md) — `data_dir` layout, online SQLite
  backups, restores, upgrades, and graceful shutdown
- [Troubleshooting & Logs](operator/troubleshooting.md) — diagnostics and the
  `slog` JSON log reference

## For developers and contributors

- [Project Intent](../INTENT.md) — why Velo exists and its non-goals
- [Technical Specification](../SPEC.md) — architecture, database schema,
  protocols, HTTP API, and UI design
- [Testing Rules](../TESTING.md) — test tiers (`unit`, `integration`, `interop`,
  `e2e`, `perf`), budgets, and determinism rules
- [Traceability Matrix](traceability.md) — intent capabilities mapped to spec
  sections and test names
- [Interop Test Containers](../deploy/README.md) — Dovecot & SMTP sink setup for
  `make test-interop` and `make e2e`
- [Design Mockups](design/meadow/) — static Meadow UI reference mockups
- [Agent Instructions](../AGENTS.md) and [Pipeline Docs](../PIPELINE.md) —
  contributor workflow and automated pipeline notes
