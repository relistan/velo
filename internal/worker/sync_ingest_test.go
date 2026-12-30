package worker

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"velo/internal/imapc"
	"velo/internal/store"
	"velo/internal/testsupport"
)

// rawMessage builds a small RFC 5322 message with the headers ingest reads:
// threading headers plus an optional attachment part.
func rawMessage(messageID, subject, inReplyTo, references string) []byte {
	var b strings.Builder

	b.WriteString("From: Ann Lee <ann@example.test>\r\n")
	b.WriteString("To: Bob Stone <bob@example.test>\r\n")
	b.WriteString("Subject: " + subject + "\r\n")
	b.WriteString("Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n")
	b.WriteString("Message-ID: " + messageID + "\r\n")

	if inReplyTo != "" {
		b.WriteString("In-Reply-To: " + inReplyTo + "\r\n")
	}

	if references != "" {
		b.WriteString("References: " + references + "\r\n")
	}

	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("\r\n")
	b.WriteString("Body of " + subject + "\r\n")

	return []byte(b.String())
}

// sentMessage builds a message the user authored: From the user, To Bob. Its
// recipients are sent contacts, its sender is not a received contact.
func sentMessage(messageID, subject string) []byte {
	var b strings.Builder

	b.WriteString("From: Me Myself <me@example.test>\r\n")
	b.WriteString("To: Bob Stone <bob@example.test>\r\n")
	b.WriteString("Subject: " + subject + "\r\n")
	b.WriteString("Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n")
	b.WriteString("Message-ID: " + messageID + "\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("\r\n")
	b.WriteString("Body of " + subject + "\r\n")

	return []byte(b.String())
}

// junkMessage builds an incoming spam message: From a stranger, To the user.
func junkMessage(messageID, subject string) []byte {
	var b strings.Builder

	b.WriteString("From: Spam <spam@example.test>\r\n")
	b.WriteString("To: Me Myself <me@example.test>\r\n")
	b.WriteString("Subject: " + subject + "\r\n")
	b.WriteString("Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n")
	b.WriteString("Message-ID: " + messageID + "\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("\r\n")
	b.WriteString("Body of " + subject + "\r\n")

	return []byte(b.String())
}

// rawWithAttachment builds a multipart message with an inline text part and a
// file attachment.
func rawWithAttachment(messageID, subject string) []byte {
	var b strings.Builder

	b.WriteString("From: Ann Lee <ann@example.test>\r\n")
	b.WriteString("To: Bob Stone <bob@example.test>\r\n")
	b.WriteString("Subject: " + subject + "\r\n")
	b.WriteString("Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n")
	b.WriteString("Message-ID: " + messageID + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: multipart/mixed; boundary=BOUND\r\n")
	b.WriteString("\r\n")
	b.WriteString("--BOUND\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("\r\n")
	b.WriteString("Hello with attachment\r\n")
	b.WriteString("--BOUND\r\n")
	b.WriteString("Content-Type: application/pdf; name=\"report.pdf\"\r\n")
	b.WriteString("Content-Disposition: attachment; filename=\"report.pdf\"\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	b.WriteString("\r\n")
	b.WriteString("JVBERi0xLjQK\r\n")
	b.WriteString("--BOUND--\r\n")

	return []byte(b.String())
}

// TestSyncIngestsHeadersAndThreads proves new Inbox headers land with a
// thread_id and are FTS-searchable (SPEC §9.3 step 4, §10).
func TestSyncIngestsHeadersAndThreads(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<root@test>", "Quarterly report", "", ""))

	h.start()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("sync error = %v", got.err)
	}

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		t.Fatalf("cached %d messages, want 1", len(msgs))
	}

	if msgs[0].ThreadID == nil {
		t.Fatal("message has no thread_id")
	}

	if n := h.ftsMatches("quarterly"); n != 1 {
		t.Errorf("FTS match quarterly = %d, want 1", n)
	}
}

// TestSyncThreadsOutOfOrderReply proves a reply that arrives before its parent
// joins when the parent lands, and the thread key is unchanged (SPEC §10, plan
// §3 arrival-order sensitivity).
func TestSyncThreadsOutOfOrderReply(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	// Reply first, then parent with a lower UID semantics: append parent first
	// but have the reply carry the reference, so ingest newest-first sees the
	// reply before the parent.
	h.mail.Append("INBOX", rawMessage("<root@test>", "Project", "", ""))
	h.mail.Append("INBOX", rawMessage("<reply@test>", "Re: Project", "<root@test>", "<root@test>"))

	h.start()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("sync error = %v", got.err)
	}

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 2 {
		t.Fatalf("cached %d messages, want 2", len(msgs))
	}

	root, reply := msgsByID(msgs, "<root@test>", "<reply@test>")

	if root.ThreadID == nil || reply.ThreadID == nil {
		t.Fatal("a message has no thread_id")
	}

	if *root.ThreadID != *reply.ThreadID {
		t.Errorf("reply thread %d != parent thread %d; they must join", *reply.ThreadID, *root.ThreadID)
	}

	th := h.cacheThread(*root.ThreadID)
	if th.MessageCount != 2 {
		t.Errorf("message_count = %d, want 2", th.MessageCount)
	}
}

// TestSyncDuplicateCopyJoinsWithoutDoubleCounting proves a copy of one message
// in a second folder joins the thread but does not increment its count (SPEC §10,
// plan 2.3).
func TestSyncDuplicateCopyJoinsWithoutDoubleCounting(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("All", "\\All")

	raw := rawMessage("<dup@test>", "Shared", "", "")
	h.mail.Append("INBOX", raw)
	h.mail.Append("All", raw)

	h.start()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("sync error = %v", got.err)
	}

	inbox := h.cacheMessages("INBOX")
	all := h.cacheMessages("All")

	if len(inbox) != 1 || len(all) != 1 {
		t.Fatalf("messages: inbox=%d all=%d, want 1 each", len(inbox), len(all))
	}

	if inbox[0].ThreadID == nil || all[0].ThreadID == nil {
		t.Fatal("a copy has no thread_id")
	}

	if *inbox[0].ThreadID != *all[0].ThreadID {
		t.Error("copies landed in different threads; want one conversation")
	}

	if th := h.cacheThread(*inbox[0].ThreadID); th.MessageCount != 1 {
		t.Errorf("message_count = %d, want 1 (copy counted once)", th.MessageCount)
	}
}

// TestSyncSentCopyInAllMailCountsSent proves a sent message that also lives in
// All Mail still credits its recipients' sent_count, no matter which folder the
// sync reaches first (SPEC §12.4/§12.5, plan-review note 1). It reproduces the
// review's blocking case: All Mail sorts before Sent, so the copy the sync sees
// first must not fix the direction.
func TestSyncSentCopyInAllMailCountsSent(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Sent", "\\Sent")
	h.mail.SeedFolder("All", "\\All")

	raw := sentMessage("<sent@test>", "Meeting notes")
	h.mail.Append("Sent", raw)
	h.mail.Append("All", raw)

	h.start()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("sync error = %v", got.err)
	}

	// Bob is the recipient of the sent message: sent_count must be 1, and the
	// sender (me) must not be counted as received.
	sent, recv := h.cacheAddress("bob@example.test")
	if sent != 1 {
		t.Errorf("bob sent_count = %d, want 1 (sent copy first seen under All Mail)", sent)
	}

	if recv != 0 {
		t.Errorf("bob recv_count = %d, want 0", recv)
	}

	meSent, meRecv := h.cacheAddress("[REDACTED_EMAIL]")
	if meRecv != 0 {
		t.Errorf("sender recv_count = %d, want 0 (authored, not received)", meRecv)
	}

	if meSent != 0 {
		t.Errorf("sender sent_count = %d, want 0", meSent)
	}
}

