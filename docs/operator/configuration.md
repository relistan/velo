# Configuration

Velo reads one TOML file (`-config`, default `./velo.toml`) and applies
`VELO_*` environment overrides before normalizing ports and validating.

- **Unknown keys are fatal:** a misspelled key in `velo.toml` or an unsupported
  `VELO_*` environment variable stops startup with an explicit error instead of
  being silently ignored.
- **No insecure fallback:** Velo never disables TLS certificate verification.
  Plaintext mail (`security = "none"`) is rejected except on loopback hosts when
  `VELO_DEV=1` is set for local development.
- **Startup dump:** at startup, Velo prints the effective configuration once to
  stdout as plain text with secret fields masked.

---

## Minimal vs. production examples

Only `imap.host` and `smtp.host` are required:

```toml
[imap]
host = "imap.example.com"

[smtp]
host = "smtp.example.com"
```

For a production deployment behind a same-host HTTPS proxy, set at least:

```toml
listen     = "127.0.0.1:8080"
public_url = "https://mail.example.com"
data_dir   = "/var/lib/velo"

[http]
trusted_proxies = ["127.0.0.1"]

[imap]
host = "imap.example.com"

[smtp]
host = "smtp.example.com"
```

See [velo.toml.example](../../velo.toml.example) for a full commented starter
file.

---

## Settings reference

| Setting | Default | Meaning |
|---|---|---|
| `listen` | `"127.0.0.1:8080"` | Plain-HTTP listener (`host:port`; port `0` picks a free port). |
| `public_url` | `"http://" + listen` | Browser-facing origin (`http` or `https`, no query/fragment). Controls cookie `Secure`, `Origin` CSRF checks, and HSTS. **Must be HTTPS in production.** |
| `data_dir` | `"./data"` | Directory holding `velo.db` and disposable `users/` caches. |
| `tls.acme_domain` | `""` | Enable built-in ACME HTTPS for this single domain (mutually exclusive with `tls.cert`/`tls.key`). |
| `tls.cert`, `tls.key` | `""` | Built-in HTTPS certificate and private key paths (set both). |
| `http.trusted_proxies` | `[]` | IPs or CIDRs allowed to set `X-Forwarded-For`. |
| `imap.host` | *(required)* | Default IMAP hostname. |
| `imap.port` | `993` (`tls`), `143` (`starttls`) | Default IMAP port (`1–65535`). |
| `imap.security` | `"tls"` | `"tls"` (implicit TLS) or `"starttls"`. |
| `smtp.host` | *(required)* | Default SMTP submission hostname. |
| `smtp.port` | `465` (`tls`), `587` (`starttls`) | Default SMTP port (`1–65535`). |
| `smtp.security` | `"starttls"` | `"tls"` (implicit TLS) or `"starttls"`. |
| `smtp.auth` | `true` | Authenticate SMTP with user credentials; set `false` only for a trusted internal relay. |
| `smtp.saves_sent` | `"auto"` | `"auto"`, `"true"`/`true`, or `"false"`/`false`: whether Velo appends sent messages to Sent (`"auto"` skips append when the server advertises Gmail's `X-GM-EXT-1`). |
| `custom_servers.allow` | `false` | Allow users to enter custom IMAP/SMTP servers under **Advanced** at sign-in. |
| `custom_servers.allowed_hosts` | `[]` | Glob allowlist (e.g. `["*.example.com"]`); empty allows any public host when `allow = true`. |
| `custom_servers.allowed_ports` | `[143, 993, 465, 587]` | Ports permitted for custom mail servers. |
| `custom_servers.allow_private_networks` | `false` | Keep `false` unless all users are trusted and the host network is controlled (prevents SSRF into internal networks). |
| `limits.attachment_mb` | `25` | Total per-message attachment/upload size cap (MiB, must be > 0). |
| `limits.draft_autosave_mb` | `1` | Above this size (MiB), background draft autosaves skip attachments until close, minimize, or send. |
| `limits.session_days` | `30` | "Stay signed in" session lifetime in days (sliding, refreshed at most once every 24 hours). |
| `limits.session_idle_hours` | `12` | Browser-session cookie idle lifetime in hours (sliding). |
| `limits.cache_idle_days` | `30` | Delete a user's `cache.db` after this many unused days. |
| `limits.body_days` | `90` | Message bodies older than this many days are not prefetched or stored, and ones that age past it are removed at the next sync. They still open, straight from the mail server. |
| `limits.body_disk_mb` | `512` | Per-user cap (MiB) on cached bodies and raw `.eml` messages, as stored (compressed); oldest bodies are evicted first while headers and threads remain. `cache.db` also holds headers and the search index, so the file is larger than this. |
| `limits.image_redirect_hops` | `2` | Extra same-scheme redirect hops the guarded image proxy may follow; `0` refuses redirects. |
| `tls_trust.ca_file` | `""` | Path to an extra PEM CA bundle trusted alongside system roots for IMAP/SMTP servers. |
| `[[user_migration]]` | none | Array of `{ from = "old:port", to = "new:port" }` pairs to carry user settings across an IMAP server move. |

---

## Environment variable overrides

Every setting except `[[user_migration]]` can be overridden with a `VELO_*`
environment variable. The file and environment are merged before validation;
**environment variables win**.

| TOML setting | Environment variable |
|---|---|
| `listen` | `VELO_LISTEN` |
| `public_url` | `VELO_PUBLIC_URL` |
| `data_dir` | `VELO_DATA_DIR` |
| `tls.acme_domain` | `VELO_TLS_ACME_DOMAIN` |
| `tls.cert` | `VELO_TLS_CERT` |
| `tls.key` | `VELO_TLS_KEY` |
| `http.trusted_proxies` | `VELO_HTTP_TRUSTED_PROXIES` |
| `imap.host` | `VELO_IMAP_HOST` |
| `imap.port` | `VELO_IMAP_PORT` |
| `imap.security` | `VELO_IMAP_SECURITY` |
| `smtp.host` | `VELO_SMTP_HOST` |
| `smtp.port` | `VELO_SMTP_PORT` |
| `smtp.security` | `VELO_SMTP_SECURITY` |
| `smtp.auth` | `VELO_SMTP_AUTH` |
| `smtp.saves_sent` | `VELO_SMTP_SAVES_SENT` |
| `custom_servers.allow` | `VELO_CUSTOM_SERVERS_ALLOW` |
| `custom_servers.allowed_hosts` | `VELO_CUSTOM_SERVERS_ALLOWED_HOSTS` |
| `custom_servers.allowed_ports` | `VELO_CUSTOM_SERVERS_ALLOWED_PORTS` |
| `custom_servers.allow_private_networks` | `VELO_CUSTOM_SERVERS_ALLOW_PRIVATE_NETWORKS` |
| `limits.attachment_mb` | `VELO_LIMITS_ATTACHMENT_MB` |
| `limits.draft_autosave_mb` | `VELO_LIMITS_DRAFT_AUTOSAVE_MB` |
| `limits.session_days` | `VELO_LIMITS_SESSION_DAYS` |
| `limits.session_idle_hours` | `VELO_LIMITS_SESSION_IDLE_HOURS` |
| `limits.cache_idle_days` | `VELO_LIMITS_CACHE_IDLE_DAYS` |
| `limits.body_days` | `VELO_LIMITS_BODY_DAYS` |
| `limits.body_disk_mb` | `VELO_LIMITS_BODY_DISK_MB` |
| `limits.image_redirect_hops` | `VELO_LIMITS_IMAGE_REDIRECT_HOPS` |
| `tls_trust.ca_file` | `VELO_TLS_TRUST_CA_FILE` |

- List values (`trusted_proxies`, `allowed_hosts`, `allowed_ports`) use
  comma-separated values with no empty elements and replace the list from TOML.
- Booleans accept `true` / `false` (and `1` / `0`).
- `VELO_DEV=1` is reserved for local development: it permits `security = "none"`
  on loopback addresses only and enables dev protocol tracing. Never set
  `VELO_DEV=1` in production.

---

## Common operator scenarios

### Allowing custom user mail servers

To let users on one instance connect to different mail providers:

```toml
[custom_servers]
allow                  = true
allowed_hosts          = ["*.example.org", "imap.fastmail.com", "smtp.fastmail.com"]
allowed_ports          = [143, 993, 465, 587]
allow_private_networks = false
```

When `allow = true`:
- The sign-in page shows an **Advanced** section with RFC 6186 SRV discovery.
- Leave `allowed_hosts = []` if users may connect to any public mail server.
- Keep `allow_private_networks = false` on shared or internet-facing instances
  so Velo's network guard blocks loopback, RFC 1918, link-local, and multicast
  targets after DNS resolution.

### Split SMTP logins and relays (e.g., Amazon SES)

Velo does **not** put per-user SMTP usernames, passwords, or sender addresses in
`velo.toml` — those belong to each user, so accounts stay isolated. The separate
password is sealed under a key kept in the user's own mailbox (see **Security &
Architecture Overview** in the operator guide):

