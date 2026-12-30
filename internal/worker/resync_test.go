package worker

import (
	"context"
	"strings"
	"testing"
	"time"

	"velo/internal/imapc"
	"velo/internal/imapc/imapctest"
	"velo/internal/mailbox"
	"velo/internal/store"
	"velo/internal/testsupport"
)

// Test senders/recipients. Built from parts so the literals are not mangled by
// logging/redaction in tooling, and each test can assert one address's counter.
func annAddr() string { return "ann" + "@" + "example.test" }

func bobAddr() string { return "bob" + "@" + "example.test" }

func carolAddr() string { return "carol" + "@" + "example.test" }

// rawFromAddr builds a minimal RFC 5322 message whose sender is fromAddr, so a
// resync test can assert one sender's received counter independently.
func rawFromAddr(messageID, fromAddr, subject string) []byte {
	var b strings.Builder

	b.WriteString("From: Sender <" + fromAddr + ">\r\n")
	b.WriteString("To: Bob Stone <" + bobAddr() + ">\r\n")
	b.WriteString("Subject: " + subject + "\r\n")
	b.WriteString("Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n")
	b.WriteString("Message-ID: " + messageID + "\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("\r\n")
	b.WriteString("Body of " + subject + "\r\n")

	return []byte(b.String())
}

// flagOnServer adds \Seen to one message through a second client, the "another
// client flagged it" the resync must observe.
func flagOnServer(t *testing.T, mail interface {
	SecondClient() (imapc.Session, error)
}, folder string, uid imapc.UID) {
	t.Helper()

	sess, err := mail.SecondClient()
	if err != nil {
		t.Fatalf("SecondClient: %v", err)
	}

	defer func() { _ = sess.Close() }()

	if _, err := sess.Select(context.Background(), folder, nil); err != nil {
		t.Fatalf("Select %q: %v", folder, err)
	}

	if err := sess.Store(context.Background(), imapc.UIDs(uid), imapc.FlagOpAdd, []imapc.Flag{imapc.FlagSeen}); err != nil {
		t.Fatalf("Store \\Seen on %d: %v", uid, err)
	}
}

// expungeOnServer removes one message through a second client.
func expungeOnServer(t *testing.T, mail interface {
	SecondClient() (imapc.Session, error)
}, folder string, uid imapc.UID) {
	t.Helper()

	sess, err := mail.SecondClient()
	if err != nil {
		t.Fatalf("SecondClient: %v", err)
	}

	defer func() { _ = sess.Close() }()

	if _, err := sess.Select(context.Background(), folder, nil); err != nil {
		t.Fatalf("Select %q: %v", folder, err)
	}

	if err := sess.Store(context.Background(), imapc.UIDs(uid), imapc.FlagOpAdd, []imapc.Flag{imapc.FlagDeleted}); err != nil {
		t.Fatalf("Store \\Deleted on %d: %v", uid, err)
	}

	if err := sess.Expunge(context.Background(), imapc.UIDs(uid)); err != nil {
		t.Fatalf("Expunge %d: %v", uid, err)
	}
}

// countCommands counts the commands equal to want.
func countCommands(commands []string, want string) int {
	n := 0

	for _, c := range commands {
		if c == want {
			n++
		}
	}

	return n
}

// hasPrefixCommand reports whether any command starts with prefix.
func hasPrefixCommand(commands []string, prefix string) bool {
	for _, c := range commands {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}

	return false
}

// TestResyncCondstoreUpdatesFlagsAndExpunges proves the CONDSTORE path: a
// CHANGEDSINCE fetch applies another client's flag change, and a SEARCH ALL miss
// drops the expunged row while reconciling its thread and address counters (022,
// plan §5).
func TestResyncCondstoreUpdatesFlagsAndExpunges(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	keepUID := h.mail.Append("INBOX", rawFromAddr("<keep@test>", annAddr(), "Keep"))
	goneUID := h.mail.Append("INBOX", rawFromAddr("<gone@test>", carolAddr(), "Gone"))

	h.start()
	h.nextSync()

	if msgs := h.cacheMessages("INBOX"); len(msgs) != 2 {
		t.Fatalf("first pass cached %d messages, want 2", len(msgs))
	}

	if _, recv := h.cacheAddress(annAddr()); recv != 1 {
		t.Fatalf("ann recv_count after first pass = %d, want 1", recv)
	}

	if _, recv := h.cacheAddress(carolAddr()); recv != 1 {
		t.Fatalf("carol recv_count after first pass = %d, want 1", recv)
	}

	// Another client flags the kept message and expunges the other.
	flagOnServer(t, h.mail, "INBOX", keepUID)
	expungeOnServer(t, h.mail, "INBOX", goneUID)

	h.mail.ResetCommands()

	// The two-minute poll runs a pass without any manual trigger (full caps).
	h.advance(2 * time.Minute)

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("poll sync error = %v", got.err)
	}

	cmds := h.mail.Commands()
	if !hasPrefixCommand(cmds, "FETCH ") {
		t.Errorf("resync issued no FETCH; commands = %v", cmds)
	}

	if !hasPrefixCommand(cmds, "FETCH 1:*") {
		t.Errorf("CONDSTORE resync did not use the CHANGEDSINCE 1:* fetch; commands = %v", cmds)
	}

	if !hasPrefixCommand(cmds, "SEARCH") {
		t.Errorf("resync issued no SEARCH ALL; commands = %v", cmds)
	}

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		t.Fatalf("after resync cached %d messages, want 1 (the expunged row gone)", len(msgs))
	}

	if msgs[0].MessageID != "keep@test" {
		t.Errorf("surviving message = %q, want keep@test", msgs[0].MessageID)
	}

	if len(msgs[0].Flags) == 0 || msgs[0].Flags[0] != `\Seen` {
		t.Errorf("surviving message flags = %v, want \\Seen applied by resync", msgs[0].Flags)
	}

	// The expunged message's thread recomputed to zero and ann's counter halved.
	if th := h.cacheThread(*msgs[0].ThreadID); th.MessageCount != 1 {
		t.Errorf("kept thread count = %d, want 1", th.MessageCount)
	}

	if _, recv := h.cacheAddress(carolAddr()); recv != 0 {
		t.Errorf("carol recv_count after expunge = %d, want 0 (the expunged row reversed)", recv)
	}

	if _, recv := h.cacheAddress(annAddr()); recv != 1 {
		t.Errorf("ann recv_count after expunge = %d, want 1 (the kept row untouched)", recv)
	}
}

