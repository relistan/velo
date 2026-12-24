# Troubleshooting & Logs

## Output streams

Velo writes to **two separate streams**:

- **`stdout`:** prints the effective configuration once at startup as plain
  multi-line text, with secret fields masked.
- **`stderr`:** emits structured `slog` JSON log records at runtime.

If your log collector ingests both stdout and stderr into a JSON parser, route
stdout separately or ignore the single startup config block.

---

## Common issues

- **Config file cannot be read:** the default path is `./velo.toml`. Pass
  `-config /etc/velo/velo.toml` and verify the service user (`velo` or
  `65532`) can read it.
- **Startup fails with `unknown configuration key(s)` or `unknown environment
  override`:** Velo rejects typos in `velo.toml` and `VELO_*` variables. Compare
  with [Configuration](configuration.md) or
  [velo.toml.example](../../velo.toml.example).
- **Startup fails on `data_dir` permissions:** ensure `data_dir` exists and is
  owned by UID/GID `65532:65532` (for container bind mounts) or the `velo`
  service user (for native installs).
- **All users share one sign-in rate limit:** the reverse proxy's peer address
  is missing from `http.trusted_proxies`, so `X-Forwarded-For` is ignored and
  all clients share one IP bucket. Verify the actual peer address reaching Velo
  (especially when using container port mappings `-p` rather than `--network
  host`).
- **Browser shows a blank page while `/healthz` returns `200 ok`:** the binary
  was built without the embedded `web/dist` assets (API returns `503`). Run
  `make build` or `make docker` instead of a bare `go build`.
- **Live updates take a long time or stall:** check that your reverse proxy
  disables response buffering (`proxy_buffering off;` in nginx, `flush_interval
  -1` in Caddy) for `/api/events`.
- **A user reports sending failed:** match the `worker: send failed` log line in
  stderr by `user_hash` (or timestamp) and check `stage`, `reason`, `smtp_code`,
  and `enhanced_code`:
  - `reason=certificate`: SMTP server certificate failed verification; verify
    the hostname and system roots, or set `tls_trust.ca_file`.
  - `reason=no_starttls` or `protocol`: `smtp.port` and `smtp.security`
    disagree (`465` uses `"tls"`, `587` uses `"starttls"`).
  - `reason=auth_rejected`: IMAP or separate sending login/password was
    rejected by the relay.
  - `reason=sender_rejected`: the relay refuses the `From` address (for example
    Amazon SES requiring a verified sender in **Settings → Accounts → Sending
    address**).
  - `reason=identity_rejected`: Amazon SES refused at `DATA` because the sending
    login is not authorized for the `From` identity; check the sending address
    and the IAM policy's identity resources.

---

## Structured log reference

Every worker log line carries `user_hash` (a short non-reversible prefix of the
user key) and **never** logs raw email addresses, passwords, cookies, subjects,
or message bodies. HTTP request logs also omit query strings.

### Sync logs

- `worker: sync started` (`INFO`) — start of a sync pass (`folders`).
- `worker: sync folder progress` (`INFO`) — per-folder progress (`folder`,
  `cached`), throttled to at most once every 10 seconds per folder.
- `worker: sync completed` (`INFO`) — pass finished (`folders`, `messages`,
  `duration_ms`).
- `worker: sync folder failed` (`WARN`) — one folder failed (`folder`, `error`).
- `worker: body structure unparseable` (`WARN`) — unparseable MIME
  `BODYSTRUCTURE` (`folder`, `uid`); ingested with minimal structure and sync
  continues.
- `worker: sync failed` (`WARN`) — retryable whole-pass transport/server error;
  worker retries with exponential backoff up to 60 seconds.

### Send & action logs

- `worker: send submitted` (`INFO`) — SMTP server accepted the message
  (`user_hash`, `send_id`, `draft_key`, `host`, `port`, `recipients` count,
  `size_bytes`).
- `worker: send failed` (`WARN` for user/server causes; `ERROR` for internal or
  deployment causes `unknown`, `not_configured`, `credentials_unavailable`) —
  logged for every refused or failed send:

  | Field | Meaning |
  |---|---|
  | `user_hash` | Short non-reversible user identifier. |
  | `send_id` | Send ID (matches the `send` SSE event). |
  | `draft_key` | Compose draft key. |
  | `draft_uid` | IMAP UID of the draft copy kept in Drafts. |
  | `outcome` | `failed` (browser notified) or `dropped` (worker stopped before notifying). |
  | `stage` | SMTP stage: `credentials`, `dial`, `tls`, `greeting`, `starttls`, `ehlo`, `auth`, `mail_from`, `rcpt_to`, `data`, or `submit`. |
  | `host`, `port`, `security` | Outgoing server dialed and security mode (`tls`, `starttls`, or `none`). |
  | `reason` | Classified cause: `auth_rejected`, `auth_unavailable`, `credentials_unavailable`, `no_starttls`, `certificate`, `tls_handshake`, `blocked_by_policy`, `unreachable`, `timeout`, `recipient_rejected`, `sender_rejected`, `policy_denied`, `message_rejected`, `identity_rejected`, `too_large`, `protocol`, `server_error`, `canceled`, `not_configured`, or `unknown`. |
  | `code` | Closed toast error code sent to the browser (`smtp_auth`, `smtp_unreachable`, `smtp_tls`, `smtp_timeout`, `recipient_rejected`, `sender_rejected`, `message_rejected`, `identity_rejected`, `too_large`, or `mail_server_error`). |
  | `smtp_code`, `enhanced_code` | Server reply codes when available (e.g. `535` and `5.7.8`). |
  | `error` | Structural error chain without raw server text. |
  | `detail` | Sanitized server/network text (credentials, addresses, and base64-like runs redacted; omitted on `MAIL FROM` / `RCPT TO` refusals so addresses never leak). |
  | `size_bytes`, `limit_bytes` | Message size and server `SIZE` limit when `reason=too_large`. |

- `worker: send finished after the worker stopped` (`WARN`) — message was
  accepted by SMTP after the worker had stopped (`outcome=submitted`); check Sent
  and Drafts.
- `worker: action failed`, `worker: undo failed`, `worker: draft discard failed`
  (`WARN`) — underlying `error` behind an `action_failed` event.
- `signin: record smtp endpoint failed` (`WARN`) — sign-in could not persist the
  user's custom SMTP endpoint; a restarted worker will fall back to `[smtp]`
  until the next sign-in.
