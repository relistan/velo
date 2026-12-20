package imapc_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"velo/internal/imapc"
	"velo/internal/imapc/imapctest"
	"velo/internal/testsupport"
)

// closeCount returns how many CLOSE commands the fake has recorded.
func closeCount(mail *imapctest.FakeMailServer) int {
	n := 0

	for _, cmd := range mail.Commands() {
		if cmd == "CLOSE" {
			n++
		}
	}

	return n
}

// acquireParts checks out n part leases, failing the test on any error.
func acquireParts(t *testing.T, pool *imapc.Pool, n int) []*imapc.PartLease {
	t.Helper()

	leases := make([]*imapc.PartLease, 0, n)

	for i := 0; i < n; i++ {
		lease, err := pool.AcquirePart(context.Background())
		if err != nil {
			t.Fatalf("AcquirePart #%d: %v", i, err)
		}

		leases = append(leases, lease)
	}

	return leases
}

// TestPartPoolCapsConcurrencyAtSix proves twenty goroutines holding part leases
// never run more than MaxPartConns at once, and that six do run at once
// (SPEC.md §6.5). Holders leave only when the test lets one go, so the count is
// decided by the pool, not by timing.
func TestPartPoolCapsConcurrencyAtSix(t *testing.T) {
	t.Parallel()

	pool, mail := newPool(t, imapctest.FullCapabilities())

	const total = 20

	var (
		current, peak atomic.Int32
		wg            sync.WaitGroup
	)

	entered := make(chan struct{}, total)
	release := make(chan struct{})

	for i := 0; i < total; i++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			lease, err := pool.AcquirePart(context.Background())
			if err != nil {
				t.Errorf("AcquirePart: %v", err)

				return
			}

			now := current.Add(1)

			for {
				old := peak.Load()
				if now <= old || peak.CompareAndSwap(old, now) {
					break
				}
			}

			entered <- struct{}{}

			<-release

			current.Add(-1)
			lease.Release()
		}()
	}

	for i := 0; i < imapc.MaxPartConns; i++ {
		testsupport.Await(t, entered, testsupport.DefaultTimeout)
	}

	// Let holders go one at a time; each hand-off admits exactly one waiter.
	for i := imapc.MaxPartConns; i < total; i++ {
		release <- struct{}{}

		testsupport.Await(t, entered, testsupport.DefaultTimeout)
	}

	close(release)
	wg.Wait()

	if got := peak.Load(); got != imapc.MaxPartConns {
		t.Fatalf("peak concurrent part leases = %d, want %d", got, imapc.MaxPartConns)
	}

	if got := dialCount(mail); got != imapc.MaxPartConns {
		t.Fatalf("dial count = %d, want %d (released connections are reused)", got, imapc.MaxPartConns)
	}
}

// TestPartPoolSeventhWaitsForARelease proves the seventh lease is not granted
// until one of the six is returned, and then reuses that connection instead of
// dialling a seventh.
func TestPartPoolSeventhWaitsForARelease(t *testing.T) {
	t.Parallel()

	pool, mail := newPool(t, imapctest.FullCapabilities())

	held := acquireParts(t, pool, imapc.MaxPartConns)

	if leased, idle := pool.PartConns(); leased != imapc.MaxPartConns || idle != 0 {
		t.Fatalf("PartConns = %d leased, %d idle, want %d, 0", leased, idle, imapc.MaxPartConns)
	}

	seventh := make(chan *imapc.PartLease, 1)

	go func() {
		lease, err := pool.AcquirePart(context.Background())
		if err != nil {
			t.Errorf("seventh AcquirePart: %v", err)
		}

		seventh <- lease
	}()

	held[0].Release()

	lease := testsupport.Await(t, seventh, testsupport.DefaultTimeout)
	if lease == nil {
		return
	}

	if got := dialCount(mail); got != imapc.MaxPartConns {
		t.Fatalf("dial count = %d, want %d (the seventh reuses the released connection)", got, imapc.MaxPartConns)
	}

	lease.Release()

	for _, l := range held[1:] {
		l.Release()
	}
}