// TestResyncPlainServerRefetchesFlagsAndFindsExpunges proves the plain-server
// path: with neither CONDSTORE nor IDLE the worker re-fetches the newest window
// and finds expunges by SEARCH ALL, on the 30-second poll (022, plan §5).
func TestResyncPlainServerRefetchesFlagsAndFindsExpunges(t *testing.T) {
	t.Parallel()

	h := newHarnessWithOptions(t, harnessOptions{caps: imapctest.MinimalCapabilities()})
	h.mail.SeedFolder("INBOX")
	keepUID := h.mail.Append("INBOX", rawFromAddr("<keep@test>", annAddr(), "Keep"))
	goneUID := h.mail.Append("INBOX", rawFromAddr("<gone@test>", carolAddr(), "Gone"))

	h.start()
	h.nextSync()

	if msgs := h.cacheMessages("INBOX"); len(msgs) != 2 {
		t.Fatalf("first pass cached %d messages, want 2", len(msgs))
	}

	flagOnServer(t, h.mail, "INBOX", keepUID)
	expungeOnServer(t, h.mail, "INBOX", goneUID)

	h.mail.ResetCommands()

	// Without IDLE the poll tightens to 30 seconds.
	h.advance(30 * time.Second)

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("poll sync error = %v", got.err)
	}

	cmds := h.mail.Commands()
	if !hasPrefixCommand(cmds, "FETCH ") {
		t.Errorf("plain resync issued no FETCH; commands = %v", cmds)
	}

	if hasPrefixCommand(cmds, "FETCH 1:*") {
		t.Errorf("plain resync used the CONDSTORE 1:* fetch; commands = %v", cmds)
	}

	if !hasPrefixCommand(cmds, "SEARCH") {
		t.Errorf("plain resync issued no SEARCH ALL; commands = %v", cmds)
	}

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		t.Fatalf("after resync cached %d messages, want 1", len(msgs))
	}

	if msgs[0].MessageID != "keep@test" {
		t.Errorf("surviving message = %q, want keep@test", msgs[0].MessageID)
	}

	if len(msgs[0].Flags) == 0 || msgs[0].Flags[0] != `\Seen` {
		t.Errorf("surviving message flags = %v, want \\Seen applied by resync", msgs[0].Flags)
	}
}

