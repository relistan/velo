package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Session is one signed-in browser session as velo.db stores it. IDHash is the
// raw 32-byte sha256(sid) and the only lookup key; IMAPSecret and SMTPSecret
// are opaque sealed blobs the vault (004) produced. SMTPSecret is nil when the
// session sends with the IMAP password (SPEC §5.6). SMTPUsername is the
// separate submission login, "" when the session sends as the IMAP username; a
// login is not a secret (the user row holds the IMAP one in the clear), so it is
// stored as is rather than sealed.
type Session struct {
	IDHash     []byte
	UserID     int64
	CreatedAt  time.Time
	ExpiresAt  time.Time
	LastSeenAt time.Time
	Remember   bool
	IMAPSecret []byte
	SMTPSecret []byte
	// SMTPUsername is the separate SMTP login, or "" for same-as-IMAP.
	SMTPUsername string
}

// CreateSession inserts a session row. The store neither reads the clock nor
// interprets expiry: every timestamp and both blobs come from the caller.
func (v *Velo) CreateSession(ctx context.Context, s Session) error {
	if len(s.IDHash) == 0 {
		return errors.New("store: session id hash is empty")
	}

	if len(s.IMAPSecret) == 0 {
		return errors.New("store: session imap secret is empty")
	}

	var smtp any
	if s.SMTPSecret != nil {
		smtp = s.SMTPSecret
	}

	if _, err := v.db.ExecContext(ctx, `
		INSERT INTO sessions
			(id_hash, user_id, created_at, expires_at, last_seen_at, remember, imap_secret, smtp_secret,
			 smtp_username)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		s.IDHash, s.UserID, s.CreatedAt.Unix(), s.ExpiresAt.Unix(), s.LastSeenAt.Unix(),
		boolInt(s.Remember), s.IMAPSecret, smtp, s.SMTPUsername); err != nil {
		return fmt.Errorf("store: create session: %w", err)
	}

	hash, err := v.userHash(ctx, s.UserID)
	if err != nil {
		return err
	}

	v.log.Info("store: session created", "user_hash", hash.prefix())

	return nil
}

// Session looks a session up by sha256(sid). An unknown id yields ErrNotFound.
func (v *Velo) Session(ctx context.Context, idHash []byte) (Session, error) {
	var (
		s        Session
		created  int64
		expires  int64
		lastSeen int64
		remember int
		smtp     []byte
	)

	err := v.db.QueryRowContext(ctx, `
		SELECT id_hash, user_id, created_at, expires_at, last_seen_at, remember, imap_secret, smtp_secret, smtp_username
		FROM sessions WHERE id_hash = ?`, idHash).
		Scan(&s.IDHash, &s.UserID, &created, &expires, &lastSeen, &remember, &s.IMAPSecret, &smtp, &s.SMTPUsername)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, fmt.Errorf("store: session: %w", ErrNotFound)
	}

	if err != nil {
		return Session{}, fmt.Errorf("store: look up session: %w", err)
	}

	s.CreatedAt = time.Unix(created, 0).UTC()
	s.ExpiresAt = time.Unix(expires, 0).UTC()
	s.LastSeenAt = time.Unix(lastSeen, 0).UTC()
	s.Remember = remember != 0
	s.SMTPSecret = smtp

	return s, nil
}

// Sessions lists a user's sessions, oldest first.
func (v *Velo) Sessions(ctx context.Context, userID int64) ([]Session, error) {
	rows, err := v.db.QueryContext(ctx, `
		SELECT id_hash, user_id, created_at, expires_at, last_seen_at, remember, imap_secret, smtp_secret, smtp_username
		FROM sessions WHERE user_id = ? ORDER BY created_at, id_hash`, userID)
	if err != nil {
		return nil, fmt.Errorf("store: list sessions: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var out []Session

	for rows.Next() {
		var (
			s        Session
			created  int64
			expires  int64
			lastSeen int64
			remember int
			smtp     []byte
		)

		if err := rows.Scan(&s.IDHash, &s.UserID, &created, &expires, &lastSeen, &remember,
			&s.IMAPSecret, &smtp, &s.SMTPUsername); err != nil {
			return nil, fmt.Errorf("store: scan session: %w", err)
		}

		s.CreatedAt = time.Unix(created, 0).UTC()
		s.ExpiresAt = time.Unix(expires, 0).UTC()
		s.LastSeenAt = time.Unix(lastSeen, 0).UTC()
		s.Remember = remember != 0
		s.SMTPSecret = smtp
		out = append(out, s)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list sessions: %w", err)
	}

	return out, nil
}

// DeleteSession removes one session. An unknown id yields ErrNotFound.
func (v *Velo) DeleteSession(ctx context.Context, idHash []byte) error {
	res, err := v.db.ExecContext(ctx, `DELETE FROM sessions WHERE id_hash = ?`, idHash)
	if err != nil {
		return fmt.Errorf("store: delete session: %w", err)
	}

	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: delete session: %w", err)
	}

	if n == 0 {
		return fmt.Errorf("store: delete session: %w", ErrNotFound)
	}

	return nil
}

// TouchSession rewrites a session's activity timestamps in place: the store
// neither reads the clock nor decides whether a session is still valid, so both
// instants come from the caller. It is how auth slides a non-remember session's
// expiry and records activity on a remember session without re-minting it
// (SPEC §5.3). An unknown id yields ErrNotFound.
func (v *Velo) TouchSession(ctx context.Context, idHash []byte, lastSeenAt, expiresAt time.Time) error {
	res, err := v.db.ExecContext(ctx,
		`UPDATE sessions SET last_seen_at = ?, expires_at = ? WHERE id_hash = ?`,
		lastSeenAt.Unix(), expiresAt.Unix(), idHash)
	if err != nil {
		return fmt.Errorf("store: touch session: %w", err)
	}

	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: touch session: %w", err)
	}

	if n == 0 {
		return fmt.Errorf("store: touch session: %w", ErrNotFound)
	}

	return nil
}

// DeleteAllSessions removes every session of the user. It is the "password now
// rejected" path (SPEC §5.5): unlike DeleteOtherSessions it does not keep one
// row, and unlike deleting "every other" row it is well defined when there is
// no current session. It is not an error when there are none.
func (v *Velo) DeleteAllSessions(ctx context.Context, userID int64) error {
	if _, err := v.db.ExecContext(ctx,
		`DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("store: delete all sessions: %w", err)
	}

	return nil
}

