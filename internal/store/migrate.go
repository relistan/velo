package store

import (
	"context"
	"database/sql"
	"fmt"
)

// schemaVersion is the version the current migrations bring the database to.
// It is the value stored in PRAGMA user_version.
const schemaVersion = 6

// migration is one forward step: the SQL to run and the version it installs.
type migration struct {
	version int
	sql     string
}

// migrations returns the ordered forward steps of velo.db's schema. It is a
// function, not a package-level variable, so the lint rule against globals
// holds and tests can drive the migrator with synthetic steps.
func migrations() []migration {
	return []migration{
		{version: 1, sql: schemaV1},
		{version: 2, sql: schemaV2},
		{version: 3, sql: schemaV3},
		{version: 4, sql: schemaV4},
		{version: 5, sql: schemaV5},
		{version: 6, sql: schemaV6},
	}
}

// schemaV5 adds the sending address to a user's settings (SPEC §5.6, §12.2). It
// is the address mail is sent as when that differs from the IMAP login (an SES
// or per-user relay login, a split account). It is not a secret, so it sits with
// the other settings. Existing rows backfill to empty (send as the IMAP login).
const schemaV5 = `
ALTER TABLE settings ADD COLUMN sender_address TEXT NOT NULL DEFAULT '';
`

// schemaV6 adds the user's roaming SMTP credentials (SPEC §5.6, §9.1). The login
// is not a secret, so it sits in the clear like the IMAP one. The password is a
// blob sealed under a per-user vault key that is held in the user's mailbox, never
// in this database; smtp_key_id names that key, so a replaced one is detected
// instead of mis-decrypted. Existing rows backfill to "no stored credentials"
// (empty login, null blob, empty key id); per-session credentials keep working
// untouched until the user's next Settings save.
const schemaV6 = `
ALTER TABLE users ADD COLUMN smtp_username TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN smtp_blob BLOB;
ALTER TABLE users ADD COLUMN smtp_key_id TEXT NOT NULL DEFAULT '';
`

// schemaV4 adds the separate SMTP login to a session (SPEC §5.6). It sits beside
// the sealed smtp_secret because a login is not a secret (the users table holds
// the IMAP one in the clear). Existing rows backfill to empty (same as IMAP).
const schemaV4 = `
ALTER TABLE sessions ADD COLUMN smtp_username TEXT NOT NULL DEFAULT '';
`

// schemaV3 adds the SMTP submission endpoint to the user identity (025,
// SPEC §5.6, §12.3). Like the IMAP columns it is durable user-row data, not a
// sign-in-only fact: a restart start (§7) and a user-entered server both need to
// reproduce the dial, and falling back to config.SMTP would send mail through
// the operator's relay. The trust flag mirrors imap_trusted so the restart start
// reproduces the network-guard policy for a user-entered server. Existing rows
// backfill to a null host (meaning "use the operator default") and untrusted.
const schemaV3 = `
ALTER TABLE users ADD COLUMN smtp_host TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN smtp_port INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN smtp_security TEXT NOT NULL DEFAULT 'tls';
ALTER TABLE users ADD COLUMN smtp_trusted INTEGER NOT NULL DEFAULT 0;
`

// schemaV2 adds the IMAP connection mode to the user identity (013). The
// mailbox identity owns its dial mode (host/port/username is the UserKey, which
// never changes), so a returning user's re-sign-in refreshes it; the defaults
// match the secure implicit-TLS mode. Existing rows backfill to tls/untrusted.
const schemaV2 = `
ALTER TABLE users ADD COLUMN imap_security TEXT NOT NULL DEFAULT 'tls';
ALTER TABLE users ADD COLUMN imap_trusted INTEGER NOT NULL DEFAULT 0;
`

// schemaV1 is velo.db's initial schema (SPEC §9.1). Timestamps are Unix
// seconds; ids are integers; foreign keys cascade so deleting a user removes
// everything that belongs to it.
const schemaV1 = `
CREATE TABLE users (
	id         INTEGER PRIMARY KEY,
	key_hash   TEXT NOT NULL UNIQUE,
	imap_host  TEXT NOT NULL,
	imap_port  INTEGER NOT NULL,
	username   TEXT NOT NULL,
	created_at INTEGER NOT NULL
);

CREATE TABLE sessions (
	id_hash      BLOB PRIMARY KEY,
	user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at   INTEGER NOT NULL,
	expires_at   INTEGER NOT NULL,
	last_seen_at INTEGER NOT NULL,
	remember     INTEGER NOT NULL,
	imap_secret  BLOB NOT NULL,
	smtp_secret  BLOB
);

CREATE TABLE settings (
	user_id           INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	signature         TEXT NOT NULL,
	sender_name       TEXT NOT NULL,
	conversation_view INTEGER NOT NULL,
	density           TEXT NOT NULL,
	page_size         INTEGER NOT NULL,
	undo_send_seconds INTEGER NOT NULL,
	images            TEXT NOT NULL,
	theme             TEXT NOT NULL,
	shortcuts         INTEGER NOT NULL
);

CREATE TABLE folder_roles (
	user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	role        TEXT NOT NULL,
	folder_name TEXT NOT NULL,
	PRIMARY KEY (user_id, role)
);

CREATE TABLE image_senders (
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	addr    TEXT NOT NULL,
	PRIMARY KEY (user_id, addr)
);

CREATE TABLE secrets (
	name  TEXT PRIMARY KEY,
	value BLOB NOT NULL
);
`

// migrate runs every step newer than the database's user_version, each in its
// own transaction that also bumps the version. A failed step rolls back, so
// the database keeps the previous version and no partial tables. A database
// from the future is refused rather than guessed at.
func migrate(ctx context.Context, db *sql.DB, steps []migration) error {
	version, err := currentVersion(ctx, db)
	if err != nil {
		return err
	}

	if version > schemaVersionOf(steps) {
		return fmt.Errorf(
			"store: velo.db schema version %d is newer than this build's %d",
			version, schemaVersionOf(steps),
		)
	}

	for _, step := range steps {
		if step.version <= version {
			continue
		}

		if err := applyStep(ctx, db, step); err != nil {
			return fmt.Errorf("store: migrate to schema version %d: %w", step.version, err)
		}
	}

	return nil
}

// currentVersion reads PRAGMA user_version, the schema version.
func currentVersion(ctx context.Context, db *sql.DB) (int, error) {
	var version int

	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return 0, fmt.Errorf("store: read schema version: %w", err)
	}

	return version, nil
}

// applyStep executes one migration in a single immediate transaction and then
// bumps the version inside that same transaction, so the two commit together.
func applyStep(ctx context.Context, db *sql.DB, step migration) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, step.sql); err != nil {
		return fmt.Errorf("apply: %w", err)
	}

	// PRAGMA user_version does not accept a bound parameter; the value is an
	// int from our own step list, never caller input.
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", step.version)); err != nil {
		return fmt.Errorf("bump version: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}

	return nil
}

// schemaVersionOf returns the highest version in steps, or 0 for none.
func schemaVersionOf(steps []migration) int {
	highest := 0

	for _, step := range steps {
		if step.version > highest {
			highest = step.version
		}
	}

	return highest
}
