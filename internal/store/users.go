package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// User is a stored user: its row id, the key it was created with, when, and
// the IMAP connection mode its mailbox identity owns (SPEC §9.1, 013).
type User struct {
	ID        int64
	Key       UserKey
	CreatedAt time.Time
	// IMAPSecurity is the transport mode the user dials with: "tls" or
	// "starttls". It never affects UserKey (the cache identity); a returning
	// sign-in refreshes it so a dial-mode change reaches the worker (013).
	IMAPSecurity string
	// IMAPTrusted reports whether the endpoint skips the network guard: true
	// for the operator's default endpoint, false for a user-supplied one
	// (SPEC §6.3).
	IMAPTrusted bool
	// SMTP is the submission endpoint and dial mode this user sends through
	// (025, SPEC §5.6, §12.3). An empty SMTPHost means the operator's default
	// endpoint, which the caller resolves; it is never cached here as the
	// operator's host so an operator's relay is never mistaken for a user's.
	SMTPHost     string
	SMTPPort     int
	SMTPSecurity string
	// SMTPTrusted mirrors IMAPTrusted for the submission dial (SPEC §6.3).
	SMTPTrusted bool
	// SMTPUsername is the user's separate SMTP login, or "" for same-as-IMAP. It
	// is not a secret (SPEC §5.6).
	SMTPUsername string
	// SMTPBlob is the user's separate SMTP password sealed under the per-user
	// vault key (nil when none is stored), and SMTPKeyID names that key. The key
	// is in the user's mailbox, so the blob alone opens nothing. Never log either.
	SMTPBlob  []byte
	SMTPKeyID string
}

// defaultIMAPSecurity is the secure implicit-TLS mode a user with no recorded
// connection mode dials with, and the column default for pre-013 rows.
const defaultIMAPSecurity = "tls"

// UpsertUser creates the user for key if it does not exist and returns it,
// preserving the original row (id, created_at) for an existing user. It keeps a
// returning user's stored connection mode untouched; the sign-in path uses
// UpsertUserConnection to refresh it. It is safe for concurrent callers: the
// same key always yields the same id.
func (v *Velo) UpsertUser(ctx context.Context, key UserKey, now time.Time) (User, error) {
	return v.upsertUser(ctx, key, now, "", false, false)
}

// UpsertUserConnection is UpsertUser that also records the user's IMAP dial
// mode (013, plan §2.1). On conflict it refreshes imap_security/imap_trusted so
// a returning user's re-sign-in reaches the worker with the current dial mode,
// while key_hash and created_at stay untouched. An empty security defaults to
// implicit TLS.
func (v *Velo) UpsertUserConnection(
	ctx context.Context, key UserKey, now time.Time, security string, trusted bool,
) (User, error) {
	return v.upsertUser(ctx, key, now, security, trusted, true)
}

// upsertUser is the shared insert-or-return. When updateMode is set the
// conflict branch refreshes the connection columns; otherwise it is a no-op
// update (RETURNING still yields the existing row).
func (v *Velo) upsertUser(
	ctx context.Context, key UserKey, now time.Time, security string, trusted, updateMode bool,
) (User, error) {
	hash := key.Hash()
	security = connectSecurity(security)

	// The DO UPDATE is what makes RETURNING yield the existing id atomically. An
	// empty UPDATE is legal and keeps the mode; a real one refreshes it.
	conflict := "DO UPDATE SET key_hash = excluded.key_hash"
	if updateMode {
		conflict = "DO UPDATE SET imap_security = excluded.imap_security, imap_trusted = excluded.imap_trusted"
	}

	row := v.db.QueryRowContext(ctx, `
		INSERT INTO users (key_hash, imap_host, imap_port, username, created_at, imap_security, imap_trusted)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(key_hash) `+conflict+`
		RETURNING `+userColumns,
		string(hash), key.IMAPHost, key.IMAPPort, key.Username, now.Unix(), security, boolInt(trusted))

	u, err := scanUser(row)
	if err != nil {
		return User{}, fmt.Errorf("store: upsert user: %w", err)
	}

	u.Key = key

	v.log.Info("store: user upserted", "user_hash", hash.prefix())

	return u, nil
}

// SetUserSMTP records the user's submission endpoint and dial mode (025,
// SPEC §5.6, §12.3). It is separate from UpsertUserConnection because a sign-in
// resolves SMTP even when the IMAP upsert is a no-op, and because a later
// operator-default change must not silently move a user-entered endpoint. An
// unknown user yields ErrNotFound; an empty host records "use the operator
// default".
func (v *Velo) SetUserSMTP(
	ctx context.Context, userID int64, host string, port int, security string, trusted bool,
) error {
	res, err := v.db.ExecContext(ctx, `
		UPDATE users
		SET smtp_host = ?, smtp_port = ?, smtp_security = ?, smtp_trusted = ?
		WHERE id = ?`,
		host, port, connectSecurity(security), boolInt(trusted), userID)
	if err != nil {
		return fmt.Errorf("store: set user smtp: %w", err)
	}

	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: set user smtp: %w", err)
	}

	if n == 0 {
		return fmt.Errorf("store: set user smtp: %w", ErrNotFound)
	}

	return nil
}

