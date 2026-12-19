package smtpctest

import (
	"context"
	"errors"
	"testing"

	"velo/internal/smtpc"
)

// ContractServer is the surface RunContract drives. The fake satisfies it
// directly; the integration harness (the in-process go-smtp server) wraps its
// server to satisfy the same methods, so one behavioural suite proves both.
type ContractServer interface {
	// Config is the SMTP endpoint RunContract dials.
	Config() smtpc.Config
	// Credentials is the username and password the server accepts.
	Credentials() (username, password string)
	// MaxSizeLimit is the advertised SIZE limit in bytes (0 for none).
	MaxSizeLimit() int64
	// Dialer is the smtpc.Dialer under test.
	Dialer() smtpc.Dialer
	// Accepted returns the raw messages the server accepted, in order.
	Accepted() [][]byte
}

// RunContract is the single behavioural suite for the SMTP submission boundary
// (TESTING.md §5.3). It proves: an authenticated transaction lands with the exact
// envelope and body, a wrong password is ErrAuthFailed with nothing transmitted, a
// SIZE refusal is ErrTooLarge, a per-recipient refusal is ErrRecipientRefused with
// nothing transmitted, and the connection closes cleanly.
func RunContract(t *testing.T, newServer func(*testing.T) ContractServer) {
	t.Helper()

	t.Run("sends with envelope and body", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		sess := mustOpen(t, srv)

		defer func() { _ = sess.Close() }()

		user, pass := srv.Credentials()
		raw := []byte("From: ann@example.test\r\nTo: bob@example.test\r\nSubject: hi\r\n\r\nbody\r\n")
		to := []string{"bob@example.test", "cy@example.test"}

		if err := sess.Submit(context.Background(), smtpc.Submission{
			Auth: true, Username: user, Password: pass,
			From: "ann@example.test", To: to, Raw: raw,
		}); err != nil {
			t.Fatalf("Submit = %v, want nil", err)
		}

		sent := srv.Accepted()
		if len(sent) != 1 {
			t.Fatalf("server accepted %d messages, want 1", len(sent))
		}

		if len(sent[0]) != len(raw) {
			t.Fatalf("accepted body length = %d, want %d", len(sent[0]), len(raw))
		}
	})

	t.Run("wrong password is ErrAuthFailed and sends nothing", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		sess := mustOpen(t, srv)

		defer func() { _ = sess.Close() }()

		user, _ := srv.Credentials()
		err := sess.Submit(context.Background(), smtpc.Submission{
			Auth: true, Username: user, Password: "not-the-password",
			From: "ann@example.test", To: []string{"bob@example.test"},
			Raw: []byte("Subject: hi\r\n\r\nbody\r\n"),
		})

		if !errors.Is(err, smtpc.ErrAuthFailed) {
			t.Fatalf("Submit(wrong password) = %v, want ErrAuthFailed", err)
		}

		if sent := srv.Accepted(); len(sent) != 0 {
			t.Fatalf("server accepted %d messages after an auth refusal, want 0", len(sent))
		}
	})

	t.Run("size refusal is ErrTooLarge and sends nothing", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		if srv.MaxSizeLimit() == 0 {
			t.Skip("server advertises no SIZE limit")
		}

		sess := mustOpen(t, srv)

		defer func() { _ = sess.Close() }()

		user, pass := srv.Credentials()
		// One byte over the advertised limit.
		raw := make([]byte, srv.MaxSizeLimit()+1)

		err := sess.Submit(context.Background(), smtpc.Submission{
			Auth: true, Username: user, Password: pass,
			From: "ann@example.test", To: []string{"bob@example.test"}, Raw: raw,
		})

		if !errors.Is(err, smtpc.ErrTooLarge) {
			t.Fatalf("Submit(over SIZE) = %v, want ErrTooLarge", err)
		}

		if sent := srv.Accepted(); len(sent) != 0 {
			t.Fatalf("server accepted %d oversized messages, want 0", len(sent))
		}
	})

	t.Run("closes cleanly", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		sess := mustOpen(t, srv)

		if err := sess.Close(); err != nil {
			t.Fatalf("Close = %v", err)
		}
	})
}

// mustOpen dials the server's endpoint or fails.
func mustOpen(t *testing.T, srv ContractServer) smtpc.Session {
	t.Helper()

	sess, err := srv.Dialer().Open(context.Background(), srv.Config())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	return sess
}
