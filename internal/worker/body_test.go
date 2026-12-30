package worker

import (
	"context"
	"errors"
	"strings"
	"testing"

	"velo/internal/imapc"
	"velo/internal/mailbox"
	"velo/internal/store"
	"velo/internal/testsupport"
)

// TestFetchBodyJobFetchesAndStores proves an on-open body fetch job gets the raw
// message on the foreground lane, stores it deflated and marks it full, and a
// second job is idempotent (016, plan §5).
func TestFetchBodyJobFetchesAndStores(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<body@test>", "Body", "", ""))

	h.start()

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		t.Fatalf("cached %d messages, want 1", len(msgs))
	}

	msgID := msgs[0].ID

	res, err := h.mgr.Submit(context.Background(), h.userID, NewFetchBodyJob(msgID), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil {
		t.Fatalf("Submit(fetch body): %v", err)
	}

	if res.Err != nil {
		t.Fatalf("fetch body result error = %v", res.Err)
	}

	h.readCache(func(c *store.Cache) {
		raw, ok, rerr := c.RawMessage(context.Background(), msgID)
		if rerr != nil {
			t.Fatalf("RawMessage: %v", rerr)
		}

		if !ok || !strings.Contains(string(raw), "Body of Body") {
			t.Errorf("raw message = %q (ok %v), want the fetched body", raw, ok)
		}

		m, merr := c.Message(context.Background(), msgID)
		if merr != nil {
			t.Fatalf("Message: %v", merr)
		}

		if m.BodyState != store.BodyStateFull {
			t.Errorf("body_state = %q, want full", m.BodyState)
		}
	})

	// A second job re-fetches (accepted) and still leaves one full body.
	res, err = h.mgr.Submit(context.Background(), h.userID, NewFetchBodyJob(msgID), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil || res.Err != nil {
		t.Fatalf("second Submit = %v / %v", res.Err, err)
	}

	h.readCache(func(c *store.Cache) {
		raw2, ok2, err2 := c.RawMessage(context.Background(), msgID)
		if err2 != nil || !ok2 || !strings.Contains(string(raw2), "Body of Body") {
			t.Errorf("after second fetch raw = %q (ok %v, err %v)", raw2, ok2, err2)
		}
	})
}

// TestFetchBodyJobMapsSentinels proves an unknown message maps to
// ErrMessageNotFound and a SELECT refusal to ErrMessageGone (016, plan §3).
func TestFetchBodyJobMapsSentinels(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<gone@test>", "Gone", "", ""))
	h.start()

	res, err := h.mgr.Submit(context.Background(), h.userID, NewFetchBodyJob(9999), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil {
		t.Fatalf("Submit(unknown): %v", err)
	}

	if !errors.Is(res.Err, ErrMessageNotFound) {
		t.Errorf("unknown id error = %v, want ErrMessageNotFound", res.Err)
	}

	// The message exists in the cache; a server that refuses the folder SELECT
	// maps to ErrMessageGone. Drive the job executor directly over a worker whose
	// pool hands out a refusing session.
	msgs := h.cacheMessages("INBOX")

	w := mustWorker(t, h)
	w.pool = imapc.NewPool(&refusingSelectOpener{inner: openSession(t, h), refuse: "INBOX"},
		h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")

	res2 := w.executeJob(context.Background(), NewFetchBodyJob(msgs[0].ID))
	if !errors.Is(res2.Err, ErrMessageGone) {
		t.Errorf("refused SELECT error = %v, want ErrMessageGone", res2.Err)
	}
}

// refusingSelectOpener hands out a session that refuses SELECT for one folder.
type refusingSelectOpener struct {
	inner  imapc.Session
	refuse string
}

// Open returns the refusing wrapper.
func (o *refusingSelectOpener) Open(context.Context, imapc.Config) (imapc.Session, error) {
	return &refusingSelectSession{Session: o.inner, refuse: o.refuse}, nil
}

// TestFetchBodyJobKeepsMessageIDOnRetry proves cloneJob copies MessageID, so a
// retried job still targets the same message (016, plan §3).
func TestFetchBodyJobKeepsMessageIDOnRetry(t *testing.T) {
	t.Parallel()

	clone := cloneJob(NewFetchBodyJob(1234))
	if clone.MessageID != 1234 {
		t.Errorf("clone.MessageID = %d, want 1234", clone.MessageID)
	}

	if clone.Kind != JobFetchBody {
		t.Errorf("clone.Kind = %v, want JobFetchBody", clone.Kind)
	}
}

// TestOpenCompletesDuringBackfill proves an on-open body fetch submitted mid-pass
// is served by the sync-pass checkpoint instead of waiting for the whole backfill
// pass, which is the first-open case SPEC §6.5 forbids stalling (016 §2.7).
func TestOpenCompletesDuringBackfill(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	const total = 6
	for i := 0; i < total; i++ {
		h.mail.Append("INBOX", rawMessage("<b"+string(rune('0'+i))+"@test>", "Msg", "", ""))
	}

	w := mustWorker(t, h)
	w.window = 2
	w.inboxWindow = 2
	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")

	sess := openSession(t, h)

	var (
		fetched  bool
		cachedAt int
		runs     int
	)

	checkpoint := func() {
		runs++

		if fetched {
			return
		}

		// Only act once headers exist to fetch a body for.
		msgs := h.cacheMessages("INBOX")
		if len(msgs) == 0 {
			return
		}

		cachedAt = len(msgs)

		j := NewFetchBodyJob(msgs[0].ID)
		if w.enqueue(context.Background(), j) != nil {
			t.Error("enqueue during sync failed")
			return
		}

		w.drainJobs()

		res := <-j.result
		if res.Err != nil {
			t.Errorf("mid-pass fetch body error = %v", res.Err)
		}

		fetched = true
	}

	if err := w.syncPassWith(t.Context(), sess, checkpoint); err != nil {
		t.Fatalf("syncPassWith: %v", err)
	}

	if !fetched {
		t.Fatal("the body fetch never ran during the pass")
	}

	// The fetch ran while backfill still had windows left: fewer than every
	// message was cached at the checkpoint, so it did not wait for the pass.
	if cachedAt >= total {
		t.Errorf("checkpoint ran only after backfill completed (%d/%d cached)", cachedAt, total)
	}

	if runs < 2 {
		t.Errorf("checkpoint ran %d times, want the mid-pass windows to invoke it", runs)
	}

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != total {
		t.Fatalf("cached %d messages, want %d", len(msgs), total)
	}

	var ok bool
	h.readCache(func(c *store.Cache) {
		_, ok, _ = c.RawMessage(context.Background(), msgs[0].ID)
	})

	if !ok {
		t.Error("the first message's body was not cached by the end of the pass")
	}
}

// syncHookOpener wraps the fake mail server's opener so a test can observe and
// hold the background sync at a specific header FETCH. It never touches the
// foreground body fetch (opts.Body), so the checkpoint's fetch still runs on its
// own lane.
type syncHookOpener struct {
	inner         imapc.Opener
	onHeaderFetch func(context.Context)
	// ready, when non-nil, gates the first Open so a test can configure the
	// freshly created worker (its windows) before the loop reads them, with the
	// channel handshake giving the race detector a happens-before edge.
	ready <-chan struct{}
}

func (o *syncHookOpener) Open(ctx context.Context, cfg imapc.Config) (imapc.Session, error) {
	if o.ready != nil {
		select {
		case <-o.ready:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	sess, err := o.inner.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}

	return &syncHookSession{Session: sess, onHeaderFetch: o.onHeaderFetch}, nil
}

// syncHookSession calls onHeaderFetch before a header (non-body) FETCH.
type syncHookSession struct {
	imapc.Session
	onHeaderFetch func(context.Context)
}

func (s *syncHookSession) Fetch(ctx context.Context, uids imapc.UIDSet, opts *imapc.FetchOptions) ([]imapc.Message, error) {
	if opts == nil || !opts.Body {
		s.onHeaderFetch(ctx)
	}

	return s.Session.Fetch(ctx, uids, opts)
}

// TestSyncOnceCheckpointDrainsFetchBodyMidBackfill pins the production syncOnce
// wiring (016 §2.7, plan-review must-fix 2): an on-open JobFetchBody submitted
// while a long backfill pass is in flight is drained by the checkpoint between
// backfill windows, not only at the top of the next loop iteration after the
// whole pass. It drives the real worker loop, not syncPassWith, so deleting
// drainJobsDuringSync from syncOnce makes it fail.
func TestSyncOnceCheckpointDrainsFetchBodyMidBackfill(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	const total = 6
	for i := 0; i < total; i++ {
		h.mail.Append("INBOX", rawMessage("<c"+string(rune('0'+i))+"@test>", "Msg", "", ""))
	}

	// With window 2: fetch #1 is the first Inbox window (ingestNew); fetch #2 is
	// the first backfill window, where the test submits the body job; fetch #3
	// is the next backfill window, which proves the pass is still running after
	// the checkpoint drained the job.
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

	// Unblock the loop if a watchdog fails the test, so the worker can stop.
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

	// Drive the real worker loop (run -> syncOnce -> syncPassWith), so this
	// proves the production checkpoint wiring, not just syncPassWith itself.
	if err := h.mgr.Ensure(context.Background(), h.params()); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	live := h.mgr.lookup(h.userID)
	if live == nil {
		t.Fatal("no live worker after Ensure")
	}

	// Set the windows before the gated first dial lets the loop proceed.
	live.window = 2
	live.inboxWindow = 2
	close(ready)

	testsupport.Await(t, atBackfill, testsupport.DefaultTimeout)

	msgs := h.cacheMessages("INBOX")
	if len(msgs) == 0 {
		t.Fatal("no headers cached at the backfill checkpoint")
	}

	if len(msgs) >= total {
		t.Fatalf("backfill already complete (%d/%d) before the checkpoint", len(msgs), total)
	}

	cachedAt := len(msgs)

	j := NewFetchBodyJob(msgs[0].ID)
	if live.enqueue(context.Background(), j) != nil {
		t.Fatal("enqueue during backfill failed")
	}

	close(proceed)

	res := testsupport.Await(t, j.result, testsupport.DefaultTimeout)
	if res.Err != nil {
		t.Fatalf("mid-pass fetch body error = %v", res.Err)
	}

	// The next backfill window is blocked, so the pass is still in flight even
	// though the submitted job has already completed: this is the checkpoint's
	// proof. Without the syncOnce wiring the job would wait for the whole pass.
	testsupport.Await(t, afterDrain, testsupport.DefaultTimeout)

	if got := h.cacheMessages("INBOX"); len(got) >= total {
		t.Errorf("pass completed before the body job ran (%d/%d cached)", len(got), total)
	}

	if cachedAt >= total {
		t.Errorf("checkpoint ran only after backfill completed (%d/%d cached)", cachedAt, total)
	}

	close(finishPass)

	if rec := h.nextSync(); rec.err != nil {
		t.Fatalf("sync pass error = %v", rec.err)
	}

	if msgs := h.cacheMessages("INBOX"); len(msgs) != total {
		t.Errorf("cached %d messages after the pass, want %d", len(msgs), total)
	}

	h.readCache(func(c *store.Cache) {
		if _, ok, err := c.RawMessage(context.Background(), j.MessageID); err != nil || !ok {
			t.Errorf("body not cached after the pass: ok=%v err=%v", ok, err)
		}
	})
}

// largeMultipartMessage builds a multipart message whose attachment pushes it
// over the 2 MiB raw cap while the text part stays tiny (017, plan §2.4).
func largeMultipartMessage(messageID string) []byte {
	var b strings.Builder

	b.WriteString("From: Ann Lee <[REDACTED_EMAIL]>\r\n")
	b.WriteString("To: Bob Stone <[REDACTED_EMAIL]>\r\n")
	b.WriteString("Subject: Big\r\n")
	b.WriteString("Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n")
	b.WriteString("Message-ID: " + messageID + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: multipart/mixed; boundary=BIG\r\n\r\n")
	b.WriteString("--BIG\r\nContent-Type: text/html; charset=utf-8\r\n\r\n")
	b.WriteString("<p>Hello big</p>\r\n")
	b.WriteString("--BIG\r\nContent-Type: application/octet-stream; name=\"blob.bin\"\r\n")
	b.WriteString("Content-Disposition: attachment; filename=\"blob.bin\"\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
	b.WriteString(strings.Repeat("QUJDRA==\r\n", 300000)) // ~2.4 MiB
	b.WriteString("--BIG--\r\n")

	return []byte(b.String())
}

// TestFetchBodyLargeStoresReducedText proves opening a >2 MiB message fetches
// only its text part, stores body_state text, and renders from cache on a second
// open (017, SPEC §9.4).
func TestFetchBodyLargeStoresReducedText(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", largeMultipartMessage("<big@test>"))
	h.start()

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		t.Fatalf("cached %d messages, want 1", len(msgs))
	}

	if msgs[0].Size <= 2<<20 {
		t.Fatalf("seeded message size = %d, want above 2 MiB", msgs[0].Size)
	}

	res, err := h.mgr.Submit(context.Background(), h.userID, NewFetchBodyJob(msgs[0].ID), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil || res.Err != nil {
		t.Fatalf("fetch body = %v / %v", res.Err, err)
	}

	h.readCache(func(c *store.Cache) {
		m, merr := c.Message(context.Background(), msgs[0].ID)
		if merr != nil {
			t.Fatalf("Message: %v", merr)
		}

		if m.BodyState != store.BodyStateText {
			t.Errorf("body_state = %q, want text", m.BodyState)
		}

		raw, ok, rerr := c.RawMessage(context.Background(), msgs[0].ID)
		if rerr != nil || !ok {
			t.Fatalf("RawMessage = ok %v err %v", ok, rerr)
		}

		if len(raw) > 2<<20 {
			t.Errorf("reduced body = %d bytes, want under 2 MiB", len(raw))
		}

		if !strings.Contains(string(raw), "Hello big") {
			t.Errorf("reduced body missing the text part: %q", raw)
		}

		if strings.Contains(string(raw), "blob.bin") {
			t.Errorf("reduced body should not carry the attachment")
		}
	})
}

// TestFetchPartJobReturnsBytes proves JobFetchPart returns whole-message and part
// bytes, and an over-cap part maps to ErrAttachmentTooLarge (017, plan §5).
func TestFetchPartJobReturnsBytes(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawWithAttachment("<att@test>", "Attachment"))
	h.start()

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		t.Fatalf("cached %d messages, want 1", len(msgs))
	}

	whole, err := h.mgr.Submit(context.Background(), h.userID, NewFetchPartJob(msgs[0].ID, ""), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil || whole.Err != nil {
		t.Fatalf("whole fetch = %v / %v", whole.Err, err)
	}

	if !strings.Contains(string(whole.Bytes), "Hello with attachment") {
		t.Errorf("whole bytes missing body: %q", whole.Bytes)
	}

	part, err := h.mgr.Submit(context.Background(), h.userID, NewFetchPartJob(msgs[0].ID, "2"), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil || part.Err != nil {
		t.Fatalf("part fetch = %v / %v", part.Err, err)
	}

	if !strings.HasPrefix(string(part.Bytes), "%PDF-1.4") {
		t.Errorf("part bytes = %q, want the decoded PDF header", part.Bytes)
	}

	// A tiny cap maps the same fetch to ErrAttachmentTooLarge.
	w := mustWorker(t, h)
	w.cfg.AttachmentMaxBytes = 2
	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")
	over := w.executeJob(context.Background(), NewFetchPartJob(msgs[0].ID, "2"))
	if !errors.Is(over.Err, ErrAttachmentTooLarge) {
		t.Errorf("over-cap error = %v, want ErrAttachmentTooLarge", over.Err)
	}
}

// TestFetchPartJobKeepsFieldsOnRetry proves cloneJob copies MessageID and Part
// so a retried part fetch targets the same message and part (017).
func TestFetchPartJobKeepsFieldsOnRetry(t *testing.T) {
	t.Parallel()

	clone := cloneJob(NewFetchPartJob(99, "1.2"))
	if clone.MessageID != 99 || clone.Part != "1.2" || clone.Kind != JobFetchPart {
		t.Errorf("clone = %+v, want FetchPart(99, 1.2)", clone)
	}
}

// TestActionJobKeepsActionIDOnRetry proves cloneJob copies the API-minted
// action id, so a retry after a stopped worker still registers the same undo
// entry the response already named (velo-e1m).
func TestActionJobKeepsActionIDOnRetry(t *testing.T) {
	t.Parallel()

	clone := cloneJob(NewActionJobWithID(&mailbox.Request{}, "api-id-1"))
	if clone.ActionID != "api-id-1" {
		t.Errorf("clone.ActionID = %q, want api-id-1", clone.ActionID)
	}

	if clone.Kind != JobAction {
		t.Errorf("clone.Kind = %v, want JobAction", clone.Kind)
	}
}
