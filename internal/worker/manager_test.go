package worker

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"

	"velo/internal/imapc"
	"velo/internal/store"
	"velo/internal/testsupport"
)

// TestManagerStartsOneWorker proves two Ensures for a user coalesce to one
// worker (and thus one cache writer, SPEC §7).
func TestManagerStartsOneWorker(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	if err := h.mgr.Ensure(context.Background(), h.params()); err != nil {
		t.Fatalf("first Ensure: %v", err)
	}

	if err := h.mgr.Ensure(context.Background(), h.params()); err != nil {
		t.Fatalf("second Ensure: %v", err)
	}

	h.settle()

	if got := h.workers(); got != 1 {
		t.Fatalf("workers = %d, want 1", got)
	}

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("first sync error = %v", got.err)
	}
}

// TestManagerEnsureAfterCloseIsRefused proves Ensure fails cleanly once the
// manager has closed.
func TestManagerEnsureAfterCloseIsRefused(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	if err := h.mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if err := h.mgr.Ensure(context.Background(), h.params()); !errors.Is(err, ErrClosed) {
		t.Fatalf("Ensure after Close = %v, want ErrClosed", err)
	}
}

// TestWorkerStopsAfterTenIdleMinutes proves the worker exits ten minutes after
// its last activity and that a Touch before the deadline keeps it alive
// (SPEC §7). No sleeps: the fake clock drives the timers (TESTING §3.1).
func TestWorkerStopsAfterTenIdleMinutes(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.start()

	w := h.mgr.lookup(h.userID)
	if w == nil {
		t.Fatal("no worker after Ensure")
	}

	// A Touch at nine minutes pushes the deadline out by another ten minutes.
	h.advance(9 * time.Minute)
	h.mgr.Touch(h.userID)
	h.settle()

	select {
	case <-w.done:
		t.Fatal("worker stopped despite a Touch before the deadline")
	default:
	}

	// Advancing past the (touched) deadline stops it.
	h.clock.Advance(10*time.Minute + time.Second)
	h.awaitDone(w)
}

// TestWorkerBackoffResetsOnSuccess proves a successful sync resets the backoff
// ladder (SPEC §7): after fail→fail→success→fail, the next retry runs after 1 s,
// not the escalated 4 s a kept ladder would schedule. A Trigger does not reset
// the ladder (only a synced pass does), so this drives the reset through the
// success arm rather than a user action.
func TestWorkerBackoffResetsOnSuccess(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.ScriptDisconnect().ScriptDisconnect()

	if err := h.mgr.Ensure(context.Background(), h.params()); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	// fail (1 s retry armed)
	if got := h.nextSync(); got.err == nil {
		t.Fatal("sync 1 = nil, want the first scripted disconnect")
	}

	h.settle()
	h.advance(time.Second)

	// fail (2 s retry armed)
	if got := h.nextSync(); got.err == nil {
		t.Fatal("sync 2 = nil, want the second scripted disconnect")
	}

	h.settle()
	h.advance(2 * time.Second)

	// success: the ladder must reset to 1 s
	if got := h.nextSync(); got.err != nil {
		t.Fatalf("sync 3 = %v, want success after the 2 s retry", got.err)
	}

	h.settle()

	// A fresh failure now schedules a retry at 1 s, not the stale 4 s ladder.
	h.mail.ScriptDisconnect()
	h.mgr.Trigger(h.userID)
	h.settle()

	if got := h.nextSync(); got.err == nil {
		t.Fatal("sync 4 = nil, want the post-success scripted disconnect")
	}

	h.settle()

	// Advance only 1 s: it must run the 1 s retry (proving the reset). A kept
	// ladder would schedule 4 s and nothing would run.
	h.clock.Advance(time.Second)
	h.settle()

	select {
	case got := <-h.syncs:
		if got.err != nil {
			t.Fatalf("sync 5 = %v, want success after the 1 s post-success retry", got.err)
		}
	default:
		t.Fatal("no retry within 1 s: the backoff ladder was not reset on success")
	}
}

// TestWorkerBackoffRetries proves a transport failure retries at 1 s and resets
// after success (SPEC §7). The scripted disconnect makes the first sync fail;
// the retry then succeeds.
func TestWorkerBackoffRetries(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.ScriptDisconnect()

	if err := h.mgr.Ensure(context.Background(), h.params()); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	first := h.nextSync()
	if first.err == nil {
		t.Fatal("first sync = nil error, want the scripted disconnect")
	}

	// The loop arms a 1 s retry; advancing 1 s runs it, and it succeeds.
	h.settle()
	h.advance(time.Second)

	second := h.nextSync()
	if second.err != nil {
		t.Fatalf("second sync = %v, want success after the 1 s retry", second.err)
	}
}