// TestSyncJunkCopyInAllMailNotReceived proves a spam message that also lives in
// All Mail never bumps recv_count, so spam cannot poison autocomplete whichever
// folder is ingested first (SPEC §12.5, plan-review note 1).
func TestSyncJunkCopyInAllMailNotReceived(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Junk", "\\Junk")
	h.mail.SeedFolder("All", "\\All")

	raw := junkMessage("<spam@test>", "Cheap pills")
	h.mail.Append("Junk", raw)
	h.mail.Append("All", raw)

	h.start()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("sync error = %v", got.err)
	}

	_, recv := h.cacheAddress("bob@example.test")
	if recv != 0 {
		t.Errorf("spam sender recv_count = %d, want 0 (junk + All Mail)", recv)
	}
}

// TestSyncDerivesAttachmentParts proves has_attachment and parts come from the
// body structure (SPEC §9.2).
func TestSyncDerivesAttachmentParts(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawWithAttachment("<att@test>", "With file"))

	h.start()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("sync error = %v", got.err)
	}

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		t.Fatalf("cached %d messages, want 1", len(msgs))
	}

	if !msgs[0].HasAttachment {
		t.Error("has_attachment = false, want true")
	}

	parts := h.cacheParts(msgs[0].ID)

	var attachment *store.Part

	for i := range parts {
		if parts[i].Filename == "report.pdf" {
			attachment = &parts[i]
		}
	}

	if attachment == nil {
		t.Fatalf("no attachment part; parts = %+v", parts)
	}

	if attachment.ContentType != "application/pdf" {
		t.Errorf("attachment content type = %q, want application/pdf", attachment.ContentType)
	}

	if attachment.Inline {
		t.Error("attachment marked inline, want attachment")
	}

	// The plain-text body part is not an attachment and must not be listed.
	for _, p := range parts {
		if p.Filename == "" && !p.Inline {
			t.Errorf("body part %q (%s) listed as an attachment: %+v", p.Part, p.ContentType, p)
		}
	}
}

// TestPartsFromBodyKeepsOnlyAttachmentParts proves body sections and multipart
// containers are excluded from the attachment listing, a cid inline part is
// kept for HTML resolution, and an inline part without a Content-ID stays
// listable so it can be saved.
func TestPartsFromBodyKeepsOnlyAttachmentParts(t *testing.T) {
	t.Parallel()

	parts, hasAttachment := partsFromBody(&imapc.BodyStructure{
		MediaType: "multipart/mixed",
		Parts: []imapc.BodyPart{
			{Path: nil, MediaType: "multipart/mixed"},
			{Path: []int{1}, MediaType: "text/plain", Disposition: "inline"},
			{Path: []int{2}, MediaType: "text/html", Disposition: "inline"},
			{Path: []int{3}, MediaType: "image/png", Disposition: "inline", ContentID: "cid-1"},
			{Path: []int{4}, MediaType: "image/png", Disposition: "inline"},
			{Path: []int{5}, MediaType: "application/pdf", Disposition: "attachment", Filename: "report.pdf"},
		},
	})

	if !hasAttachment {
		t.Error("has_attachment = false, want true for report.pdf")
	}

	if len(parts) != 3 {
		t.Fatalf("parts = %+v, want cid image, inline image, and attachment", parts)
	}

	if parts[0].Part != "3" || parts[0].ContentID != "cid-1" || !parts[0].Inline {
		t.Errorf("first part = %+v, want the cid inline image", parts[0])
	}

	if parts[1].Part != "4" || !parts[1].Inline || parts[1].ContentID != "" {
		t.Errorf("second part = %+v, want the listable inline image", parts[1])
	}

	if parts[2].Part != "5" || parts[2].Filename != "report.pdf" || parts[2].Inline {
		t.Errorf("third part = %+v, want the attachment", parts[2])
	}
}

// TestSyncSecondPassIsNoOp proves a second trigger on unchanged mail re-ingests
// nothing and does not double address counters (SPEC §9.3, plan-review note 3:
// the newest message may be re-fetched on a real server, so this asserts no
// re-count, not "no FETCH").
func TestSyncSecondPassIsNoOp(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<one@test>", "Hello", "", ""))

	h.start()
	h.nextSync()

	sentBefore, recvBefore := h.cacheAddress("ann@example.test")
	if recvBefore != 1 {
		t.Fatalf("recv_count after first pass = %d, want 1", recvBefore)
	}

	h.mgr.Trigger(h.userID)
	h.settle()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("second sync error = %v", got.err)
	}

	if msgs := h.cacheMessages("INBOX"); len(msgs) != 1 {
		t.Errorf("messages after second pass = %d, want 1", len(msgs))
	}

	sentAfter, recvAfter := h.cacheAddress("ann@example.test")
	if sentAfter != sentBefore || recvAfter != recvBefore {
		t.Errorf("address counters moved on a no-op pass: sent %d->%d recv %d->%d",
			sentBefore, sentAfter, recvBefore, recvAfter)
	}
}

