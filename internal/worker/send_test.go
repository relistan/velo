package worker

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"velo/internal/compose"
	"velo/internal/events"
	"velo/internal/imapc"
	"velo/internal/imapc/imapctest"
	"velo/internal/smtpc/smtpctest"
	"velo/internal/store"
	"velo/internal/testsupport"
)

// The outbox and send executor's unit tests (025, plan §4). They drive the
// injected FakeClock and a FakeSMTP, synchronising on the fake rather than
// sleeping (TESTING §3.1, §5.1). P1 assertions read the fake mail server's
// independent second client, not the cache.

// sendOptions configures a send harness before the worker starts.
type sendOptions struct {
	// seed runs against the fake mail server before the first sync, so a test
	// can put a message the send must flag.
	seed func(h *harness)
	// configure runs after the folders and SMTP are wired but before start.
	configure func(h *harness, smtp *smtpctest.FakeSMTP)
}

// sendHarness builds a started harness with Drafts and Sent folders, their roles,
// a FakeSMTP wired into the config, and saves_sent = always.
func sendHarness(t *testing.T, opts sendOptions) (*harness, *smtpctest.FakeSMTP) {
	t.Helper()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Drafts", "\\Drafts")
	h.mail.SeedFolder("Sent", "\\Sent")
	h.roles.set(h.userID, map[string]string{store.RoleSent: "Sent", store.RoleDrafts: "Drafts"})

	// The harness's IMAP login is also the submission login (SPEC §5.6), so the
	// fake accepts the same credentials the worker will send.
	smtp := smtpctest.NewFakeSMTP().SetCredentials(h.key.Username, "canary-password")
	h.mgr.cfg.SMTPDialer = smtp
	h.mgr.cfg.SMTPSavesSent = SavesSentAlways

	if opts.seed != nil {
		opts.seed(h)
	}

	if opts.configure != nil {
		opts.configure(h, smtp)
	}

	h.start()

	return h, smtp
}

// sendAddr builds a test address from a local part, so no address literal
// appears in the source.
func sendAddr(local string) string { return local + "@" + "example.test" }

// sendDraftMessage builds a compose message from Ann to Bob.
func sendDraftMessage() compose.Message {
	return compose.Message{
		From:    compose.Address{Name: "Ann Lee", Addr: sendAddr("ann")},
		To:      []compose.Address{{Name: "Bob", Addr: sendAddr("bob")}},
		Subject: "Sending soon",
		Body:    compose.Body{HTML: "<p>Hello Bob</p>"},
	}
}

// publishAndWorker builds an unstarted worker view over the harness's cache with
// a recording publisher, so a test can assert the events a send publishes.
func publishAndWorker(t *testing.T, h *harness) (*worker, *fakePublisher) {
	t.Helper()

	w := h.mgr.lookup(h.userID)
	if w == nil {
		t.Fatal("no live worker")
	}

	pub := &fakePublisher{notify: make(chan struct{}, 16)}
	w.cfg.Publisher = pub

	return w, pub
}

