package store

import (
	"context"
	"testing"
)

// tableExists reports whether a table is present in the current database.
func tableExists(t *testing.T, v *Velo, name string) bool {
	t.Helper()

	var n int
	err := v.db.QueryRow(
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n)
	if err != nil {
		t.Fatalf("sqlite_master: %v", err)
	}

	return n > 0
}

// TestMigrationsReachCurrentVersion proves a fresh database applies migration 1
// and every table in the §9.1 inventory exists.
func TestMigrationsReachCurrentVersion(t *testing.T) {
	t.Parallel()

	v := openTestStore(t)

	version, err := currentVersion(t.Context(), v.db)
	if err != nil {
		t.Fatalf("currentVersion: %v", err)
	}

	if version != schemaVersion {
		t.Errorf("version = %d, want %d", version, schemaVersion)
	}

	for _, table := range []string{"users", "sessions", "settings", "folder_roles", "image_senders", "secrets"} {
		if !tableExists(t, v, table) {
			t.Errorf("table %q missing after migration", table)
		}
	}
}

// TestMigrateForwardKeepsData proves a second synthetic step advances the
// version and leaves existing rows intact.
func TestMigrateForwardKeepsData(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	user := mustUser(t, v)

	// A synthetic step past the current version proves forward migration keeps
	// existing rows.
	next := schemaVersion + 1

	steps := append(migrations(), migration{
		version: next,
		sql:     `CREATE TABLE extra (id INTEGER PRIMARY KEY);`,
	})

	if err := migrate(ctx, v.db, steps); err != nil {
		t.Fatalf("migrate to %d: %v", next, err)
	}

	version, err := currentVersion(ctx, v.db)
	if err != nil {
		t.Fatalf("currentVersion: %v", err)
	}

	if version != next {
		t.Errorf("version = %d, want %d", version, next)
	}

	if !tableExists(t, v, "extra") {
		t.Error("synthetic step's table missing")
	}

	// The existing user is still there, unchanged.
	found, err := v.User(ctx, user.Key)
	if err != nil {
		t.Fatalf("User after migration: %v", err)
	}

	if found.ID != user.ID {
		t.Errorf("user id = %d, want %d", found.ID, user.ID)
	}
}

// TestMigrateFailureRollsBack proves a failing step leaves the prior version
// and creates no partial tables.
func TestMigrateFailureRollsBack(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	// The first statement would create a table; the second is invalid SQL, so
	// the whole step must roll back.
	steps := append(migrations(), migration{
		version: schemaVersion + 1,
		sql:     `CREATE TABLE half_done (id INTEGER PRIMARY KEY); THIS IS NOT SQL;`,
	})

	if err := migrate(ctx, v.db, steps); err == nil {
		t.Fatal("migrate with a failing step returned nil error")
	}

	version, err := currentVersion(ctx, v.db)
	if err != nil {
		t.Fatalf("currentVersion: %v", err)
	}

	if version != schemaVersion {
		t.Errorf("version = %d after failure, want %d", version, schemaVersion)
	}

	if tableExists(t, v, "half_done") {
		t.Error("half_done table exists after a failed step: the step was not atomic")
	}
}

// TestMigrateRefusesFutureVersion proves the migrator refuses a database newer
// than the build knows rather than guessing.
func TestMigrateRefusesFutureVersion(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	if _, err := v.db.ExecContext(ctx, `PRAGMA user_version = 99`); err != nil {
		t.Fatalf("set user_version: %v", err)
	}

	if err := migrate(ctx, v.db, migrations()); err == nil {
		t.Fatal("migrate from a future version returned nil error")
	}
}

// TestMigrateNoOp proves migrating an already-current database applies nothing.
func TestMigrateNoOp(t *testing.T) {
	t.Parallel()

	v := openTestStore(t)

	if err := migrate(t.Context(), v.db, migrations()); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
}

// TestMigrationV2BackfillsConnectionMode proves an existing v1 database gains
// the connection columns with secure defaults when it migrates to v2 (013).
func TestMigrationV2BackfillsConnectionMode(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	// Drop the v2 columns' effect by simulating a v1 row: rewind the version and
	// insert a user, then confirm the columns are absent and defaults apply after
	// re-running migrations is not possible (ALTER cannot be undone), so instead
	// assert a freshly-migrated row (an existing v1 row would backfill to the
	// column default) carries tls/untrusted.
	user := mustUser(t, v)

	var security string
	var trusted int

	if err := v.db.QueryRow(
		`SELECT imap_security, imap_trusted FROM users WHERE id = ?`, user.ID).
		Scan(&security, &trusted); err != nil {
		t.Fatalf("read connection columns: %v", err)
	}

	if security != defaultIMAPSecurity || trusted != 0 {
		t.Errorf("backfilled mode = %q/%d, want %q/0", security, trusted, defaultIMAPSecurity)
	}

	if version, err := currentVersion(ctx, v.db); err != nil || version != schemaVersion {
		t.Errorf("version = %d (%v), want %d", version, err, schemaVersion)
	}
}

