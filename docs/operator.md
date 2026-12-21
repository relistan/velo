# Operator guide

Velo is one program with one TOML file and one data directory. This guide gets
that program running for your users in under half an hour, then covers the
parts you will need later: a reverse proxy, backups, upgrades and the container
path. The authoritative configuration surface is SPEC §4; behavior is defined by
SPEC §17.

## Before you start

You need:

- An IMAP server and an SMTP submission server. Both must offer TLS or STARTTLS;
  Velo never disables certificate verification.
- An HTTPS host name for the browser, such as `mail.example.com`.
- A reverse proxy that terminates TLS (the recommended path), or a certificate
  for Velo's built-in HTTPS.
- A writable directory for Velo's data. Velo creates `velo.db`, the image-proxy
  secret and per-user caches there on first start.

The design target is one to five users on one instance.

## 1. Configure Velo

Copy the example and edit it:

```sh
cp velo.toml.example velo.toml
```

The two required values are `imap.host` and `smtp.host`. A minimal config that
uses every other default is also valid:

```toml
[imap]
host = "imap.example.com"

[smtp]
host = "smtp.example.com"
```

For a real deployment, set at least:

```toml
listen     = "127.0.0.1:8080"
public_url = "https://mail.example.com"
data_dir   = "/var/lib/velo"

[http]
trusted_proxies = ["127.0.0.1"]
```

`public_url` is the address users type. It controls the cookie `Secure` flag,
the Origin check on state-changing requests and HSTS. It must be HTTPS in
production. `listen` is the plain-HTTP address the proxy reaches. Keeping it on
loopback or a private interface means nobody reaches Velo except through the
proxy.

### Required and optional settings

| Setting | Default | Meaning |
|---|---|---|
| `imap.host` | required | Default IMAP server. |
| `smtp.host` | required | Default SMTP submission server. |
| `listen` | `127.0.0.1:8080` | Plain-HTTP listener. |
| `public_url` | `http://` + `listen` | Browser-facing origin; use HTTPS in production. |
| `data_dir` | `./data` | `velo.db` and per-user caches. |
| `imap.port` | 993 for TLS, 143 for STARTTLS | IMAP port. |
| `imap.security` | `tls` | `tls` or `starttls`. |
| `smtp.port` | 465 for TLS, 587 for STARTTLS | SMTP port. |
| `smtp.security` | `starttls` | `tls` or `starttls`. |
| `smtp.auth` | `true` | Set false only for a trusted internal relay. |
| `smtp.saves_sent` | `auto` | `auto`, `true` or `false`; whether Velo files sent mail. |
| `http.trusted_proxies` | empty | IPs or CIDRs allowed to set `X-Forwarded-For`. |
| `tls.acme_domain` | empty | Built-in HTTPS certificate for this one domain. |
| `tls.cert`, `tls.key` | empty | Built-in HTTPS certificate pair; set both. |
| `custom_servers.allow` | `false` | Whether users may enter their own mail servers. |
| `custom_servers.allowed_hosts` | empty | If non-empty, custom hosts must match one of these globs. |
| `custom_servers.allowed_ports` | `[143, 993, 465, 587]` | Ports allowed for custom mail servers. |
| `custom_servers.allow_private_networks` | `false` | Keep false unless users are trusted and the network is controlled. |
| `limits.attachment_mb` | `25` | Per-message attachment limit. |
| `limits.draft_autosave_mb` | `1` | Autosave skips attachments above this size. |
| `limits.session_days` | `30` | "Stay signed in" lifetime, sliding. |
| `limits.session_idle_hours` | `12` | Browser-session lifetime, sliding. |
| `limits.cache_idle_days` | `30` | A user's cache is swept after this long unused. |
| `limits.body_days` | `90` | Bodies fetched for search within this window. |
| `limits.body_disk_mb` | `512` | Cap on cached bodies and raw messages. |
| `tls_trust.ca_file` | empty | Extra CA bundle for your mail servers. |
| `[[user_migration]]` | none | `from` and `to` `host:port` pairs adopted across a server move. |

SMTP sign-in credentials are not operator settings. By default Velo
authenticates to SMTP with the user's IMAP username and password. A user whose
mail server sends from a different login (a split account) can set a separate
sending username, password or both under Advanced at sign-in, or later in
Settings (saving there replaces both values, so a blank field goes back to the
sign-in value). Values typed under Advanced at sign-in apply to that session
only. Values saved in Settings are kept for the user, so every browser and every
fresh sign-in gets them, and there is nothing to put in `velo.toml`, the
environment or the startup configuration dump.