// SetUserSMTPCredentials stores the user's roaming separate SMTP login and the
// password sealed under the per-user vault key (SPEC §5.6). A nil or empty blob
// stores a login with no separate password (and clears keyID). The blob is opaque
// ciphertext: the key that opens it is not in this database. An unknown user
// yields ErrNotFound.
func (v *Velo) SetUserSMTPCredentials(
	ctx context.Context, userID int64, username string, blob []byte, keyID string,
) error {
	var sealed any

	if len(blob) > 0 {
		sealed = blob
	} else {
		keyID = ""
	}

	return v.execUserSMTP(ctx, "set user smtp credentials", `
		UPDATE users SET smtp_username = ?, smtp_blob = ?, smtp_key_id = ?
		WHERE id = ?`, username, sealed, keyID, userID)
}

// SetUserSMTPUsername changes only the user's separate SMTP login and leaves the
// sealed password and its key id as they are (the "password omitted" mode of PUT
// /api/smtp_credentials, SPEC §5.6). An unknown user yields ErrNotFound.
func (v *Velo) SetUserSMTPUsername(ctx context.Context, userID int64, username string) error {
	return v.execUserSMTP(ctx, "set user smtp username", `
		UPDATE users SET smtp_username = ? WHERE id = ?`, username, userID)
}

// ClearUserSMTPCredentials removes the user's separate SMTP login, sealed
// password and key id, returning the user to "same as IMAP" (SPEC §5.6). The key
// message in the user's mailbox is not touched. An unknown user yields
// ErrNotFound.
func (v *Velo) ClearUserSMTPCredentials(ctx context.Context, userID int64) error {
	return v.execUserSMTP(ctx, "clear user smtp credentials", `
		UPDATE users SET smtp_username = '', smtp_blob = NULL, smtp_key_id = ''
		WHERE id = ?`, userID)
}

// execUserSMTP runs one UPDATE of a user's SMTP credential columns and maps a
// zero-row result to ErrNotFound. what names the operation in the error.
func (v *Velo) execUserSMTP(ctx context.Context, what, query string, args ...any) error {
	res, err := v.db.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("store: %s: %w", what, err)
	}

	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: %s: %w", what, err)
	}

	if n == 0 {
		return fmt.Errorf("store: %s: %w", what, ErrNotFound)
	}

	return nil
}

// connectSecurity normalizes a user's IMAP security mode, defaulting to tls for
// an empty value so a caller that never set one gets the secure mode.
func connectSecurity(mode string) string {
	if mode == "" {
		return defaultIMAPSecurity
	}

	return mode
}

// User looks a user up by key. It returns ErrNotFound when no user has it.
func (v *Velo) User(ctx context.Context, key UserKey) (User, error) {
	return v.userRow(ctx, "key_hash = ?", string(key.Hash()))
}

// UserByID looks a user up by row id for the authenticated-request worker start
// (013). An unknown id yields ErrNotFound.
func (v *Velo) UserByID(ctx context.Context, id int64) (User, error) {
	return v.userRow(ctx, "id = ?", id)
}

// userRow reads one user row by one WHERE predicate, decoding the connection
// mode.
func (v *Velo) userRow(ctx context.Context, where string, arg any) (User, error) {
	row := v.db.QueryRowContext(ctx, `
		SELECT `+userColumns+`
		FROM users WHERE `+where, arg)

	u, err := scanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, fmt.Errorf("store: user: %w", ErrNotFound)
	}

	if err != nil {
		return User{}, fmt.Errorf("store: look up user: %w", err)
	}

	return u, nil
}

// userColumns is the column list scanUser reads, shared by the upsert's RETURNING
// clause and the lookup so the two never disagree on order.
const userColumns = `id, imap_host, imap_port, username, created_at, imap_security, imap_trusted,
	smtp_host, smtp_port, smtp_security, smtp_trusted, smtp_username, smtp_blob, smtp_key_id`

// scanUser reads one user row's columns into a User. It is shared by the upsert's
// RETURNING clause and the lookup so the two can never disagree on column order.
func scanUser(row interface{ Scan(...any) error }) (User, error) {
	var (
		id           int64
		host         string
		port         int
		username     string
		created      int64
		security     string
		trusted      int
		smtpHost     string
		smtpPort     int
		smtpSecurity string
		smtpTrusted  int
		smtpUser     string
		smtpBlob     []byte
		smtpKeyID    string
	)

	if err := row.Scan(&id, &host, &port, &username, &created, &security, &trusted,
		&smtpHost, &smtpPort, &smtpSecurity, &smtpTrusted, &smtpUser, &smtpBlob, &smtpKeyID); err != nil {
		return User{}, err
	}

	return User{
		ID:           id,
		Key:          UserKey{IMAPHost: host, IMAPPort: port, Username: username},
		CreatedAt:    time.Unix(created, 0).UTC(),
		IMAPSecurity: security,
		IMAPTrusted:  trusted != 0,
		SMTPHost:     smtpHost,
		SMTPPort:     smtpPort,
		SMTPSecurity: smtpSecurity,
		SMTPTrusted:  smtpTrusted != 0,
		SMTPUsername: smtpUser,
		SMTPBlob:     smtpBlob,
		SMTPKeyID:    smtpKeyID,
	}, nil
}

// DeleteUser removes a user and everything that cascades from it: sessions,
// settings, folder roles and image senders (SPEC §9.1). Deleting an unknown
// user is not an error.
func (v *Velo) DeleteUser(ctx context.Context, id int64) error {
	if _, err := v.db.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id); err != nil {
		return fmt.Errorf("store: delete user: %w", err)
	}

	return nil
}