// TestWorkerBackoffDoubles proves consecutive failures double the delay (1 s,
// then 2 s): after two failures the third sync runs only after the 2 s retry,
// not after 1 s.
func TestWorkerBackoffDoubles(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.ScriptDisconnect().ScriptDisconnect()

	if err := h.mgr.Ensure(context.Background(), h.params()); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	if got := h.nextSync(); got.err == nil {
		t.Fatal("first sync = nil, want a failure")
	}

	h.settle()
	h.advance(time.Second)

	if got := h.nextSync(); got.err == nil {
		t.Fatal("second sync = nil, want the second failure")
	}

	// Third sync is scheduled 2 s after the second (backoff doubled). Advancing
	// 1 s must not run it; the worker settles having completed two syncs.
	h.settle()
	h.clock.Advance(time.Second)
	h.settle()

	select {
	case got := <-h.syncs:
		t.Fatalf("third sync ran after 1 s (%v), want it deferred to the 2 s retry", got.err)
	default:
	}
}

// TestAuthFailureEndsSessionsOnce proves a refused credential calls the hook once
// and stops the worker, and (with a real store) deletes the user's sessions
// (SPEC §5.5).
func TestAuthFailureEndsSessionsOnce(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	dataDir := t.TempDir()
	if err := store.SeedVelo(ctx, dataDir); err != nil {
		t.Fatalf("SeedVelo: %v", err)
	}

	st, err := store.Open(ctx, dataDir, nil)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}

	t.Cleanup(func() { _ = st.Close() })

	h := newHarnessWithStore(t, st)

	user, err := st.UpsertUser(ctx,
		store.UserKey{IMAPHost: "imap.example.test", IMAPPort: 993, Username: "[REDACTED_EMAIL]"},
		h.clock.Now())
	if err != nil {
		t.Fatalf("UpsertUser: %v", err)
	}

	h.userID = user.ID

	if err := st.CreateSession(ctx, store.Session{
		IDHash:     []byte("hash-1"),
		UserID:     user.ID,
		CreatedAt:  h.clock.Now(),
		ExpiresAt:  h.clock.Now().AddDate(1, 0, 0),
		LastSeenAt: h.clock.Now(),
		IMAPSecret: []byte("sealed"),
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	h.mail.SetRefuseAuth(true)

	if err := h.mgr.Ensure(ctx, h.params()); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	got := h.nextSync()
	if !errors.Is(got.err, imapc.ErrAuthFailed) {
		t.Fatalf("sync error = %v, want imapc.ErrAuthFailed", got.err)
	}

	w := h.mgr.lookup(h.userID)
	if w != nil {
		h.awaitDone(w)
	}

	if got := h.authFailures(); len(got) != 1 || got[0] != h.userID {
		t.Fatalf("auth failures = %v, want [%d]", got, h.userID)
	}

	sessions, err := st.Sessions(ctx, h.userID)
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}

	if len(sessions) != 0 {
		t.Fatalf("sessions after auth failure = %d, want 0", len(sessions))
	}
}

// TestNoPasswordCanary proves the worker's logs never contain the plaintext
// password (TESTING §8.2, P2).
func TestNoPasswordCanary(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.start()

	if h.handler.Contains("canary-password") {
		t.Errorf("P2: password found in worker logs: %s", h.handler.Text())
	}
}

// TestPasswordFuncErrorStopsWorker proves a password-decryption failure stops the
// worker cleanly without dialing or logging a secret.
func TestPasswordFuncErrorStopsWorker(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	p := h.params()
	p.Password = func() (string, error) { return "", errors.New("vault unavailable") }

	if err := h.mgr.Ensure(context.Background(), p); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	w := h.mgr.lookup(h.userID)
	if w == nil {
		t.Fatal("no worker after Ensure")
	}

	h.awaitDone(w)

	if len(h.mail.Commands()) != 0 {
		t.Fatalf("commands = %v, want none (no dial without a password)", h.mail.Commands())
	}
}

// TestManagerStopJoinsWorker proves Stop joins the worker and forgets it.
func TestManagerStopJoinsWorker(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.start()

	if err := h.mgr.Stop(context.Background(), h.userID); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	if got := h.workers(); got != 0 {
		t.Fatalf("workers after Stop = %d, want 0", got)
	}

	// Stopping an unknown user is a no-op.
	if err := h.mgr.Stop(context.Background(), 999); err != nil {
		t.Fatalf("Stop(unknown) = %v, want nil", err)
	}
}