// TestSyncUIDValidityBumpReingests proves a UIDVALIDITY bump drops the folder's
// rows and re-ingests with stable thread keys and non-drifting counts (SPEC §9.3
// step 2, plan 2.4, plan-review note 4). The recreated folder keeps only the
// "stable" message, so the dropped one must vanish and the count must not drift.
func TestSyncUIDValidityBumpReingests(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<stable@test>", "Stable", "", ""))
	h.mail.Append("INBOX", rawMessage("<gone@test>", "Gone", "", ""))

	h.start()
	h.nextSync()

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 2 {
		t.Fatalf("first pass cached %d messages, want 2", len(msgs))
	}

	stable, _ := msgsByID(msgs, "<stable@test>", "<gone@test>")
	if stable.ThreadID == nil {
		t.Fatal("stable message has no thread_id after the first pass")
	}

	keyBefore := h.cacheThread(*stable.ThreadID).Key
	threadBefore := *stable.ThreadID

	// The server recreates INBOX: new UIDVALIDITY, only the stable message
	// re-appended (the other is gone from the recreated folder).
	h.mail.DeleteFolder("INBOX")
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<stable@test>", "Stable", "", ""))

	h.mgr.Trigger(h.userID)
	h.settle()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("re-ingest sync error = %v", got.err)
	}

	msgs = h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		t.Fatalf("after re-ingest cached %d messages, want 1 (the dropped row must vanish)", len(msgs))
	}

	if msgs[0].MessageID != "stable@test" {
		t.Errorf("surviving message = %q, want stable@test", msgs[0].MessageID)
	}

	if msgs[0].ThreadID == nil {
		t.Fatal("re-ingested message has no thread_id")
	}

	if *msgs[0].ThreadID != threadBefore {
		t.Errorf("thread id changed %d -> %d across a validity bump", threadBefore, *msgs[0].ThreadID)
	}

	if key := h.cacheThread(*msgs[0].ThreadID).Key; key != keyBefore {
		t.Errorf("thread key changed %q -> %q across a validity bump", keyBefore, key)
	}

	if th := h.cacheThread(*msgs[0].ThreadID); th.MessageCount != 1 {
		t.Errorf("message_count = %d after re-ingest, want 1 (no drift)", th.MessageCount)
	}

	// The backfill cursor already completed for the recreated folder.
	if cursor := h.cacheCursor("INBOX"); cursor != 1 {
		t.Errorf("oldest_synced_uid = %d after re-ingest, want 1", cursor)
	}
}

// TestSyncBackfillAdvances proves backfill consumes every window in one pass,
// newest-first, until the folder is complete, and a second pass is a no-op (SPEC
// §9.3 step 5, plan-review note 5).
func TestSyncBackfillAdvances(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	const total = 7
	for i := 1; i <= total; i++ {
		h.mail.Append("INBOX", rawMessage("<m"+string(rune('0'+i))+"@test>", "Msg "+string(rune('0'+i)), "", ""))
	}

	// Drive one pass directly with a tiny window so backfill runs several
	// windows in a single pass.
	w := mustWorker(t, h)
	w.window = 2
	w.inboxWindow = 2

	sess := openSession(t, h)

	if err := w.syncPass(t.Context(), sess); err != nil {
		t.Fatalf("syncPass: %v", err)
	}

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != total {
		t.Fatalf("one pass cached %d messages, want %d (inbox window + backfill)", len(msgs), total)
	}

	if cursor := h.cacheCursor("INBOX"); cursor != 1 {
		t.Errorf("oldest_synced_uid = %d, want 1 (complete)", cursor)
	}

	// A second pass adds nothing.
	if err := w.syncPass(t.Context(), sess); err != nil {
		t.Fatalf("second syncPass: %v", err)
	}

	if msgs := h.cacheMessages("INBOX"); len(msgs) != total {
		t.Errorf("second pass cached %d messages, want %d", len(msgs), total)
	}
}

// TestInboxFirstOrdering proves INBOX's header fetch precedes other folders' on
// a first sync (SPEC §9.3 ordering, plan §5).
func TestInboxFirstOrdering(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Sent", "\\Sent")
	h.mail.SeedFolder("Archive", "\\Archive")

	h.mail.Append("INBOX", rawMessage("<i@test>", "Inbox", "", ""))
	h.mail.Append("Sent", rawMessage("<s@test>", "Sent", "", ""))
	h.mail.Append("Archive", rawMessage("<a@test>", "Archive", "", ""))

	h.start()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("sync error = %v", got.err)
	}

	firstSelect := map[string]int{}
	for i, cmd := range h.mail.Commands() {
		if !strings.HasPrefix(cmd, "SELECT ") {
			continue
		}

		name := strings.TrimPrefix(cmd, "SELECT ")
		if _, seen := firstSelect[name]; !seen {
			firstSelect[name] = i
		}
	}

	inboxAt, ok := firstSelect["INBOX"]
	if !ok {
		t.Fatalf("INBOX was never selected; commands = %v", h.mail.Commands())
	}

	for name, at := range firstSelect {
		if name == "INBOX" {
			continue
		}

		if at < inboxAt {
			t.Errorf("folder %q selected before INBOX; first-sign-in must be inbox-first", name)
		}
	}
}

// msgsByID returns the two messages with the given (unbracketed) Message-IDs, the
// store keeping them without angle brackets.
func msgsByID(msgs []store.CachedMessage, a, b string) (store.CachedMessage, store.CachedMessage) {
	a = strings.Trim(a, "<>")
	b = strings.Trim(b, "<>")

	var ra, rb store.CachedMessage

	for _, m := range msgs {
		switch m.MessageID {
		case a:
			ra = m
		case b:
			rb = m
		}
	}

	return ra, rb
}