For those stored credentials the database holds the lock and the user's mailbox
holds the key. The separate SMTP password is sealed with AES-256-GCM under a
random per-user key, and the sealed blob is kept in `velo.db`. The key itself is
never in `velo.db`: it is one small message in a folder named `Velo` in the
user's own IMAP account, which Velo creates the first time the user saves a
separate password, leaves unsubscribed and never touches INBOX for. A stolen
`velo.db` therefore yields no SMTP password without access to the user's mailbox.
Know what this means for your users:

- The separate SMTP username is not a secret and is stored unencrypted in
  `velo.db`, like the IMAP username.
- The `Velo` folder (and its message, "Velo vault key (do not delete)") must not
  be deleted. If it is, Velo cannot open the stored password; sign-in still
  works, the user is asked for the sending password again, and saving it in
  Settings makes a new key.
- If the account cannot create the folder or store the message (a read-only
  account, a refused `CREATE` or `APPEND`, a server error), Velo falls back to
  keeping the separate credentials for that session only. Settings says so with
  "These apply to this browser only", and a `WARN` log line names the user hash
  and the failing stage, never the key or a password.
- Browsers that are already signed in pick up a change at their next sign-in.

Velo rejects unknown keys, so a typo fails at startup instead of being ignored.
The default config path is `./velo.toml`; choose another with
`velo -config /etc/velo/velo.toml`.

### Environment overrides

Every setting can also be supplied or overridden with a `VELO_*` environment
variable. The file and the environment are merged before validation; an
environment value wins. The accepted names are:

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
| `tls_trust.ca_file` | `VELO_TLS_TRUST_CA_FILE` |

Comma-separated values replace list settings; booleans accept `true` or `false`.
`user_migration` has no environment form because it is a list of pairs. An
unsupported `VELO_*` name is an error, so a misspelled override cannot be
silently ignored.

## 2. Run it behind a proxy

This is the tested and recommended arrangement. Velo serves plain HTTP; the
proxy serves HTTPS and forwards requests to `listen`.

An nginx site can be as small as:

```nginx
server {
    listen 443 ssl;
    server_name mail.example.com;

    ssl_certificate     /etc/letsencrypt/live/mail.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/mail.example.com/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;

        # The event stream is server-sent events; do not buffer it.
        proxy_buffering off;
        proxy_read_timeout 1h;
    }
}
```

Set `public_url = "https://mail.example.com"` and list the proxy's address in
`http.trusted_proxies`. If the proxy is on the same host, `127.0.0.1` is enough.
Velo honours `X-Forwarded-For` only from a listed peer. An unlisted proxy makes
every visitor look like the same address, so the per-IP sign-in limits throttle
everyone together. The container quickstart in §3 uses host networking, so its
peer really is `127.0.0.1` and the example config's loopback entry covers it.

### Built-in HTTPS instead

If you do not have a proxy, Velo can terminate TLS itself:

```toml
listen     = ":443"
public_url = "https://mail.example.com"

[tls]
cert = "/etc/velo/cert.pem"
key  = "/etc/velo/key.pem"
```

Or use ACME for one domain:

```toml
[tls]
acme_domain = "mail.example.com"
```

With built-in TLS, `listen` must use the port of `public_url` (443 unless the
URL names another port). ACME also needs port 80 reachable for the challenge.
Built-in TLS and a fronting proxy are alternatives, not a combined setup.

## 3. Install the container

The image is distroless and runs as the non-root user `65532`. Build it with:

```sh
make docker                 # velo:latest
```

Prepare a config and data directory:

```sh
cp velo.toml.example velo.toml
# Edit the mail servers and public_url. Leave data_dir = "/var/lib/velo"; the
# volume below is mounted there. If you change data_dir, mount the volume at
# the same path inside the container instead.
mkdir -p data
sudo chown -R 65532:65532 data
```

Use host networking so the container reaches the host's loopback directly and a
same-host proxy connects as `127.0.0.1`:

```sh
docker run -d --name velo \
  --network host \
  -v "$PWD/velo.toml:/etc/velo/velo.toml:ro" \
  -v "$PWD/data:/var/lib/velo" \
  velo:latest
```

Because the container is on the host network, the example's
`listen = "127.0.0.1:8080"` and `trusted_proxies = ["127.0.0.1"]` are correct
as shipped: the proxy reaches Velo from the real loopback address, so
`X-Forwarded-For` is honoured and per-IP sign-in limits stay per user. This
arrangement is for a Linux host; on Docker Desktop or Podman's VM the container
does not share the host's loopback, so use a port mapping instead (below).

If you must publish a port mapping (`-p 127.0.0.1:8080:8080`), the peer Velo
sees is the runtime's port-forwarding address, which differs between Docker,
Podman and Docker Desktop; it is not a fixed bridge gateway, so do not guess
one. Set `listen = "0.0.0.0:8080"` (via `-e VELO_LISTEN=0.0.0.0:8080`) so the
mapping can reach it, then read the peer address on the host with a short packet
capture while you make one request (Velo itself never logs client addresses,
SPEC §16):

