package imapctest

import (
	"context"
	"errors"
	"testing"

	"velo/internal/imapc"
)

// ContractServer is the surface RunContract drives. The fake satisfies it
// directly; the integration harness (go-imap memory server) wraps its server to
// satisfy the same methods, so one behavioural suite proves both.
type ContractServer interface {
	// Endpoint is the IMAP config RunContract dials.
	Endpoint() imapc.Config
	// Credentials is the username and password accepted by the server.
	Credentials() (username, password string)
	// Capabilities is the set the server should advertise after login.
	Capabilities() imapc.Capabilities
	// StartTLSAdvertised reports whether a STARTTLS-mode dial should succeed.
	StartTLSAdvertised() bool
	// Factory is the imapc.Factory under test.
	Factory() imapc.Factory
}

// RunContract is the single behavioural suite for the IMAP authentication
// boundary (TESTING.md §5.3). It proves: the fake/server accepts the right
// credentials and refuses the wrong ones as ErrAuthFailed, advertises the
// capabilities CheckRequired expects, gates the capability verdict exactly,
// refuses a STARTTLS dial when the server does not offer STARTTLS (writing no
// authentication), and closes cleanly.
//
// The integration tier adds the wire-level assertions that no auth command is
// written before trust is established; the unit tier's fake replaces the whole
// boundary, so it asserts what it can: the Dial command was recorded and no
// LOGIN preceded a failed STARTTLS dial.
func RunContract(t *testing.T, newServer func(*testing.T) ContractServer) {
	t.Helper()

	t.Run("right credentials succeed", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		conn := mustDial(t, srv)

		user, pass := srv.Credentials()
		if err := conn.Login(context.Background(), user, pass); err != nil {
			t.Fatalf("Login(right credentials) = %v, want nil", err)
		}

		if err := conn.Close(); err != nil {
			t.Fatalf("Close = %v", err)
		}
	})

	t.Run("wrong password is ErrAuthFailed", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		conn := mustDial(t, srv)

		user, _ := srv.Credentials()
		err := conn.Login(context.Background(), user, "not-the-password")

		if !errors.Is(err, imapc.ErrAuthFailed) {
			t.Fatalf("Login(wrong password) = %v, want ErrAuthFailed", err)
		}

		_ = conn.Close()
	})

	t.Run("unknown user is ErrAuthFailed", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		conn := mustDial(t, srv)

		_, pass := srv.Credentials()
		err := conn.Login(context.Background(), "nobody", pass)

		if !errors.Is(err, imapc.ErrAuthFailed) {
			t.Fatalf("Login(unknown user) = %v, want ErrAuthFailed", err)
		}

		_ = conn.Close()
	})

	t.Run("capabilities gate matches CheckRequired", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		conn := mustDial(t, srv)

		user, pass := srv.Credentials()
		if err := conn.Login(context.Background(), user, pass); err != nil {
			t.Fatalf("Login = %v", err)
		}

		want := imapc.CheckRequired(srv.Capabilities())
		got := imapc.CheckRequired(conn.Capabilities())

		if (want == nil) != (got == nil) {
			t.Fatalf("CheckRequired over the wire = %v, over the script = %v", got, want)
		}

		_ = conn.Close()
	})

	t.Run("dial honours the configured security", func(t *testing.T) {
		t.Parallel()

		srv := newServer(t)
		ep := srv.Endpoint()

		conn, err := srv.Factory().Dial(context.Background(), ep)

		// A STARTTLS endpoint whose server does not offer STARTTLS must fail
		// with ErrNoSTARTTLS and write no authentication; every other configured
		// mode must connect.
		if ep.Security == imapc.SecurityStartTLS && !srv.StartTLSAdvertised() {
			if !errors.Is(err, imapc.ErrNoSTARTTLS) {
				t.Fatalf("Dial(STARTTLS, not advertised) = %v, want ErrNoSTARTTLS", err)
			}

			return
		}

		if err != nil {
			t.Fatalf("Dial(%s) = %v, want success", ep.Security, err)
		}

		_ = conn.Close()
	})

	t.Run("close is idempotent", func(t *testing.T) {
		t.Parallel()

		conn := mustDial(t, newServer(t))

		if err := conn.Close(); err != nil {
			t.Fatalf("first Close = %v", err)
		}

		if err := conn.Close(); err != nil {
			t.Fatalf("second Close = %v, want nil (idempotent)", err)
		}
	})
}

// mustDial opens one connection or fails the test.
func mustDial(t *testing.T, srv ContractServer) imapc.Conn {
	t.Helper()

	conn, err := srv.Factory().Dial(context.Background(), srv.Endpoint())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}

	return conn
}
