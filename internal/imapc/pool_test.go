package imapc_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"velo/internal/imapc"
	"velo/internal/imapc/imapctest"
)

// newPool builds a pool over a fake mail server with the given capabilities.
func newPool(t *testing.T, caps imapc.Capabilities) (*imapc.Pool, *imapctest.FakeMailServer) {
	t.Helper()

	mail := imapctest.NewFakeMailServer().
		SetCredentials("[REDACTED_EMAIL]", "canary-password").
		SetCapabilities(caps).
		SetStartTLS(true)

	pool := imapc.NewPool(mail, endpointFor(mail), "[REDACTED_EMAIL]", "canary-password")

	t.Cleanup(func() { _ = pool.Close() })

	return pool, mail
}

// endpointFor builds an imapc.Config from the fake's endpoint.
func endpointFor(mail *imapctest.FakeMailServer) imapc.Config {
	return imapc.Config{Host: mail.Endpoint().Host, Port: mail.Endpoint().Port, Security: mail.Endpoint().Security}
}

// dialCount returns how many DIAL commands the fake has recorded.
func dialCount(mail *imapctest.FakeMailServer) int {
	n := 0

	for _, cmd := range mail.Commands() {
		if len(cmd) >= 4 && cmd[:4] == "DIAL" {
			n++
		}
	}

	return n
}

// TestPoolDialsEachLaneOnce proves each lane dials once and later acquires
// reuse the connection (SPEC.md §6.5, plan §5).
func TestPoolDialsEachLaneOnce(t *testing.T) {
	t.Parallel()

	pool, mail := newPool(t, imapctest.FullCapabilities())

	for _, role := range []imapc.Role{imapc.RoleIdle, imapc.RoleForeground, imapc.RoleBackground} {
		lease, err := pool.Acquire(context.Background(), role)
		if err != nil {
			t.Fatalf("Acquire(%s): %v", role, err)
		}

		if lease.Session() == nil {
			t.Fatalf("Acquire(%s) returned a nil session", role)
		}

		lease.Release()

		again, err := pool.Acquire(context.Background(), role)
		if err != nil {
			t.Fatalf("second Acquire(%s): %v", role, err)
		}

		again.Release()
	}

	if got := dialCount(mail); got != 3 {
		t.Fatalf("dial count = %d, want 3 (one per lane)", got)
	}
}

// TestPoolNeverOpensAFourthConnection proves concurrent acquires across the
// three lanes never exceed the ceiling (plan §5).
func TestPoolNeverOpensAFourthConnection(t *testing.T) {
	t.Parallel()

	pool, mail := newPool(t, imapctest.FullCapabilities())

	var wg sync.WaitGroup

	roles := []imapc.Role{imapc.RoleIdle, imapc.RoleForeground, imapc.RoleBackground}

	for i := 0; i < 30; i++ {
		wg.Add(1)

		go func(role imapc.Role) {
			defer wg.Done()

			lease, err := pool.Acquire(context.Background(), role)
			if err != nil {
				t.Errorf("Acquire(%s): %v", role, err)

				return
			}

			defer lease.Release()
			_ = lease.Session()
		}(roles[i%len(roles)])
	}

	wg.Wait()

	if got := dialCount(mail); got > 3 {
		t.Fatalf("dial count = %d, want <= 3", got)
	}
}

// TestPoolLaneIsExclusive proves a held lane blocks a second acquire for the
// same role until Release, and never dials a fourth connection.
func TestPoolLaneIsExclusive(t *testing.T) {
	t.Parallel()

	pool, mail := newPool(t, imapctest.FullCapabilities())

	lease, err := pool.Acquire(context.Background(), imapc.RoleForeground)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}

	acquired := make(chan struct{})

	go func() {
		second, err := pool.Acquire(context.Background(), imapc.RoleForeground)
		if err != nil {
			t.Errorf("second Acquire: %v", err)

			return
		}

		second.Release()

		close(acquired)
	}()

	// The second acquire must not have returned while the first lease is held.
	select {
	case <-acquired:
		t.Fatal("second Acquire returned while the lane was held")
	default:
	}

	lease.Release()

	<-acquired

	if got := dialCount(mail); got != 1 {
		t.Fatalf("dial count = %d, want 1 (same lane reused)", got)
	}
}

// TestPoolRedialAfterPoison proves a poisoned lane redials on the next acquire.
func TestPoolRedialAfterPoison(t *testing.T) {
	t.Parallel()

	pool, mail := newPool(t, imapctest.FullCapabilities())

	lease, err := pool.Acquire(context.Background(), imapc.RoleBackground)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}

	lease.Poison()
	lease.Release()

	if got := dialCount(mail); got != 1 {
		t.Fatalf("dial count after first acquire = %d, want 1", got)
	}

	again, err := pool.Acquire(context.Background(), imapc.RoleBackground)
	if err != nil {
		t.Fatalf("Acquire after poison: %v", err)
	}

	again.Release()

	if got := dialCount(mail); got != 2 {
		t.Fatalf("dial count after poison redial = %d, want 2", got)
	}
}

// TestPoolLoginFailureIsErrAuthFailed proves a refused login returns
// ErrAuthFailed and does not hand out a lease (plan §2.2).
func TestPoolLoginFailureIsErrAuthFailed(t *testing.T) {
	t.Parallel()

	mail := imapctest.NewFakeMailServer().
		SetCredentials("[REDACTED_EMAIL]", "canary-password").
		SetCapabilities(imapctest.FullCapabilities()).
		SetStartTLS(true)

	pool := imapc.NewPool(mail, endpointFor(mail), "[REDACTED_EMAIL]", "wrong-password")

	t.Cleanup(func() { _ = pool.Close() })

	_, err := pool.Acquire(context.Background(), imapc.RoleForeground)
	if !errors.Is(err, imapc.ErrAuthFailed) {
		t.Fatalf("Acquire(wrong password) = %v, want ErrAuthFailed", err)
	}
}

// TestPoolCheckRequiredBeforeLease proves a server missing MOVE and UIDPLUS is
// refused at first acquire (CheckRequired runs before a lease is handed out).
func TestPoolCheckRequiredBeforeLease(t *testing.T) {
	t.Parallel()

	pool, _ := newPool(t, imapctest.NoMoveCapabilities())

	_, err := pool.Acquire(context.Background(), imapc.RoleForeground)
	if !errors.Is(err, imapc.ErrMissingCapability) {
		t.Fatalf("Acquire(no MOVE/UIDPLUS) = %v, want ErrMissingCapability", err)
	}
}

// TestPoolCloseClosesAllLanes proves Close drains every lane and a later
// Acquire fails.
func TestPoolCloseClosesAllLanes(t *testing.T) {
	t.Parallel()

	pool, mail := newPool(t, imapctest.FullCapabilities())

	for _, role := range []imapc.Role{imapc.RoleIdle, imapc.RoleForeground, imapc.RoleBackground} {
		lease, err := pool.Acquire(context.Background(), role)
		if err != nil {
			t.Fatalf("Acquire(%s): %v", role, err)
		}

		lease.Release()
	}

	mail.ResetCommands()

	if err := pool.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	closed := 0

	for _, cmd := range mail.Commands() {
		if cmd == "CLOSE" {
			closed++
		}
	}

	if closed != 3 {
		t.Fatalf("CLOSE count = %d, want 3", closed)
	}

	if _, err := pool.Acquire(context.Background(), imapc.RoleForeground); err == nil {
		t.Fatal("Acquire after Close = nil, want an error")
	}
}