```sh
curl -fsS http://127.0.0.1:8080/healthz &
sudo tcpdump -n -c 1 -i any 'tcp port 8080 and tcp[tcpflags] & tcp-syn != 0'
```

List the source address that capture shows in `http.trusted_proxies` and
restart. Confirm that distinct `X-Forwarded-For` values land in distinct per-IP
buckets. Getting it wrong is safe but makes every visitor share one sign-in
limit; §7 has the symptom. Host networking, or a proxy container on the same
user-defined network (peer readable with `docker network inspect`), avoids the
guesswork because the peer is stable there.

The image declares `/var/lib/velo` as a volume. A Docker named volume inherits
the image directory's non-root ownership; a bind mount such as `./data` needs
the `chown` above. The config mount is read-only and the container never edits
it. Velo's own files are created under `data_dir`.

Distroless has no shell or `curl`. Probe the health endpoint from the host, your
proxy, or your monitoring system:

```sh
curl -fsS http://127.0.0.1:8080/healthz
```

`/healthz` returns `200` with `ok` once the process is listening; it does not
require the store or a mail server to be reachable, so it is a liveness check.
Keep the container restarted on failure (`--restart unless-stopped`) and treat
the probe as readiness for the proxy.

The image also carries the example at `/etc/velo/velo.toml.example` for
reference. Mount your edited copy at `/etc/velo/velo.toml`, which is the default
command's config path.

## 4. Install the binary

Go 1.26+ and Node.js 24+ are needed only to build:

```sh
make build
sudo install -m 0755 bin/velo /usr/local/bin/velo
sudo useradd --system --home-dir /var/lib/velo --shell /usr/sbin/nologin velo
sudo mkdir -p /etc/velo
sudo install -d -m 0700 -o velo -g velo /var/lib/velo
sudo install -m 0600 -o velo -g velo velo.toml.example /etc/velo/velo.toml
```

Edit `/etc/velo/velo.toml`, then run it under your service manager as the same
unprivileged user:

```sh
velo -config /etc/velo/velo.toml
```

On first start Velo creates `data_dir`, `velo.db`, the `users/` directory and
the image-proxy secret. It logs the effective configuration once with secret
named fields masked, then listens. If `data_dir` does not exist or is not
writable by that user, startup fails with the path in the error; create it and
give the service user ownership.

## 5. Backups

Back up `velo.db`. It holds users, sessions, settings and the image-proxy
secret. The secret is what signs image-proxy URLs, so keep it with the database.

`users/` is a per-user cache and search index. It is disposable: deleting it, or
losing it, loses only time while Velo rebuilds from the mail server. Do not
back it up.

SQLite's online backup is safe while Velo runs:

```sh
sqlite3 /var/lib/velo/velo.db ".backup '/var/backups/velo-$(date +%F).db'"
```

If you prefer a file copy, stop Velo first. Copying only `velo.db` while the
database is live can miss the WAL (`velo.db-wal`). Restore by stopping Velo,
putting the backup at `data_dir/velo.db`, and starting it again. A schema
version newer than the binary's is refused, so restore with a matching or newer
Velo build.

## 6. Upgrades

1. Back up `velo.db`.
2. Stop the old process or container.
3. Replace `bin/velo`, or pull/build the new image.
4. Start it with the same config and data directory.

Velo migrates `velo.db` forward on startup. The cache is rebuilt automatically
when its schema changes; it is never a source of truth. In-flight Undo windows
are lost across a restart (SPEC §17, §18).

Check the upgrade with:

```sh
curl -fsS https://mail.example.com/healthz
```

## 7. Troubleshooting

- **Startup says the config cannot be read:** the default is `./velo.toml`;
  pass `-config` with an absolute path, and check the file is readable by the
  service user.
- **Unknown configuration key:** the loader rejects typos and unsupported keys.
  Compare with `velo.toml.example`; do not guess a key name.
- **Data directory permission denied:** create `data_dir` and mirror the
  container's `65532:65532` ownership for a bind mount, or the service user's
  ownership for a binary install.
- **Users all share one rate limit:** the proxy address is not in
  `http.trusted_proxies`, so `X-Forwarded-For` is ignored. With the
  host-network container in §3 the peer is `127.0.0.1`; with a port mapping it
  is the runtime's port-forwarding address, which you must read from the
  request log and list. Check `trusted_proxies` matches the address the proxy
  actually reaches Velo from.
