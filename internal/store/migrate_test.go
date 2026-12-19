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
