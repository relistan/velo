# Roaming separate SMTP credentials via a mailbox-held vault key

## Problem

A split-account user (the mail server wants a different login for sending than
for IMAP) sets a separate SMTP username and password. Today both are stored per
session (`sessions.smtp_username`, `sessions.smtp_secret` sealed under the
cookie key), so every other browser or fresh sign-in has to be given them again.
The SMTP *server* settings are already per user (`users.smtp_host` and friends),
so only the credentials fail to roam.

## Design

"The database holds the lock, the mailbox holds the key."

* The SMTP **username** is not a secret (the IMAP one is already plaintext in
  `users`). Store it per user in `users.smtp_username`.
* The SMTP **password** is sealed with AES-256-GCM under a random per-user
  **vault key** `K` and stored per user in `users.smtp_blob`, with the key id in
  `users.smtp_key_id`.
* `K` lives only in the user's IMAP account, as one small message in a dedicated
  unsubscribed folder (default name `Velo`). A stolen `velo.db` yields nothing
  without mailbox access; mailbox access alone yields a key but no ciphertext; a
  stolen cookie alone yields nothing.
* At sign-in Velo is already authenticated to IMAP. It fetches `K`, opens the
  user's blob and, if there is a stored password, seals it into the new session's
  `smtp_secret` under the cookie key. **Everything downstream (worker, send
  path, `Authenticated.SMTPPassword` hook, `GET /api/session`) is unchanged**,
  because the session still carries the credentials the same way it does today.
* Settings save writes the per-user store *and* the current session, so the live
  worker path (`Workers.SetSMTPCredentials`) is unchanged.

## Decisions (from the design discussion)

| Question | Decision |
|---|---|
| Key location | Dedicated folder, created by Velo, left unsubscribed. No Drafts, no IMAP METADATA. |
| Key unavailable (read-only account, CREATE or APPEND refused, message deleted, server error) | Fall back to today's behavior: credentials are per session only; the user is prompted at sign-in or on a refused send. Never fail or slow sign-in beyond a bounded timeout. |
| Propagation | Other already signed-in sessions pick up changes at their next sign-in. No push. |
| Migration | Existing per-session credentials keep working untouched. They move to the per-user store on the next Settings save. No automatic promotion at sign-in. |

Assumption (flag it in the PR, do not silently change): credentials typed into
the **sign-in form's Advanced fields** stay session-only, as today. They override
what the per-user store would supply for that session but are not persisted.
Only the Settings save persists them per user.

## Credential resolution at sign-in

For the new session, in order:

1. Explicit `smtp_username` / `smtp_password` in the sign-in request (session-only).
2. Per-user store, if `K` was obtained and the blob opens (username from
   `users.smtp_username`, password from the opened blob).
3. Nothing (sends with the IMAP credentials).

The username and password resolve independently (a user may store only a
username). A stored username with no stored password keeps sending with the IMAP
password, matching today's `SMTPCredentialsSet` / `SMTPPasswordSet` split.

## Vault key message

Stored by APPEND to folder `Velo` (honour the server's hierarchy delimiter and
namespace prefix, e.g. Dovecot `INBOX.` prefix; get both from LIST).

```
Message-ID: <velo-vault-key@velo.invalid>
X-Velo-Vault-Key-Id: <key id>
Subject: Velo vault key (do not delete)
Date: <now>

<base64 of the 32-byte key, with a short human-readable warning above it>
```

* Key id = first 8 bytes of `sha256(K)`, hex. The blob stores the key id it was
  sealed under (`users.smtp_key_id`) so a replaced or recreated key is detected,
  not mis-decrypted.
* Flags: `\Seen`. Never touch INBOX. Do not SUBSCRIBE the folder.
* Find the message with SEARCH on the `X-Velo-Vault-Key-Id` header (any value),
  falling back to Message-ID, then FETCH the body.

### First-use race

Two sessions may both find no key and both APPEND. Rule: **after APPEND, SEARCH
again; the lowest UID wins.** If your own message is not the lowest, delete it
(`\Deleted` + UID EXPUNGE) and adopt the lowest. UIDs are assigned in commit
order, so every racer converges on the same key.

### Failure handling

Every IMAP step is best-effort with its own short timeout (reuse the sign-in
timeout budget; do not extend the sign-in wall clock unboundedly). Any failure
returns "no key" and logs a `WARN` carrying `user_hash` and the failing stage but
never the key, the blob or any password. The caller falls back to the
per-session behavior.

If the message exists but the blob fails to open (key replaced, blob from an old
key id), treat it as "no stored password": the user re-enters it once in
Settings, which seals under the current key.

## Code changes

Read each file before editing; match its comment density and idiom.

### `internal/vault`
* Add user-level sealing keyed by an arbitrary 32-byte key, separate from the
  per-session cookie `Session`: for example `SealWithKey(key, plaintext, purpose,
  userID, keyID, rand)` and `OpenWithKey(...)`. Mix purpose, user id and key id
  into the GCM additional data so a blob cannot move between users or columns.
  Add a new `PurposeUserSMTP`. Keep the package pure (no net, no clock).
* `NewKey(rand)` returning a key and its id.
* Update the package doc: the user-level key lives outside the database.

### New `internal/keystore` (name may vary; keep it small)
* `Fetch(ctx, conn, ...) (Key, error)`: ensure folder, find key message, return
  the key and id. `Ensure(...)` additionally creates the key when absent.