// submitSend submits a send job for d through the running worker.
func (h *harness) submitSend(t *testing.T, d *DraftSave, delay time.Duration) SendResult {
	t.Helper()

	res, err := h.mgr.Submit(context.Background(), h.userID, NewSendJob(d, delay), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil {
		t.Fatalf("Submit(send): %v", err)
	}

	if res.Err != nil {
		t.Fatalf("send job: %v", res.Err)
	}

	if res.Send == nil {
		t.Fatal("send job returned no result")
	}

	return *res.Send
}

// undoSend submits an undo-send job and returns its result.
func (h *harness) undoSend(t *testing.T, sendID string) JobResult {
	t.Helper()

	res, err := h.mgr.Submit(context.Background(), h.userID, NewSendUndoJob(sendID), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil {
		t.Fatalf("Submit(undo): %v", err)
	}

	return res
}

// awaitSendState waits until a send event of the given state has been published,
// synchronising on the publisher rather than polling (TESTING §3.2). The watchdog
// is testsupport.Await's, not a hand-rolled timer.
func awaitSendState(t *testing.T, pub *fakePublisher, state string) events.Send {
	t.Helper()

	for {
		if got := sendEventsOfState(pub, state); len(got) > 0 {
			return got[len(got)-1]
		}

		testsupport.Await(t, pub.notify, testsupport.DefaultTimeout)
	}
}

// sendEventsOfState returns the recorded send events of one state.
func sendEventsOfState(pub *fakePublisher, state string) []events.Send {
	var out []events.Send

	for _, ev := range pub.byName(events.NameSend) {
		if s, ok := ev.Data.(events.Send); ok && s.State == state {
			out = append(out, s)
		}
	}

	return out
}

// TestSendNothingBeforeDeadlineAndUndo proves nothing reaches the SMTP server
// before the deadline, and an undo before it sends nothing and reopens the draft
// (SPEC §12.3 steps 2 and 4; TESTING §3.1's worked example).
func TestSendNothingBeforeDeadlineAndUndo(t *testing.T) {
	t.Parallel()

	h, smtp := sendHarness(t, sendOptions{})
	_, pub := publishAndWorker(t, h)

	res := h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, 5*time.Second)
	if res.SendID == "" {
		t.Fatal("send returned no id")
	}

	// One second before the deadline: nothing reached SMTP, and a draft copy is
	// on the server.
	h.advance(4 * time.Second)

	if got := len(smtp.Sent()); got != 0 {
		t.Fatalf("SMTP received %d messages before the deadline, want 0", got)
	}

	if drafts := serverDrafts(t, h); len(drafts) != 1 {
		t.Fatalf("Drafts has %d copies before send, want 1", len(drafts))
	}

	// Undo before the deadline: the send is cancelled and the draft reopened.
	undoRes := h.undoSend(t, res.SendID)
	if undoRes.Err != nil {
		t.Fatalf("undo: %v", undoRes.Err)
	}

	if undoRes.DraftIdentity == nil || undoRes.DraftIdentity.UID == 0 {
		t.Fatalf("undo returned no draft identity: %+v", undoRes.DraftIdentity)
	}

	// Past the (now cancelled) deadline: still nothing sent, no send event.
	h.advance(10 * time.Second)

	if got := len(smtp.Sent()); got != 0 {
		t.Fatalf("SMTP received %d messages after an undo, want 0", got)
	}

	if got := len(sendEventsOfState(pub, "sent")); got != 0 {
		t.Fatalf("published %d sent events after an undo, want 0", got)
	}
}

// TestSendAfterDeadlineFilesSentCopy proves the message is submitted at the
// deadline, the Sent copy carries Bcc and the wire copy does not, and the draft
// is deleted (SPEC §12.3, §12.4).
func TestSendAfterDeadlineFilesSentCopy(t *testing.T) {
	t.Parallel()

	h, smtp := sendHarness(t, sendOptions{})
	_, pub := publishAndWorker(t, h)

	msg := sendDraftMessage()
	msg.Bcc = []compose.Address{{Name: "Hidden", Addr: sendAddr("hidden")}}

	h.submitSend(t, &DraftSave{Key: "k1", Message: msg, Full: true}, 5*time.Second)
	h.advance(6 * time.Second)

	awaitSendState(t, pub, "sent")

	sent := smtp.Sent()
	if len(sent) != 1 {
		t.Fatalf("SMTP received %d messages, want 1", len(sent))
	}

	// The wire body must carry no Bcc header but the envelope must include the
	// Bcc recipient.
	if bytes.Contains(bytes.ToLower(sent[0].Raw), []byte("\r\nbcc:")) {
		t.Fatalf("wire copy carried a Bcc header")
	}

	if len(sent[0].Envelope.To) != 2 || sent[0].Envelope.To[1] != sendAddr("hidden") {
		t.Fatalf("envelope recipients = %v, want bob and hidden", sent[0].Envelope.To)
	}

	if got := len(sendEventsOfState(pub, "sent")); got != 1 {
		t.Fatalf("published %d sent events, want 1", got)
	}

	// The Sent copy carries Bcc and \Seen (SPEC §12.4).
	filed := serverFolderMessages(t, h, "Sent")
	if len(filed) != 1 {
		t.Fatalf("Sent has %d messages, want 1", len(filed))
	}

	if !bytes.Contains(bytes.ToLower(filed[0].body), []byte("\r\nbcc:")) {
		t.Fatalf("Sent copy dropped the Bcc header")
	}

	if !hasFlag(filed[0].flags, imapc.FlagSeen) {
		t.Fatalf("Sent copy not marked \\Seen: %v", filed[0].flags)
	}

	// The draft is deleted after a successful send (SPEC §12.4).
	if drafts := serverDrafts(t, h); len(drafts) != 0 {
		t.Fatalf("Drafts still has %d copies after send, want 0", len(drafts))
	}
}

// TestSendSubmitsWhileSyncIsMidPass proves a send whose Undo Send window ends
// during a long sync pass is submitted at once, not when the pass finishes: the
// SMTP exchange needs no IMAP connection, so a pass holding the loop must not
// delay it (SPEC §12.3). The pass is held inside a header FETCH; the clock moves
// past the deadline; the message reaches the SMTP server while the pass is still
// held, and is filed once the pass resumes.
func TestSendSubmitsWhileSyncIsMidPass(t *testing.T) {
	t.Parallel()

	var (
		holdNext    atomic.Bool
		atFetch     = make(chan struct{})
		release     = make(chan struct{})
		dataStarted = make(chan struct{})
		once        sync.Once
	)

	h, smtp := sendHarness(t, sendOptions{
		configure: func(h *harness, smtp *smtpctest.FakeSMTP) {
			smtp.SetDataStarted(func() { close(dataStarted) })

			hold := func(ctx context.Context) {
				if !holdNext.CompareAndSwap(true, false) {
					return
				}

				close(atFetch)

				select {
				case <-release:
				case <-ctx.Done():
				}
			}

			h.mgr.cfg.Opener = &syncHookOpener{inner: h.mail, onHeaderFetch: hold}
		},
	})
	// Registered after the harness's own cleanup, so it runs first: the shutdown
	// flush must not find the hook held while Manager.Close joins the worker.
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	_, pub := publishAndWorker(t, h)
	h.nextSync()

	h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, 5*time.Second)

	// The send job asks for a pass of its own; let it finish before arming.
	h.nextSync()

	// New mail starts a pass that parks inside its header FETCH. The hook is
	// armed first: the Append alone wakes the loop through IDLE.
	holdNext.Store(true)
	h.mail.Append("INBOX", rawMessage("<new@test>", "New mail", "", ""))
	h.mgr.Trigger(h.userID)

	testsupport.Await(t, atFetch, testsupport.DefaultTimeout)

	// The loop is inside the pass, so advance the clock without settling on it.
	h.clock.Advance(6 * time.Second)

	// DATA begins while the FETCH is still held: nothing has released the pass.
	testsupport.Await(t, dataStarted, testsupport.DefaultTimeout)

	once.Do(func() { close(release) })

	awaitSendState(t, pub, "sent")

	if got := len(smtp.Sent()); got != 1 {
		t.Fatalf("SMTP received %d messages, want 1", got)
	}

	if drafts := serverDrafts(t, h); len(drafts) != 0 {
		t.Fatalf("Drafts has %d copies after the send was filed, want 0", len(drafts))
	}
}

