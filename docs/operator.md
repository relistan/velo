# Operator Guide

Velo is a self-hosted webmail client for one to five people: one binary, one
TOML file (`velo.toml`), and one data directory (`data_dir`, typically
`/var/lib/velo` in container and service deployments). It keeps a local SQLite
cache and search index while your IMAP and SMTP servers remain the source of
truth.

This guide is split into focused sections:

- [Installation](operator/installation.md) — container (Docker/Podman) and
  native binary setup, systemd service unit, and `/healthz`
- [Configuration](operator/configuration.md) — `velo.toml` reference, `VELO_*`
  environment variables, custom user servers, split SMTP/relays, and server
  migrations
- [Reverse Proxy & TLS](operator/reverse-proxy.md) — nginx, Caddy,
  `trusted_proxies`, and built-in HTTPS / ACME
- [Operations](operator/operations.md) — data directory layout, online SQLite
  backups, restores, upgrades, graceful shutdown, and cache limits
- [Troubleshooting & Logs](operator/troubleshooting.md) — common startup/runtime
  issues and the structured `slog` JSON log reference

---

## Prerequisites

You need:

- An IMAP server and an SMTP submission server. Both must offer **TLS** or
  **STARTTLS** (TLS 1.2+); Velo never disables certificate verification and never
  transmits credentials in plaintext in production.
- An HTTPS hostname for users (for example `mail.example.com`).
- Either an HTTPS reverse proxy in front of Velo (recommended) or a certificate /
  ACME setup for Velo's built-in HTTPS.
- A writable `data_dir` for `velo.db`, per-user caches, and the image-proxy
  signing secret.

---

## Security & Architecture Overview

Understanding a few design invariants helps when deploying and operating Velo:

- **Credential vault ("database holds the lock, browser holds the key"):** Velo
  encrypts each session's mail password with AES-256-GCM using a random key
  stored only in the user's `HttpOnly` session cookie. A stolen `velo.db`
  without browser cookies yields no passwords, and a stolen cookie without
  `velo.db` yields no passwords.
- **Separate SMTP credentials ("database holds the lock, your mailbox holds the
  key"):** a user who sends with a different login than they read with can save
  a separate SMTP username and password in Settings, and every browser and
  fresh sign-in then gets them. The password is sealed with AES-256-GCM under a
  random per-user key, and the sealed blob is kept in `velo.db`. The key is never
  in `velo.db`: it is one small message ("Velo vault key (do not delete)") in an
  unsubscribed `Velo` folder in the user's own IMAP account, which Velo creates
  the first time the user saves a separate password and never puts in INBOX. A
  stolen `velo.db` yields no SMTP password without access to the user's mailbox.
  Things to know:
  - The separate SMTP username is not a secret and is stored unencrypted in
    `velo.db`, like the IMAP username.
  - If the `Velo` folder or its message is deleted, Velo cannot open the stored
    password. Sign-in still works and the user re-enters the sending password
    once in Settings, which makes a new key.
  - If the account cannot create the folder or store the message (a read-only
    account, a refused `CREATE` or `APPEND`, a server error), Velo keeps the
    separate credentials for that session only. Settings says "These apply to
    this browser only" and a `WARN` log line names the user hash and the failing
    stage, never the key or a password.
  - Values typed under **Advanced** at sign-in apply to that session only.
    Browsers that are already signed in pick up a Settings change at their next
    sign-in.
- **At-rest cache:** per-user `users/<user-hash>/cache.db` files and `uploads/`
  are **not encrypted** by Velo so full-text search (FTS5) stays fast in pure
  Go. If you require encryption at rest for cached message metadata and recent
  bodies, place `data_dir` on encrypted host storage.
- **Mail isolation & SSRF protection:** every message body renders in a
  script-less sandboxed iframe, and allowed remote images are fetched through
  Velo's `/api/img` proxy on ports 80/443 through a network guard that blocks
  loopback, private, link-local, and multicast addresses. When
  `custom_servers.allow = true`, keep `allow_private_networks = false` unless
  users are trusted and the network is controlled.
- **Rate limiting & `trusted_proxies`:** Velo enforces in-memory brute-force
  limits on sign-in (5 failures / 15 min per account+server, 20 failures / 15 min
  per client IP, 60 requests / 15 min per IP) and per-session API limits (50
  req/s, burst 100). Client IPs read `X-Forwarded-For` **only** from peers
  listed in `http.trusted_proxies`; an unlisted proxy collapses all visitors
  into one rate-limit bucket.
- **No background polling when signed out:** each signed-in user gets an
  in-memory worker that stops 10 minutes after the last request or open event
  stream. Nothing runs for signed-out users.