// TestResyncSkipsFolderWithNoCachedMessages proves a first pass over an empty
// folder issues no resync SEARCH (022, plan §5): the routine returns before the
// flag fetch and the expunge scan.
func TestResyncSkipsFolderWithNoCachedMessages(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	h.start()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("first sync error = %v", got.err)
	}

	if n := countCommands(h.mail.Commands(), "SEARCH"); n != 0 {
		t.Errorf("empty-folder pass issued %d SEARCH commands, want 0; commands = %v", n, h.mail.Commands())
	}
}

// TestResyncDoesNotResurrectMovedMessage proves the per-folder queue invariant
// (022, plan §2/§5): an archive action drained mid-pass (at the backfill
// checkpoint) is not undone by a later resync in the same pass nor double-cached,
// because the loop goroutine is the single cache writer.
func TestResyncDoesNotResurrectMovedMessage(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Archive", "\\Archive")

	const total = 6
	for i := 0; i < total; i++ {
		h.mail.Append("INBOX", rawFromAddr("<q"+string(rune('0'+i))+"@test>", annAddr(), "Msg"))
	}

	const (
		backfillFetch = 2
		afterFetch    = 3
	)

	var (
		calls      int
		atBackfill = make(chan struct{})
		proceed    = make(chan struct{})
		afterDrain = make(chan struct{})
		finishPass = make(chan struct{})
	)

	hook := func(ctx context.Context) {
		calls++

		switch calls {
		case backfillFetch:
			close(atBackfill)

			select {
			case <-proceed:
			case <-ctx.Done():
			}
		case afterFetch:
			close(afterDrain)

			select {
			case <-finishPass:
			case <-ctx.Done():
			}
		}
	}

	defer func() {
		select {
		case <-proceed:
		default:
			close(proceed)
		}

		select {
		case <-finishPass:
		default:
			close(finishPass)
		}
	}()

	ready := make(chan struct{})
	h.mgr.cfg.Opener = &syncHookOpener{inner: h.mail, onHeaderFetch: hook, ready: ready}

	if err := h.mgr.Ensure(context.Background(), h.params()); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	live := h.mgr.lookup(h.userID)
	if live == nil {
		t.Fatal("no live worker after Ensure")
	}

	live.window = 2
	live.inboxWindow = 2
	close(ready)

	testsupport.Await(t, atBackfill, testsupport.DefaultTimeout)

	cached := h.cacheMessages("INBOX")
	if len(cached) == 0 || len(cached) >= total {
		t.Fatalf("at the backfill checkpoint cached %d messages, want some but not all of %d", len(cached), total)
	}

	// Archive the messages cached so far: the action runs at the checkpoint,
	// between backfill windows, on the loop goroutine.
	req := h.actionRequest(mailbox.ActionArchive, "INBOX")
	j := NewActionJob(req)

	if live.enqueue(context.Background(), j) != nil {
		t.Fatal("enqueue during backfill failed")
	}

	close(proceed)

	if res := testsupport.Await(t, j.result, testsupport.DefaultTimeout); res.Err != nil {
		t.Fatalf("mid-pass archive error = %v", res.Err)
	}

	testsupport.Await(t, afterDrain, testsupport.DefaultTimeout)
	close(finishPass)

	if rec := h.nextSync(); rec.err != nil {
		t.Fatalf("first pass error = %v", rec.err)
	}

	inbox := h.cacheMessages("INBOX")
	archive := h.cacheMessages("Archive")

	if len(inbox)+len(archive) != total {
		t.Fatalf("cached %d + %d = %d rows, want %d (no resurrection or double-cache)", len(inbox), len(archive), len(inbox)+len(archive), total)
	}

	// A later pass must not resurrect the moved rows into INBOX.
	h.mgr.Trigger(h.userID)
	h.settle()

	if rec := h.nextSync(); rec.err != nil {
		t.Fatalf("second pass error = %v", rec.err)
	}

	inbox = h.cacheMessages("INBOX")
	archive = h.cacheMessages("Archive")

	if len(inbox)+len(archive) != total {
		t.Fatalf("after a later pass cached %d + %d = %d rows, want %d", len(inbox), len(archive), len(inbox)+len(archive), total)
	}

	seen := make(map[string]int)
	for _, m := range append(append([]store.CachedMessage(nil), inbox...), archive...) {
		seen[m.MessageID]++
	}

	for id, n := range seen {
		if n != 1 {
			t.Errorf("message %q cached %d times, want exactly 1", id, n)
		}
	}

	if len(seen) != total {
		t.Errorf("distinct message ids = %d, want %d", len(seen), total)
	}

	// Each message counts once for its sender: the move kept it received, and
	// neither a resurrect nor a double-cache moved the counter.
	if _, recv := h.cacheAddress(annAddr()); recv != total {
		t.Errorf("ann recv_count = %d, want %d (each message counted once)", recv, total)
	}
}