- Point `[smtp]` at your submission relay (for example
  `email-smtp.us-east-1.amazonaws.com`, port `587`, `security = "starttls"`).
- Users with a separate SMTP login or a relay that requires a verified `From`
  address (such as Amazon SES with an IAM SMTP credential) sign in with their
  IMAP credentials and set **Separate sending username**, **Separate sending
  password**, and **Sending address** in **Settings → Accounts**.
- For a trusted internal relay on a controlled network that does not use `AUTH`,
  set `smtp.auth = false`.

### Migrating users to a new mail server (`[[user_migration]]`)

Velo keys each user in `velo.db` by `(imap.host, imap.port, username)`. If you
retire an old IMAP hostname or change its port, add a `[[user_migration]]`
entry so returning users keep their Velo settings, sending address, and trusted
image-sender allowlist without orphan caches:

```toml
[[user_migration]]
from = "imap.old.example.com:993"
to   = "imap.example.com:993"
```

When a user signs in against `to` (or whose old key matches `from`), Velo
adopts their settings from the `from` record and removes the old cache directory.
Username changes are treated as distinct mailboxes and are not migrated.

### Custom Certificate Authorities

If your internal IMAP or SMTP server uses a private CA, point `tls_trust.ca_file`
at a PEM bundle on disk:

```toml
[tls_trust]
ca_file = "/etc/velo/mail-ca.pem"
```

Velo loads both the system root pool and `ca_file`.