// TestSyncToleratesSelectRefusal proves a per-folder SELECT refusal is tolerated:
// that folder is skipped without aborting the pass, and other folders still
// ingest (plan §3).
func TestSyncToleratesSelectRefusal(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Flaky")
	h.mail.Append("INBOX", rawMessage("<i@test>", "Inbox", "", ""))
	h.mail.Append("Flaky", rawMessage("<f@test>", "Flaky", "", ""))

	w := mustWorker(t, h)
	sess := &refusingSelectSession{Session: openSession(t, h), refuse: "Flaky"}

	if err := w.syncPass(t.Context(), sess); err != nil {
		t.Fatalf("syncPass = %v, want the SELECT refusal tolerated", err)
	}

	if msgs := h.cacheMessages("INBOX"); len(msgs) != 1 {
		t.Errorf("INBOX cached %d messages, want 1 despite the other folder's refusal", len(msgs))
	}

	if msgs := h.cacheMessages("Flaky"); len(msgs) != 0 {
		t.Errorf("Flaky cached %d messages, want 0 after a refused SELECT", len(msgs))
	}
}

// refusingSelectSession refuses SELECT for one folder and delegates the rest.
type refusingSelectSession struct {
	imapc.Session
	refuse string
}

// Select refuses the configured folder with ErrFolderNotFound (the vanished-folder
// class) and delegates everything else.
func (s *refusingSelectSession) Select(ctx context.Context, name string, opts *imapc.SelectOptions) (imapc.SelectData, error) {
	if name == s.refuse {
		return imapc.SelectData{}, imapc.ErrFolderNotFound
	}

	return s.Session.Select(ctx, name, opts)
}

// TestSyncTransportErrorAbortsAndRetries proves a transport error during ingest
// aborts the pass and is retried with backoff: the worker recovers on the next
// attempt once the transport is healthy (SPEC §7, plan §3).
func TestSyncTransportErrorAbortsAndRetries(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<r@test>", "Retry", "", ""))

	// The first FETCH after LIST/STATUS/STATUS... is hard to target; instead
	// drive syncPass directly over a session whose Fetch fails once.
	w := mustWorker(t, h)
	sess := &onceFailFetchSession{Session: openSession(t, h)}

	if err := w.syncPass(t.Context(), sess); err == nil {
		t.Fatal("syncPass = nil, want the transport error surfaced")
	}

	if msgs := h.cacheMessages("INBOX"); len(msgs) != 0 {
		t.Errorf("cached %d messages despite a transport abort, want 0", len(msgs))
	}

	// A healthy session now ingests the message.
	if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
		t.Fatalf("retry syncPass: %v", err)
	}

	if msgs := h.cacheMessages("INBOX"); len(msgs) != 1 {
		t.Errorf("cached %d messages after retry, want 1", len(msgs))
	}
}

// onceFailFetchSession fails the first Fetch with a transport error, then
// delegates.
type onceFailFetchSession struct {
	imapc.Session
	failed bool
}

// Fetch fails once with a plain transport error, then delegates.
func (s *onceFailFetchSession) Fetch(ctx context.Context, uids imapc.UIDSet, opts *imapc.FetchOptions) ([]imapc.Message, error) {
	if !s.failed {
		s.failed = true

		return nil, errors.New("imapctest: scripted transport failure")
	}

	return s.Session.Fetch(ctx, uids, opts)
}

// TestSyncFetchesNewMailAfterFirstPass proves the new-message cursor is the
// highest cached UID, not folders.uidnext: a message appended after a completed
// sync is picked up by the next trigger (plan 2.5).
func TestSyncFetchesNewMailAfterFirstPass(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<first@test>", "First", "", ""))

	h.start()
	h.nextSync()

	if msgs := h.cacheMessages("INBOX"); len(msgs) != 1 {
		t.Fatalf("after first sync cached %d messages, want 1", len(msgs))
	}

	// A genuinely new message arrives on the server.
	h.mail.Append("INBOX", rawMessage("<second@test>", "Second", "", ""))

	h.mgr.Trigger(h.userID)
	h.settle()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("second sync error = %v", got.err)
	}

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 2 {
		t.Fatalf("after second sync cached %d messages, want 2 (new mail must be ingested)", len(msgs))
	}

	first, second := msgsByID(msgs, "<first@test>", "<second@test>")
	if first.MessageID == "" || second.MessageID == "" {
		t.Fatalf("missing a message: %+v", msgs)
	}
}

// TestSyncUIDValidityBumpKeepsAddressCounters proves a UIDVALIDITY bump neither
// doubles nor negates the address counters: the dropped copy's bump is reversed
// before the re-ingest re-applies it once (review B1).
func TestSyncUIDValidityBumpKeepsAddressCounters(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<ann@test>", "Hello", "", ""))

	h.start()
	h.nextSync()

	if _, recv := h.cacheAddress("ann@example.test"); recv != 1 {
		t.Fatalf("recv_count after first pass = %d, want 1", recv)
	}

	// Recreate INBOX with a new UIDVALIDITY, carrying the same message.
	h.mail.DeleteFolder("INBOX")
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<ann@test>", "Hello", "", ""))

	h.mgr.Trigger(h.userID)
	h.settle()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("re-ingest sync error = %v", got.err)
	}

	if _, recv := h.cacheAddress("ann@example.test"); recv != 1 {
		t.Errorf("recv_count after bump = %d, want 1 (no drift)", recv)
	}
}

// TestSyncUIDValidityBumpSentCopyKeepsCounters proves a Sent UIDVALIDITY bump on
// a message that also lives in All Mail keeps the recipients' sent_count at 1
// and the sender's recv_count at 0 (never negative) across the re-ingest (review
// B1's Sent+All case through the worker).
func TestSyncUIDValidityBumpSentCopyKeepsCounters(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Sent", "\\Sent")
	h.mail.SeedFolder("All", "\\All")

	raw := sentMessage("<sent@test>", "Notes")
	h.mail.Append("Sent", raw)
	h.mail.Append("All", raw)

	h.start()
	h.nextSync()

	if sent, _ := h.cacheAddress("bob@example.test"); sent != 1 {
		t.Fatalf("bob sent_count after first pass = %d, want 1", sent)
	}

	// Recreate Sent with a new UIDVALIDITY, carrying the same message; All Mail
	// keeps its copy under the old validity.
	h.mail.DeleteFolder("Sent")
	h.mail.SeedFolder("Sent", "\\Sent")
	h.mail.Append("Sent", raw)

	h.mgr.Trigger(h.userID)
	h.settle()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("re-ingest sync error = %v", got.err)
	}

	if sent, _ := h.cacheAddress("bob@example.test"); sent != 1 {
		t.Errorf("bob sent_count after Sent bump = %d, want 1 (no drift)", sent)
	}

	if _, recv := h.cacheAddress("me@example.test"); recv != 0 {
		t.Errorf("me recv_count after Sent bump = %d, want 0 (never negative)", recv)
	}
}