* Built on `imapc.Session` (`List`, `Create`, `Select`, `Search`, `Fetch`,
  `Append`, `Store`, `Expunge`). Check `internal/imapc/session.go` for how to get
  a `Session` from a `Conn` or the `Opener`; `imapc.Conn` itself only has
  `Login/Capabilities/Close`.
* Takes everything as dependencies: the dialer or session, the random source,
  the clock. No globals.

### `internal/store`
* New migration `schemaV5`: `ALTER TABLE users ADD COLUMN smtp_username TEXT NOT
  NULL DEFAULT ''`, `smtp_blob BLOB`, `smtp_key_id TEXT NOT NULL DEFAULT ''`.
  Do not edit earlier migrations.
* `User` gets the three fields. Add `SetUserSMTPCredentials(ctx, userID, username,
  blob, keyID)` and a clear variant. Keep `ON DELETE CASCADE` semantics.

### `internal/signin`
* After `authenticate` succeeds and the user row exists, run the key fetch
  best-effort on the already-authenticated IMAP connection (or a second dial if
  the `Conn` is closed before this point; prefer reusing the connection and
  closing it after). Apply the resolution order above into `auth.StartParams`.
* `StartParams.SMTPUsername` / `SMTPPassword` continue to feed `Manager.Start`
  unchanged; the new code only chooses their values.
* The `OnSignIn` event already carries the resolved username and password, so the
  worker needs no change.

### `internal/auth`
* `Manager.UpdateSMTPCredentials` / `UpdateSMTPUsername` / `clearSMTP` keep
  updating the session. Add a per-user persistence step reachable from the API
  layer (a new `Manager` method or a small collaborator), because the session
  row alone is no longer the whole truth.

### `internal/api`
* `putSMTPCredentials`: after the existing session update, dial IMAP with the
  session's decoded IMAP password (`sess.auth.IMAPPassword`), `Ensure` the key,
  seal and persist `users.smtp_*`. If the key store is unavailable, still succeed
  for the session and report it (below).
* `keepSMTPPassword` (password omitted): update `users.smtp_username` too; the
  stored blob is untouched.
* `deleteSMTPCredentials`: clear the session and the per-user username, blob and
  key id. Leave the key message in the mailbox.
* `GET /api/session`: add `smtpRoaming` (bool): true when the per-user store was
  written or read successfully for this session. The web Settings page shows a
  short note when it is false and separate credentials are set ("These apply to
  this browser only"). Keep the web change minimal; match existing Settings
  styles in `web/`.

### `internal/worker`
* No change expected. Verify `initSMTPPassword` and `SetSMTPCredentials` still
  receive the same values.

### Docs
* `SPEC.md` §5.2 and §5.6: describe the per-user username and sealed blob, the
  mailbox-held key, the fallback and the resolution order. Replace the "per
  session only" language. Update the §9.1 schema list and the §14 `PUT/DELETE
  /api/smtp_credentials` and `GET /api/session` rows.
* `docs/operator.md`: the credential vault paragraph becomes "database holds the
  lock, your mailbox holds the key". State plainly that the separate SMTP
  username is stored unencrypted, that a stolen `velo.db` yields no SMTP
  password without mailbox access, and that a `Velo` folder is created in the
  user's mailbox which must not be deleted. Update the "kept per session" text.
* `docs/traceability.md`: add rows for the new behavior and the tests below.

## Tests

Follow the repo's testing conventions (see `TESTING.md`; the package
`testmain_test.go` files use goleak). Use `internal/imapc/imapctest` for the IMAP
side.

* `vault`: seal/open round trip under a user key; wrong key, wrong user id, wrong
  key id and wrong purpose all fail with `ErrDecrypt`.
* `keystore`: no folder, so create folder and key; existing key is reused; CREATE
  refused, APPEND refused and SELECT failure each return "no key" without
  panicking; two concurrent first-use racers converge on the lowest UID and the
  loser's message is removed; hierarchy delimiter and namespace prefix honoured.
* `store`: migration v5 applies on a v4 database and backfills; setters and clear;
  cascade delete.
* `signin`: second browser gets the stored username and password without
  Advanced fields; explicit Advanced fields override and are not persisted;
  key unavailable falls back and sign-in still succeeds; blob that will not open
  falls back to IMAP credentials with no error.
* `api`: Settings save persists per user and the other session's next sign-in
  sees it; password-omitted updates only the username; DELETE clears per-user
  data; `smtpRoaming` is false when the key store fails.
* An integration test across two sign-ins if the existing integration harness
  (`test/integration`) makes that cheap.

Keep any normal-path test-only validation out of the PR description.

## Out of scope

* Pushing a changed credential to other live sessions.
* Rotating the vault key.
* IMAP METADATA or Drafts as alternative stores.
* Promoting existing session credentials automatically at sign-in.

## Constraints for the implementer

* The working tree has unrelated uncommitted changes (`SPEC.md`,
  `docs/operator.md`, `internal/config/*`, `internal/imgfetch/*`, `cmd/velo/app.go`,
  `velo.toml.example`). Do not revert, stash or reformat them; edit `SPEC.md` and
  `docs/operator.md` in place and keep your hunks separate.
* Do not commit, push or open a PR. Leave the changes in the working tree.
* Never log or return the vault key, the blob or any password.
* All files end with a newline.
* Run the repo's checks (see `Makefile`) for the packages touched and report any
  failure verbatim.
