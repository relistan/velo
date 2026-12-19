//go:build integration

package integration

import (
	"context"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"

	"velo/internal/imapc"
	"velo/internal/testsupport"
)

// TestRealConnIdleCloseJoins proves the real conn's Idle starts, receives an
// update from a second client, and that Close joins the IDLE goroutines without
// a leak (goleak at TestMain is the evidence). It drives the real go-imap client
// over loopback TLS.
func TestRealConnIdleCloseJoins(t *testing.T) {
	t.Parallel()

	srv := newMemMailboxServer(t, imap.CapSet{
		imap.CapIMAP4rev1: {},
		imap.CapUIDPlus:   {},
		imap.CapIdle:      {},
	}, false)
	srv.SeedFolder("INBOX")

	sess, err := srv.Opener().Open(context.Background(), srv.Endpoint())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	if err := sess.Login(context.Background(), srv.username, srv.password); err != nil {
		t.Fatalf("Login: %v", err)
	}

	if _, err := sess.Select(context.Background(), "INBOX", nil); err != nil {
		t.Fatalf("Select: %v", err)
	}

	updates := make(chan imapc.Update, 8)
	_, err = sess.Idle(context.Background(), func(u imapc.Update) {
		if u.Kind != imapc.UpdateExists {
			return
		}

		select {
		case updates <- u:
		default:
		}
	})
	if err != nil {
		t.Fatalf("Idle: %v", err)
	}

	second, err := srv.SecondClient()
	if err != nil {
		t.Fatalf("SecondClient: %v", err)
	}

	if _, err := second.Append(context.Background(), "INBOX", []byte("Subject: x\r\n\r\nbody\r\n"), nil, time.Time{}); err != nil {
		t.Fatalf("second Append: %v", err)
	}

	_ = testsupport.Await(t, updates, testsupport.DefaultTimeout)

	if err := second.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}

	// Close while IDLE is still running must join the IDLE goroutines without a
	// leak (goleak at TestMain is the evidence). Do NOT call handle.Stop: Close
	// owns the join.
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// TestIdleStopThenClose proves Stop ends IDLE and Close is then a clean no-op.
func TestIdleStopThenClose(t *testing.T) {
	t.Parallel()

	srv := newMemMailboxServer(t, imap.CapSet{
		imap.CapIMAP4rev1: {},
		imap.CapUIDPlus:   {},
		imap.CapIdle:      {},
	}, false)
	srv.SeedFolder("INBOX")

	sess, err := srv.Opener().Open(context.Background(), srv.Endpoint())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	if err := sess.Login(context.Background(), srv.username, srv.password); err != nil {
		t.Fatalf("Login: %v", err)
	}

	if _, err := sess.Select(context.Background(), "INBOX", nil); err != nil {
		t.Fatalf("Select: %v", err)
	}

	handle, err := sess.Idle(context.Background(), func(imapc.Update) {})
	if err != nil {
		t.Fatalf("Idle: %v", err)
	}

	if err := handle.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	// Stop is idempotent.
	if err := handle.Stop(); err != nil {
		t.Fatalf("second Stop: %v", err)
	}

	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
