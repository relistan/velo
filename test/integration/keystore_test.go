//go:build integration

package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"

	"velo/internal/imapc"
	"velo/internal/keystore"
	"velo/internal/testsupport"
)

// TestKeystoreOverTheWire runs the vault key store (SPEC §5.6) through the real
// go-imap client against the memory server: CREATE of the Velo folder, APPEND of
// the key message, the header SEARCH with an empty value, FETCH of the body and the
// first-use race's UID EXPUNGE cleanup. The wire is the boundary the unit tier's
// fake only models.
func TestKeystoreOverTheWire(t *testing.T) {
	t.Parallel()

	srv := newMemMailboxServer(t, imap.CapSet{
		imap.CapIMAP4rev1: {},
		imap.CapUIDPlus:   {},
		imap.CapMove:      {},
		imap.CapIdle:      {},
	}, true)
	srv.SeedFolder("INBOX")

	open := func() imapc.Session {
		sess, err := srv.Opener().Open(context.Background(), srv.Endpoint())
		if err != nil {
			t.Fatalf("Open: %v", err)
		}

		t.Cleanup(func() { _ = sess.Close() })

		if err := sess.Login(context.Background(), srv.username, srv.password); err != nil {
			t.Fatalf("Login: %v", err)
		}

		return sess
	}

	rnd := testsupport.Random(t)
	clock := testsupport.NewClock(t)
	keys := keystore.New(rnd, clock, keystore.Config{Timeout: 5 * time.Second})

	if _, err := keys.Fetch(context.Background(), open()); !errors.Is(err, keystore.ErrNoKey) {
		t.Fatalf("Fetch on an empty mailbox = %v, want ErrNoKey", err)
	}

	created, err := keys.Ensure(context.Background(), open())
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	// Another connection, and a second Ensure, read the same key back.
	for name, read := range map[string]func() (string, error){
		"Fetch": func() (string, error) {
			k, err := keys.Fetch(context.Background(), open())

			return k.ID(), err
		},
		"Ensure": func() (string, error) {
			k, err := keys.Ensure(context.Background(), open())

			return k.ID(), err
		},
	} {
		id, err := read()
		if err != nil || id != created.ID() {
			t.Errorf("%s = (%q, %v), want the created key %q", name, id, err, created.ID())
		}
	}

	sess := open()

	data, err := sess.Select(context.Background(), "Velo", nil)
	if err != nil || data.NumMessages != 1 {
		t.Fatalf("Velo folder = (%d messages, %v), want exactly one key message", data.NumMessages, err)
	}

	inbox, err := sess.Select(context.Background(), "INBOX", nil)
	if err != nil || inbox.NumMessages != 0 {
		t.Errorf("INBOX = (%d messages, %v), want it untouched", inbox.NumMessages, err)
	}
}