// TestSendIsFiledAtTheSyncCheckpoint proves a send submitted during a pass is
// filed (Sent copy, draft delete, `sent` event) at the pass's next IMAP command
// boundary, not after the whole pass: the checkpoint drains finished sends as it
// drains queued jobs. The pass is held at its first FETCH, the send submitted,
// and the pass stepped on to its expunge SEARCH, a command only the sync pass
// issues; the `sent` event must already be out when it gets there.
func TestSendIsFiledAtTheSyncCheckpoint(t *testing.T) {
	t.Parallel()

	var (
		holdNext    atomic.Bool
		fetches     atomic.Int32
		searches    atomic.Int32
		atFetch     = make(chan struct{})
		step        = make(chan struct{})
		atSearch    = make(chan struct{})
		release     = make(chan struct{})
		dataStarted = make(chan struct{})
		stepOn      = sync.OnceFunc(func() { close(step) })
		free        = sync.OnceFunc(func() { close(release) })
	)

	h, _ := sendHarness(t, sendOptions{
		// With a cached message, a pass that finds INBOX changed resyncs it first:
		// a flag FETCH, then the expunge SEARCH.
		seed: func(h *harness) {
			h.mail.Append("INBOX", rawMessage("<old@test>", "Old mail", "", ""))
		},
		configure: func(h *harness, smtp *smtpctest.FakeSMTP) {
			smtp.SetDataStarted(func() { close(dataStarted) })

			fetchHook := func(ctx context.Context) {
				if !holdNext.Load() || fetches.Add(1) != 1 {
					return
				}

				close(atFetch)

				select {
				case <-step:
				case <-ctx.Done():
				}
			}

			searchHook := func(ctx context.Context) {
				if !holdNext.Load() || searches.Add(1) != 1 {
					return
				}

				close(atSearch)

				select {
				case <-release:
				case <-ctx.Done():
				}
			}

			h.mgr.cfg.Opener = &searchHookOpener{
				inner:    &syncHookOpener{inner: h.mail, onHeaderFetch: fetchHook},
				onSearch: searchHook,
			}
		},
	})
	// Registered after the harness's own cleanup, so it runs first: a failed wait
	// must not leave a hook held while Manager.Close joins the worker.
	t.Cleanup(func() {
		stepOn()
		free()
	})
	w, pub := publishAndWorker(t, h)
	h.nextSync()

	h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, 5*time.Second)

	// The send job asks for a pass of its own; let it finish before arming.
	h.nextSync()

	holdNext.Store(true)
	// A pass skips a folder whose STATUS has not moved, so INBOX needs new mail.
	h.mail.Append("INBOX", rawMessage("<new@test>", "New mail", "", ""))
	h.mgr.Trigger(h.userID)

	testsupport.Await(t, atFetch, testsupport.DefaultTimeout)
	h.clock.Advance(6 * time.Second)
	testsupport.Await(t, dataStarted, testsupport.DefaultTimeout)

	// The sender goroutine rings sendNotify once it has queued its outcome; the
	// loop is inside the pass, so the ring stays buffered until the test takes it.
	testsupport.Await(t, w.sendNotify, testsupport.DefaultTimeout)

	if got := len(sendEventsOfState(pub, "sent")); got != 0 {
		t.Fatalf("published %d sent events before the checkpoint, want 0", got)
	}

	stepOn()

	// Held at the SEARCH: the pass has not finished, yet the checkpoint before
	// that command has already filed the send.
	testsupport.Await(t, atSearch, testsupport.DefaultTimeout)

	if got := len(sendEventsOfState(pub, "sent")); got != 1 {
		t.Fatalf("published %d sent events at the SEARCH, want 1 (filed at the checkpoint)", got)
	}

	free()
}