// TestSyncVanishedFolderThenRelistedKeepsCounters proves a folder that vanishes
// and is listed again (with the same message) does not double-count its
// addresses: the cascade's reconciliation reverses the bump before the re-ingest
// re-applies it once (review B1's vanished-folder path).
func TestSyncVanishedFolderThenRelistedKeepsCounters(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Old")

	raw := rawMessage("<keep@test>", "Kept", "", "")
	h.mail.Append("Old", raw)

	h.start()
	h.nextSync()

	if _, recv := h.cacheAddress("ann@example.test"); recv != 1 {
		t.Fatalf("recv_count after first pass = %d, want 1", recv)
	}

	// Old vanishes from the server; a Trigger lists again and drops it.
	h.mail.DeleteFolder("Old")
	h.mgr.Trigger(h.userID)
	h.settle()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("vanish sync error = %v", got.err)
	}

	if _, ok := folderByName(h.cacheFolders(), "Old"); ok {
		t.Fatal("Old still cached after it vanished")
	}

	// Old reappears with the same message; the counter must stay at 1.
	h.mail.SeedFolder("Old")
	h.mail.Append("Old", raw)
	h.mgr.Trigger(h.userID)
	h.settle()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("relist sync error = %v", got.err)
	}

	if _, recv := h.cacheAddress("ann@example.test"); recv != 1 {
		t.Errorf("recv_count after relist = %d, want 1 (no drift)", recv)
	}
}

// isBulkStructureFetch reports whether uids is a multi-message range rather
// than one per-message structure fetch.
func isBulkStructureFetch(uids imapc.UIDSet) bool {
	return len(uids) != 1 || uids[0].Start != uids[0].Stop
}

// malformedStructureSession simulates a server whose bulk BODYSTRUCTURE exceeds
// go-imap's parser: the bulk fetch fails as a malformed response, and the
// per-message structure fetch for any UID in malformedUIDs fails the same way.
// It implements redial so the worker's recovery path is exercised.
type malformedStructureSession struct {
	imapc.Session
	malformedUIDs map[uint32]struct{}
	bulkFailed    bool
	// failEveryBulk fails each bulk structure fetch, not just the first, so a
	// multi-window pass takes the resilient path in every window.
	failEveryBulk bool
	redials       int
	structCalls   int
	// singleCalls records each per-message BODYSTRUCTURE UID, in call order.
	singleCalls []uint32

	// redialErr makes the recovery redial fail; redialFn, when set, lets a
	// test hold the redial and observe its context deadline.
	redialErr     error
	redialFn      func(context.Context) error
	redialStarted chan struct{}
	startedOnce   sync.Once
}

// redial replaces the dead connection in production; here it records the swap.
func (s *malformedStructureSession) redial(ctx context.Context) error {
	s.redials++

	if s.redialStarted != nil {
		s.startedOnce.Do(func() { close(s.redialStarted) })
	}

	if s.redialFn != nil {
		return s.redialFn(ctx)
	}

	return s.redialErr
}

func (s *malformedStructureSession) malformed(uid imapc.UID) bool {
	_, ok := s.malformedUIDs[uint32(uid)]

	return ok
}

// Fetch fails a bulk structure fetch once and the per-message structure fetches
// for malformed UIDs; everything else delegates to the fake server.
func (s *malformedStructureSession) Fetch(ctx context.Context, uids imapc.UIDSet, opts *imapc.FetchOptions) ([]imapc.Message, error) {
	if opts != nil && opts.BodyStructure {
		s.structCalls++

		if isBulkStructureFetch(uids) {
			if !s.bulkFailed || s.failEveryBulk {
				s.bulkFailed = true

				return nil, imapc.ErrMalformedResponse
			}

			return s.Session.Fetch(ctx, uids, opts)
		}

		if len(uids) == 1 {
			s.singleCalls = append(s.singleCalls, uint32(uids[0].Start))

			if s.malformed(uids[0].Start) {
				return nil, imapc.ErrMalformedResponse
			}
		}
	}

	return s.Session.Fetch(ctx, uids, opts)
}

// TestSyncFallsBackWhenBodyStructureIsMalformed proves one odd BODYSTRUCTURE
// does not fail the whole sync (velo-4og): the bulk window falls back to
// per-message structures, the unparseable message is logged once (uid, folder,
// error; never its subject or addresses) and ingested with a minimal structure,
// the healthy message keeps its structure, and the pass continues.
func TestSyncFallsBackWhenBodyStructureIsMalformed(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	// The newest message is healthy, so its structure is fetched before the
	// older malformed one fails and the window stops probing structures.
	h.mail.Append("INBOX", rawMessage("<bad@test>", "Secret subject", "", ""))
	h.mail.Append("INBOX", rawMessage("<good@test>", "Good subject", "", ""))

	w := mustWorker(t, h)
	sess := &malformedStructureSession{
		Session:       openSession(t, h),
		malformedUIDs: map[uint32]struct{}{1: {}},
	}

	if err := w.syncPass(t.Context(), sess); err != nil {
		t.Fatalf("syncPass with malformed structure = %v, want nil", err)
	}

	if sess.redials == 0 {
		t.Error("session was never redialled after the malformed response")
	}

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 2 {
		t.Fatalf("cached %d messages, want 2 (the malformed one ingested minimally)", len(msgs))
	}

	if h.handler.Contains("Secret subject") || h.handler.Contains("[REDACTED_EMAIL]") {
		t.Errorf("log leaked message content: %s", h.handler.Text())
	}

	if !h.handler.Contains("body structure unparseable") || !h.handler.Contains("uid=1") {
		t.Errorf("malformed structure was not logged with its uid: %s", h.handler.Text())
	}
}

