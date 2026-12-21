package keystore

import (
	"context"
	"fmt"
	"io"
	"log/slog"

	"velo/internal/imapc"
	"velo/internal/store"
	"velo/internal/vault"
)

// UserStore is the slice of *store.Velo roaming credentials write (SPEC §5.6,
// §9.1): a user's separate SMTP login, the password sealed under the vault key,
// and the key's id.
type UserStore interface {
	SetUserSMTPCredentials(ctx context.Context, userID int64, username string, blob []byte, keyID string) error
	SetUserSMTPUsername(ctx context.Context, userID int64, username string) error
	ClearUserSMTPCredentials(ctx context.Context, userID int64) error
}

// Roaming persists a user's separate SMTP credentials per user rather than per
// session, so every browser and fresh sign-in gets them (SPEC §5.6). The login is
// stored as is; the password is sealed under the mailbox-held vault key. It is the
// write half the API reaches from Settings; sign-in reads through Store.Fetch.
type Roaming struct {
	store  UserStore
	keys   *Store
	opener imapc.Opener
	rand   io.Reader
	log    *slog.Logger
}

// NewRoaming builds the roaming writer. opener dials the user's IMAP server to
// reach the key; rand supplies the GCM nonce. A nil logger discards.
func NewRoaming(st UserStore, keys *Store, opener imapc.Opener, rand io.Reader, logger *slog.Logger) *Roaming {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	return &Roaming{store: st, keys: keys, opener: opener, rand: rand, log: logger}
}

// Save stores the user's separate SMTP login and password for roaming. A nil
// password stores the login alone and needs no key. Otherwise the password is
// sealed under the key in the user's mailbox, created on first use, which takes an
// IMAP session opened with imapPassword.
//
// When the key store is unavailable (a read-only account, a refused CREATE or
// APPEND, a server error) Save does not fail: it clears the user's stored
// credentials, so no other browser later picks up the superseded ones, and logs a
// warning naming only the user hash and the failing stage. The caller keeps the
// credentials on the session, as before roaming, and GET /api/session reports the
// mismatch as smtpRoaming false. An error is a database failure.
func (r *Roaming) Save(
	ctx context.Context, user store.User, imapPassword, username string, password *string,
) error {
	if password == nil {
		if err := r.store.SetUserSMTPCredentials(ctx, user.ID, username, nil, ""); err != nil {
			return fmt.Errorf("keystore: save smtp login: %w", err)
		}

		return nil
	}

	key, err := r.ensureKey(ctx, user, imapPassword)
	if err != nil {
		r.log.Warn("keystore: vault key unavailable",
			"user_hash", userHash(user), "stage", string(StageOf(err)))

		if cerr := r.store.ClearUserSMTPCredentials(ctx, user.ID); cerr != nil {
			return fmt.Errorf("keystore: clear smtp credentials: %w", cerr)
		}

		return nil
	}

	blob, err := vault.SealWithKey(key, []byte(*password), vault.PurposeUserSMTP, user.ID, r.rand)
	if err != nil {
		return fmt.Errorf("keystore: seal smtp password: %w", err)
	}

	if err := r.store.SetUserSMTPCredentials(ctx, user.ID, username, blob, key.ID()); err != nil {
		return fmt.Errorf("keystore: save smtp credentials: %w", err)
	}

	return nil
}

// SaveUsername changes only the user's separate SMTP login and keeps the stored
// password: the "password omitted" mode of PUT /api/smtp_credentials.
func (r *Roaming) SaveUsername(ctx context.Context, userID int64, username string) error {
	if err := r.store.SetUserSMTPUsername(ctx, userID, username); err != nil {
		return fmt.Errorf("keystore: save smtp login: %w", err)
	}

	return nil
}

// Clear removes the user's stored separate SMTP login, password and key id. The
// key message stays in the mailbox: it holds no secret on its own, and a later
// save reuses it.
func (r *Roaming) Clear(ctx context.Context, userID int64) error {
	if err := r.store.ClearUserSMTPCredentials(ctx, userID); err != nil {
		return fmt.Errorf("keystore: clear smtp credentials: %w", err)
	}

	return nil
}

// ensureKey dials the user's IMAP server, logs in and returns the vault key,
// creating it on first use, all inside the store's budget. The dial and login are
// part of that budget: a stuck one is cut by closing the session.
func (r *Roaming) ensureKey(ctx context.Context, user store.User, imapPassword string) (vault.Key, error) {
	cfg := imapc.Config{
		Host:     user.Key.IMAPHost,
		Port:     user.Key.IMAPPort,
		Security: imapc.Security(user.IMAPSecurity),
		Trusted:  user.IMAPTrusted,
	}

	sl := &slot{}

	return r.keys.run(ctx, sl, func() (vault.Key, error) {
		sess, err := r.opener.Open(ctx, cfg)
		if err != nil {
			return vault.Key{}, &Error{Stage: StageDial, Err: err}
		}

		if !sl.adopt(sess) {
			return vault.Key{}, &Error{Stage: StageTimeout, Err: ErrTimeout}
		}

		defer func() { _ = sess.Close() }()

		if err := sess.Login(ctx, user.Key.Username, imapPassword); err != nil {
			return vault.Key{}, &Error{Stage: StageLogin, Err: err}
		}

		return r.keys.ensure(ctx, sess)
	})
}

// userHash is the short, non-identifying user hash a log line carries (SPEC §16,
// P4).
func userHash(user store.User) string {
	hash := user.Key.Hash().String()
	if len(hash) > 12 {
		return hash[:12]
	}

	return hash
}