// searchHookOpener wraps an opener so a test can observe and hold the sync pass's
// expunge SEARCH, which no foreground path issues.
type searchHookOpener struct {
	inner    imapc.Opener
	onSearch func(context.Context)
}

func (o *searchHookOpener) Open(ctx context.Context, cfg imapc.Config) (imapc.Session, error) {
	sess, err := o.inner.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}

	return &searchHookSession{Session: sess, onSearch: o.onSearch}, nil
}

// searchHookSession calls onSearch before every SEARCH.
type searchHookSession struct {
	imapc.Session
	onSearch func(context.Context)
}

func (s *searchHookSession) Search(ctx context.Context, criteria *imapc.SearchCriteria) (imapc.UIDSet, error) {
	s.onSearch(ctx)

	return s.Session.Search(ctx, criteria)
}

// TestSendAnswersOriginal proves a reply flags the original \Answered (SPEC
// §12.4).
func TestSendAnswersOriginal(t *testing.T) {
	t.Parallel()

	h, _ := sendHarness(t, sendOptions{seed: func(h *harness) {
		h.mail.Append("INBOX", rawMessage("<orig@test>", "Original", "", ""))
	}})

	msg := sendDraftMessage()
	msg.InReplyTo = "orig@test"

	_, pub := publishAndWorker(t, h)
	h.submitSend(t, &DraftSave{Key: "k1", Message: msg, Full: true}, time.Second)
	h.advance(2 * time.Second)
	awaitSendState(t, pub, "sent")

	if !originalFlagged(t, h, "INBOX", "<orig@test>", imapc.FlagAnswered) {
		t.Fatal("original was not flagged \\Answered")
	}
}

// TestSendForwardedOnlyWherePermitted proves a forward sets $Forwarded on the
// original where the folder permits keywords (SPEC §12.4, plan-review note 1).
func TestSendForwardedOnlyWherePermitted(t *testing.T) {
	t.Parallel()

	h, _ := sendHarness(t, sendOptions{seed: func(h *harness) {
		h.mail.Append("INBOX", rawMessage("<fwd@test>", "Forward me", "", ""))
	}})

	msg := sendDraftMessage()
	msg.ForwardedFrom = "fwd@test"

	_, pub := publishAndWorker(t, h)
	h.submitSend(t, &DraftSave{Key: "k1", Message: msg, Full: true}, time.Second)
	h.advance(2 * time.Second)
	awaitSendState(t, pub, "sent")

	if !originalFlagged(t, h, "INBOX", "<fwd@test>", imapc.Flag("$Forwarded")) {
		t.Fatal("original was not flagged $Forwarded")
	}
}

// TestSendForwardedSkipsKeywordlessFolder proves a folder that forbids keywords
// never receives $Forwarded (SPEC §8.4, §12.4).
func TestSendForwardedSkipsKeywordlessFolder(t *testing.T) {
	t.Parallel()

	h, _ := sendHarness(t, sendOptions{
		seed: func(h *harness) {
			h.mail.Append("INBOX", rawMessage("<fwd@test>", "Forward me", "", ""))
		},
		configure: func(h *harness, _ *smtpctest.FakeSMTP) {
			h.mail.RefuseKeywords(true)
		},
	})

	msg := sendDraftMessage()
	msg.ForwardedFrom = "fwd@test"

	_, pub := publishAndWorker(t, h)
	h.submitSend(t, &DraftSave{Key: "k1", Message: msg, Full: true}, time.Second)
	h.advance(2 * time.Second)
	awaitSendState(t, pub, "sent")

	if originalFlagged(t, h, "INBOX", "<fwd@test>", imapc.Flag("$Forwarded")) {
		t.Fatal("$Forwarded was set in a folder that forbids keywords")
	}
}

// TestSendSavesSentAuto proves saves_sent = "auto" files on a non-Gmail server but
// not on a Gmail (X-GM-EXT-1) one (SPEC §12.4, plan-review note 2).
func TestSendSavesSentAuto(t *testing.T) {
	t.Parallel()

	t.Run("files a non-Gmail server", func(t *testing.T) {
		t.Parallel()

		h, _ := sendHarness(t, sendOptions{configure: func(h *harness, _ *smtpctest.FakeSMTP) {
			h.mgr.cfg.SMTPSavesSent = SavesSentAuto
		}})

		_, pub := publishAndWorker(t, h)
		h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Second)
		h.advance(2 * time.Second)
		awaitSendState(t, pub, "sent")

		if filed := serverFolderMessages(t, h, "Sent"); len(filed) != 1 {
			t.Fatalf("Sent has %d messages on a non-Gmail server, want 1", len(filed))
		}
	})

	t.Run("skips a Gmail server", func(t *testing.T) {
		t.Parallel()

		h, _ := sendHarness(t, sendOptions{configure: func(h *harness, _ *smtpctest.FakeSMTP) {
			h.mgr.cfg.SMTPSavesSent = SavesSentAuto

			caps := imapctest.FullCapabilities()
			caps.Raw = append(caps.Raw, "X-GM-EXT-1")
			h.mail.SetCapabilities(caps)
			h.capsOverride = caps
		}})

		_, pub := publishAndWorker(t, h)
		h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Second)
		h.advance(2 * time.Second)
		awaitSendState(t, pub, "sent")

		if filed := serverFolderMessages(t, h, "Sent"); len(filed) != 0 {
			t.Fatalf("Sent has %d messages on a Gmail server, want 0 (it files its own)", len(filed))
		}
	})
}