- **A user says sending failed:** the browser shows a short reason (it names
  the class: login refused, server unreachable, secure connection, timeout,
  recipient, sender, size). Find the matching `worker: send failed` line in §8 by
  `user_hash`: `stage` and `reason` say where it broke, and `smtp_code` and
  `enhanced_code` carry the server's answer. `reason=certificate` means the
  sending server's certificate does not verify (add its CA to
  `tls_trust.ca_file`); `reason=no_starttls` or `protocol` usually means the
  port and `smtp.security` disagree (465 is `tls`, 587 is `starttls`);
  `reason=auth_rejected` means the sending login or password is wrong.
- **The page is blank and `/healthz` is healthy:** the binary was built without
  `web/dist`. Run `make web` before `go build`, or use `make build`/`make docker`,
  which do it for you.

## 8. Logs

Velo logs structured JSON lines to stderr. Every worker line carries a
`user_hash` (a short, non-reversible prefix of the user key) and never a raw
email address, password or message content. Sync activity is logged at `INFO`:

- `worker: sync started` — one line at the start of a pass, with `folders`.
- `worker: sync folder progress` — the cached message count as each folder
  finishes its pass, with `folder` and `cached`. Throttled to at most one line
  per folder every ten seconds, so a busy mailbox does not flood the log.
- `worker: sync completed` — one line when the pass finishes, with `folders`,
  `messages` and `duration_ms`.
- `worker: sync folder failed` — a `WARN` naming the `folder` and `error` when a
  folder's sync fails.
- `worker: body structure unparseable` — a `WARN` naming the `folder` and `uid`
  when the server sent a MIME body structure Velo could not parse. That message
  is ingested with a minimal structure and the rest of the sync continues.
- `worker: sync failed` — a `WARN` for a retryable whole-pass failure (a
  transport or server error); the worker retries with backoff up to 60 seconds.

Sending mail is logged too, so a failed send is never silent:

- `worker: send failed` — one line for every send the sending server (or the
  connection to it) refused. It is a `WARN` when the user or the mail server can
  act on it and an `ERROR` for a bug or a broken deployment (`reason` of
  `unknown`, `not_configured` or `credentials_unavailable`). Fields:

  | Field | Meaning |
  |---|---|
  | `user_hash` | The same short user hash every worker line carries. |
  | `send_id` | The id of this send (also the `send_id` of the `send` event). |
  | `draft_key` | The compose window's draft key, a random id. |
  | `draft_uid` | The UID of the draft copy the send left in Drafts. |
  | `outcome` | `failed` when the browser was told, `dropped` when the worker had already stopped. |
  | `stage` | Where the SMTP dialogue failed: `credentials`, `dial`, `tls`, `greeting`, `starttls`, `ehlo`, `auth`, `mail_from`, `rcpt_to`, `data` or `submit`. |
  | `host`, `port`, `security` | The sending server Velo dialed and its mode (`tls`, `starttls` or `none`). |
  | `reason` | The classified cause, such as `auth_rejected`, `unreachable`, `blocked_by_policy`, `certificate`, `tls_handshake`, `no_starttls`, `timeout`, `recipient_rejected`, `sender_rejected`, `policy_denied`, `message_rejected`, `too_large`, `protocol`, `server_error` or `canceled`. |
  | `code` | The closed code the browser received, which picks the toast text. |
  | `smtp_code`, `enhanced_code` | The server's reply codes, when it refused a command (for example `535` and `5.7.8`). |
  | `error` | The structural error chain, with no server text. |
  | `detail` | The server's or the network's own text, sanitized: usernames, passwords, address-shaped text (also when percent-encoded or split by spaces) and base64-looking runs replaced, whitespace collapsed, length bounded. It is omitted for a refused sender or recipient, whose reply names the address; read `smtp_code` and `enhanced_code` instead. |
  | `size_bytes`, `limit_bytes` | The message size and the server's `SIZE` limit, for `too_large`. |

  The line never carries an address, a subject, a body or a password.
- `worker: send submitted` — an `INFO` line when the server accepted a message,
  with `send_id`, `draft_key`, `host`, `port`, `recipients` (a count) and
  `size_bytes`.
- `worker: send finished after the worker stopped` — a `WARN` when a send was
  accepted after its worker had already stopped, so nobody could be told
  (`outcome` is `submitted`). Check Sent and Drafts. A send that *failed* after
  its worker stopped is the usual `worker: send failed` line with
  `outcome=dropped` instead of `failed`.
- `worker: action failed`, `worker: undo failed`, `worker: draft discard failed`
  — a `WARN` with the `error` behind an `action_failed` event.
- `signin: record smtp endpoint failed` — a `WARN` when a sign-in could not store
  the user's own sending server. Until the next sign-in, a restarted worker sends
  through the default `[smtp]` server instead, which usually fails with
  `auth_rejected` or `blocked_by_policy`.
