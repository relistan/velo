# Velo — Technical Specification

This is the technical companion to [INTENT.md](INTENT.md). The intent
document is the authority: where this spec and the intent disagree, the
intent wins and this spec is wrong. Each decision below cites the
principle it serves, using the intent's numbering:

- **P1** — The mail server is the source of truth.
- **P2** — Credentials are sacred.
- **P3** — Mail is hostile.
- **P4** — Users never see each other.
- **P5** — If you know Gmail, you already know Velo.
- **P6** — Instant, not eventually.
- **P7** — Calm and clean.
- **P8** — Simple to run.

As in the intent, an earlier principle wins when two conflict.

## 1. System overview

```
 ┌──────────── Browser ─────────────┐        ┌────────────────────── velo (one Go binary) ───────────────────────┐        ┌── Mail servers ──┐
 │ SPA (Preact + TypeScript)        │        │ HTTP: embedded SPA, JSON API, SSE events, image proxy             │        │                  │
 │  list · conversation · compose   │ HTTPS  │ auth: sessions, credential vault, rate limits                     │ TLS /  │  IMAP (read)     │
 │  keyboard · optimistic + undo    │◄──────►│ account workers: one per signed-in user                           │◄──────►│                  │
 │ message bodies in sandboxed      │  JSON  │   IMAP conns (idle · foreground · background), sync, outbox       │STARTTLS│  SMTP (send)     │
 │ iframes                          │  SSE   │ render: MIME parse, sanitize, rewrite resource URLs               │        │                  │
 └──────────────────────────────────┘        │ store: velo.db (users, sessions, settings) + cache.db per user    │        └──────────────────┘
                                             └───────────────────────────────────────────────────────────────────┘
```

The browser never talks to a mail server. Velo signs in to the mail
servers on the user's behalf, keeps a per-user cache of their mailbox, and
serves the web application everything it needs from that cache (P6).
Every change a user makes is applied to the mail server, and the cache
follows (P1).

## 2. Repository layout

```
cmd/velo/main.go         flags, config load, wiring, signal handling
internal/config/         TOML config, defaults, validation
internal/auth/           sign-in, sessions, credential vault, rate limits
internal/vault/          sealing under the session key and the per-user key
internal/keystore/       the per-user vault key, held in the user's mailbox
internal/netguard/       dialing with TLS modes and private-network guard
internal/imapc/          thin wrapper over go-imap: capabilities, pooling
internal/worker/         per-user account worker, sync engine, outbox
internal/mailbox/        special folders, views, action planner (pure)
internal/thread/         conversation assignment (pure)
internal/search/         Gmail query parser and SQL/IMAP translation
internal/compose/        MIME building, drafts, reply/forward quoting
internal/render/         MIME parsing, HTML sanitizing, URL rewriting
internal/store/          velo.db and per-user cache.db, migrations
internal/api/            HTTP handlers, SSE, middleware
web/                     the SPA (Vite project)
  src/app/               shell, router, keyboard, toasts
  src/mail/              list, conversation, folders
  src/compose/           compose windows, editor (lazy-loaded)
  src/settings/
  src/design/            tokens, base styles, icon sprite
  dist/                  build output, embedded with go:embed
e2e/                     Playwright tests
testdata/                MIME fixtures, sanitizer corpus, mail server configs
deploy/                  Dockerfile, docker-compose for test mail servers
```

Packages marked *pure* take data and return decisions without doing I/O,
so the hardest logic (what an action means on the server, how messages
group into conversations, what a query means) is tested without a mail
server (P8).

## 3. Runtime and dependencies

- Go 1.26 or newer. One static binary; the SPA is embedded with
  `go:embed` (P8).
- Go dependencies, kept deliberately short:

  | Dependency | Purpose |
  |---|---|
  | `github.com/emersion/go-imap/v2` | IMAP client (and in-memory server for tests) |
  | `github.com/emersion/go-smtp` | SMTP client (and test server) |
  | `github.com/emersion/go-sasl` | PLAIN / LOGIN authentication |
  | `github.com/emersion/go-message` | MIME parsing and building, charsets |
  | `modernc.org/sqlite` | SQLite with FTS5, pure Go, no cgo |
  | `github.com/microcosm-cc/bluemonday` | HTML allowlist sanitizer |
  | `github.com/tdewolff/parse/v2` | CSS tokenizer for sanitizing `<style>` and `style=` |
  | `golang.org/x/net/html` | HTML rewriting pass |
  | `golang.org/x/crypto/acme/autocert` | Optional built-in HTTPS certificates |
  | `github.com/BurntSushi/toml` | Configuration file |
  | `github.com/relistan/rubberneck` | Print the loaded configuration at startup (§4) |
  | `github.com/vearutop/statigz` | Serve the embedded SPA pre-compressed (§15.10) |
  | `github.com/gogs/chardet` | Charset sniffing fallback for mislabelled mail (§13.1, §19) |

  `go-imap/v2` is pinned to an exact version and used only through
  `internal/imapc`, so a change in its API touches one package.

  A few small libraries replace code we would otherwise write and get
  subtly wrong. They are part of the dependency list, not optional
  extras:

  | Dependency | Purpose |
  |---|---|
  | `github.com/jonboulle/clockwork` | The injected `Clock` and its `FakeClock` (TESTING §4.5, §11.4) |
  | `github.com/gabriel-vasile/mimetype` | Sniff image-proxy responses and attachment types (§13.3, §13.5) |
  | `github.com/k3a/html2text` | Editor HTML to the `text/plain` part, links as `text <url>` (§12.2) |
  | `mvdan.cc/xurls/v2` | Linkify URLs when converting `text/plain` mail to HTML (§13.1) |
  | `golang.org/x/sync` | `errgroup` / `singleflight` in the worker and API |
  | `go.uber.org/goleak` | Goroutine-leak check in every `TestMain` (TESTING §11.2); test-only |
  | `github.com/google/go-cmp` | Structural comparison in table tests; test-only |
  | `github.com/hexops/autogold/v2` | Golden files with an update flag (TESTING §6.2); test-only |
  | `pgregory.net/rapid` | Property tests for the pure packages (§2, §19); test-only |

  `rubberneck` is imported as `github.com/relistan/rubberneck` (its
  `gopkg.in` path is stale). It is used only by `cmd/velo` after the
  config is loaded and defaults are applied, and always with a masking
  function so no password or secret field is ever printed (P2); output
  is written as plain multi-line text to an injected `io.Writer` (stdout
  in `cmd/velo`), not through `slog`, so it is not split into one JSON
  record per line (§4, §17).

  Deliberately not taken: a threading library (JWZ is not the algorithm
  in §10), a rate-limit library (§5.4's fixed windows must use the
  injected clock), an alternative MIME library (it would duplicate
  `go-message`), and an SSE library (the event hub is small and is
  tested directly).
- HTTP routing uses the standard library `net/http.ServeMux` patterns.
  Logging uses `log/slog`.
- Web dependencies: Preact, `@preact/signals`, TypeScript, Vite, and
  TipTap (ProseMirror) for the compose editor. No CSS framework.

## 4. Configuration

One TOML file (`-config`, default `./velo.toml`). Every key can be
overridden by an environment variable `VELO_<SECTION>_<KEY>`. Defaults are
chosen so that a config naming only the mail servers works (P8). At startup
the effective config is printed once as plain text to stdout, with secret
fields masked (§17).

Velo is designed to run behind an HTTPS reverse proxy such as nginx
(P8): the proxy terminates TLS, and Velo listens on plain HTTP on an
address only the proxy can reach (`127.0.0.1:8080`, a private
interface, or a unix socket). Built-in HTTPS (§4.1) exists for the rare
operator without a proxy, but the proxy arrangement is the tested and
recommended one, and `public_url` is always HTTPS in production.

```toml
listen     = "127.0.0.1:8080"             # plain HTTP; the proxy in front speaks HTTPS
public_url = "https://mail.example.com"   # used for cookies, Origin checks, links
data_dir   = "/var/lib/velo"

[tls]                                      # built-in HTTPS; omit entirely behind a proxy (§4.1)
acme_domain = ""                           # ACME certificate for this domain
# cert = "/etc/velo/cert.pem"              # or a certificate pair
# key  = "/etc/velo/key.pem"

[http]
trusted_proxies = ["127.0.0.1"]            # peers allowed to set X-Forwarded-For (§5.4)

[imap]
host     = "imap.example.com"
port     = 993
security = "tls"                           # "tls" | "starttls"

[smtp]
host       = "smtp.example.com"
port       = 587
security   = "starttls"                    # "tls" | "starttls"
auth       = true                          # false only for trusted internal relays
saves_sent = "auto"                        # "auto" | true | false (see §12.4)

[custom_servers]
allow                  = false             # may users enter their own servers?
allowed_hosts          = []                # if non-empty, custom servers must match (glob)
allowed_ports          = [143, 993, 465, 587]   # for mail servers only (§6.3)
allow_private_networks = false             # see §6.3

[limits]
attachment_mb       = 25                   # per message, total
draft_autosave_mb   = 1                    # above this, autosave skips attachments (§12.1)
session_days        = 30                   # "stay signed in" lifetime, sliding
session_idle_hours  = 12                   # browser-session lifetime, sliding
cache_idle_days     = 30                   # cache deleted after this long unused
body_days           = 90                   # older bodies are not prefetched or kept (§9.2)
body_disk_mb        = 512                  # per-user cap on cached bodies and raw messages
image_redirect_hops = 2                    # extra image redirects followed; 0 disables them

[tls_trust]
ca_file = ""                               # extra CA bundle for mail servers

# Optional: adopt users from a decommissioned mail server (see §9.1)
# [[user_migration]]
# from = "imap.old.example.com:993"
# to   = "imap.example.com:993"
```

There is no setting that turns certificate verification off (P2).
Plaintext mail connections (`security = "none"`) are accepted only when
the host is a loopback address and `VELO_DEV=1` is set, for local
development; it is never offered in the UI.

### 4.1 Built-in HTTPS

With `[tls]` set, Velo serves HTTPS itself: `acme_domain` runs ACME
(over port 80 and the HTTPS port of `public_url`) for that one domain;
`cert` and `key` load files instead. Velo then binds `listen` to the
port of `public_url`'s scheme (443 unless it says otherwise), so
`listen = ":443"` and port-80 reachability are required for ACME. With
no `[tls]` at all — the expected case — Velo serves plain HTTP on
`listen`, for a proxy to terminate TLS. `public_url` tells Velo what
scheme and host the user actually reaches (cookie `Secure` flag, Origin
checks, HSTS). It must be HTTPS in production; Velo warns at startup
when it is not.

## 5. Sign-in and sessions

### 5.1 Sign-in flow

1. The SPA posts `username`, `password`, `remember` and, if custom servers
   are allowed and the user opened "Advanced", the IMAP and SMTP host,
   port and security mode. Optional "separate sending username" and
   "separate sending password" fields (§5.6) are shown collapsed under
   Advanced.
2. When the user opens "Advanced" and the username is an email address,
   the SPA asks Velo to prefill server fields from RFC 6186 SRV records
   (`_imaps._tcp`, `_imap._tcp`, `_submissions._tcp`, `_submission._tcp`)
   for that domain. The user can edit the result.
3. Velo checks custom servers against the network guard (§6.3), then
   connects to the IMAP server, secures the connection (§6.1), and tries
   `LOGIN` or `AUTHENTICATE PLAIN`, with a 15 s timeout. Required
   capabilities are checked next (§6.4). Only IMAP is checked: reading
   mail is what the user came for, and a down or misconfigured SMTP
   server must not stop them reading it.
4. On success Velo upserts the user (keyed by IMAP host, port and
   username), creates a session (§5.2), starts the account worker (§7) and
   returns the session cookie. SMTP credentials (the same username and
   password unless the user set a separate sending username or password,
   §5.6) are
   verified lazily, the first time the user sends: a send that fails
   authentication tells them so and offers to update their SMTP
   credentials, without touching their sign-in. Sending, and only
   sending, is blocked until they do.