// TestSendSavesSentNever proves saves_sent = "false" never files a Sent copy but
// still counts the recipients (SPEC §12.4).
func TestSendSavesSentNever(t *testing.T) {
	t.Parallel()

	h, _ := sendHarness(t, sendOptions{configure: func(h *harness, _ *smtpctest.FakeSMTP) {
		h.mgr.cfg.SMTPSavesSent = SavesSentNever
	}})

	_, pub := publishAndWorker(t, h)
	h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Second)
	h.advance(2 * time.Second)
	awaitSendState(t, pub, "sent")

	if filed := serverFolderMessages(t, h, "Sent"); len(filed) != 0 {
		t.Fatalf("Sent has %d messages with saves_sent=false, want 0", len(filed))
	}

	// The recipient is counted as a sent contact even without a filed copy.
	if sent, _ := h.cacheAddress(sendAddr("bob")); sent != 1 {
		t.Fatalf("bob sent_count = %d, want 1", sent)
	}
}

// TestSendRefusedKeepsDraft proves an SMTP refusal publishes send{failed}, keeps
// the draft and sends nothing (SPEC §12.3, §18).
func TestSendRefusedKeepsDraft(t *testing.T) {
	t.Parallel()

	h, smtp := sendHarness(t, sendOptions{})
	_, pub := publishAndWorker(t, h)

	smtp.RefuseRecipient(sendAddr("bob"))

	h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Second)
	h.advance(2 * time.Second)

	if sent := len(smtp.Sent()); sent != 0 {
		t.Fatalf("SMTP accepted %d messages, want 0", sent)
	}

	failed := awaitSendState(t, pub, "failed")
	if failed.Message == "" {
		t.Fatal("send{failed} carried no message")
	}

	if failed.Code != events.SendFailureRecipient {
		t.Errorf("send{failed} code = %q, want %q", failed.Code, events.SendFailureRecipient)
	}

	// The draft is still on the server (SPEC §12.3: "the draft stays in Drafts").
	if drafts := serverDrafts(t, h); len(drafts) != 1 {
		t.Fatalf("Drafts has %d copies after a refusal, want 1", len(drafts))
	}
}

// TestSendRefusedCarriesDraftIdentity proves a refused send's `send{failed}`
// event carries the draft copy's live identity, so the SPA reopens the draft on
// that copy and supersedes it instead of claiming a stale pre-send identity and
// appending a duplicate (027 B3, SPEC §12.1).
func TestSendRefusedCarriesDraftIdentity(t *testing.T) {
	t.Parallel()

	h, smtp := sendHarness(t, sendOptions{})
	_, pub := publishAndWorker(t, h)

	smtp.RefuseRecipient(sendAddr("bob"))

	h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Second)
	h.advance(2 * time.Second)

	failed := awaitSendState(t, pub, "failed")
	if failed.Draft == nil {
		t.Fatal("send{failed} carried no draft identity")
	}

	// The carried UID is the copy actually on the server, and its Message-ID is
	// the one that copy bears, so the next save's verified delete matches it.
	drafts := serverDrafts(t, h)
	raw, ok := drafts[failed.Draft.UID]
	if !ok {
		t.Fatalf("send{failed} draft UID %d is not a copy on the server (%v)", failed.Draft.UID, keysOf(drafts))
	}

	if failed.Draft.MessageID == "" {
		t.Error("send{failed} draft identity carried an empty Message-ID")
	}

	if !strings.Contains(string(raw), "<"+failed.Draft.MessageID+">") {
		t.Errorf("server draft %d does not bear Message-ID %q", failed.Draft.UID, failed.Draft.MessageID)
	}

	if failed.Draft.UIDValidity == 0 {
		t.Error("send{failed} draft identity carried no UIDVALIDITY")
	}
}

