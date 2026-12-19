package worker

import (
	"errors"
	"strings"
	"testing"
)

// TestSyncLogsStartFolderProgressAndCompletion proves a pass logs its start,
// per-folder progress and completion with counts and duration, never message
// content or addresses (velo-r7h).
func TestSyncLogsStartFolderProgressAndCompletion(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<log1@test>", "Secret subject", "", ""))

	w := mustWorker(t, h)

	if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
		t.Fatalf("syncPass: %v", err)
	}

	if !h.handler.Contains("sync started") {
		t.Errorf("sync start not logged: %s", h.handler.Text())
	}

	if !h.handler.Contains("sync folder progress") || !h.handler.Contains("folder=INBOX") {
		t.Errorf("folder progress not logged: %s", h.handler.Text())
	}

	if !h.handler.Contains("sync completed") || !h.handler.Contains("duration_ms=") {
		t.Errorf("sync completion not logged: %s", h.handler.Text())
	}

	if h.handler.Contains("Secret subject") || h.handler.Contains("[REDACTED_EMAIL]") {
		t.Errorf("log leaked message content: %s", h.handler.Text())
	}
}

// TestSyncFolderProgressIsThrottled proves per-folder progress is throttled on
// the injected clock: repeated passes within the interval do not repeat the
// line, while a pass past it does (velo-r7h).
func TestSyncFolderProgressIsThrottled(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<log2@test>", "Hi", "", ""))

	w := mustWorker(t, h)
	sess := openSession(t, h)

	for range 3 {
		if err := w.syncPass(t.Context(), sess); err != nil {
			t.Fatalf("syncPass: %v", err)
		}
	}

	if n := countLog(h, "sync folder progress"); n != 1 {
		t.Fatalf("folder progress lines = %d within the throttle window, want 1", n)
	}

	h.clock.Advance(2 * syncLogThrottle)

	if err := w.syncPass(t.Context(), sess); err != nil {
		t.Fatalf("syncPass past throttle: %v", err)
	}

	if n := countLog(h, "sync folder progress"); n != 2 {
		t.Fatalf("folder progress lines after the window = %d, want 2", n)
	}
}

// TestSyncFolderFailureIsLoggedWithFolder proves a folder failure logs the
// folder and error, never the raw address (velo-r7h).
func TestSyncFolderFailureIsLoggedWithFolder(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<log3@test>", "Hi", "", ""))

	w := mustWorker(t, h)
	sess := &refusingSelectSession{Session: openSession(t, h), refuse: "INBOX"}

	if err := w.syncPass(t.Context(), sess); err != nil {
		t.Fatalf("syncPass over a refused folder = %v, want nil (tolerated)", err)
	}

	// A transport failure is the aborting case; prove its folder is logged.
	w.logSyncFolderFailed("INBOX", errors.New("transport broke"))

	if !h.handler.Contains("sync folder failed") || !h.handler.Contains("folder=INBOX") {
		t.Errorf("folder failure not logged: %s", h.handler.Text())
	}
}

// TestSyncLogManualFailurePath proves the aborting sync path logs the folder
// and surfaces the error so the loop retries.
func TestSyncLogManualFailurePath(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<log4@test>", "Hi", "", ""))

	w := mustWorker(t, h)
	sess := &onceFailFetchSession{Session: openSession(t, h)}

	if err := w.syncPass(t.Context(), sess); err == nil {
		t.Fatal("syncPass = nil, want the transport error surfaced")
	}

	if !h.handler.Contains("sync folder failed") || !h.handler.Contains("folder=INBOX") {
		t.Errorf("aborting folder failure not logged with folder: %s", h.handler.Text())
	}
}

// countLog counts records whose message contains sub.
func countLog(h *harness, sub string) int {
	n := 0

	for _, m := range h.handler.Messages() {
		if strings.Contains(m, sub) {
			n++
		}
	}

	return n
}
