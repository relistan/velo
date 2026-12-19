package worker

import (
	"testing"
	"time"

	"velo/internal/imapc/imapctest"
)

// This file drives the §9.3 trigger layer (022): the periodic poll on both the
// IDLE and no-IDLE cadences, the Inbox IDLE push, the 25-minute IDLE re-issue and
// a clean IDLE join on Close. Every timer is the injected clock; no test sleeps
// (TESTING §3.1).
//
// Two loop facts shape these tests: the idle-stop check runs first each
// iteration (the shared harness keeps the 10-minute default), and a poll wake
// resets nextPoll = now + pollEvery, so the effective poll instants move with how
// the fake clock is advanced. Advance in steps, each under the idle stop, and
// settle between them so the loop re-arms.

// TestPollSyncsAllFolders proves the two-minute poll runs a full pass without a
// manual trigger, applying another client's flag change (022, plan §5).
func TestPollSyncsAllFolders(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	uid := h.mail.Append("INBOX", rawFromAddr("<poll@test>", annAddr(), "Poll"))

	h.start()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("first sync error = %v", got.err)
	}

	// A second client flags the message.
	flagOnServer(t, h.mail, "INBOX", uid)

	// One poll step (well under the 10-minute idle stop) runs a pass with no
	// Trigger.
	h.advance(2 * time.Minute)

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("poll sync error = %v", got.err)
	}

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		t.Fatalf("cached %d messages after poll, want 1", len(msgs))
	}

	if len(msgs[0].Flags) == 0 || msgs[0].Flags[0] != `\Seen` {
		t.Errorf("flag after poll = %v, want \\Seen applied by the poll's resync", msgs[0].Flags)
	}
}

// TestNoIdlePollsEvery30Seconds proves the no-IDLE cadence: with minimal
// capabilities (no IDLE) the poll tightens to 30 seconds and runs a pass on each
// step (022, plan §5).
func TestNoIdlePollsEvery30Seconds(t *testing.T) {
	t.Parallel()

	h := newHarnessWithOptions(t, harnessOptions{
		idleStop: 5 * time.Minute,
		caps:     imapctest.MinimalCapabilities(),
	})
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawFromAddr("<no-idle@test>", annAddr(), "Idle"))

	h.start()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("first sync error = %v", got.err)
	}

	h.advance(30 * time.Second)

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("first 30 s poll error = %v", got.err)
	}

	h.advance(30 * time.Second)

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("second 30 s poll error = %v", got.err)
	}

	// No IDLE was ever issued: the server does not advertise it.
	if n := countCommands(h.mail.Commands(), "IDLE"); n != 0 {
		t.Errorf("IDLE issued %d times to a no-IDLE server, want 0", n)
	}
}

// TestIdlePushSyncsInbox proves an Inbox append from another client wakes the
// loop through IDLE and runs a pass without waiting for the poll (022, plan §5).
func TestIdlePushSyncsInbox(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawFromAddr("<first@test>", annAddr(), "First"))

	h.start()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("first sync error = %v", got.err)
	}

	// IDLE is armed after the first successful sync.
	if n := countCommands(h.mail.Commands(), "IDLE"); n == 0 {
		t.Fatalf("IDLE not armed after the first sync; commands = %v", h.mail.Commands())
	}

	// A second client appends new mail; the IDLE update requests a pass with no
	// clock advance and no poll.
	h.mail.Append("INBOX", rawFromAddr("<pushed@test>", annAddr(), "Pushed"))

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("IDLE-driven sync error = %v", got.err)
	}

	if msgs := h.cacheMessages("INBOX"); len(msgs) != 2 {
		t.Errorf("cached %d messages after the IDLE push, want 2", len(msgs))
	}
}

// TestIdleReissuedAfter25Minutes proves IDLE is stopped and re-issued before a
// server-side idle timeout can drop it (SPEC §6.5, 022 plan §5). It builds a
// dedicated harness with an idle stop longer than the reissue interval and
// advances in settling steps, so the reissue deadline is observed rather than
// jumped past.
func TestIdleReissuedAfter25Minutes(t *testing.T) {
	t.Parallel()

	h := newHarnessWithOptions(t, harnessOptions{idleStop: 30 * time.Minute, fullCaps: true})
	h.mail.SeedFolder("INBOX")

	h.start()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("first sync error = %v", got.err)
	}

	before := countCommands(h.mail.Commands(), "IDLE")
	if before == 0 {
		t.Fatalf("IDLE not armed after the first sync; commands = %v", h.mail.Commands())
	}

	// Settling steps, each well under the 30-minute idle stop, so the loop
	// re-arms between them and the 25-minute reissue deadline is reachable.
	h.advance(9 * time.Minute)
	h.advance(9 * time.Minute)
	h.advance(7 * time.Minute)

	if after := countCommands(h.mail.Commands(), "IDLE"); after <= before {
		t.Errorf("IDLE count %d -> %d over 25 minutes, want a stop + re-issue", before, after)
	}

	// The worker is still running (the reissue did not disturb the lifecycle).
	w := h.mgr.lookup(h.userID)
	if w == nil {
		t.Fatal("no live worker after the reissue")
	}

	select {
	case <-w.done:
		t.Fatal("worker stopped after the 25-minute reissue")
	default:
	}
}

// TestIdleStopJoinsOnClose proves Close with IDLE running returns and leaks no
// goroutine; goleak in TestMain is the evidence (022, plan §5).
func TestIdleStopJoinsOnClose(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	h.start()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("first sync error = %v", got.err)
	}

	if n := countCommands(h.mail.Commands(), "IDLE"); n == 0 {
		t.Fatalf("IDLE not armed; commands = %v", h.mail.Commands())
	}

	if err := h.mgr.Close(); err != nil {
		t.Fatalf("Manager.Close with IDLE running: %v", err)
	}
}