// TestPartPoolReusesIdleConnection proves a released part connection is reused
// by the next acquire, and a poisoned one is closed and redialled.
func TestPartPoolReusesIdleConnection(t *testing.T) {
	t.Parallel()

	pool, mail := newPool(t, imapctest.FullCapabilities())

	first := acquireParts(t, pool, 1)[0]
	sess := first.Session()
	first.Release()

	again := acquireParts(t, pool, 1)[0]
	if again.Session() != sess {
		t.Fatal("second AcquirePart did not reuse the released connection")
	}

	again.Poison()
	again.Release()
	again.Release() // a second Release must not return a second token

	if got := closeCount(mail); got != 1 {
		t.Fatalf("CLOSE count after poison = %d, want 1", got)
	}

	third := acquireParts(t, pool, 1)[0]
	defer third.Release()

	if third.Session() == sess {
		t.Fatal("a poisoned connection was handed out again")
	}

	if got := dialCount(mail); got != 2 {
		t.Fatalf("dial count = %d, want 2", got)
	}
}

// TestPartPoolDoesNotBlockLanes proves part leases and lane leases are
// independent: six held part leases do not delay any lane, and three held lanes
// do not delay a part lease (SPEC.md §6.5).
func TestPartPoolDoesNotBlockLanes(t *testing.T) {
	t.Parallel()

	pool, _ := newPool(t, imapctest.FullCapabilities())

	done := make(chan struct{})

	go func() {
		defer close(done)

		parts := acquireParts(t, pool, imapc.MaxPartConns)

		lanes := make([]*imapc.Lease, 0, 3)

		for _, role := range []imapc.Role{imapc.RoleIdle, imapc.RoleForeground, imapc.RoleBackground} {
			lease, err := pool.Acquire(context.Background(), role)
			if err != nil {
				t.Errorf("Acquire(%s) with all part leases held: %v", role, err)

				return
			}

			lanes = append(lanes, lease)
		}

		for _, p := range parts {
			p.Release()
		}

		// All three lanes are still held; a part lease must not need one.
		extra, err := pool.AcquirePart(context.Background())
		if err != nil {
			t.Errorf("AcquirePart with all lanes held: %v", err)
		} else {
			extra.Release()
		}

		for _, l := range lanes {
			l.Release()
		}
	}()

	testsupport.Await(t, done, testsupport.DefaultTimeout)
}

// TestPartPoolDialFailureFreesTheSlot proves a refused connection returns an
// error and gives its slot back: more failures than slots never wedge the
// semaphore, and the pool works once the server accepts again.
func TestPartPoolDialFailureFreesTheSlot(t *testing.T) {
	t.Parallel()

	t.Run("login refused", func(t *testing.T) {
		t.Parallel()

		pool, mail := newPool(t, imapctest.FullCapabilities())
		mail.SetRefuseAuth(true)

		for i := 0; i < imapc.MaxPartConns+2; i++ {
			if _, err := pool.AcquirePart(context.Background()); !errors.Is(err, imapc.ErrAuthFailed) {
				t.Fatalf("AcquirePart #%d = %v, want ErrAuthFailed", i, err)
			}
		}

		if leased, _ := pool.PartConns(); leased != 0 {
			t.Fatalf("leased = %d after failures, want 0", leased)
		}

		mail.SetRefuseAuth(false)

		acquireParts(t, pool, 1)[0].Release()
	})

	t.Run("dial refused", func(t *testing.T) {
		t.Parallel()

		boom := errors.New("connection refused")
		refuse := &atomic.Bool{}
		refuse.Store(true)

		mail := imapctest.NewFakeMailServer().
			SetCredentials("[REDACTED_EMAIL]", "canary-password").
			SetCapabilities(imapctest.FullCapabilities()).
			SetStartTLS(true)

		pool := imapc.NewPool(openerFunc(func(ctx context.Context, cfg imapc.Config) (imapc.Session, error) {
			if refuse.Load() {
				return nil, boom
			}

			return mail.Open(ctx, cfg)
		}), endpointFor(mail), "[REDACTED_EMAIL]", "canary-password")

		t.Cleanup(func() { _ = pool.Close() })

		for i := 0; i < imapc.MaxPartConns+2; i++ {
			if _, err := pool.AcquirePart(context.Background()); !errors.Is(err, boom) {
				t.Fatalf("AcquirePart #%d = %v, want the dial error", i, err)
			}
		}

		refuse.Store(false)

		acquireParts(t, pool, 1)[0].Release()
	})
}

// openerFunc adapts a function to imapc.Opener.
type openerFunc func(context.Context, imapc.Config) (imapc.Session, error)

func (f openerFunc) Open(ctx context.Context, cfg imapc.Config) (imapc.Session, error) {
	return f(ctx, cfg)
}