// TestQueuedWakeIsNotParked proves a worker with a wake queued does not read as
// idle, so a test cannot settle before the work it asked for has started.
func TestQueuedWakeIsNotParked(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		wake func(*worker)
	}{
		{"touch", (*worker).touch},
		{"sync", (*worker).requestSync},
		{"idle", func(w *worker) { w.idleUpdate(imapc.Update{}) }},
		{"job", func(w *worker) { _ = w.enqueue(context.Background(), newJob(JobPrefetch)) }},
		{"prefetch", func(w *worker) { w.queuePrefetch([]int64{1}) }},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// No loop runs, so the queued wake stays queued.
			w := mustWorker(t, newHarness(t))
			isParked := func() bool {
				select {
				case <-w.parked():
					return true
				default:
					return false
				}
			}

			w.setParked(true)

			if !isParked() {
				t.Fatal("not parked with no wake queued")
			}

			tc.wake(w)

			if isParked() {
				t.Error("still parked after a wake was signalled")
			}

			w.setParked(true)

			if isParked() {
				t.Error("parked on entering wait with a wake queued")
			}
		})
	}
}

// deafClock arms timers that the fake clock fires but that never deliver, which
// holds the loop between its wait timer firing and it waking.
type deafClock struct{ *clockwork.FakeClock }

func (c deafClock) NewTimer(d time.Duration) clockwork.Timer {
	return deafTimer{c.FakeClock.NewTimer(d)}
}

type deafTimer struct{ clockwork.Timer }

func (deafTimer) Chan() <-chan time.Time { return nil }

// TestFiredWaitTimerIsNotParked proves a worker whose wait timer has fired does
// not read as idle before it wakes, so a test cannot settle before the due work.
func TestFiredWaitTimerIsNotParked(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mgr.cfg.Clock = deafClock{h.clock}
	h.start()

	w := h.mgr.lookup(h.userID)
	if w == nil {
		t.Fatal("no worker after Ensure")
	}

	isParked := func() bool {
		select {
		case <-w.parked():
			return true
		default:
			return false
		}
	}

	h.clock.Advance(pollInterval - time.Nanosecond)

	if !isParked() {
		t.Fatal("not parked with the wait timer still pending")
	}

	h.clock.Advance(time.Nanosecond)

	if isParked() {
		t.Fatal("still parked after the wait timer fired")
	}

	// Waking the loop by hand lets it park again, which settle must see.
	h.mgr.Touch(h.userID)
	h.settle()
}

// lateClock moves the clock just before arming, as an advance that lands between
// the loop reading Now() and arming its timer does.
type lateClock struct {
	*clockwork.FakeClock
	late time.Duration
}

func (c lateClock) NewTimer(d time.Duration) clockwork.Timer {
	c.Advance(c.late)

	return c.FakeClock.NewTimer(d)
}

// TestLateArmedWaitStaysParked proves a timer armed late reads as parked until
// it fires, not until the deadline it was meant for, so settle cannot hang.
func TestLateArmedWaitStaysParked(t *testing.T) {
	t.Parallel()

	const late = 10 * time.Second

	h := newHarness(t)
	w := mustWorker(t, h)
	w.cfg.Clock = lateClock{h.clock, late}

	woke := make(chan wake, 1)
	wakeAt := h.clock.Now().Add(time.Minute)

	go func() { woke <- w.wait(wakeAt) }()

	testsupport.Await(t, w.parked(), testsupport.DefaultTimeout)
	h.clock.Advance(wakeAt.Sub(h.clock.Now()))

	select {
	case <-w.parked():
	default:
		t.Fatal("not parked at the deadline with the late timer still pending")
	}

	h.clock.Advance(late)

	if got := testsupport.Await(t, woke, testsupport.DefaultTimeout); got != wakeTimer {
		t.Errorf("wait = %v, want wakeTimer", got)
	}
}

// TestNextBackoffCaps proves the ladder doubles and caps at 60 s (SPEC §7).
func TestNextBackoffCaps(t *testing.T) {
	t.Parallel()

	if got := nextBackoff(time.Second); got != 2*time.Second {
		t.Errorf("nextBackoff(1s) = %v, want 2s", got)
	}

	if got := nextBackoff(40 * time.Second); got != backoffMax {
		t.Errorf("nextBackoff(40s) = %v, want the 60s cap", got)
	}
}