// TestSendAuthRefusalDoesNotSignOut proves an SMTP auth refusal blocks sending
// but never ends the user's sessions (SPEC §5.6, §18).
func TestSendAuthRefusalDoesNotSignOut(t *testing.T) {
	t.Parallel()

	h, smtp := sendHarness(t, sendOptions{})
	_, pub := publishAndWorker(t, h)

	smtp.SetRefuseAuth(true)

	h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Second)
	h.advance(2 * time.Second)

	awaitSendState(t, pub, "failed")

	if ends := h.authFailures(); len(ends) != 0 {
		t.Fatalf("SMTP auth refusal ended sessions %v, want none", ends)
	}

	failed := awaitSendState(t, pub, "failed")
	if failed.Code != events.SendFailureAuth {
		t.Errorf("auth refusal code = %q, want %q", failed.Code, events.SendFailureAuth)
	}

	if drafts := serverDrafts(t, h); len(drafts) != 1 {
		t.Fatalf("Drafts has %d copies, want 1 (kept on auth refusal)", len(drafts))
	}
}

// TestSendTooLargeCode proves a SIZE refusal publishes the closed too_large code
// and keeps the draft (027, SPEC §12.3, §18).
func TestSendTooLargeCode(t *testing.T) {
	t.Parallel()

	h, _ := sendHarness(t, sendOptions{configure: func(_ *harness, smtp *smtpctest.FakeSMTP) {
		// One byte is smaller than any message, so every submission overflows.
		smtp.SetMaxSize(1)
	}})
	_, pub := publishAndWorker(t, h)

	h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Second)
	h.advance(2 * time.Second)

	failed := awaitSendState(t, pub, "failed")
	if failed.Code != events.SendFailureTooLarge {
		t.Errorf("SIZE refusal code = %q, want %q", failed.Code, events.SendFailureTooLarge)
	}

	if drafts := serverDrafts(t, h); len(drafts) != 1 {
		t.Fatalf("Drafts has %d copies after a SIZE refusal, want 1", len(drafts))
	}
}

// TestSendNoRecipientsRefused proves a send with no recipients is a clean
// malformed request, not an SMTP round trip (plan-review note 9).
func TestSendNoRecipientsRefused(t *testing.T) {
	t.Parallel()

	h, smtp := sendHarness(t, sendOptions{})

	msg := sendDraftMessage()
	msg.To = nil

	res, err := h.mgr.Submit(context.Background(), h.userID,
		NewSendJob(&DraftSave{Key: "k1", Message: msg, Full: true}, time.Second),
		func(ctx context.Context) error { return h.mgr.Ensure(ctx, h.params()) })
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	if !errors.Is(res.Err, ErrSendNoRecipients) {
		t.Fatalf("send with no recipients = %v, want ErrSendNoRecipients", res.Err)
	}

	if smtp.Opens() != 0 {
		t.Fatalf("opened %d SMTP connections for a no-recipient send, want 0", smtp.Opens())
	}
}

// TestUndoAfterDeadlineIsNotFound proves an undo of an already-submitted or
// unknown send is ErrSendNotFound (SPEC §12.3).
func TestUndoAfterDeadlineIsNotFound(t *testing.T) {
	t.Parallel()

	h, _ := sendHarness(t, sendOptions{})

	res := h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Second)
	h.advance(2 * time.Second)

	if got := h.undoSend(t, res.SendID); !errors.Is(got.Err, ErrSendNotFound) {
		t.Fatalf("undo after deadline = %v, want ErrSendNotFound", got.Err)
	}

	if got := h.undoSend(t, "nope"); !errors.Is(got.Err, ErrSendNotFound) {
		t.Fatalf("undo of an unknown id = %v, want ErrSendNotFound", got.Err)
	}
}

// TestEnsureAdoptsSeparateSMTPPassword proves a live worker picks up a separate
// sending password a later Ensure carries, so a send authenticates with it rather
// than the IMAP password (SPEC §5.6, review B1: the manager used to return early
// and never refresh a running worker's credentials).
func TestEnsureAdoptsSeparateSMTPPassword(t *testing.T) {
	t.Parallel()

	h, smtp := sendHarness(t, sendOptions{configure: func(h *harness, _ *smtpctest.FakeSMTP) {
		h.mgr.cfg.SMTPAuth = true
	}})

	// The fake accepts only the separate sending password, so a fallback to the
	// IMAP password would be refused at AUTH and nothing would be sent.
	smtp.SetCredentials(h.key.Username, "separate-sending-canary")

	// A second start with the separate password reaches the already-running worker.
	p := h.params()
	separate := "separate-sending-canary"
	p.SMTPPassword = func() (string, error) { return separate, nil }
	p.SMTPPasswordSet = true

	if err := h.mgr.Ensure(context.Background(), p); err != nil {
		t.Fatalf("Ensure (separate password): %v", err)
	}

	_, pub := publishAndWorker(t, h)
	h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Second)
	h.advance(2 * time.Second)

	awaitSendState(t, pub, "sent")

	if sent := len(smtp.Sent()); sent != 1 {
		t.Fatalf("SMTP accepted %d messages, want 1 (the separate sending password was not adopted)", sent)
	}
}