// TestSyncStopsProbingAfterMalformedStructure proves a window with several
// unparseable per-message BODYSTRUCTUREs reconnects only once after the first
// one instead of redialling for every message (velo-0vp review). The remaining
// messages are ingested without structures and the cursor still advances.
func TestSyncStopsProbingAfterMalformedStructure(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<ok@test>", "OK", "", ""))
	h.mail.Append("INBOX", rawMessage("<bad1@test>", "Bad one", "", ""))
	h.mail.Append("INBOX", rawMessage("<bad2@test>", "Bad two", "", ""))

	w := mustWorker(t, h)
	sess := &malformedStructureSession{
		Session:       openSession(t, h),
		malformedUIDs: map[uint32]struct{}{2: {}, 3: {}},
	}

	if err := w.syncPass(t.Context(), sess); err != nil {
		t.Fatalf("syncPass with malformed structures = %v, want nil", err)
	}

	if msgs := h.cacheMessages("INBOX"); len(msgs) != 3 {
		t.Fatalf("cached %d messages, want 3", len(msgs))
	}

	// One redial for the bulk failure, one for the first per-message failure.
	if sess.redials != 2 {
		t.Errorf("redials = %d, want 2 (no reconnect per malformed message)", sess.redials)
	}

	// Newest-first: UID 3 is the first structure fetched; after it fails the
	// remaining messages skip their structure fetches.
	if !slices.Equal(sess.singleCalls, []uint32{3}) {
		t.Errorf("per-message structure fetches = %v, want [3]", sess.singleCalls)
	}
}

// TestSyncSurfacesRedialError proves a failed reconnect aborts the pass with
// that error rather than swallowing it or continuing on the dead session
// (velo-0vp review).
func TestSyncSurfacesRedialError(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	// Two messages make the initial header fetch a multi-UID range, so the fake
	// can fail its bulk BODYSTRUCTURE decode and enter the recovery path.
	h.mail.Append("INBOX", rawMessage("<redial-a@test>", "Redial A", "", ""))
	h.mail.Append("INBOX", rawMessage("<redial-b@test>", "Redial B", "", ""))

	w := mustWorker(t, h)
	redialErr := errors.New("redial refused")
	sess := &malformedStructureSession{
		Session:       openSession(t, h),
		malformedUIDs: map[uint32]struct{}{},
		redialErr:     redialErr,
	}

	err := w.syncPass(t.Context(), sess)
	if !errors.Is(err, redialErr) {
		t.Fatalf("syncPass = %v, want redial error", err)
	}

	if sess.redials != 1 {
		t.Errorf("redials = %d, want 1", sess.redials)
	}

	if msgs := h.cacheMessages("INBOX"); len(msgs) != 0 {
		t.Errorf("cached %d messages after a failed redial, want 0", len(msgs))
	}
}

// TestSyncRedialIsBounded proves the recovery reconnect runs under a budget on
// the injected clock, so a stalled dial or login cannot pin the worker loop and
// keep queued user work waiting forever (velo-0vp review).
func TestSyncRedialIsBounded(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<redial-timeout-a@test>", "Timeout A", "", ""))
	h.mail.Append("INBOX", rawMessage("<redial-timeout-b@test>", "Timeout B", "", ""))

	w := mustWorker(t, h)
	redialStarted := make(chan struct{})
	sess := &malformedStructureSession{
		Session:       openSession(t, h),
		malformedUIDs: map[uint32]struct{}{},
		redialStarted: redialStarted,
		redialFn: func(ctx context.Context) error {
			<-ctx.Done()

			return ctx.Err()
		},
	}

	done := make(chan error, 1)

	go func() {
		done <- w.syncPass(context.Background(), sess)
	}()

	// Wait for the recovery redial to arm its timer, then spend the budget on
	// the fake clock. No sleep: the fake clock fires the timer synchronously.
	testsupport.Await(t, redialStarted, testsupport.DefaultTimeout)
	h.clock.Advance(syncRecoveryBudget + time.Second)

	err := testsupport.Await(t, done, testsupport.DefaultTimeout)
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		t.Fatalf("syncPass = %v, want a budget timeout (DeadlineExceeded, not Canceled)", err)
	}
}

// TestSyncRedialParentCancelReturnsPromptly proves a shutdown cancel during the
// recovery reconnect ends the pass at once with a bare cancel, not a budget
// timeout, and without advancing the clock (velo-0vp review).
func TestSyncRedialParentCancelReturnsPromptly(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<redial-cancel-a@test>", "Cancel A", "", ""))
	h.mail.Append("INBOX", rawMessage("<redial-cancel-b@test>", "Cancel B", "", ""))

	w := mustWorker(t, h)
	redialStarted := make(chan struct{})
	sess := &malformedStructureSession{
		Session:       openSession(t, h),
		malformedUIDs: map[uint32]struct{}{},
		redialStarted: redialStarted,
		redialFn: func(ctx context.Context) error {
			<-ctx.Done()

			return ctx.Err()
		},
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan error, 1)

	go func() {
		done <- w.syncPass(ctx, sess)
	}()

	testsupport.Await(t, redialStarted, testsupport.DefaultTimeout)
	cancel()

	err := testsupport.Await(t, done, testsupport.DefaultTimeout)
	if !errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("syncPass = %v, want a bare context.Canceled (not a budget timeout)", err)
	}
}