// TestPartPoolContextCancelEndsTheWait proves a waiter whose context is
// cancelled returns that error without taking or leaking a slot.
func TestPartPoolContextCancelEndsTheWait(t *testing.T) {
	t.Parallel()

	pool, _ := newPool(t, imapctest.FullCapabilities())
	held := acquireParts(t, pool, imapc.MaxPartConns)

	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)

	go func() {
		_, err := pool.AcquirePart(ctx)
		result <- err
	}()

	cancel()

	if err := testsupport.Await(t, result, testsupport.DefaultTimeout); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled AcquirePart = %v, want context.Canceled", err)
	}

	if leased, _ := pool.PartConns(); leased != imapc.MaxPartConns {
		t.Fatalf("leased = %d, want %d (the waiter took no slot)", leased, imapc.MaxPartConns)
	}

	// The slot a release frees is usable: the cancelled waiter did not eat it.
	held[0].Release()
	acquireParts(t, pool, 1)[0].Release()

	for _, l := range held[1:] {
		l.Release()
	}
}

// TestPartPoolCloseIdlePartsKeepsLeased proves CloseIdleParts closes parked
// connections only and leaves a leased one working.
func TestPartPoolCloseIdlePartsKeepsLeased(t *testing.T) {
	t.Parallel()

	pool, mail := newPool(t, imapctest.FullCapabilities())
	leases := acquireParts(t, pool, 4)

	for _, l := range leases[:3] {
		l.Release()
	}

	if got := pool.CloseIdleParts(); got != 3 {
		t.Fatalf("CloseIdleParts = %d, want 3", got)
	}

	if got := closeCount(mail); got != 3 {
		t.Fatalf("CLOSE count = %d, want 3 (the leased connection stays open)", got)
	}

	if leased, idle := pool.PartConns(); leased != 1 || idle != 0 {
		t.Fatalf("PartConns = %d leased, %d idle, want 1, 0", leased, idle)
	}

	if got := pool.CloseIdleParts(); got != 0 {
		t.Fatalf("second CloseIdleParts = %d, want 0", got)
	}

	leases[3].Release()

	// The released connection parks again and closes on the next sweep.
	if got := pool.CloseIdleParts(); got != 1 {
		t.Fatalf("CloseIdleParts after release = %d, want 1", got)
	}
}

// TestPartPoolCloseClosesEverything proves Close closes the lanes and every
// part connection, leased or parked, wakes a waiter with ErrPoolClosed, refuses
// later acquires, and lets a late release pass quietly.
func TestPartPoolCloseClosesEverything(t *testing.T) {
	t.Parallel()

	pool, mail := newPool(t, imapctest.FullCapabilities())

	lane, err := pool.Acquire(context.Background(), imapc.RoleForeground)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}

	lane.Release()

	held := acquireParts(t, pool, imapc.MaxPartConns)

	waiter := make(chan error, 1)

	go func() {
		_, err := pool.AcquirePart(context.Background())
		waiter <- err
	}()

	mail.ResetCommands()

	if err := pool.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if err := testsupport.Await(t, waiter, testsupport.DefaultTimeout); !errors.Is(err, imapc.ErrPoolClosed) {
		t.Fatalf("waiter after Close = %v, want ErrPoolClosed", err)
	}

	// The foreground lane plus six leased part connections.
	if got := closeCount(mail); got != 1+imapc.MaxPartConns {
		t.Fatalf("CLOSE count = %d, want %d", got, 1+imapc.MaxPartConns)
	}

	if _, err := pool.AcquirePart(context.Background()); !errors.Is(err, imapc.ErrPoolClosed) {
		t.Fatalf("AcquirePart after Close = %v, want ErrPoolClosed", err)
	}

	// A fetch finishing after Close releases without parking anything or
	// closing a connection twice.
	for _, l := range held {
		l.Release()
	}

	if leased, idle := pool.PartConns(); leased != 0 || idle != 0 {
		t.Fatalf("PartConns after late releases = %d leased, %d idle, want 0, 0", leased, idle)
	}

	if got := closeCount(mail); got != 1+imapc.MaxPartConns {
		t.Fatalf("CLOSE count after late releases = %d, want %d", got, 1+imapc.MaxPartConns)
	}

	if err := pool.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

// TestPartPoolCloseClosesParkedConnections proves Close also closes part
// connections that are parked, not just leased ones.
func TestPartPoolCloseClosesParkedConnections(t *testing.T) {
	t.Parallel()

	pool, mail := newPool(t, imapctest.FullCapabilities())
	leases := acquireParts(t, pool, 3)

	leases[0].Release()
	leases[1].Release()

	mail.ResetCommands()

	if err := pool.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if got := closeCount(mail); got != 3 {
		t.Fatalf("CLOSE count = %d, want 3 (two parked, one leased)", got)
	}

	leases[2].Release()
}