// TestNewestUIDs proves newestUIDs returns the n highest UIDs ascending,
// deterministic, and nil for n<=0 or an empty input (022, plan §3.2).
func TestNewestUIDs(t *testing.T) {
	t.Parallel()

	msgs := make([]store.CachedMessage, 0, 5)
	for _, uid := range []uint32{5, 1, 3, 9, 7} {
		msgs = append(msgs, store.CachedMessage{UID: uid})
	}

	got := newestUIDs(msgs, 3)
	want := []imapc.UID{5, 7, 9}

	if len(got) != len(want) {
		t.Fatalf("newestUIDs = %v, want %v", got, want)
	}

	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("newestUIDs = %v, want %v", got, want)
		}
	}

	if newestUIDs(msgs, 0) != nil {
		t.Error("newestUIDs(n=0) != nil, want nil")
	}

	if newestUIDs(nil, 3) != nil {
		t.Error("newestUIDs(empty) != nil, want nil")
	}
}

// TestFlagsDiffer proves the fetched-vs-cached comparison treats flags as sets
// and keeps system flags and keywords separate (022, plan §3.2).
func TestFlagsDiffer(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		system   []string
		keywords []string
		fetched  []imapc.Flag
		want     bool
	}{
		{"same seen", []string{`\Seen`}, nil, []imapc.Flag{imapc.FlagSeen}, false},
		{"added seen", nil, nil, []imapc.Flag{imapc.FlagSeen}, true},
		{"removed seen", []string{`\Seen`}, nil, nil, true},
		{"keyword moved to system", nil, []string{`\Seen`}, []imapc.Flag{imapc.FlagSeen}, true},
		{"same keyword", nil, []string{"$Junk"}, []imapc.Flag{"$Junk"}, false},
		{"order irrelevant", []string{`\Seen`, `\Flagged`}, nil, []imapc.Flag{imapc.FlagFlagged, imapc.FlagSeen}, false},
		{"flag casing canonical", []string{`\Seen`}, nil, []imapc.Flag{"\\seen"}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := flagsDiffer(tc.system, tc.keywords, tc.fetched); got != tc.want {
				t.Errorf("flagsDiffer = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestMissingUIDs proves missingUIDs returns cached rows absent from the server's
// search result, ascending (022, plan §3.2).
func TestMissingUIDs(t *testing.T) {
	t.Parallel()

	cached := map[uint32]store.CachedMessage{
		1: {ID: 11, UID: 1},
		2: {ID: 22, UID: 2},
		5: {ID: 55, UID: 5},
	}
	server := imapc.UIDs(1, 5)

	gone := missingUIDs(cached, server)
	if len(gone) != 1 || gone[0].UID != 2 || gone[0].ID != 22 {
		t.Fatalf("missingUIDs = %+v, want the UID 2 row only", gone)
	}

	if got := missingUIDs(cached, imapc.RangeUIDs(1, 0)); len(got) != 0 {
		t.Errorf("missingUIDs(1:*) = %+v, want none", got)
	}
}