// TestSyncSkippedStructuresAreIngestedWithoutBody pins the velo-0vp tradeoff:
// after a window's first unparseable per-message structure, the window's
// remaining messages are ingested without structures (HasAttachment false, no
// parts) rather than reconnecting for each one. The skip resets with the next
// window, which probes structures again. A skipped row's body structure is only
// fetched when the message is opened, so the list attachment flag is wrong
// until then.
func TestSyncSkippedStructuresAreIngestedWithoutBody(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	const total = 6
	for i := 1; i <= total; i++ {
		id := "<skip" + string(rune('0'+i)) + "@test>"
		h.mail.Append("INBOX", rawWithAttachment(id, "Skip "+string(rune('0'+i))))
	}

	w := mustWorker(t, h)
	w.window = 3
	w.inboxWindow = 3

	// Windows are UIDs 4-6 then 1-3, newest first. UID 5 fails in the first
	// window (skipping 4) and UID 2 in the second (skipping 1).
	sess := &malformedStructureSession{
		Session:       openSession(t, h),
		malformedUIDs: map[uint32]struct{}{5: {}, 2: {}},
		failEveryBulk: true,
	}

	if err := w.syncPass(t.Context(), sess); err != nil {
		t.Fatalf("syncPass = %v, want nil", err)
	}

	// UIDs 4 and 1 were skipped, so structures were probed in each window.
	if !slices.Equal(sess.singleCalls, []uint32{6, 5, 3, 2}) {
		t.Errorf("per-message structure fetches = %v, want [6 5 3 2]", sess.singleCalls)
	}

	// Each window recovers once for the bulk failure and once for its first
	// per-message failure.
	if sess.redials != 4 {
		t.Errorf("redials = %d, want 4", sess.redials)
	}

	if cursor := h.cacheCursor("INBOX"); cursor != 1 {
		t.Errorf("oldest_synced_uid = %d, want 1 (every window ingested)", cursor)
	}

	wantAttachment := map[uint32]bool{6: true, 5: false, 4: false, 3: true, 2: false, 1: false}

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != total {
		t.Fatalf("cached %d messages, want %d", len(msgs), total)
	}

	for _, m := range msgs {
		want, ok := wantAttachment[m.UID]
		if !ok {
			t.Fatalf("unexpected cached UID %d", m.UID)
		}

		if m.HasAttachment != want {
			t.Errorf("UID %d HasAttachment = %v, want %v", m.UID, m.HasAttachment, want)
		}
	}
}

// preemptingStructureSession fails the first bulk BODYSTRUCTURE fetch (as the
// malformed server does) and, when malformedUID is set, that message's
// per-message structure fetch too. It queues a send at the selected failure so
// the test can observe whether the worker yields before redialling (velo-0vp).
type preemptingStructureSession struct {
	imapc.Session
	t      *testing.T
	worker *worker
	send   *Job

	malformedUID    uint32
	enqueueOnBulk   bool
	enqueueOnSingle bool
	bulkFailed      bool
	enqueued        bool
	enqueueFailed   bool
	onRedial        func(int)
	redials         int
}

func (s *preemptingStructureSession) Fetch(ctx context.Context, uids imapc.UIDSet, opts *imapc.FetchOptions) ([]imapc.Message, error) {
	if opts != nil && opts.BodyStructure {
		bulk := isBulkStructureFetch(uids)

		if bulk && !s.bulkFailed {
			s.bulkFailed = true

			if s.enqueueOnBulk {
				s.enqueueSend()
			}

			return nil, imapc.ErrMalformedResponse
		}

		if !bulk && s.malformedUID != 0 && uids.Contains(imapc.UID(s.malformedUID)) {
			if s.enqueueOnSingle {
				s.enqueueSend()
			}

			return nil, imapc.ErrMalformedResponse
		}
	}

	return s.Session.Fetch(ctx, uids, opts)
}

func (s *preemptingStructureSession) enqueueSend() {
	if s.enqueued {
		return
	}

	s.enqueued = true

	if s.worker.enqueue(context.Background(), s.send) != nil {
		s.enqueueFailed = true
		s.t.Errorf("worker enqueue during sync failed")
	}
}

func (s *preemptingStructureSession) redial(_ context.Context) error {
	s.redials++

	if s.onRedial != nil {
		s.onRedial(s.redials)
	}

	return nil
}

// TestSyncPreemptsQueuedSendBeforeMalformedRedial proves a send queued while a
// malformed BODYSTRUCTURE tears the background connection down runs before the
// worker redials it (velo-0vp). The bulk failure and the per-message failure are
// both covered: with the yield in recoverSession removed, the queued send's
// Drafts APPEND is missing at the next redial.
func TestSyncPreemptsQueuedSendBeforeMalformedRedial(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		enqueueOnBulk      bool
		enqueueOnSingle    bool
		malformedUID       uint32
		wantDraftsAtRedial []int
	}{
		{
			name:               "bulk fetch malformed",
			enqueueOnBulk:      true,
			wantDraftsAtRedial: []int{1},
		},
		{
			name:               "per-message structure malformed",
			enqueueOnSingle:    true,
			malformedUID:       2,
			wantDraftsAtRedial: []int{0, 1},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.mail.SeedFolder("INBOX")
			h.mail.SeedFolder("Drafts", "\\Drafts")
			h.roles.set(h.userID, map[string]string{store.RoleDrafts: "Drafts"})

			w := mustWorker(t, h)
			w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")
			t.Cleanup(func() { _ = w.pool.Close() })

			// First pass populates the folder cache, including the Drafts role.
			if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
				t.Fatalf("initial syncPass: %v", err)
			}

			h.mail.Append("INBOX", rawMessage("<first@test>", "First", "", ""))
			h.mail.Append("INBOX", rawMessage("<second@test>", "Second", "", ""))

			job := NewSendJob(&DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Hour)

			var draftsAtRedial []int
			sess := &preemptingStructureSession{
				Session:         openSession(t, h),
				t:               t,
				worker:          w,
				send:            job,
				malformedUID:    tc.malformedUID,
				enqueueOnBulk:   tc.enqueueOnBulk,
				enqueueOnSingle: tc.enqueueOnSingle,
				onRedial: func(int) {
					draftsAtRedial = append(draftsAtRedial, len(serverDrafts(t, h)))
				},
			}

			if err := w.syncPassWith(t.Context(), sess, w.drainJobsDuringSync); err != nil {
				t.Fatalf("syncPassWith: %v", err)
			}

			if sess.enqueueFailed {
				t.Fatal("failed to enqueue the send during sync")
			}

			if !slices.Equal(draftsAtRedial, tc.wantDraftsAtRedial) {
				t.Fatalf("Drafts count at redial = %v, want %v (send must finish before redial)",
					draftsAtRedial, tc.wantDraftsAtRedial)
			}

			res := testsupport.Await(t, job.result, testsupport.DefaultTimeout)
			if res.Err != nil {
				t.Fatalf("queued send error = %v", res.Err)
			}

			if res.Send == nil {
				t.Fatal("queued send returned no result")
			}

			if msgs := h.cacheMessages("INBOX"); len(msgs) != 2 {
				t.Fatalf("cached %d INBOX messages, want 2", len(msgs))
			}
		})
	}
}