5. Authentication failures return one message, "Wrong username or
   password", regardless of which server refused. Connection, TLS and
   capability failures return specific, actionable messages ("Couldn't
   verify the server's certificate", "This server doesn't support
   STARTTLS"), because these reveal nothing about the account.

### 5.2 Credential vault

Velo must be able to reconnect to the mail server for as long as a user
is signed in, which means it must be able to recover their password. It
must also not hold passwords in a form that a copy of the data directory
reveals (P2). The design: **the database holds the lock, the browser
holds the key.**

- At sign-in Velo generates a random 32-byte session id `sid` and a
  random 32-byte session key `k`.
- It stores, in `sessions`: `sha256(sid)`, the user id, and the password
  encrypted with AES-256-GCM under `k`, with `sha256(sid) || user_id` as
  additional data so a ciphertext cannot be moved to another row.
- `k` is never stored by Velo. It lives only in the cookie:
  `velo_session = base64url(sid) "." base64url(k)`.
- On each request Velo looks up the row by `sha256(sid)` and decrypts
  with `k` when it needs the password (to start a worker or reconnect).

A stolen database without cookies yields no passwords; a stolen cookie
without the database yields no password either. Each session encrypts its
own copy, so signing out deletes that copy. While a worker runs, it holds
the decrypted password in memory; Go cannot reliably wipe memory, and we
accept that.

### 5.3 Cookie and request protection
A user's separate SMTP password (§5.6) is the one secret that outlives a
session, so it has a second lock: **the database holds the lock, the
user's mailbox holds the key.** It is sealed with AES-256-GCM under a
random 32-byte per-user vault key, with the purpose, the user id and the
key id as additional data so a ciphertext cannot be moved to another user
or column. The sealed blob is in `users`; the key is only ever a message
in the user's own IMAP account. A stolen database without mailbox access
yields no password; mailbox access alone yields a key but no ciphertext;
a stolen cookie alone yields nothing.


- Cookie attributes: `HttpOnly`, `Secure` (whenever `public_url` is
  HTTPS), `SameSite=Lax`, `Path=/`.
- **Stay signed in** sets `Max-Age` to `session_days`, sliding: the
  server's `expires` and the cookie are refreshed at most once a day.
  Otherwise the cookie is a browser-session cookie and the server expires
  the session after `session_idle_hours` without activity.
- Every state-changing API request must use a non-GET method, carry the
  header `X-Velo: 1`, and have an `Origin` equal to `public_url`. The
  custom header cannot be sent cross-site without a CORS preflight, which
  Velo never approves.

### 5.4 Brute-force limits

Sign-in attempts are proxied to the user's mail server, so Velo limits
them in memory (P8):

| Key | Limit | On breach |
|---|---|---|
| Username + server | 5 failures / 15 min | Refuse for 15 min, same generic message |
| Client IP | 20 failures / 15 min | Refuse for 15 min |
| Client IP | 60 sign-in requests / 15 min | `429` |

The client IP is taken from the connection, or from `X-Forwarded-For`
only when the peer is in `http.trusted_proxies`. Every counter and
refusal lives in a map with a periodic sweep of entries idle past their
window (15 min), so the maps stay bounded; the refusal itself says
nothing about which limit was hit. When Velo sits behind a proxy that is
not listed, every visitor shares one address, and the per-IP buckets
above throttle everyone when one attacker fails; operators fronting Velo
with a proxy must therefore list it in `trusted_proxies`, and Velo logs
a startup warning when every request arrives from a single peer that is
not a trusted proxy.

### 5.5 Sign-out and expiry

- **Sign out** deletes the session row and clears the cookie.
- **Sign out of all other sessions** (in Settings) deletes every other
  session of the user.
- If the mail server rejects the password during a reconnect, the worker
  stops, all of the user's sessions are deleted, and connected browsers
  receive `signed_out` with reason `credentials` (§14.3) and show the
  sign-in page.

### 5.6 SMTP credentials

Most servers take the same username and password for IMAP and SMTP, so
that is the default and the sign-in form asks for nothing more. Some do
not (per-user submission relays, providers with separate app passwords,
split accounts that receive at one address and send from another). Velo
supports that without weakening the vault (§5.2):

- The sign-in form has optional "separate sending username" and
  "separate sending password" fields (`smtp_username` and
  `smtp_password` in `POST /api/session`); each may be set without the
  other. A blank username means "same as the IMAP username" and a blank
  password means "same as the IMAP password". A username equal to the
  IMAP username is stored as blank. A username longer than 254 bytes, or
  containing a control character (CR, LF and NUL included) or invalid
  UTF-8, is refused with a 400 `invalid_request` and a message that does
  not echo it, at sign-in before any dial and on `PUT`. SMTP `AUTH` uses
  the separate username and password when set, and the IMAP ones
  otherwise.
- There is no operator configuration for these: they belong to the
  user, so `velo.toml` (and the startup configuration dump, §4) carries
  no SMTP username or password.
- **They roam with the user.** A separate SMTP username is not a secret
  (the IMAP username is stored in the clear on the user row, §9.1), so it
  is stored per user in `users.smtp_username`. The separate SMTP password
  is sealed under the per-user vault key (§5.2) and stored per user in
  `users.smtp_blob`, with the key's id in `users.smtp_key_id`, so a
  replaced key is detected rather than mis-decrypted.
- **The vault key lives in the user's mailbox**, as one small message in a
  dedicated folder (default `Velo`) that Velo creates and leaves
  unsubscribed. INBOX is never touched. The folder name honours the
  server's hierarchy delimiter and namespace prefix as `LIST` reports
  them (for example `INBOX.Velo` under an `INBOX.` prefix). The message is
  flagged `\Seen` and carries `Message-ID: <velo-vault-key@velo.invalid>`,
  `X-Velo-Vault-Key-Id: <key id>` and `Subject: Velo vault key (do not
  delete)`; its body is a short warning followed by the base64 key. The key
  id is the first 8 bytes of `sha256(key)`, hex. Velo finds the message
  with a `SEARCH` on the key-id header (any value), falling back to the
  Message-ID, and takes the lowest UID.
- **First use.** The key is created when a user first saves a separate
  password in Settings, never at sign-in. Two sessions may both find no
  key and both `APPEND`; after appending, each searches again and the
  lowest UID wins. A loser deletes its own message (`\Deleted` and
  `UID EXPUNGE`, which leaves other mail alone) and adopts the winner's
  key, so every racer converges on one key.
- **At sign-in** Velo is already authenticated to IMAP. For a user whose
  row holds a sealed password it fetches the key on that connection,
  opens the blob and seals the password into the new session under that
  session's `k`, exactly as a password typed at sign-in would be. Nothing
  downstream changes: the worker, the send path and `GET /api/session`
  see the same session credentials they always did. Each separate value
  resolves independently, in order: an explicit value in the sign-in
  request, which stays session-only and is never persisted; then the
  per-user store; then none, which sends with the IMAP credentials. A
  stored username with no stored password keeps sending with the IMAP
  password.
- **The key store is best-effort.** A read-only account, a refused
  `CREATE` or `APPEND`, a deleted message, a server error or a timeout is
  "no key": credentials fall back to per session only, the user is
  prompted at sign-in or on a refused send as before. Sign-in never
  fails for it, and the key read has its own 15 s budget on top of the
  connect and login budget (§5.1), after which the connection is closed. Each
  failure logs a `WARN` with the user hash and the failing stage, never
  the key, the blob or a password. A message that exists but whose blob
  will not open (the key was replaced) is treated as no stored password:
  the user re-enters it once in Settings, which seals it under the current
  key.
- **Propagation.** Other browsers that are already signed in pick up a
  change at their next sign-in, or when a send fails; Velo does not push
  it. Credentials that were stored per session before this feature keep
  working untouched and move to the per-user store on the next Settings
  save; they are not promoted automatically at sign-in.
- They are verified the first time they are used, not at sign-in.
- **Update in Settings** replaces the separate username and password for
  the current session and stores them per user
  (`PUT /api/smtp_credentials`; a blank field
  reverts that field to "same as IMAP", and at least one must be set).
  `PUT` has replace semantics, not merge: a request carrying only a
  password also reverts the username to the IMAP one, and one carrying
  only a username drops any separate password. A request that omits the
  `password` field (or sends `null`) is the one exception: it keeps the
  separate password already saved and changes only the username, because
  the server never returns the password and a client editing the login
  cannot resend it. An explicit `""` is not omission; it drops the
  password. Omitting the password when no separate password is saved and
  the username is blank is the same 400 as an empty request. Settings
  disables Save while both fields are blank, or, with a password saved,
  while nothing has changed. A save that includes a password dials IMAP
  with the session's password, creates or reads the vault key and stores
  the sealed blob; a save without one stores the username alone and never
  touches the mailbox. If the key store is unavailable the save still
  succeeds for the session, the user's stored credentials are cleared so
  other browsers do not later pick up superseded ones, and
  `GET /api/session` reports `smtpRoaming` false, which Settings shows as
  "These apply to this browser only." When a login edit omits the password
  and the session's password never reached the per-user store (credentials
  from before this feature, or typed in sign-in's Advanced fields), only the
  session changes, because storing the login alone would send other
  browsers out with it and the IMAP password.
- **A saved separate password never looks empty.** `GET /api/session`
  reports `smtpPasswordSet`, true only when a separate password is stored
  (a username alone leaves it false). When it is true, Settings renders
  the password field disabled and grayed, holding a fixed eight-bullet
  mask (never the real length, which the server does not send), with a
  decorative lock icon and the visible, field-describing text "A sending
  password is saved." Two actions sit beside it: Change enables an empty
  field (Cancel discards what was typed and relocks it), and Remove drops
  only the password, keeping the saved username (`PUT` with the saved
  username and an empty password, or `DELETE` when there is no username).
  A blank entry after Change never replaces the saved password; it is sent
  as an omitted `password`. Sign-in has no saved password to show, so the
  Advanced fields there stay plain inputs. Clearing them (`DELETE`) removes
  the session's and the user's stored login, blob and key id, returning
  both to "same as IMAP"; the key message stays in the mailbox, because it
  holds no secret on its own and a later save reuses it.
- **Sending address.** The address mail is sent as is the IMAP username
  unless the user sets a *sending address* (`senderAddress`) in Settings,
  beside the sending login. Some relays authorize the identity a message is
  sent as, not the login: Amazon SES, for one, accepts a login that is an IAM
  access key and refuses any `From` outside the identities that key may use.
  The sending address is not a secret and is not tied to a session, so it is
  a user setting stored with the others in `velo.db` (§9.1) and saved with
  `PATCH /api/settings`; it carries over to new sessions and to a migrated
  identity (`[[user_migration]]`, §9.1). It is one bare mailbox (no display
  name, brackets or list), at most 254 bytes, trimmed and stripped of
  control characters; anything else is a 400 `invalid_request`. Blank means "same as the IMAP username". It is the
  `From` header, the `MAIL FROM` envelope sender and the domain of the
  `Message-ID` (§12.2), so the Drafts and Sent copies agree with what was
  submitted. The client never supplies it with a draft (P4). The web treats
  both the sign-in username and the sending address as the user's own: either
  reads "me" (§15.3) and reply-all leaves both out, ignoring case.
- An SMTP authentication failure never signs the user out; it only
  blocks sending, with a message that says exactly that (§18).

## 6. Connecting to mail servers

### 6.1 Security modes

| Mode | IMAP default port | SMTP default port | Behaviour |
|---|---|---|---|
| `tls` | 993 | 465 | TLS handshake immediately on connect |
| `starttls` | 143 | 587 | Plain connect, then `STARTTLS`; if the server does not advertise it, fail. Capabilities are re-read after the upgrade and nothing sent before it is trusted |

TLS 1.2 is the minimum. No authentication command is ever sent on an
unencrypted connection, and there is no fallback to one (P2).

### 6.2 Certificates

Server certificates are verified against the system roots plus
`tls_trust.ca_file`, with the configured host name as the server name.
Verification cannot be disabled. A failure is reported to the user as a
certificate problem, not as a wrong password.

### 6.3 Custom servers and the network guard

When users may enter their own servers, Velo will open connections to
hosts chosen by anyone who can reach its sign-in page. The network guard
stops that from being used to probe the operator's network:

- The host is resolved once. If any resolved address is loopback,
  private (RFC 1918, RFC 4193), CGNAT (100.64/10), link-local,
  multicast, unspecified or otherwise non-global, the host is refused,
  unless `allow_private_networks` is set or the host matches
  `allowed_hosts`.
- The port must be in `allowed_ports`. This check applies to mail
  servers users configure; it is not applied by the image proxy (§13.3),
  which only ever fetches `http`/`https` URLs and therefore needs
  80/443.
- Velo dials the vetted address, not the name, so DNS cannot change the
  answer between check and connect; TLS still verifies the host name.
- Refusals use one message ("Vélo can't connect to that server") so the
  guard cannot be used to map which internal hosts exist.

The operator's default servers are trusted and skip the guard, because
they are often internal. The image proxy (§13.3) uses the guard's
address rules, not its port list.

### 6.4 IMAP capabilities

| Capability | Required? | Used for |
|---|---|---|
| `IMAP4rev1` or `IMAP4rev2` | Required | Everything |
| `MOVE` or `UIDPLUS` | One required | Moving without disturbing other messages; `UIDPLUS` also gives new UIDs for undo |
| `IDLE` | Optional | Push for the Inbox; otherwise poll every 30 s |
| `CONDSTORE`, `QRESYNC` | Optional | Cheap resync of flags and expunges (§9.3) |
| `SPECIAL-USE`, `CREATE-SPECIAL-USE` | Optional | Finding and creating Sent, Drafts, Trash, Junk, Archive |
| `LIST-STATUS`, `ESEARCH` | Optional | Fewer round trips |
| `X-GM-EXT-1` | Optional | Recognising Gmail, for archive and sent copies |

A server with neither `MOVE` nor `UIDPLUS` is refused at sign-in: without
them, moving one message can permanently delete others marked deleted by
another client (P1).

### 6.5 Connection budget

Each signed-in user has at most nine IMAP connections, all owned by the
worker: three fixed lanes and a bounded set of part-fetch connections.

- **Idle** — `SELECT INBOX` and `IDLE`, re-issued every 25 minutes.
- **Foreground** — user-driven work: opening a message, actions, drafts,
  and the headers of search hits the cache has never seen. Never waits
  behind background work.
- **Background** — initial sync, backfill, body fetching.
- **Part fetch** — up to six connections, each fetching one MIME part (an
  inline `cid:` image, an attachment, or the raw message) at a time. A
  message with many inline images makes the browser ask for up to six at
  once (its per-host limit), so the server fetches up to six at once: a
  seventh waits for one to finish. Part fetches skip the worker's job loop
  and never take a lane, so they neither wait behind other work nor delay
  it. These connections are dialled on demand, reused while part fetches
  keep coming, closed after 30 seconds without one, and all closed when
  the worker stops. If the server refuses an extra connection, the fetch
  falls back to the foreground lane, one at a time. A search's server pass
  (§11.2) uses these connections the same way, one folder at a time.

SMTP connections are opened per send and closed afterwards. Mail servers
commonly limit connections per user and IP (Dovecot defaults to 10). Three
lanes plus six part connections is nine, which stays inside that when
nothing else is connected; because the part connections are short-lived,
a user who also runs a desktop client is squeezed only while, and shortly
after, an image-heavy message loads.

Inline images are the one part response the browser may cache: privately,
for five minutes, varying on the session cookie (§13.5). A cached part is
keyed by message row id and part, and row ids are cache ids, not stable
for ever, so the lifetime is kept short.

The design target is roughly one to five signed-in users on an instance
(intent: a family or a small team). At that scale — a handful of workers,
at most forty-five IMAP connections, and usually far fewer — memory and
connection budgets are trivial, and per-user resources cost nothing to allocate this way.

## 7. The account worker

One goroutine per signed-in user owns that user's mail server
connections, their `cache.db` writer, and their outbox. API handlers read
the cache directly (SQLite WAL allows concurrent readers) and send
commands to the worker over a channel for anything that changes state.
One writer per cache means no locking logic beyond SQLite's own (P8).

- **Start**: on sign-in, or on the first request from a session when no
  worker is running (after a restart, say), using that session's
  password.
- **Stop**: ten minutes after the last request and the last open event
  stream from any of the user's sessions. Pending sends are completed
  first (§12.3).
- **Errors**: network failures reconnect with backoff (1 s doubling to
  60 s). An authentication failure ends all sessions (§5.5).

There is no background activity for users who are not signed in (intent:
"nothing happens while you are away").

## 8. Mailbox model

### 8.1 Special folders

Each folder gets a **role** from its `SPECIAL-USE` attribute or, failing
that, from its name:

| Role | Names tried, case-insensitive, at top level or under `INBOX` |
|---|---|
| `inbox` | `INBOX` |
| `sent` | Sent, Sent Items, Sent Messages, Sent Mail |
| `drafts` | Drafts |
| `trash` | Trash, Deleted Items, Deleted Messages, Bin |
| `junk` | Junk, Spam, Junk E-mail, Junk Email |
| `archive` | Archive, Archives |
| `all` | (`\All` attribute only) |

Users can override any role in Settings. When a role is needed and no
folder has it, Velo creates one with the standard English name, using
`CREATE ... (USE (\Sent))` where `CREATE-SPECIAL-USE` is available.

All other folders are plain folders, shown in the navigation in the
server's hierarchy, using the server's delimiter for nesting (P5). Velo
has no labels of its own: the folders are the server's, seen exactly as
Apple Mail or Thunderbird would see them.

### 8.2 Folder management

Creating, renaming, moving and deleting folders map to IMAP `CREATE`,
`RENAME` and `DELETE`, with consequences Gmail does not have:

- **Deleting a folder deletes its mail.** IMAP `DELETE` permanently
  removes the folder and, on most servers, expunges its messages. This
  is not Gmail's "remove label", and Velo does not pretend it is: the
  confirmation names the count ("Delete Projects and its 128
  messages? This cannot be undone") and uses destructive styling.
  A folder with subfolders cannot be deleted until its subfolders are
  deleted or moved first (Velo refuses with a clear message rather than
  attempting a server-side subtree delete, whose semantics vary by
  server).
- **Renaming a parent renames its subtree** on most servers
  (`RENAME` moves children with the delimiter); the folder tree refresh
  after the rename shows the truth. A folder that only exists to hold
  children (`\Noselect`) can be renamed but not selected or deleted
  while it has children; Velo offers to move its children instead.
- Renaming or deleting a folder that carries a role loses the role
  mapping; Velo re-assigns by name (§8.1) on the next sync.

### 8.3 Views

| View | Contents |
|---|---|
| Inbox | Messages in `inbox` |
| Starred | `\Flagged` messages in any folder except `trash` and `junk` |
| Sent, Drafts, Spam, Trash | Messages in that role's folder |
| All Mail | The `all` folder if the server has one; otherwise every folder except `junk` and `trash` |
| Folder | Messages in that folder |
| Search | §11 |

In conversation view, a view lists every conversation that has at least
one message matching the view. The row shows the whole conversation
(minus Spam and Trash, unless that is the view): every participant, the
message count, the latest snippet, folder chips for every folder holding
one of its messages, and the date of its newest message. Rows are sorted
by that date, so replying to a conversation brings it to the top, as in
Gmail.

### 8.4 Actions

All actions go through `internal/mailbox`'s planner, a pure function from
(cache state, action, selection, current view) to a list of IMAP
operations and the inverse list for undo. The planner is where Gmail
semantics are translated, and it is tested exhaustively without a server.

| Action | On a conversation, from the current view | IMAP |
|---|---|---|
| Archive | Its messages in `inbox` leave the Inbox | `MOVE` to `archive`; on Gmail (`X-GM-EXT-1`) to `all`; otherwise create `Archive` |
| Delete | All of its messages go to Trash, as in Gmail | `MOVE` to `trash` |
| Delete forever | (In Trash or Spam) | `STORE +FLAGS (\Deleted)` then `UID EXPUNGE` of exactly those UIDs |
| Empty Trash / Spam | Whole folder, after confirmation | As above, all UIDs |
| Report spam | Its received messages go to Spam | `MOVE` to `junk`, set `$Junk`, clear `$NotJunk` |
| Not spam | Back to Inbox | `MOVE` to `inbox`, set `$NotJunk`, clear `$Junk` |
| Star | The newest message (an approximation of Gmail's thread-level star: it lands on the newest message, even the user's own reply; unstar clears all) | `STORE +FLAGS (\Flagged)` |
| Unstar | All of its messages | `STORE -FLAGS (\Flagged)` |
| Mark read / unread | All of its messages / the newest | `\Seen` |
| Move to *folder* | Its messages in the current view's folder | `MOVE` to that folder |

Without `MOVE`, a move is `UID COPY`, `UID STORE +FLAGS (\Deleted)` and
`UID EXPUNGE` (which `UIDPLUS` guarantees affects only those UIDs).
Keywords such as `$Junk` are set only when the folder's `PERMANENTFLAGS`
allow keywords.

The same actions on a single message inside a conversation affect only
that message.

### 8.5 Optimism and undo

1. The SPA updates its own state at once and calls `POST /api/actions`.
2. The worker applies the change to the cache immediately, marking the
   affected rows as pending, then runs the IMAP operations on the
   foreground connection.
3. On success, pending marks clear. On failure, the cache rows are
   restored from the server, and the SPA receives `action_failed` and
   shows a toast; the screen returns to the truth (P1).

The worker keeps a per-folder queue: sync (§9.3) and actions never run
concurrently against the same folder, so a poll landing mid-move cannot
cache a message twice or clobber a pending mark. The undo registry is
in-memory; a Velo restart inside the window loses undo (the mail is
already where the user put it), which is acceptable and matches Gmail.

Every action except **delete forever** and **emptying Trash or Spam**
returns an `action_id` that can be undone for 30 seconds (the toast
shows **Undo** for the Gmail-like ~10 s; `z` works for the full
window). Emptying is expunge: after it, the messages are gone from the
server, and only raw-message caches could restore them, which Velo
does not promise — so it asks for confirmation first (§8.4) and offers
no Undo. Undo runs the inverse operations the planner produced. A moved
message is found again by the UID from `COPYUID`; if the server gave
none, by `UID SEARCH HEADER Message-ID` in the destination folder.

## 9. Cache

### 9.1 Storage layout

```
data_dir/
  velo.db                  users (incl. the user's SMTP login and sealed SMTP
                           password), sessions (incl. vault ciphertext),
                           settings, image-sender allowlist, secrets
  users/<user-hash>/
    cache.db               this user's cache and search index
    uploads/               attachments for unsent drafts
```

`<user-hash>` is the hex SHA-256 of the user key (IMAP host, port,
username), so user input never forms a path (P4). Directories are `0700`
and files `0600`. Settings live in `velo.db`, not the cache, so clearing
the cache never loses them.

**Moving the mail server.** The user key contains the IMAP host, so an
operator who moves mail (new host or port) gets new user identities and
old settings orphaned — a real event for self-hosters. Velo therefore
supports a rename list in the config:

```toml
[[user_migration]]
from = "imap.old.example.com:993"
to   = "imap.example.com:993"
```

On sign-in, if the key's host matches a `from`, Velo adopts the `to`
user's settings and deletes the `from` user's cache directory; two keys
never map to the same live user afterwards. A username change is not
handled (it is a different mailbox); only host and port are.

### 9.2 Schema (cache.db)

```sql
folders(id, name, delim, role, parent_id, subscribed,
        uidvalidity, uidnext, highestmodseq, total, unread,
        oldest_synced_uid)                 -- backfill progress
messages(id, folder_id, uid, modseq, flags, keywords,
         message_id, in_reply_to, refs, thread_id,
         internal_date, date, from_name, from_addr, to_json, cc_json,
         reply_to, subject, snippet, size, has_attachment, body_state,
         pending,                          -- optimistic change not yet confirmed
         UNIQUE(folder_id, uid))
threads(id, key, subject_norm, last_date, message_count)
thread_refs(ref_id PRIMARY KEY, thread_id) -- every Message-ID seen or referenced
bodies(message_rowid PRIMARY KEY, text, mime)  -- text for search; mime = deflated raw message if ≤ 2 MiB
parts(message_rowid, part, filename, content_type, size, content_id, inline)
addresses(addr PRIMARY KEY, name, sent_count, recv_count, last_seen)
message_fts USING fts5(subject, from_text, to_text, body,
                       content='', contentless_delete=1,
                       tokenize='unicode61 remove_diacritics 2')
meta(key PRIMARY KEY, value)               -- schema version
```

`contentless_delete=1` requires SQLite ≥ 3.43 (modernc.org/sqlite
tracks recent releases); without it, rows cannot be removed from a
contentless FTS table, and the index would rot as messages are expunged
or moved. The alternative — an external-content table joined to
`messages` — buys nothing here, because the body text lives in `bodies`
anyway and headers are re-indexed from source rows on rebuild.

**Metadata outranks bytes.** Headers, envelopes, threading data and
parts listings are small and are never evicted while a folder is synced,
so lists, folder chips and search-by-header stay fast on a wholly backfilled
mailbox regardless of `body_days`. Only `bodies` (text and raw MIME) is
bounded, by age and by size; attachment bytes downloaded on their own are
never stored. A message whose body has been evicted is fully functional —
it is simply fetched from the server when opened. Body text is searched
locally for stored bodies and on the server for the rest (§11.2). Removing a
body removes its words from the index and keeps the header terms.

- **`body_disk_mb`** caps each user's stored text and raw MIME, as stored
  (compressed). The write that crosses it evicts oldest-first (by
  `internal_date`) until nine tenths remain, sparing the message being
  opened. It counts body bytes only, not the rest of `cache.db`; SQLite
  reuses the freed pages rather than shrinking the file.
- **`body_days`**: bodies of older messages are not prefetched or stored,
  and each sync pass removes any that have aged past it.

Neither limit delays or refuses an open: the reply to the body fetch carries
the message, whether or not the cache goes on to keep it.

Schema changes do not migrate: a cache with an old schema version is
deleted and rebuilt, because the cache is disposable (P1, P8). `velo.db`
uses ordinary forward migrations.

### 9.3 Sync

On worker start, and then on every trigger, the worker syncs folders:

1. **Folder list.** `LIST` with `SPECIAL-USE` and, where supported,
   `RETURN (STATUS (MESSAGES UNSEEN UIDNEXT UIDVALIDITY HIGHESTMODSEQ))`.
   New folders are added, vanished ones removed, roles assigned.
2. **Validity.** If a folder's `UIDVALIDITY` changed, its cached messages
   are dropped and it is synced from scratch.
3. **Changes to known messages.**
   - With `QRESYNC`: `SELECT ... (QRESYNC (uidvalidity modseq))`, applying
     `VANISHED` and changed `FETCH` responses.
   - With `CONDSTORE` only: `UID FETCH 1:* (FLAGS) (CHANGEDSINCE modseq)`,
     plus `UID SEARCH ALL` compared against cached UIDs for expunges.
   - With neither: flags of the newest 2,000 cached messages are
     re-fetched, and expunges found with `UID SEARCH ALL`.
4. **New messages.** `UID FETCH <uidnext>:*` for `UID FLAGS INTERNALDATE
   RFC822.SIZE ENVELOPE BODYSTRUCTURE` and the `References` and
   `In-Reply-To` headers, newest first, in batches of 200. Each message
   is threaded (§10), added to the FTS index, and contributes to
   `addresses`.
5. **Backfill.** Older messages are fetched the same way, newest first,
   on the background connection, until every folder is complete.
6. **Bodies.** Each pass starts by applying `body_days` and `body_disk_mb`
   (§9.2). It downloads no bodies: they are cached only by opening a
   message or a draft, or by the list-page prefetch (§9.4).

Order matters for first sign-in: the newest 50 Inbox headers and their
snippets are fetched before anything else and announced with a `changed`
event, so the inbox appears within seconds; then other role folders, then the rest, then backfill (P6).

**Triggers.** `IDLE` notifications on the Inbox; a poll of all folders
every 2 minutes while the worker runs; an immediate sync of affected
folders after Velo's own actions and sends; and the SPA's refresh button.

**Unchanged folders are skipped.** Step 1's `STATUS` already says whether a
folder moved. A folder whose `UIDVALIDITY`, `UIDNEXT`, `MESSAGES` and
`UNSEEN` (and `HIGHESTMODSEQ` with CONDSTORE) are exactly what its last
completed pass saw is not selected, so steps 3 and 4 issue no `SELECT`,
flag `FETCH` or expunge `SEARCH` for it; backfill (step 5) is separate and
continues as before. New mail changes `UIDNEXT` and `MESSAGES`, an
expunge changes `MESSAGES`, and with CONDSTORE any flag change moves
`HIGHESTMODSEQ`. Without CONDSTORE a flag change that leaves `UNSEEN`
alone (starred, answered, a keyword) is invisible to `STATUS`, so every
folder is resynced in full at least every 10 minutes (every hour with
CONDSTORE, as a safety net). What a folder last synced against is kept in
memory and written only after the folder's work succeeds, so a failed pass
retries the folder it died in, and a restarted worker does one full pass.

### 9.4 Bodies on demand

- A list page whose rows lack snippets, or a conversation whose messages do,
  triggers a foreground fetch of the first 2 KiB of each first inline text part
  (`BODY.PEEK`, batched by folder and part), ahead of the body prefetch. Where
  those bytes hold no text (HTML that opens with a large style block), up to
  32 KiB is read, then the other text type. Messages are read ten at a time,
  so an open waits for at most one such step. A message found to have no text
  is not asked for again while the worker runs, and neither are those left
  over when a page holds more unreadable structures than the worker will
  reconnect to isolate. A body fetched anyway fills the
  snippet itself. A snippet is metadata (§9.2): it survives body eviction and
  header re-syncs, and goes only with its row.
- A list page also prefetches up to its first 25 uncached messages. It
  skips mail older than `body_days`, and mail no newer than what
  `body_disk_mb` has already evicted since the worker started, so a full
  cache does not fetch the same messages over and over.
- Opening a message fetches the full message if it is not cached, stores
  it (up to 2 MiB raw, deflated), and parses it. Larger messages store
  only text parts; their attachments are streamed from the server on
  download.
- Whatever is stored gets its search text into `bodies.text` (§11.2) after
  the reply, so no open waits for it. Nothing is downloaded for search. A
  body cached without text (by an earlier release, or a worker that stopped
  in between) is indexed by the next worker when nothing else is waiting, one
  at a time.

### 9.5 Lifetime

- A cache not used for `cache_idle_days` is deleted by a daily sweep.
- **Clear Velo's copy of my mail** in Settings deletes the user's cache
  and rebuilds it.
- Deleting `users/` while Velo is stopped loses nothing but sync time.

### 9.6 At-rest protection

The cache is not encrypted by Velo in this version. Mail is as sensitive
as the mailbox it came from, and the operator is expected to keep
`data_dir` on encrypted storage. Encrypting it with keys held only while
the user is signed in is possible in principle, but a search index that
works on encrypted pages needs SQLite encryption (cgo, SQLCipher) or a
custom design, which conflicts with P8 for now. See §23.

## 10. Conversations

Conversations are assigned at ingest by `internal/thread`, which follows
Gmail's rules closely enough that conversations group as Gmail users
expect (P5):

1. A message's reference set is its `Message-ID`, `In-Reply-To`, and the
   last 20 entries of `References`. Messages without a `Message-ID` get a
   synthetic one hashed from date, sender and subject.
2. The **normalized subject** strips reply and forward prefixes from a
   **fixed, closed list** (`Re:`, `Fwd:`, `Fw:`, `Aw:`, `Wg:`, `Sv:`,
   `Vs:`, `Antw:`, `Réf:`, `回复:`), list tags in square brackets, and
   whitespace. The list is deliberately closed: adding a language later
   is a decision, not a drip of pull requests, and an unknown prefix
   simply fails to match, so the message starts a conversation of its own.
3. The message joins the conversation of any referenced id found in
   `thread_refs` **whose normalized subject matches**. As in Gmail, a
   reply with a changed subject starts a new conversation.
4. If references match two conversations with the same subject, they are
   merged into the older one.
5. A message with no references but a reply prefix joins the newest
   conversation with the same normalized subject, a shared participant,
   and activity within the last 14 days.
6. A conversation holds at most 100 messages; the 101st starts a new one,
   as in Gmail.
7. All of the message's reference ids are recorded in `thread_refs`, so a
   reply that arrives before its parent still finds its conversation.

A conversation's `key` (used in URLs) is derived from the hash of the
thread's **root message id**: the `Message-ID` of the oldest message in
the conversation *as first seen*. The root id is fixed when the thread
row is created and is **not** recomputed afterwards, so a late-arriving
older parent or a merge does not change the key of an existing
conversation — a conversation's URL stays valid for its lifetime. A
merge adopts the older conversation's key; the newer key still resolves
by searching for the root `Message-ID` (`rfc822msgid:`) and redirecting
(§14.1). An unknown key likewise falls back to that search. Keys are
thus stable in-session and, because they hash only a `Message-ID`, they
usually survive a cache rebuild too.

In the conversation view, copies of one `Message-ID` in several folders
(a sent message also in All Mail, say) are shown once, with folder chips
from every copy.

## 11. Search

### 11.1 Query language

`internal/search` parses Gmail's syntax into an expression tree:

| Syntax | Meaning |
|---|---|
| `word`, `"exact phrase"` | Subject, participants or body |
| `from:` `to:` `cc:` `bcc:` | Address or name |
| `subject:` | Subject |
| `has:attachment`, `filename:` | Attachments |
| `is:unread` `is:read` `is:starred` | Flags |
| `in:inbox` `in:sent` `in:drafts` `in:spam` `in:trash` `in:anywhere` | Folder role |
| `label:` | Folder by name — kept because Gmail users type it; it means the same as the folder views |
| `before:` `after:` (`YYYY/MM/DD`) | Date |
| `older_than:` `newer_than:` (`7d`, `2m`, `1y`) | Relative date |
| `larger:` `smaller:` (`5M`, `200K`) | Size |
| `rfc822msgid:` | Message-ID |
| `OR`, `-term`, `( )` | Boolean structure |

The default scope is All Mail (no Spam or Trash), as in Gmail. Unknown
operators are treated as text, never as errors.
### 11.2 Execution

The tree becomes one SQL query: text terms as an FTS5 `MATCH` and
everything else as `WHERE` clauses, grouped into conversations and
sorted by date. This covers every cached header and every message whose
body text is cached, so those appear before the server answers.

Body text is what a reader can see in the message: every inline
`text/plain` and `text/html` part, both sides of an alternative (the server
matches a word in either), and forwarded `message/rfc822` messages, even
when attached. Attachments are not body text. It is cut at 131,072
characters per message. A text-only over-cap body (§9.4) holds the HTML
alternative alone where there are two.

A search also asks the mail server, unless it has no text term, or the
cache can answer it: only `from:` `to:` `cc:` `subject:` terms (plus
dates, size, flags, attachment and folder terms) **and** every folder's
headers backfilled. A bare word or phrase, and `bcc:`, always go to the
server.

The server pass translates the tree to IMAP `UID SEARCH` for each folder
in scope and **downloads no message bodies**. Only what IMAP can express
goes server-side (`has:attachment` and `filename:` cannot be expressed
and are evaluated locally against `parts`). It runs outside the worker's
job loop on a part connection (§6.5), so it never delays opening a
message; opening a result fetches that one message. Hits the cache has
never seen (new mail, or mail not yet backfilled) have their headers
fetched and threaded by the loop, 50 at a time and at most 500 per pass.
There is one pass per user: the same query joins it and a different one
cancels it.

The worker keeps the matching row ids in memory for the eight most recent
queries. The page is the local query, or any held hit that also satisfies
the terms with no text in them (dates, size, flags, attachments). The
server matches substrings, headers and attachments that the local index
does not hold, so the index cannot rule a word out of a message: once a
server answer is held, a negated word matches only what the server
matched.

With no answer held, the SPA shows "Searching older mail…"; with one, the
pass refreshes it quietly. `search_more` is published once every folder
has answered, with `merged` true when the set differs from the one held.
A failed, cancelled or capped pass publishes nothing and keeps the
previous set.

### 11.3 Search form

The dropdown under the search bar (From, To, Subject, Has the words,
Doesn't have, Size, Date within, Search in, Has attachment) builds a
query string and puts it in the search bar, so users learn the syntax by
using the form, as in Gmail (P5).

## 12. Sending

### 12.1 Drafts

- Compose state lives in the SPA. It is saved with `PUT
  /api/drafts/{key}` 2 seconds after the user stops typing, and when the
  window is closed or minimized. Saves come in two kinds: an
  **autosave** (typing pauses) and a **full save** (window closed or
  minimized, navigation away, attachment set changed, or send).
- Each save builds the message (§12.2) and `APPEND`s it to `drafts` with
  `\Draft \Seen`, then deletes the previous copy by UID — unless
  another client changed it (below). The `Message-ID` stays the same
  across saves, so the draft is one message that changes, wherever it
  is viewed (P1).
- **Size gate.** A full save always builds the complete message,
  attachments included. An autosave `APPEND`s the draft **without
  attachments** whenever the built message would exceed
  `draft_autosave_mb` (default 1 MiB) — which covers every ordinary
  text draft in full. Attachments are uploaded separately (`POST
  /api/uploads`) to the user's `uploads/` directory and referenced by id
  in the compose state; they reach the server-side draft on the next
  full save. The SPA warns once when an autosave skips attachments
  ("Attachments are added when you close or send this draft") and shows
  a badge in the compose window while the server copy lacks them.
- **Two clients, one draft.** If another client edited the same draft
  (its UID changed or the draft vanished), Velo does not delete the
  other copy: the new save is `APPEND`ed without deleting the previous
  UID, and the SPA shows "Draft was changed elsewhere; a copy was
  kept". A duplicate draft is the safe outcome; deleting someone else's
  edit is not.
- Opening an existing draft from Drafts parses it back into compose
  state; its attachments are referenced in place on the server. Uploads
  not used by any draft are deleted after 24 hours.
  A list row can outlive the copy it names (a later save, possibly from
  another tab or client), so the SPA opens a draft with the row's
  `messageId` as well as its id, and the server finds the live copy in
  Drafts by `Message-ID`, keeping the row's own copy when it is still
  there. A draft with no live copy is a 404.
- **Discard.** The compose window closes at once and the delete runs in
  the background (`DELETE /api/drafts/{key}` answers 204 when the delete
  is queued, not done). The SPA hides the draft's row, and takes it off
  the Drafts count, immediately, and puts both back, with an error
  toast, if the delete fails; a reload while the delete is pending does
  not bring the row back. A Drafts row in `GET /api/threads` carries the
  draft's `messageId` (and no other row does): every save appends a new
  copy, so the row id and UID change while the `Message-ID` does not, and
  it is the identity the save response already gave the SPA. The SPA
  finds the row to hide by that `Message-ID`, so a draft composed or
  autosaved in this session is hidden the same way as one reopened from
  the list.
- **Discard while a save is in flight.** The delete names the copy it
  removes (the key alone maps to none, so the server has no
  delete-by-key), so a discard that arrives while a save is still in
  flight cannot name it yet. The window still closes at once and takes
  no further action: from that moment no autosave, full save, minimize,
  close, attachment change or send starts, and a reply to a save
  already in flight changes nothing in the window (no error, notice or
  flag). When the in-flight saves have settled, the SPA deletes the
  newest copy any of them returned (or the last known one if they all
  failed), and only then hides the row, as above. A save that failed
  with no copy ever made needs no delete.

### 12.2 Building the message

- Structure: `multipart/mixed` containing `multipart/alternative`
  (`text/plain`, `text/html`) and the attachments. Plain-text mode sends
  only `text/plain`.
- The `text/plain` part is generated from the editor's HTML, with links
  shown as `text <url>` and quotes prefixed with `> `. Every line break
  the editor shows is one line of the text, including runs of blank
  lines. In plain-text mode, text typed in the plain editor is sent as
  typed: spaces, indentation, blank lines and quote markers are
  unchanged.
- Headers: `From` (the sender name and the sending address from Settings,
  which is the IMAP username when none is set, §5.6), `To`, `Cc`,
  `Subject` (RFC 2047 encoded), `Date`, `Message-ID`
  (`<random@from-domain>`), `MIME-Version`, and for replies `In-Reply-To`
  and `References` (parent's `References` plus its `Message-ID`, trimmed
  to the newest 20). `Bcc` appears only on the Drafts and Sent copies.
  No `User-Agent` header.
- Replies quote the original below an attribution line ("On Tue, 3 Mar
  2026 at 14:02, Ann Lee <ann@example.com> wrote:"), as Gmail does, and
  forwards include Gmail's "Forwarded message" header block and the
  original attachments.
- The total size is checked against `attachment_mb` and the SMTP server's
  `SIZE` limit before sending.

### 12.3 Send and Undo Send

1. `POST /api/drafts/{key}/send` saves the final draft to the server
   first, so the message exists on the mail server before anything else
   happens (P1).
2. The send goes into the worker's in-memory outbox with a deadline of
   now plus the user's Undo Send delay (5, 10, 20 or 30 s; default 5).
3. The SPA shows "Sending…", then "Message sent. **Undo** · **View
   message**", as Gmail does.
4. **Undo** before the deadline removes the send from the outbox and
   reopens the draft in a compose window.
5. At the deadline the worker submits over SMTP: `MAIL FROM`, `RCPT TO`
   for every To, Cc and Bcc address, and `DATA` with `Bcc` removed. The
   submission starts at the deadline on its own, even while a sync pass is
   running: it needs no IMAP connection, so it never waits for the pass.
6. Then (§12.4) it files the sent copy and deletes the draft. This runs on
   the worker loop, so during a sync pass it happens at the pass's next IMAP
   command boundary rather than after the whole pass.

Failure handling:

- **SMTP refuses** (or some recipients are refused): nothing is sent,
  the draft stays in Drafts, and the SPA gets `send` with state `failed`,
  a closed `code` and a short safe text, with a toast offering **Open
  draft**. The worker classifies every failure once, at the step it
  happened in (§18), and logs it (§16, §17). The mail server's own reply
  text never reaches the SPA (P2).
- **Velo crashes during the undo window**: the outbox is lost, the
  message is still in Drafts, and the user sees it unsent. Nothing is
  lost and nothing is sent twice.
- **Graceful shutdown**: pending sends are submitted immediately rather
  than held. The user pressed Send; delivering early is better than
  leaving a draft they believe was sent.
- **Crash after SMTP succeeds but before the draft is deleted**: the
  draft remains alongside the sent message. A stale draft is acceptable;
  a double send is not.

### 12.4 After sending

- **Sent copy.** Unless the server files sent mail itself, Velo `APPEND`s
  the message to `sent` with `\Seen`. `saves_sent = "auto"` treats Gmail
  (`X-GM-EXT-1`) as filing its own and everything else as not.
- **Replied flag.** The original gets `\Answered` (or `$Forwarded` for a
  forward).
- **Draft.** Deleted by UID.
- **Addresses.** Recipients' `sent_count` is incremented for
  autocomplete.

### 12.5 Autocomplete

`GET /api/contacts?q=` matches prefixes of names and addresses in
`addresses`, ranked by `3 × sent_count + recv_count`, decayed by age of
`last_seen`. Received addresses come only from folders other than `junk`
and `trash`. Ten results at most.

## 13. Rendering untrusted mail

Every step here exists because of P3. Defences are layered: any one
failing is not enough to compromise the user.

### 13.1 Parsing and choosing a part

The message is parsed with `go-message`, decoding charsets to UTF-8. The
`text/html` alternative is preferred; otherwise `text/plain` is
converted to HTML (escaped, `format=flowed` honoured, URLs linked, line
breaks kept).

### 13.2 Sanitizing

- An allowlist policy (bluemonday) keeps structural and formatting
  elements and attributes used by real mail: tables and their layout
  attributes, `font`, `center`, images, lists, `style` attributes.
- Removed: scripts, event handler attributes, `iframe`, `object`,
  `embed`, `form` and its controls, `base`, `meta`, `link`, SVG and
  MathML, and any URL scheme other than `http`, `https`, `mailto` and
  `cid`.
- `<style>` blocks and `style` attributes are kept after a CSS pass:
  `@import`, `@font-face` sources, `expression()`, `behavior` and
  `-moz-binding` are removed, and every `url()` goes through the same
  rewriting as images.
- A rewriting pass (`x/net/html`) then:
  - points `cid:` references at `/api/messages/{id}/parts/{part}`
    (inline images are part of the message and always shown);
  - replaces remote image and CSS URLs with the image proxy if images
    are allowed for this message, or with nothing if not (§13.3);
  - gives links `target="_blank" rel="noopener noreferrer"`.
- Quoted history in replies (Gmail's `gmail_quote`, `blockquote type=cite`
  and common equivalents) is wrapped so the SPA can collapse it behind
  "•••", as Gmail does.

### 13.3 Remote images

- By default remote images are not loaded. The SPA shows "Images in this
  message are hidden. **Display images below** · **Always display images
  from sender@example.com**", as in Gmail with "Ask before displaying".
  The setting "Always display external images" removes the question.
- Allowed images load through `/api/img?u=<url>&s=<hmac>`, never directly
  from the browser, so senders never see the user's IP address or browser.
  The HMAC (keyed by a server secret, scoped to the user) stops the proxy
  from being used for anything but URLs Velo itself wrote.
- The proxy fetches with the network guard's address rules (§6.3) —
  one resolve, dial the vetted address, refuse anything non-global — but
  not its port list: it only ever fetches `http` and `https` URLs, so
  the ports are 80 and 443 by construction. It follows at most
  `limits.image_redirect_hops` extra redirects, never changes the
  scheme, and sends every redirect hop back through the same guarded
  dial. Zero disables redirects; the default is two extra hops.
  `GET` only, no cookies or referrer, a 10 s timeout and a 10 MiB
  limit. It returns only responses whose sniffed type is an image, with
  `Content-Security-Policy: default-src 'none'; sandbox` and
  `X-Content-Type-Options: nosniff`.

### 13.4 Isolation in the page

Each message body is shown in an `iframe` loaded from
`/api/messages/{id}/html`:

- `sandbox="allow-same-origin allow-popups
  allow-popups-to-escape-sandbox"`. Without `allow-scripts`, nothing in
  the message can run, so `allow-same-origin` is safe and lets the SPA
  size the frame to its content.
- The frame is exactly as tall as the message. Senders often ship
  `html{height:100%}` (even `!important`), which would pin the document to
  the frame's own height and leave a thin box showing the top of the
  message, so the SPA overrides `height` and `min-height` on the frame's
  `html` and `body` with inline `!important` values before measuring.
- The response carries its own strict CSP: `default-src 'none';
  img-src 'self' data:; style-src 'unsafe-inline'; font-src data:;
  sandbox allow-same-origin allow-popups allow-popups-to-escape-sandbox`,
  so it is equally safe if opened directly in a tab.
- `Referrer-Policy: no-referrer`.
- Printing a message (§15.4.1) prints this same frame as it is: it adds no
  frame, no request and no sandbox flag. The only thing done to the frame
  is the parent adjusting its size and adding inert text and style to its
  document while the print dialog is open, as it already does to size the
  frame and fold quotes.
- Message bodies render on a white "paper" surface in dark mode as well,
  because most HTML mail assumes a white background. Velo does not try
  to invert senders' colours.

### 13.5 Attachments

- Downloads are served with `Content-Disposition: attachment` (RFC 6266
  filenames), `X-Content-Type-Options: nosniff` and a sandboxing CSP.
- Images are previewed in a lightbox; PDFs in the browser's own viewer
  inside a sandboxed frame. Every other type, HTML included, is
  download-only.
- **Show original** serves the raw message as `text/plain`, and
  **Download message** as `.eml`.
- Everything here is `no-store` except an inline image part, which the
  browser may keep privately for five minutes (`Cache-Control: private,
  max-age=300`, `Vary: Cookie`), so reopening a message does not refetch
  each `cid:` image from the mail server (§6.5).

## 14. HTTP API

### 14.1 Conventions

- JSON in and out, under `/api/`. Errors are `{"error": {"code",
  "message"}}` with a fitting status; `message` is written to be shown to
  the user.
- `401` with code `signed_out` means the session is gone; the SPA shows
  sign-in and keeps any unsaved compose state in memory to save after.
- Ids in URLs are opaque strings; thread keys are described in §10. An
  unknown thread key is not a `404`: the thread is looked up by its root
  `Message-ID` (§10) and the URL redirected to the conversation's
  current key, so bookmarks survive merges.
- Every other path serves the SPA's `index.html`, so URLs such as
  `/inbox/<key>` can be bookmarked and reloaded.

### 14.2 Endpoints

| Method and path | Purpose |
|---|---|
| `POST /api/session` | Sign in (§5.1) |
| `GET /api/session` | Current user, settings, server features (e.g. whether Archive exists), whether separate SMTP credentials are set (`smtpCredentialsSet`), whether a separate SMTP password is stored (`smtpPasswordSet`), the separate SMTP username if any, and whether those credentials are also stored for the user so other browsers get them (`smtpRoaming`; false with credentials set means this browser only) (§5.6) |
| `DELETE /api/session` | Sign out; `?others=1` signs out all other sessions |
| `GET /api/discover?email=` | SRV prefill for custom servers (§5.1); callable without a session (it is used on the sign-in page) but rate-limited per IP under the sign-in limits (§5.4) and returns only resolved host/port triples, never an error that distinguishes existing domains |
| `GET /api/folders` | Folders with role, hierarchy, total and unread counts |
| `POST /api/folders` · `PATCH /api/folders/{id}` · `DELETE /api/folders/{id}` | Create, rename or move, delete (with `?force=1` to delete a non-empty folder after the SPA has confirmed) |
| `GET /api/threads?view=&q=&page=&size=` | One page of conversations (or messages, with conversation view off): `{total, items}` |
| `GET /api/threads/{key}` | A conversation: messages, headers, folders, part lists |
| `GET /api/messages/{id}/html` | Sanitized body for the iframe (§13.4); `?images=1` allows remote images |
| `GET /api/messages/{id}/parts/{part}` | Attachment or inline part |
| `GET /api/messages/{id}/raw` | Show original / download `.eml` |
| `POST /api/actions` | `{op, threads?, messages?, view, target?}` → `{action_id}` (§8.4) |
| `POST /api/actions/{id}/undo` | Undo (§8.5) |
| `POST /api/uploads` | Upload an attachment (multipart) → `{upload_id, name, size, type}` |
| `PUT /api/drafts/{key}` · `DELETE /api/drafts/{key}` | Save or discard a draft (§12.1) |
| `POST /api/drafts/{key}/send` | Send with undo window → `{send_id, deadline}` |
| `POST /api/sends/{id}/undo` | Undo Send |
| `GET /api/contacts?q=` | Autocomplete (§12.5) |
| `GET /api/settings` · `PATCH /api/settings` | User settings, including the sender name and the sending address (`senderAddress`, §5.6); an invalid sending address is a 400 `invalid_request` |
| `PUT /api/smtp_credentials` · `DELETE /api/smtp_credentials` | Set (`{username, password}`, either may be blank but not both; an omitted `password` keeps the saved one and changes only the username) or clear the separate SMTP username and password, for the session and for the user (§5.6) |
| `POST /api/senders/{addr}/images` | Always display images from this sender |
| `DELETE /api/senders/{addr}/images` | Stop always displaying images from this sender |
| `GET /api/cache` | Cache status: cached messages against the server's counts at the last sync, overall and per folder, with conversation, contact, body, attachment and size totals, and the `body_disk_mb` cap |
| `DELETE /api/cache` | Clear Velo's copy of my mail (§9.5) |
| `GET /api/img?u=&s=` | Image proxy (§13.3) |
| `GET /api/events` | Event stream (§14.3) |
| `GET /healthz` | Liveness, for the operator |

Pagination is by page number, as Gmail's "1–50 of 2,345" is (P5). Page
size comes from Settings (25, 50 or 100).

### 14.3 Events

`GET /api/events` is a Server-Sent Events stream; the browser reconnects
on its own. Velo sends a comment every 25 s to keep proxies from closing
it. Events are hints to refetch, not data to apply, so a missed event
costs at most a stale screen until the next one:

| Event | Data | SPA does |
|---|---|---|
| `counts` | `{folders: [{id, total, unread}]}` | Updates navigation and tab title |
| `changed` | `{threads: [key], folders: [id]}` | Drops affected cached pages and conversations; refetches the visible one if affected. A star, unstar or their undo publishes it as soon as the cache is updated, ahead of the `STORE`. Mark read, mark unread, their undo and mark-read-on-open publish it after the `STORE`. Re-reading the conversation on screen does not mark it read, except for mail that has arrived since it was shown, and not even then while a message already shown is unread |
| `sync` | `{phase, done, total}` | Shows first-sync progress quietly in the list footer |
| `action_failed` | `{action_id, message}` | Toast, refetch |
| `send` | `{send_id, state, message?, code?, draft?}` | Toast on `failed`, worded from `code` (§18); "View message" link on `sent` |
| `search_more` | `{query, merged}` | Drops the "Searching older mail…" notice; refetches results if `merged` and still showing that query |
| `signed_out` | `{reason}` | Shows sign-in |

## 15. Web application

### 15.1 Stack and structure

- Preact with signals for state, TypeScript, Vite. Routing is a small
  history-API router written for Velo; no routing library.
- The compose editor (TipTap) is loaded on first use of compose or reply,
  keeping the first load small.
- Every asset (fonts, icons, scripts) is served by Velo. The app makes no
  request to any third party, so nobody but the operator learns who uses
  it (P4).
- Client-side cache: recently viewed pages and conversations are kept in
  memory, so Back is instant; the next and previous conversation are
  prefetched while one is open, and a list row is prefetched after 150 ms
  of hover (P6).
- UI strings live in one message catalogue from day one. This version
  ships English; dates and numbers are formatted with `Intl` in the
  browser's locale.

### 15.2 Layout

Routes: `/inbox`, `/starred`, `/sent`, `/drafts`, `/all`, `/spam`,
`/trash`, `/folder/<name>`, `/search/<query>`, `/settings/<tab>` and
`/status` (cache status, shown in place of the list as settings are). The
mail views are each optionally followed by `/<thread-key>`; pages as `/inbox/p2`.

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ ≡  Velo       [ Search mail                                     ▾ ]  ?  ⚙  A │ top bar
├────────────┬─────────────────────────────────────────────────────────────────┤
│ [Compose]  │ ☐▾  ⟳  ⋮                                    1–50 of 2,345  ‹  › │ toolbar
│            ├─────────────────────────────────────────────────────────────────┤
│ Inbox   12 │ ☐ ☆  Ann Lee, me 3   Lunch Friday — Sounds good, see…   2:14 PM │
│ Starred    │ ☐ ☆  GitHub          [ci] Build passed — All checks h…  1:02 PM │
│ Sent       │ ☐ ★  Bo Chen         Q3 plan — Attached is the dra…  @    Mar 4 │
│ Drafts   2 │  …                                                              │
│ All Mail   │                                                                 │
│ Spam       │                                                                 │
│ Trash      │                                         ┌ New Message ── _ ⤢ × ┐│
│ Folders  + │                                         │ To                   ││
│  Projects  │                                         │ Subject              ││
│   Velo     │                                         │                      ││
└────────────┴─────────────────────────────────────────┴──────────────────────┴┘
```

- **Top bar**: menu button (collapses the navigation to an icon rail),
  wordmark, search field with the search-form dropdown, help, cache status,
  settings (on narrow screens cache status moves into the account menu),
  and an account menu (address, sign out).
- **Navigation**: Compose, the role views (unread counts on Inbox and
  folders, the total on Drafts, as in Gmail), then folders as a
  collapsible tree with a `+` to create one. Dropping conversations on a
  folder moves them; the picker reachable from **Move to** also creates
  folders.
- **Toolbar**: select menu (All, None, Read, Unread, Starred, Unstarred),
  refresh, more; when a selection exists, the action buttons replace
  refresh: Archive, Delete, Mark as read/unread, Move to,
  more. Pagination on the right.
- **Toasts** appear bottom-left, carry Undo where it applies, and stay
  for 10 s.
- **Title**: "Inbox (12) – Velo".

### 15.3 Message list

- Row: checkbox, star, participants ("Ann Lee, me 3", unread names bold),
  subject and snippet, folder chips, attachment icon, date (time today,
  "Mar 4" this year, "3/4/25" before).
- Unread rows are bold on a white surface; read rows on a faintly tinted
  one, as Gmail distinguishes them.
- Hover reveals Archive, Delete, Mark as read/unread on the right in
  place of the date, as does keyboard focus. A tap is not a hover: one tap
  opens the row or toggles its checkbox, neither that nor the focus it
  leaves reveals them, and touch users act through the toolbar.
- **Selecting a range.** A plain click on a row's checkbox (or `x` on the
  active row) toggles that row and makes it the **anchor**. A shift-click
  on another row's checkbox, or anywhere on the row, selects the rows
  from the anchor to the clicked row, inclusive and in the displayed
  order, then moves the anchor to the clicked row. As in Gmail, the
  range takes the anchor's current state: a selected anchor selects the
  range, an unselected one deselects it. Rows outside the range keep
  their state. A shift-click on the row body selects and does not open
  the conversation (or, in Drafts, the draft); a plain click still
  opens it. Ctrl/Cmd-click has no list behaviour of its own and still
  opens the row. Shift-press on a row does not start a browser text
  selection. The anchor is a row key: with no anchor, or when the anchor
  is no longer on the page (it was archived, or the page or view
  changed), a shift-click acts as a plain click. `* a`/`* n` and the
  other `*` filters, Clear, and leaving the page also forget the anchor.
  A range reaches only the loaded page, the same rows `* a` selects, in
  both conversation and message lists.
- Drafts show "Draft" in red in the participants; drafts inside a
  conversation are counted and labelled.

### 15.4 Conversation view

- Replaces the list (Gmail's default; there is no split reading pane).
  The toolbar shows Back, the conversation actions and "‹ ›" to step
  through conversations.
- Subject heading with folder chips, then messages oldest first. Read
  older messages are collapsed to one line (sender, snippet, date); many
  collapsed messages fold into a "N older messages" divider. The newest
  and unread messages are expanded.
- Expanded message header: initial avatar, sender name and address,
  "to me ▾" disclosure of all recipients and headers, date with relative
  time, star, reply, and a more menu (Reply all, Forward, Delete this
  message, Mark unread from here, Show original, Download message).
- **Print** is a button in each expanded message's header (a printer icon
  labelled "Print"); it prints that one message and nothing else, as
  described in §15.4.1. It is disabled until the message body has loaded
  (and stays disabled if the body failed to load), and while that
  message's print dialog is open.
- Under the last message: **Reply**, **Reply all**, **Forward**, opening
  an inline compose (which becomes a docked window when popped out —
  popout arrives with step 7 of §21, not before). The three buttons are a
  labelled group ("Reply actions") pinned to the bottom edge of the
  scrolling pane while the end of the conversation is below the fold, so
  replying never needs a scroll to the end, as in Gmail; once the last
  message is in view the bar rests directly under it, and it never covers
  the inline compose. It acts on the newest message, as `r` / `a` / `f`
  do (§15.8), sits on the surface colour with a top rule in both themes,
  stays below toasts, dialogs and compose windows, and adds the device's
  safe-area inset on narrow screens (§15.9). It is absent while the
  conversation loads or fails to load.
- Starting a reply or forward scrolls the inline compose into view and
  puts focus where typing goes next: the start of the body for Reply and
  Reply all, the To field for Forward. Only that request does so; showing
  an already open draft again moves neither scroll nor focus.
- Opening a conversation marks it read, as in Gmail.

#### 15.4.1 Printing a message

Print is per message, never per conversation: with several messages
expanded, only the one whose button was pressed prints.

- **What prints**: a header block (From, To and Cc as `Name <address>`,
  or the bare address when there is no name, then Date in full with the
  weekday and time in the user's locale and zone, then Subject), the
  message body, then the attachment names and sizes. To and Cc lines are
  left out when empty. The header block carries no `Bcc`: a received
  message's Bcc is never shown (§12.2) and the header reads only those
  five fields, so Reply-To, folder chips and the avatar do not print.
  Attachment content, download links, Show original and every other
  control do not print.
- **What the paper shows is what the screen shows**: remote images print
  only if the reader has loaded them for this message (§13.3); folded
  quoted history stays folded and its "•••" toggle is not printed.
- **No new request and no new surface**: printing prints the message's own
  already-loaded body frame, with the same sandbox, CSP and
  `Referrer-Policy` as on screen (§13.4). It opens no second frame, so it
  fetches nothing: not the body again, and not a single image again
  through the proxy (§13.3), so a sender sees no extra hit from a print.
  Nothing about the sandbox or the CSP is relaxed for printing; the frame
  still has no `allow-scripts`, and there is no print dialog opened from
  inside the frame. The print dialog is opened by the SPA through an
  injected seam (TESTING §4.5), not by message content.
- **Layout**: when the dialog opens, the page is cut down by a print
  stylesheet to the one message: navigation, top bar, list, toolbar,
  toasts, compose windows, the pinned reply bar, the other messages, the
  screen header and the Show original / Download links are all removed,
  and the app's scroll panes and fixed heights are released so the message
  flows across as many pages as it needs. Paper is white and ink is black
  in both themes. Page margins are 18 mm. Only while printing is the body
  frame fixed at 6.5 inches wide, which fits both Letter and A4 inside
  those margins, so its content is measured at the width it prints at on
  a phone as well as on a desktop; it is given its full content height so
  it never scrolls or cuts, and the header block is placed at the top of
  the same frame so the header and the start of the message share the
  first page. A table or image wider than the page is shrunk to fit (never
  below 40 percent) rather than cut. Every change to the frame is undone
  when the dialog closes. The header block is added to the frame document
  as text with inline styles, not markup from the message.
- **Keyboard**: no new shortcut. `p` is already "previous message" and
  `⌘/Ctrl+P` is the browser's own print command, which prints the page as
  it stands rather than one message, so Velo does not take it over; the
  Print button is reachable by Tab like any other.
- The page is put back when the browser reports the dialog closed
  (`afterprint`); on a browser without that event it is put back as soon as
  `print()` returns. Either way, whether the dialog printed, was cancelled
  or failed to open, focus returns to the Print button.
- A message whose body is still loading, or failed to load, cannot be
  printed (the button is disabled), so an empty or error page is never
  printed.

### 15.5 Compose

- A docked window, 540 px wide, at the bottom right; further windows dock
  to its left. Its title bar shows "New Message" or the subject, and
  minimize, full-screen and close buttons. Close saves the draft.
  **Scope note**: docked windows and one compose at a time are the
  milestone-1 target; multiple simultaneous compose windows and popping
  an inline reply out into a window come later (§21), not at first
  release.
- Fields: To (with Cc and Bcc links), Subject, body. Recipients become
  chips; invalid addresses are marked before sending.
- **Enter starts the next line, not a new paragraph**, as in Gmail. Each
  line of the body is a `<div>` with no spacing around it, and an empty
  line is `<div><br></div>`. In a list, Enter makes the next item, and
  Enter on an empty item leaves the list. Paragraphs in quoted or pasted
  HTML keep their spacing. Pasting and copying plain text keep one
  newline per line.
- Bottom bar: **Send** (`⌘/Ctrl+Enter`), formatting options toggle
  (bold, italic, underline, font size, colour, lists, indent, quote,
  link, remove formatting), attach, insert link, more (plain-text mode),
  discard.
- Files dropped anywhere on the window attach. Pasted images become
  attachments, not remote links.
- The signature is inserted below the body, separated by `-- `, and
  above quoted text in replies.
- The quoted original is fetched after a reply or forward opens. It is
  added below whatever has been typed by then and the signature, never
  replacing them.

### 15.6 Keyboard shortcuts

On by default (intent decision), turned off in Settings. Ignored while
typing in a field, except the `⌘/Ctrl` combinations.

| Key | Action | Key | Action |
|---|---|---|---|
| `c` | Compose | `/` | Search |
| `j` / `k` | Older / newer conversation | `n` / `p` | Next / previous message in conversation |
| `o`, `Enter` | Open | `u` | Back to list |
| `e`, `y` | Archive | `#` | Delete |
| `?` | Show all shortcuts | `s` | Star / unstar |
| `x` | Select | `z` | Undo |
| `Shift+i` / `Shift+u` | Mark read / unread | `v`, `l` | Move to |
| `r` / `a` / `f` | Reply / reply all / forward | `[` / `]` | Archive and go newer / older |
| `g i` `g s` `g t` `g d` `g a` | Go to Inbox, Starred, Sent, Drafts, All Mail | `g l` | Go to folder |
| `* a` `* n` `* r` `* u` `* s` `* t` | Select all, none, read, unread, starred, unstarred | `.` | More actions menu |
| `⌘/Ctrl+Enter` | Send | `Esc` | Close dialog or leave field |

`l` ("Label as" in Gmail) opens the same folder picker as `v`, because a
message has one folder (intent: folders, not labels).

Printing a message has no shortcut (§15.4.1): `p` is taken, and
`⌘/Ctrl+P` belongs to the browser.

### 15.7 Visual design

The goal is P7: Gmail's familiar shape, with a quieter and more
deliberate finish of Velo's own.

- **Tokens** in CSS custom properties: neutrals in ten steps, one accent
  (a calm blue), and semantic colours for danger and warning only. Every
  colour has a light and dark value; the theme follows the system unless
  set in Settings.
- **Type**: Inter (variable, self-hosted), 14 px base for the list and
  message text, 22 px for conversation subjects, tabular numerals for
  counts and dates. Hierarchy through weight and colour, not size.
- **Space**: a 4 px grid. Density changes row height and padding only:
  Default 40 px, Comfortable 48 px, Compact 32 px.
- **Surfaces**: flat. Only floating things (compose windows, menus,
  toasts, dialogs) have shadows. Corner radius 8 px; the Compose button
  and search field are fully rounded.
- **Icons**: Material Symbols (Apache 2.0) outlined, as a self-hosted
  sprite of only the icons used. Gmail users already know what they mean
  (P5).
- **Motion**: 150 ms ease-out for menus, toasts and compose windows;
  nothing else moves. `prefers-reduced-motion` turns motion off.
- No Gmail logos, colours of the Gmail wordmark, or Google Sans (intent
  non-goal).

### 15.8 Accessibility

- Target WCAG 2.2 AA.
- The message list is a `grid` with a roving focus; selection and
  unread state are exposed to assistive technology. Focus moves to the
  conversation heading on open and back to the row on return.
- Every icon button has a label and a tooltip that includes its shortcut.
- Toasts are announced through a polite live region; errors through an
  assertive one.
- Contrast meets AA in both themes; the UI works at 200% zoom.
- Single-key shortcuts can be turned off (WCAG 2.1.4).

### 15.9 Smaller screens

- Below 1280 px the navigation starts collapsed to the icon rail.
- Below 768 px Velo is single-column: the list and conversation take the
  full width, navigation becomes a drawer, compose opens full-screen,
  and row hover actions move into the selection toolbar.

### 15.10 Performance budgets

| Measure | Budget |
|---|---|
| App shell JavaScript, gzipped, without the editor | ≤ 150 KB |
| List page or conversation from cache, server time p95, 100k-message mailbox | ≤ 50 ms |
| Local search, server time p95, 100k messages | ≤ 300 ms |
| First inbox page after first-ever sign-in | ≤ 3 s on a typical server |
| Action reflected on screen | Same frame (optimistic) |

The 100k-message budgets above are a stress test, not the design target:
the intent's scale is one to five users, and their mailboxes are more
likely to be 5k–50k messages. Search is allowed to take noticeably
longer than a list page (300 ms vs 50 ms) because it may consult the
mail server; the intent's "nearly as quickly as the inbox" is
interpreted as "local results on screen immediately, anything older
arriving under the 'Searching older mail' notice" (§11.2).

## 16. Security summary

Beyond §5, §6 and §13:

- **App headers**: `Content-Security-Policy: default-src 'self';
  script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self'
  data: blob:; frame-src 'self'; connect-src 'self'; object-src 'none';
  base-uri 'none'; form-action 'self'; frame-ancestors 'none'`,
  `Referrer-Policy: no-referrer`, `X-Content-Type-Options: nosniff`, a
  minimal `Permissions-Policy`, and HSTS when served over HTTPS.
- **Isolation (P4)**: every API handler resolves the user from the
  session and opens only that user's `cache.db`; there is no API that
  takes a user id. Image proxy HMACs are scoped to the user. Tests assert
  that one user's ids are unknown to another (§19).
- **Logging**: `slog` JSON to stderr; stdout carries only the startup
  config block (§17). Logs carry a short hash of the user
  key, never usernames, passwords, cookies, addresses, subjects or
  message content. IMAP and SMTP protocol traces exist only under
  `VELO_DEV=1` and redact authentication commands even then.
  Every failed send logs one `worker: send failed` record carrying the
  stage, the sending server's host and port (a server name, not a
  mailbox), the classified reason, the SMTP reply codes and a sanitized
  cause (§18). The cause has the sending and IMAP usernames and
  passwords replaced, percent escapes decoded first (so `alice%40host`
  is seen as an address), any address-shaped text replaced, including
  one split by whitespace around the `@`, base64-looking runs of 16 or
  more characters replaced (an `AUTH` echo), control characters and runs
  of whitespace collapsed and its length bounded;
  for `MAIL FROM` and `RCPT TO`, whose reply text names the address, only
  the reply codes are logged. The record never carries a recipient, a
  subject, a body, a Message-ID (it embeds the sender's domain) or a
  password.
- **Limits**: request bodies 1 MiB except uploads (`attachment_mb`);
  per-session API rate limit of 50 requests/s with bursts of 100.

## 17. Operations

- **Running**: `velo -config velo.toml`. On first start it creates
  `data_dir`, `velo.db`, and the server secret used to sign image proxy
  URLs. After loading, defaults and `VELO_*` overrides are applied and
  the effective config is printed once at startup (via `rubberneck`, §3)
  with all credential and secret fields masked. It is plain multi-line
  text on stdout, written before the server starts; the structured
  `slog` JSON logs go to stderr. A log collector that ingests both
  streams will see the config block as unstructured lines among the JSON
  records; route stdout separately or ignore it if that matters.
- **HTTPS**: Velo is designed to terminate TLS at the operator's proxy
  (nginx, Caddy, Apache), which also sets `X-Forwarded-For`; list such
  proxies in `http.trusted_proxies`. Built-in HTTPS (`[tls]`, §4.1)
  exists for operators without a proxy.
- **Container**: a distroless image with the binary, `data_dir` as a
  volume.
- **Shutdown**: on SIGINT or SIGTERM, Velo stops accepting requests,
  closes event streams, submits pending sends (§12.3), runs the changes
  still queued (or logs them as failed), logs out of IMAP, and exits
  within 30 s. A change already under way is cut off, so that pending
  sends keep their time; the next sync shows what the server did.
- **Backups**: `velo.db` holds what matters (users, settings,
  sessions). `users/` need not be backed up (P1).

## 18. Failure handling

| Situation | What the user sees |
|---|---|
| Mail server unreachable | Cached mail stays readable; a quiet banner says "Can't reach the mail server. Retrying…"; actions queue and fail with a toast after 30 s |
| Password changed elsewhere | Sign-in page with "Your mail password has changed. Sign in again." |
| Action refused by server | Toast with the reason; screen returns to the truth |
| Send refused | Toast with the reason for its class (below) and **Open draft**; message safe in Drafts |
| SMTP authentication refused | Toast: sending is blocked, sign-in untouched; offer to update SMTP credentials (§5.6) |
| Velo restarted | Next request starts the worker again; nothing to do unless the session expired; in-flight Undo windows are lost |
| Cache deleted | Rebuilt on next sign-in, inbox first |

### 18.1 Send failures

A send that the mail server refuses is classified once, in the worker, at
the step of the SMTP dialogue it failed in. The class is the `code` the
`send` event carries; the SPA words its toast from the code alone and
falls back to the event's own safe `message` for a code it does not
know. Server reply text never reaches the SPA (P2). Every class keeps
the draft in Drafts and offers **Open draft**, except `smtp_auth`, whose
action is **Update credentials** (§5.6).

| `code` | Cause | Toast |
|---|---|---|
| `smtp_auth` | `AUTH` refused (any reply to `AUTH`, 4xx included, because some servers answer a wrong password with 454), or the sending password could not be read | Sending is blocked: the mail server refused your sending login. Check your sending username and password. Your sign-in is unaffected. |
| `smtp_unreachable` | Name would not resolve, connection refused or unroutable, or the network guard refused a custom server (§6.3) | Couldn't reach the sending server. Check your connection and the server settings. It's still in Drafts. |
| `smtp_tls` | Certificate rejected (unknown authority, wrong name), TLS handshake failed, or STARTTLS not offered or refused | Couldn't make a secure connection to the sending server. Check its port and security settings. It's still in Drafts. |
| `smtp_timeout` | The server, or the send's time budget, ran out at any step | The sending server took too long to respond. Try again in a moment. It's still in Drafts. |
| `recipient_rejected` | A permanent refusal of `RCPT TO` | The mail server rejected a recipient. Check the addresses and try again. It's still in Drafts. |
| `sender_rejected` | A permanent refusal of `MAIL FROM` (the login may not send as this address) | The mail server won't send from this address. It's still in Drafts. |
| `message_rejected` | A permanent refusal of `DATA` or of the body, not for size (spam or policy) | The mail server rejected this message. It's still in Drafts. |
| `identity_rejected` | A permanent refusal of `DATA` or of the body saying the login is not authorized to send as the identity. Only the Amazon SES reply (`not authorized to perform ses:SendRawEmail` or `ses:SendEmail` on an `identity/` resource) is recognized; any other refusal, including an unverified-address one that may name a recipient, stays `message_rejected` | Sending is blocked: the mail server refused your sending identity. Check your sending address in Settings. It's still in Drafts. |
| `too_large` | The message is over the advertised `SIZE`, or the server answered 552 to `MAIL FROM` or the body | This message is too large for the mail server. It's still in Drafts. |
| `mail_server_error` | Everything else: a temporary (4xx) refusal, a server that offers no `AUTH`, a reply that is not SMTP (a port or mode mismatch), a dropped connection, a cancelled send | The mail server couldn't send this message. It's still in Drafts. |

The worker also records a finer `reason` in the log, never in the event:
`auth_rejected`, `auth_unavailable`, `credentials_unavailable`,
`no_starttls`, `certificate`, `tls_handshake`, `blocked_by_policy`,
`unreachable`, `timeout`, `recipient_rejected`, `sender_rejected`,
`policy_denied` (a refusal with a 5.7.x status, a relay or policy denial
that the recipient or sender wording would misdescribe),
`message_rejected`, `identity_rejected`, `too_large`, `protocol`, `server_error`, `canceled`,
`not_configured` and `unknown`. The stage is one of `credentials`, `dial`,
`tls`, `greeting`, `starttls`, `ehlo`, `auth`, `mail_from`, `rcpt_to`,
`data` or `submit`. A failure is logged at `warn` when the user or the
mail server can act on it and at `error` when it is a bug or a broken
deployment (`unknown`, `not_configured`, `credentials_unavailable`). A
send that is accepted logs `worker: send submitted` at `info`. A send
whose worker stopped before the outcome could be filed is still logged: a
failure as the usual `worker: send failed` record with `outcome=dropped`
(every record carries `outcome`, `failed` or `dropped`), a success as
`worker: send finished after the worker stopped`. No outcome is silent. A failed
action, undo or draft discard (the `action_failed` event) logs its cause
the same way.

## 19. Testing

**Go, unit (no mail server):**

- Action planner: every action × view × capability set (`MOVE`,
  `UIDPLUS` only, Gmail), including inverse operations for undo, and
  the no-undo actions (delete forever, empty Trash/Spam).
- Threading: fixtures of real header sets, including subject changes,
  out-of-order arrival, missing `Message-ID`, mailing-list tags, the
  100-message split and merges, and conversation-key stability across
  merges and late-arriving parents. The fixture set is capped at about
  100 cases and the subject-prefix list is the fixed one in §10;
  "closely enough that conversations group as Gmail users expect" is
  the bar, not byte-for-byte Gmail parity, and exotic cases beyond the
  corpus are documented rather than chased.
- Search parser and SQL/IMAP translation: every operator, negation,
  `OR`, grouping, malformed input; server-side translation only emits
  IMAP-expressible terms.
- Sanitizer: a corpus of hostile messages made of vendored third-party
  sets (H5SC, HTTPLeaks and DOMPurify's test suite, kept unmodified) and
  about 200 hand-written cases at most (CSS exfiltration, `url()` and
  `@import`, `javascript:` and data URL tricks, broken charsets); and
  hand-written HTML mail checked for layout survival with golden files.
  There is no corpus of real newsletters, because none with a usable
  license exists. Layout survival is therefore only as good as those
  hand-written messages, and exotic CSS that fails is documented, not
  chased indefinitely (P7 budgets one accent colour; perfection is not
  promised). See [TESTING.md](TESTING.md) §6.4.
- Drafts: the size gate (autosave skips attachments above
  `draft_autosave_mb`), the full-save triggers, and the two-clients
  conflict path (no delete of a changed-away draft).
- MIME building: round-trip of new messages, replies, forwards, plain
  text, non-ASCII headers and filenames.
- Vault: encryption round-trip, wrong key, moved ciphertext rejected,
  separate SMTP credentials (username and password, each alone and
  together, and the same-as-IMAP defaults); the per-user key rejects a
  wrong key, user id, key id or purpose. Key store: key and folder
  creation, reuse, refused `CREATE`/`APPEND`/`SELECT` falling back to
  per-session credentials, the first-use race converging on the lowest
  UID, hierarchy delimiter and namespace prefix. Sign-in and Settings:
  a second browser receiving the stored credentials, explicit Advanced
  fields overriding without persisting.
- Network guard: every refused address class, IPv4-mapped IPv6, DNS that
  answers with mixed addresses; image proxy allowed on 80/443 only.

**Go, integration:**

- Fast tests against the in-process `go-imap` memory server and a
  `go-smtp` test server.
- `make test-integration` runs Dovecot and an SMTP sink in containers
  (`deploy/`), in two profiles: *full* (`QRESYNC`, `CONDSTORE`,
  `SPECIAL-USE`, `MOVE`, `IDLE`) and *minimal* (only `UIDPLUS`), each
  over TLS and STARTTLS with a test CA. Includes a refusal test for a
  server without STARTTLS and for an untrusted certificate. The matrix
  is deliberately two profiles, not the full combinatorial cross
  product: the behaviour differences live in the pure packages
  (`internal/mailbox`, `internal/thread`), which are unit-tested across
  every capability combination; the container profiles exist to prove
  the *plumbing* works over real TLS and STARTTLS, which does not vary
  with capabilities. A capability combination beyond the two profiles
  (say, CONDSTORE without QRESYNC) is exercised by unit tests, not a
  container.
- Source of truth (P1): after each action, an independent IMAP client
  checks the server state; changes made by that client appear in Velo's
  cache after sync.
- Isolation (P4): two users on one instance; every endpoint is called
  with the other user's ids and must return `404`.

**Playwright (`e2e/`):**

- Sign in (default and custom servers), list, open, archive and undo,
  delete, move to Spam, star, move, select-all actions, pagination.
- Compose with attachments, reply inline, forward, draft autosave and
  reopen (including the size gate and its warning), Undo Send, send
  failure, SMTP-auth failure with the update-credentials path.
- Folder management: create, rename, delete-empty and delete-non-empty
  with its confirmation.
- Search with operators and the search form; the "Searching older mail"
  merge.
- A keyboard-only run through the shortcut table.
- Hostile messages: none sets a canary global, loads a remote URL while
  images are hidden, or escapes its frame.
- `axe-core` checks on every main screen in light and dark themes.

**Performance:** a generated 100k-message mailbox fixture checks the
budgets in §15.10.

## 20. Build and run

| Target | Does |
|---|---|
| `make web` | `npm ci && vite build` into `web/dist` |
| `make build` | `make web`, then `go build -o bin/velo ./cmd/velo` |
| `make dev` | Vite dev server with `/api` proxied to `go run ./cmd/velo` and `VELO_DEV=1` |
| `make test` | Go unit tests and web unit tests |
| `make test-integration` | Starts the containers in `deploy/` and runs integration tests |
| `make e2e` | Playwright against a built binary and the test containers |
| `make docker` | Container image |

## 21. Build order

Each step ends with something usable and tested. Each also carries a
**fidelity bar**: what is deliberately *not* in that step's version of
the UI, so scope cannot balloon (P8). Deferred items land in the step
named, or later, and nothing else slips in.

1. **Skeleton** — config, sign-in, sessions, vault, connection security,
   network guard. *Not yet*: custom servers, SMTP credentials, any UI
   beyond the sign-in page.
2. **Inbox** — folder and header sync, folder tree, conversation list;
   SPA shell with navigation and list. *Not yet*: drag-and-drop onto
   folders, hover actions, density modes, dark mode.
3. **Reading** — threading, conversation view, rendering and
   sanitizing, attachments. *Not yet*: quote collapsing (ships with a
   simple scroll), PDF preview (images only).
4. **Acting** — actions, optimism, undo, event stream, `IDLE`.
   Sanitizer corpus reaches its capped size here, not before.
5. **Writing** — compose, drafts (with the size gate), sending, Undo
   Send, autocomplete. *Not yet*: multiple simultaneous compose
   windows, popout replies; one docked window.
6. **Finding** — search and the search form, including the server-side
   merge for uncached bodies.
7. **Polish** — keyboard shortcuts, settings, density, themes, small
   screens, accessibility pass, drag-and-drop and hover actions.
8. **Shipping** — container image, operator documentation, and only now
   a look at anything deferred above.

Built-in HTTPS (§4.1) is not a milestone: the proxy arrangement is the
supported path, and CI runs it.

## 22. Decisions made here that the intent left open

These follow from the principles but are not stated in the intent. Each
can be revisited.

- **Session key in the cookie** (§5.2), so the database alone never
  yields passwords.
- **SMTP verified lazily, at first send, with optional separate
  credentials that roam with the user: the login in `users`, the password
  sealed under a key held in the user's own mailbox** (§5.1, §5.6).
- **`MOVE` or `UIDPLUS` required** (§6.4).
- **Three IMAP lanes plus up to six on-demand part-fetch connections per
  user** (§6.5): six matches a browser's per-host limit, so a message full
  of inline images loads in parallel instead of one image at a time. The
  cost is up to nine connections against a server's per-user limit
  (Dovecot's default is ten), paid only while parts are being fetched.
- **One worker per user, stopping ten minutes after last use** (§7).
- **Cache not encrypted at rest** in this version (§9.6).
- **Cache schema changes rebuild rather than migrate** (§9.2).
- **Metadata never evicted; bodies bounded by age and disk cap** (§9.2).
- **Gmail's threading rules**, including splitting on subject change and
  at 100 messages (§10).
- **Conversation keys fixed at thread creation**, stable across merges
  and late parents (§10).
- **Search merges server results** without downloading bodies, and asks the
  server only for what the cache cannot answer (§11.2).
- **Draft autosave size-gated**; attachments join the server copy on
  full saves only (§12.1). A duplicate draft is preferred over deleting
  another client's edit (§12.1).
- **Pending sends go out at graceful shutdown** (§12.3).
- **Message bodies in sandboxed, script-less, same-origin iframes**, on a
  white surface in dark mode (§13.4).
- **Pagination, not infinite scroll**, and no split reading pane (§14.2,
  §15.4).
- **Preact, TipTap, Inter and Material Symbols** (§15).
- **`l` opens Move to** (§15.6).
- **HTTPS terminated at the operator's proxy by default**; built-in TLS
  is the fallback (§4, §4.1).
- **No empty Trash/Spam undo** (§8.5).
- **Folders, not labels**, everywhere: no Velo-side label store, so
  other clients see exactly what Velo sees (§8.1); deleting a folder
  deletes its mail, with a count-in-confirmation (§8.2).
- **Design target: one to five users**; per-user workers and connections
  are sized for that, not for hundreds (§6.5).

## 23. Open items

- **Encrypting the cache at rest** with keys available only while the
  user is signed in, if a design can be found that keeps search fast and
  the build pure Go.
- **Serving message bodies from a separate origin** (as Gmail does with
  its user-content domain) as an operator option, for defence in depth.
- **Gmail's real labels** via `X-GM-EXT-1`, which would allow several
  labels per message on Gmail servers only. Dropped from this version:
  Velo is not those mailboxes' only client, and the rest of this spec
  assumes folders everywhere. Revisit only if Gmail becomes a primary
  target.
- **Desktop notifications** while a Velo tab is open.
- **Filters and vacation replies** through ManageSieve, which would need
  no background activity from Velo.
- **Metrics** for operators, if `/healthz` and logs prove insufficient.