// TestEnsureWithoutPasswordDoesNotClearRecipient proves a plain Ensure leaves an
// already-adopted separate password in place: an omitted field must not silently
// drop it (only DELETE /api/smtp_credentials clears it, SPEC §5.6).
func TestEnsureWithoutPasswordDoesNotClear(t *testing.T) {
	t.Parallel()

	h, smtp := sendHarness(t, sendOptions{configure: func(h *harness, _ *smtpctest.FakeSMTP) {
		h.mgr.cfg.SMTPAuth = true
	}})

	smtp.SetCredentials(h.key.Username, "separate-sending-canary")

	separate := "separate-sending-canary"
	p := h.params()
	p.SMTPPassword = func() (string, error) { return separate, nil }
	p.SMTPPasswordSet = true

	if err := h.mgr.Ensure(context.Background(), p); err != nil {
		t.Fatalf("Ensure (separate password): %v", err)
	}

	// A later Ensure carrying no password must leave the adopted one in place.
	if err := h.mgr.Ensure(context.Background(), h.params()); err != nil {
		t.Fatalf("Ensure (no password): %v", err)
	}

	_, pub := publishAndWorker(t, h)
	h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Second)
	h.advance(2 * time.Second)

	awaitSendState(t, pub, "sent")

	if sent := len(smtp.Sent()); sent != 1 {
		t.Fatalf("SMTP accepted %d messages, want 1 (the adopted password was cleared)", sent)
	}
}

// TestSendUsesSeparateSMTPUsername proves a split account authenticates SMTP
// with the separate login, whether it comes with its own password or alone (the
// IMAP password then still applies), and that a live SetSMTPCredentials takes
// effect without a restart (SPEC §5.6). The fake accepts only the relay login, so
// a fallback to the IMAP username is refused at AUTH and nothing is sent.
func TestSendUsesSeparateSMTPUsername(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		relayPwd string
		apply    func(h *harness, p *StartParams)
	}{
		{
			name:     "start params with separate password",
			relayPwd: "relay-pass",
			apply: func(_ *harness, p *StartParams) {
				p.SMTPUsername = "relay-user"
				p.SMTPPassword = func() (string, error) { return "relay-pass", nil }
				p.SMTPPasswordSet = true
			},
		},
		{
			name:     "start params username only keeps IMAP password",
			relayPwd: "canary-password",
			apply: func(_ *harness, p *StartParams) {
				p.SMTPUsername = "relay-user"
			},
		},
		{
			name:     "live update",
			relayPwd: "relay-pass",
			apply: func(h *harness, _ *StartParams) {
				h.mgr.SetSMTPCredentials(h.userID, "relay-user", "relay-pass", true)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h, smtp := sendHarness(t, sendOptions{configure: func(h *harness, _ *smtpctest.FakeSMTP) {
				h.mgr.cfg.SMTPAuth = true
			}})

			smtp.SetCredentials("relay-user", tt.relayPwd)

			p := h.params()
			tt.apply(h, &p)

			if err := h.mgr.Ensure(context.Background(), p); err != nil {
				t.Fatalf("Ensure: %v", err)
			}

			// Applied again now the worker is live, which is what the live-update
			// case needs; the start-params cases already took effect via Ensure.
			tt.apply(h, &p)

			_, pub := publishAndWorker(t, h)
			h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Second)
			h.advance(2 * time.Second)

			awaitSendState(t, pub, "sent")

			if sent := len(smtp.Sent()); sent != 1 {
				t.Fatalf("SMTP accepted %d messages, want 1 (the separate login was not used)", sent)
			}
		})
	}
}

// TestSendWithoutSeparateUsernameUsesIMAPUsername proves the default: with no
// separate login the IMAP username authenticates SMTP (SPEC §5.6).
func TestSendWithoutSeparateUsernameUsesIMAPUsername(t *testing.T) {
	t.Parallel()

	h, smtp := sendHarness(t, sendOptions{configure: func(h *harness, _ *smtpctest.FakeSMTP) {
		h.mgr.cfg.SMTPAuth = true
	}})

	_, pub := publishAndWorker(t, h)
	h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Second)
	h.advance(2 * time.Second)

	awaitSendState(t, pub, "sent")

	if sent := len(smtp.Sent()); sent != 1 {
		t.Fatalf("SMTP accepted %d messages, want 1 (IMAP username default)", sent)
	}
}

// TestFlushStopsAtBudget proves a shutdown flush against a blocked submission
// endpoint returns within its budget instead of hanging, so Close/exit stays
// inside the §17 window (review B2). The fake holds DATA until the submit's
// context ends; the flush's own deadline bounds it.
func TestFlushStopsAtBudget(t *testing.T) {
	t.Parallel()

	// dataStarted fires as DATA begins, i.e. after the flush has armed its
	// deadline and handed the send to the (blocked) fake. Waiting on it removes
	// any race between arming the timer and advancing the fake clock.
	dataStarted := make(chan struct{}, 1)

	h, smtp := sendHarness(t, sendOptions{configure: func(_ *harness, smtp *smtpctest.FakeSMTP) {
		smtp.BlockData().SetDataStarted(func() {
			select {
			case dataStarted <- struct{}{}:
			default:
			}
		})
	}})

	h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Hour)

	done := make(chan struct{})

	go func() {
		h.mgr.FlushSends(context.Background())
		close(done)
	}()

	// Wait until the flush is inside the blocked submit, then spend the budget.
	testsupport.Await(t, dataStarted, testsupport.DefaultTimeout)
	h.clock.Advance(shutdownFlushTimeout + time.Second)

	testsupport.Await(t, done, testsupport.DefaultTimeout)

	// Nothing was delivered: the blocked send failed (kept draft) rather than
	// hanging the shutdown.
	if sent := len(smtp.Sent()); sent != 0 {
		t.Fatalf("SMTP accepted %d messages, want 0 (the send was aborted at the budget)", sent)
	}
}

