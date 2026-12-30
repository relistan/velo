# Operations: Data, Backups & Upgrades

## Data directory layout

Inside `data_dir` (default `./data`, `/var/lib/velo` in production):

```
data_dir/
  velo.db                  # SQLite: users, encrypted session vault, settings,
                           # trusted image-senders, image-proxy HMAC secret
  velo.db-wal / -shm       # SQLite WAL files while running
  acme/                    # Present only when [tls].acme_domain is enabled
  users/
    <user-hash>/
      cache.db             # Disposable per-user mail cache and FTS5 index
      uploads/             # Temporary attachments for unsent drafts
```

- `<user-hash>` is a SHA-256 hash of `(imap.host, imap.port, username)`. User
  input never forms filesystem paths.
- Directories are created with mode `0700` and database files with `0600`.
- **What matters:** `velo.db` (and `acme/` if using built-in ACME).
- **What is disposable:** `users/` is strictly a local cache and search index.
  Deleting it (or losing it) loses only sync time while Velo re-fetches from
  the mail server; user settings and trusted image senders live in `velo.db`.

---

## Backups and restores

### Backing up

Back up `velo.db`. Keeping the image-proxy signing secret inside `velo.db`
alongside users and settings ensures signed image URLs remain valid across
restores. **Do not back up `users/`** — it can be rebuilt from IMAP at any time.

Use SQLite's online backup while Velo is running (safe with WAL mode):

```sh
sqlite3 /var/lib/velo/velo.db ".backup '/var/backups/velo-$(date +%F).db'"
```

If you prefer copying files directly with `cp` or `rsync`, **stop Velo first**
so the WAL (`velo.db-wal`) is checkpointed cleanly. Copying only `velo.db`
while the process is running can produce an inconsistent or incomplete backup.

### Restoring

1. Stop Velo.
2. Replace `data_dir/velo.db` with your backup (remove any stale `velo.db-wal` /
   `velo.db-shm` files from the old database).
3. Start Velo with a binary whose version is **the same or newer** than the
   backup's schema version (a binary refuses to start against a newer database
   schema).

---

## Upgrades

1. Back up `velo.db` (above).
2. Stop the running Velo process or container.
3. Replace `/usr/local/bin/velo` or build/pull the new `velo:latest` image.
4. Start Velo with the same `velo.toml` and `data_dir`.
5. Verify health:
   ```sh
   curl -fsS https://mail.example.com/healthz
   ```

What happens automatically on upgrade:

- `velo.db` runs forward SQL migrations automatically on startup.
- If a user's `cache.db` schema version changed, Velo automatically deletes and
  rebuilds that cache from IMAP without touching `velo.db`.
- Any in-flight **Undo** windows (for actions or Undo Send) are lost on restart;
  see graceful shutdown below for how pending sends are handled.

---

## Graceful shutdown

On `SIGINT` or `SIGTERM`, Velo shuts down within a **30-second drain budget**:

1. Stops accepting new HTTP requests and closes open `/api/events` SSE streams.
2. Immediately submits any pending sends waiting in the Undo-Send window over
   SMTP (so a message the user already clicked Send on is delivered rather than
   abandoned).
3. Logs out of open IMAP connections and closes `velo.db`.

An ungraceful kill (`SIGKILL`) during an Undo-Send window drops the in-memory
outbox; the unsent message remains safely in the user's IMAP **Drafts** folder
and is never sent twice.

---

## Cache lifecycle and limits

- **Idle cache sweep:** once a day (and controlled by `limits.cache_idle_days`,
  default `30`), Velo deletes `users/<hash>/` cache directories for accounts
  that have not been active within the window.
- **Draft upload cleanup:** orphaned attachments in `uploads/` not referenced by
  any active draft are swept after 24 hours.
- **Body retention (`limits.body_days`, `limits.body_disk_mb`):** headers,
  threads, and attachment metadata are kept for the full synced mailbox, while
  cached message bodies and raw `.eml` payloads are bounded per user. Bodies of
  mail older than `body_days` (default `90`) are removed at each sync. Crossing
  `body_disk_mb` (default `512`) evicts the oldest bodies until nine tenths of
  the cap remain. Evicted mail still opens and is still searchable, both from
  the mail server. Freed space is reused inside `cache.db`; the file does not
  shrink. The `body_disk_mb` cap does not count headers or the search index, so
  size the disk for more than the cap.