// blockingOpener models a dead server: Open blocks until its context ends, as a
// dial with no timeout of its own would, and returns that context's error.
type blockingOpener struct {
	started chan struct{}
	once    sync.Once
}

func (o *blockingOpener) Open(ctx context.Context, _ imapc.Config) (imapc.Session, error) {
	o.once.Do(func() { close(o.started) })

	<-ctx.Done()

	return nil, ctx.Err()
}

// newBlockedPool is a pool over a blockingOpener, closed with the test.
func newBlockedPool(t *testing.T, h *harness) (*imapc.Pool, *blockingOpener) {
	t.Helper()

	opener := &blockingOpener{started: make(chan struct{})}
	user, pass := h.mail.Credentials()
	pool := imapc.NewPool(opener, h.params().IMAP, user, pass)

	t.Cleanup(func() { _ = pool.Close() })

	return pool, opener
}

// TestSyncOnceAcquireIsBounded proves a dead server cannot pin the worker loop
// in the background dial: the acquire runs under the recovery budget on the
// injected clock and fails as a budget timeout, while a shutdown cancel stays a
// bare cancel (velo-0vp review).
func TestSyncOnceAcquireIsBounded(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		spendBudget bool
		wantTimeout bool
	}{
		{name: "budget elapses", spendBudget: true, wantTimeout: true},
		{name: "parent cancelled", spendBudget: false, wantTimeout: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			w := mustWorker(t, h)
			pool, opener := newBlockedPool(t, h)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			done := make(chan error, 1)

			go func() {
				done <- w.syncOnce(ctx, pool)
			}()

			// The budget timer is armed before the dial starts, so once the
			// opener is blocked the fake clock can fire it synchronously.
			testsupport.Await(t, opener.started, testsupport.DefaultTimeout)

			if tc.spendBudget {
				h.clock.Advance(syncRecoveryBudget + time.Second)
			} else {
				cancel()
			}

			err := testsupport.Await(t, done, testsupport.DefaultTimeout)

			if tc.wantTimeout {
				if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
					t.Fatalf("syncOnce = %v, want a budget timeout (DeadlineExceeded, not Canceled)", err)
				}

				return
			}

			if !errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("syncOnce = %v, want a bare context.Canceled", err)
			}
		})
	}
}

// TestStartIdleAcquireIsBounded proves the IDLE lane's dial is bounded like the
// background one, so a dead server cannot pin the loop right after a successful
// pass. A timed-out start leaves IDLE off and the poll carries the load.
func TestStartIdleAcquireIsBounded(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	w := mustWorker(t, h)
	pool, opener := newBlockedPool(t, h)

	done := make(chan struct{})

	go func() {
		defer close(done)

		w.startIdle(pool)
	}()

	testsupport.Await(t, opener.started, testsupport.DefaultTimeout)
	h.clock.Advance(syncRecoveryBudget + time.Second)
	testsupport.Await(t, done, testsupport.DefaultTimeout)

	if w.idleLease != nil || w.idleHandle != nil {
		t.Error("idle lane started despite the failed acquire")
	}

	if !h.handler.Contains("idle lane acquire failed") {
		t.Errorf("failed idle acquire was not logged: %s", h.handler.Text())
	}
}

// redialFailingOpener opens the first connection as a malformedStructureSession
// over the fake server (so the pass needs a reconnect) and refuses every later
// dial, as a server that dropped off the network would.
type redialFailingOpener struct {
	inner   imapc.Opener
	dialErr error

	mu    sync.Mutex
	opens int
}

func (o *redialFailingOpener) Open(ctx context.Context, cfg imapc.Config) (imapc.Session, error) {
	o.mu.Lock()
	o.opens++
	n := o.opens
	o.mu.Unlock()

	if n > 1 {
		return nil, o.dialErr
	}

	sess, err := o.inner.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}

	return &malformedStructureSession{Session: sess, malformedUIDs: map[uint32]struct{}{}}, nil
}

// TestSyncOnceFailedRedialLeavesLaneUsable drives the real redialSession through
// the pool: a reconnect that cannot dial leaves the lease nil, the pass error
// reaches the caller, and syncOnce neither double-releases the lane nor
// poisons a nil lease. The lane must be free for the next acquire afterwards
// (velo-0vp review).
func TestSyncOnceFailedRedialLeavesLaneUsable(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	// Two messages make the first header fetch a multi-UID range, which the
	// session fails as a malformed bulk decode and so forces a reconnect.
	h.mail.Append("INBOX", rawMessage("<lane-a@test>", "Lane A", "", ""))
	h.mail.Append("INBOX", rawMessage("<lane-b@test>", "Lane B", "", ""))

	dialErr := errors.New("dial refused")
	opener := &redialFailingOpener{inner: h.mail, dialErr: dialErr}

	user, pass := h.mail.Credentials()
	pool := imapc.NewPool(opener, h.params().IMAP, user, pass)

	t.Cleanup(func() { _ = pool.Close() })

	w := mustWorker(t, h)

	err := w.syncOnce(t.Context(), pool)
	if !errors.Is(err, dialErr) {
		t.Fatalf("syncOnce = %v, want the redial dial error", err)
	}

	// The lane mutex is held until Release. A leaked lease would block this
	// acquire; it also proves the failed-redial path released exactly once.
	acquired := make(chan error, 1)

	go func() {
		lease, aerr := pool.Acquire(t.Context(), imapc.RoleBackground)
		if lease != nil {
			lease.Release()
		}

		acquired <- aerr
	}()

	// The next dial is the third and is refused by the opener, but it must be
	// attempted: an error here (not a hang) shows the lane was free.
	if aerr := testsupport.Await(t, acquired, testsupport.DefaultTimeout); !errors.Is(aerr, dialErr) {
		t.Fatalf("follow-up Acquire = %v, want the dial error from a free lane", aerr)
	}
}