// DeleteOtherSessions removes every session of the user except the one whose
// id hash is keep (SPEC §5.5). It is not an error when there are none.
func (v *Velo) DeleteOtherSessions(ctx context.Context, userID int64, keep []byte) error {
	if _, err := v.db.ExecContext(ctx,
		`DELETE FROM sessions WHERE user_id = ? AND id_hash <> ?`, userID, keep); err != nil {
		return fmt.Errorf("store: delete other sessions: %w", err)
	}

	return nil
}

// UpdateSessionSMTP replaces (or, when blob is nil and username is empty, clears)
// one session's separate SMTP credentials: the sealed password blob and the
// plain login, leaving its id, key, expiry and IMAP secret untouched (SPEC §5.6:
// "Update in Settings changes the credentials for the current session only").
// The store does not interpret the blob: the vault sealed it under the session's
// key, and only that session's cookie can open it. An unknown id yields
// ErrNotFound.
func (v *Velo) UpdateSessionSMTP(ctx context.Context, idHash []byte, username string, blob []byte) error {
	var smtp any
	if blob != nil {
		smtp = blob
	}

	res, err := v.db.ExecContext(ctx,
		`UPDATE sessions SET smtp_secret = ?, smtp_username = ? WHERE id_hash = ?`,
		smtp, username, idHash)
	if err != nil {
		return fmt.Errorf("store: update session smtp: %w", err)
	}

	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: update session smtp: %w", err)
	}

	if n == 0 {
		return fmt.Errorf("store: update session smtp: %w", ErrNotFound)
	}

	return nil
}

// UpdateSessionSMTPUsername changes only one session's separate SMTP login,
// leaving the sealed SMTP password as it is. It backs a PUT that omits the
// password ("keep the one already saved", SPEC §5.6). An unknown id yields
// ErrNotFound.
func (v *Velo) UpdateSessionSMTPUsername(ctx context.Context, idHash []byte, username string) error {
	res, err := v.db.ExecContext(ctx,
		`UPDATE sessions SET smtp_username = ? WHERE id_hash = ?`, username, idHash)
	if err != nil {
		return fmt.Errorf("store: update session smtp username: %w", err)
	}

	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: update session smtp username: %w", err)
	}

	if n == 0 {
		return fmt.Errorf("store: update session smtp username: %w", ErrNotFound)
	}

	return nil
}