// TestShutdownFlushDelivers proves a shutdown flush submits a pending send now
// (SPEC §12.3, §17).
func TestShutdownFlushDelivers(t *testing.T) {
	t.Parallel()

	h, smtp := sendHarness(t, sendOptions{})

	// Arm a long deadline, then flush as a shutdown would.
	h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Hour)

	if len(smtp.Sent()) != 0 {
		t.Fatal("a message was sent before the flush")
	}

	done := make(chan struct{})

	go func() {
		h.mgr.FlushSends(context.Background())
		close(done)
	}()

	testsupport.Await(t, done, testsupport.DefaultTimeout)

	if sent := len(smtp.Sent()); sent != 1 {
		t.Fatalf("SMTP received %d messages after flush, want 1", sent)
	}

	// The flush files the Sent copy on the loop before acknowledging.
	if filed := serverFolderMessages(t, h, "Sent"); len(filed) != 1 {
		t.Fatalf("Sent has %d messages after a flushed send, want 1", len(filed))
	}
}

// TestFlagPresentReadsTheRightColumn proves the already-set check reads the
// keyword column for a keyword and the system-flag column for a system flag, so a
// forward's $Forwarded is not wrongly reported missing and a reply's \Answered is
// not wrongly reported present (SPEC §8.4, review note 2).
func TestFlagPresentReadsTheRightColumn(t *testing.T) {
	t.Parallel()

	msg := store.CachedMessage{
		Flags:    []string{"\\Seen", "\\Answered"},
		Keywords: []string{"$Forwarded", "$Junk"},
	}

	cases := map[string]bool{
		"\\Answered": true,
		"\\Seen":     true,
		"\\Flagged":  false,
		"$Forwarded": true,
		"$Junk":      true,
		"$NotThere":  false,
	}

	for flag, want := range cases {
		if got := flagPresent(msg, flag); got != want {
			t.Errorf("flagPresent(%q) = %v, want %v", flag, got, want)
		}
	}

	// A keyword that happens to share a name with a system flag is not confused:
	// the leading backslash decides the column.
	if flagPresent(store.CachedMessage{Flags: []string{"$Forwarded"}}, "$Forwarded") {
		t.Error("flagPresent read $Forwarded out of the system-flag column")
	}
}

// --- helpers ---

// serverFolderMessage is one message read back from a folder by a second client.
type serverFolderMessage struct {
	uid   uint32
	body  []byte
	flags []imapc.Flag
}

// serverFolderMessages reads every message in a folder from an independent
// second client (P1).
func serverFolderMessages(t *testing.T, h *harness, folder string) []serverFolderMessage {
	t.Helper()

	sess, err := h.mail.SecondClient()
	if err != nil {
		t.Fatalf("SecondClient: %v", err)
	}

	defer func() { _ = sess.Close() }()

	if _, err := sess.Select(context.Background(), folder, nil); err != nil {
		t.Fatalf("Select %s: %v", folder, err)
	}

	found, err := sess.Search(context.Background(), &imapc.SearchCriteria{})
	if err != nil {
		t.Fatalf("Search %s: %v", folder, err)
	}

	uids, _ := found.Nums()

	out := make([]serverFolderMessage, 0, len(uids))

	for _, uid := range uids {
		msgs, ferr := sess.Fetch(context.Background(), imapc.UIDs(uid), &imapc.FetchOptions{Body: true, Flags: true})
		if ferr != nil {
			t.Fatalf("Fetch %d: %v", uid, ferr)
		}

		if len(msgs) == 1 {
			out = append(out, serverFolderMessage{uid: uint32(uid), body: msgs[0].BodyBytes, flags: msgs[0].Flags})
		}
	}

	return out
}

// originalFlagged reports whether the message with messageID in folder carries
// flag, read back from the second client.
func originalFlagged(t *testing.T, h *harness, folder, messageID string, flag imapc.Flag) bool {
	t.Helper()

	for _, m := range serverFolderMessages(t, h, folder) {
		if !bytes.Contains(m.body, []byte(messageID)) {
			continue
		}

		return hasFlag(m.flags, flag)
	}

	t.Fatalf("message %s not found in %s", messageID, folder)

	return false
}

// imapctestReexport keeps the imapctest import used in this file's capability
// manipulation readable.
var _ = imapctest.FullCapabilities