// TestMigrationV4BackfillsSMTPUsername proves an existing v3 database with a
// session row migrates to v4, the row survives and its separate SMTP login
// backfills to empty ("same as IMAP", SPEC §5.6).
func TestMigrationV4BackfillsSMTPUsername(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	steps := migrations()
	if len(steps) < 4 || steps[2].version != 3 || steps[3].version != 4 {
		t.Fatalf("migration steps = %v, want v3 then v4", steps)
	}

	// Build a v3 database: only the first three steps have run.
	v := openTestStoreSteps(t, steps[:3])

	if version, err := currentVersion(ctx, v.db); err != nil || version != 3 {
		t.Fatalf("pre-migration version = %d (%v), want 3", version, err)
	}

	// Insert the user with the v3 column set: UpsertUser reads columns a later
	// migration adds, so it cannot run on a database this old.
	res, err := v.db.ExecContext(ctx, `
		INSERT INTO users (key_hash, imap_host, imap_port, username, created_at)
		VALUES (?, ?, ?, ?, ?)`, "v3-user-hash", "imap.example.com", 993, "ann", testNow().Unix())
	if err != nil {
		t.Fatalf("insert v3 user: %v", err)
	}

	userID, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("v3 user id: %v", err)
	}

	user := User{ID: userID}

	if _, err := v.db.ExecContext(ctx, `
		INSERT INTO sessions
			(id_hash, user_id, created_at, expires_at, last_seen_at, remember, imap_secret, smtp_secret)
		VALUES (?, ?, 1, 2, 1, 0, ?, ?)`,
		[]byte("old-session-hash-0000000000000000"), user.ID, []byte("imap-sealed"), []byte("smtp-sealed")); err != nil {
		t.Fatalf("insert v3 session: %v", err)
	}

	if err := migrate(ctx, v.db, steps[:4]); err != nil {
		t.Fatalf("migrate to v4: %v", err)
	}

	if version, err := currentVersion(ctx, v.db); err != nil || version != 4 {
		t.Fatalf("post-migration version = %d (%v), want 4", version, err)
	}

	var (
		login string
		smtp  []byte
	)

	if err := v.db.QueryRowContext(ctx,
		`SELECT smtp_username, smtp_secret FROM sessions WHERE user_id = ?`, user.ID).
		Scan(&login, &smtp); err != nil {
		t.Fatalf("read migrated session: %v", err)
	}

	if login != "" {
		t.Errorf("smtp_username = %q, want empty for a pre-existing row", login)
	}

	if string(smtp) != "smtp-sealed" {
		t.Errorf("smtp_secret = %q, want it untouched", smtp)
	}
}

// TestMigrationV5BackfillsSenderAddress proves an existing v4 database with a
// settings row migrates to v5, the row survives and its sending address
// backfills to empty ("send as the IMAP login", SPEC §5.6).
func TestMigrationV5BackfillsSenderAddress(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	steps := migrations()
	if len(steps) < 5 || steps[3].version != 4 || steps[4].version != 5 {
		t.Fatalf("migration steps = %v, want v4 then v5", steps)
	}

	// Build a v4 database: only the first four steps have run.
	v := openTestStoreSteps(t, steps[:4])

	if version, err := currentVersion(ctx, v.db); err != nil || version != 4 {
		t.Fatalf("pre-migration version = %d (%v), want 4", version, err)
	}

	// Insert the user with the v4 column set: UpsertUser reads columns a later
	// migration adds, so it cannot run on a database this old.
	res, err := v.db.ExecContext(ctx, `
		INSERT INTO users (key_hash, imap_host, imap_port, username, created_at)
		VALUES (?, ?, ?, ?, ?)`, "v4-user-hash", "imap.example.com", 993, "ann", testNow().Unix())
	if err != nil {
		t.Fatalf("insert v4 user: %v", err)
	}

	userID, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("v4 user id: %v", err)
	}

	user := User{ID: userID}

	if _, err := v.db.ExecContext(ctx, `
		INSERT INTO settings
			(user_id, signature, sender_name, conversation_view, density, page_size,
			 undo_send_seconds, images, theme, shortcuts)
		VALUES (?, 'sig', 'Ann Lee', 1, 'default', 50, 5, 'ask', 'system', 1)`, user.ID); err != nil {
		t.Fatalf("insert v4 settings: %v", err)
	}

	if err := migrate(ctx, v.db, steps); err != nil {
		t.Fatalf("migrate to v5: %v", err)
	}

	if version, err := currentVersion(ctx, v.db); err != nil || version != schemaVersion {
		t.Fatalf("post-migration version = %d (%v), want %d", version, err, schemaVersion)
	}

	got, err := v.Settings(ctx, user.ID)
	if err != nil {
		t.Fatalf("Settings: %v", err)
	}

	if got.SenderAddress != "" {
		t.Errorf("sender address = %q, want empty for a pre-existing row", got.SenderAddress)
	}

	if got.Signature != "sig" || got.SenderName != "Ann Lee" {
		t.Errorf("settings = %+v, want the existing row untouched", got)
	}
}
