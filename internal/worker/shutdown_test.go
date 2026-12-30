package worker

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"velo/internal/events"
	"velo/internal/imapc"
	"velo/internal/mailbox"
	"velo/internal/testsupport"
)

// waitingContext reports when its holder first starts waiting on it, so a test
// knows a request has reached the worker without sleeping.
type waitingContext struct {
	context.Context
	once    sync.Once
	waiting chan struct{}
}

func newWaitingContext() *waitingContext {
	return &waitingContext{Context: context.Background(), waiting: make(chan struct{})}
}

func (c *waitingContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })

	return c.Context.Done()
}

// gate holds one step of a worker until opened.
type gate struct {
	once    sync.Once
	entered chan struct{}
	release chan struct{}
	open    func()
}

// newGate builds a gate that opens at cleanup at the latest, so a failing test
// does not leave Manager.Close waiting on a held worker. Call it after the
// harness, whose cleanup then runs later.
func newGate(t *testing.T) *gate {
	t.Helper()

	g := &gate{entered: make(chan struct{}), release: make(chan struct{})}
	g.open = sync.OnceFunc(func() { close(g.release) })
	t.Cleanup(g.open)

	return g
}

func (g *gate) hold() {
	g.once.Do(func() { close(g.entered) })
	<-g.release
}

// gatedOpener holds a session's open or close at a gate.
type gatedOpener struct {
	imapc.Opener
	open  *gate
	close *gate
}

func (o *gatedOpener) Open(ctx context.Context, cfg imapc.Config) (imapc.Session, error) {
	if o.open != nil {
		o.open.hold()
	}

	sess, err := o.Opener.Open(ctx, cfg)
	if err != nil || o.close == nil {
		return sess, err
	}

	return &closeGatedSession{Session: sess, close: o.close}, nil
}

type closeGatedSession struct {
	imapc.Session
	close *gate
}

func (s *closeGatedSession) Close() error {
	s.close.hold()

	return s.Session.Close()
}

type submitted struct {
	res JobResult
	err error
}

// submitWaiting submits j in the background and returns once the caller is
// waiting on the worker.
func submitWaiting(t *testing.T, h *harness, j *Job) <-chan submitted {
	t.Helper()

	ctx := newWaitingContext()
	done := make(chan submitted, 1)

	go func() {
		res, err := h.mgr.Submit(ctx, h.userID, j, h.ensure)
		done <- submitted{res, err}
	}()

	testsupport.Await(t, ctx.waiting, testsupport.DefaultTimeout)

	return done
}

func (h *harness) ensure(ctx context.Context) error { return h.mgr.Ensure(ctx, h.params()) }

// commandsStarting counts the commands the server received with prefix.
func (h *harness) commandsStarting(prefix string) int {
	n := 0

	for _, c := range h.mail.Commands() {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}

	return n
}

// holdShutdownFlush idle-stops a worker with a send pending and holds its flush
// inside the submission. The returned func lets the worker finish stopping.
func holdShutdownFlush(t *testing.T) (*harness, *worker, func()) {
	t.Helper()

	h, smtp := sendHarness(t, sendOptions{})
	t.Cleanup(smtp.ReleaseData)

	data := make(chan struct{})
	smtp.BlockData().SetDataStarted(sync.OnceFunc(func() { close(data) }))
	h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Hour)
	h.settle()

	w := h.mgr.lookup(h.userID)
	h.clock.Advance(defaultIdleStop)
	testsupport.Await(t, data, testsupport.DefaultTimeout)

	return h, w, smtp.ReleaseData
}

// TestSubmitDuringShutdownFlushIsAnswered proves a request that arrives while a
// worker is flushing on its way out is run once, by its replacement.
func TestSubmitDuringShutdownFlushIsAnswered(t *testing.T) {
	t.Parallel()

	h, _, release := holdShutdownFlush(t)
	done := submitWaiting(t, h, createJob("During"))

	release()

	got := testsupport.Await(t, done, testsupport.DefaultTimeout)
	if got.err != nil || got.res.Err != nil {
		t.Fatalf("Submit: %v / %v", got.err, got.res.Err)
	}

	if n := h.commandsStarting("CREATE During"); n != 1 {
		t.Errorf("job reached the server %d times, want 1", n)
	}
}

// TestEnqueueDuringShutdownFlushKeepsItsPromise proves Enqueue never accepts a
// job that will not run.
func TestEnqueueDuringShutdownFlushKeepsItsPromise(t *testing.T) {
	t.Parallel()

	h, w, release := holdShutdownFlush(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := h.mgr.Enqueue(ctx, h.userID, createJob("During"), h.ensure)

	release()
	h.awaitDone(w)

	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}

	if n := h.commandsStarting("CREATE During"); n != 0 {
		t.Errorf("job reached the server %d times after being refused", n)
	}
}

// wedge leaves the loop stuck inside a CREATE that only the worker's
// cancellation ends. The harness must already be started over held.
func wedge(t *testing.T, h *harness, held *heldCreateOpener) {
	t.Helper()

	if err := h.mgr.Enqueue(t.Context(), h.userID, createJob(held.name), nil); err != nil {
		t.Fatalf("Enqueue slow job: %v", err)
	}

	testsupport.Await(t, held.entered, testsupport.DefaultTimeout)
}

func holdCreate(h *harness) *heldCreateOpener {
	held := &heldCreateOpener{
		inner:   h.mail,
		name:    "Slow",
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	h.mgr.cfg.Opener = held

	return held
}

// TestCloseRunsQueuedJobs proves a job accepted before Close still runs.
func TestCloseRunsQueuedJobs(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	held := holdCreate(h)
	h.start()
	wedge(t, h, held)

	if err := h.mgr.Enqueue(t.Context(), h.userID, createJob("Queued"), nil); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	if err := h.mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if n := h.commandsStarting("CREATE Queued"); n != 1 {
		t.Errorf("queued job reached the server %d times, want 1", n)
	}
}

// TestCloseDeliversQueuedSend proves a send still queued at shutdown is armed
// and then submitted (SPEC §12.3).
func TestCloseDeliversQueuedSend(t *testing.T) {
	t.Parallel()

	var held *heldCreateOpener

	h, smtp := sendHarness(t, sendOptions{seed: func(h *harness) { held = holdCreate(h) }})
	wedge(t, h, held)

	done := submitWaiting(t, h, NewSendJob(&DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Hour))

	if err := h.mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	got := testsupport.Await(t, done, testsupport.DefaultTimeout)
	if got.err != nil || got.res.Err != nil {
		t.Fatalf("Submit: %v / %v", got.err, got.res.Err)
	}

	if n := len(smtp.Sent()); n != 1 {
		t.Errorf("SMTP received %d messages, want 1", n)
	}
}

// failedActions lists the action_failed events published.
func failedActions(pub *fakePublisher) []events.ActionFailed {
	var out []events.ActionFailed

	for _, ev := range pub.byName(events.NameActionFailed) {
		if failed, ok := ev.Data.(events.ActionFailed); ok {
			out = append(out, failed)
		}
	}

	return out
}

func enqueueDeletes(t *testing.T, h *harness) {
	t.Helper()

	for _, j := range []*Job{
		NewActionJobWithID(&mailbox.Request{Action: mailbox.ActionEmptyTrash}, "queued-delete"),
		NewDraftDiscardJob(DraftIdentity{UID: 1}),
	} {
		if err := h.mgr.Enqueue(t.Context(), h.userID, j, nil); err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
	}
}

func assertDeletesReported(t *testing.T, pub *fakePublisher) {
	t.Helper()

	want := []events.ActionFailed{
		{ActionID: "queued-delete", Message: actionFailedMessage},
		{Message: draftDiscardFailedMessage},
	}

	if got := failedActions(pub); !slices.Equal(got, want) {
		t.Errorf("action_failed = %+v, want %+v", got, want)
	}
}

// TestSpentShutdownBudgetReportsQueuedJobs proves a delete or discard there is
// no time left to run is reported rather than dropped.
func TestSpentShutdownBudgetReportsQueuedJobs(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	pub := &fakePublisher{}
	h.mgr.cfg.Publisher = pub
	held := holdCreate(h)
	h.start()
	wedge(t, h, held)
	enqueueDeletes(t, h)

	if err := h.mgr.CloseWithin(context.Background(), 0); err != nil {
		t.Fatalf("CloseWithin: %v", err)
	}

	assertDeletesReported(t, pub)
}

// TestCloseReleasesCallerOfFullQueue proves a caller waiting for room when the
// manager closes is told so.
func TestCloseReleasesCallerOfFullQueue(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	defer fillQueue(t, h)()

	done := submitWaiting(t, h, createJob("Refused"))

	if err := h.mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if got := testsupport.Await(t, done, testsupport.DefaultTimeout); !errors.Is(got.err, ErrClosed) {
		t.Fatalf("err = %v, want ErrClosed", got.err)
	}
}

// TestUnusableCredentialsAnswerQueuedJobs proves a worker that stops because it
// cannot sign in still answers what it accepted, without trying the refused
// password again.
func TestUnusableCredentialsAnswerQueuedJobs(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		logins int
		hold   func(h *harness, g *gate) StartParams
	}{
		{"password refused", 1, func(h *harness, g *gate) StartParams {
			h.mail.SetRefuseAuth(true)
			h.mgr.cfg.Opener = &gatedOpener{Opener: h.mail, open: g}

			return h.params()
		}},
		{"password unreadable", 0, func(h *harness, g *gate) StartParams {
			p := h.params()
			p.Password = func() (string, error) {
				g.hold()

				return "", errors.New("vault: cannot open secret")
			}

			return p
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			pub := &fakePublisher{}
			h.mgr.cfg.Publisher = pub
			g := newGate(t)

			if err := h.mgr.Ensure(t.Context(), tc.hold(h, g)); err != nil {
				t.Fatalf("Ensure: %v", err)
			}

			testsupport.Await(t, g.entered, testsupport.DefaultTimeout)
			w := h.mgr.lookup(h.userID)
			enqueueDeletes(t, h)
			done := submitWaiting(t, h, createJob("Queued"))

			g.open()

			got := testsupport.Await(t, done, testsupport.DefaultTimeout)
			if got.err != nil || !errors.Is(got.res.Err, ErrMailServer) {
				t.Fatalf("Submit = %v / %v, want a reply carrying ErrMailServer", got.err, got.res.Err)
			}

			h.awaitDone(w)
			assertDeletesReported(t, pub)

			if n := h.commandsStarting("LOGIN"); n != tc.logins {
				t.Errorf("LOGIN sent %d times, want %d: %q", n, tc.logins, h.mail.Commands())
			}
		})
	}
}

// TestPartFetchDuringTeardownUsesReplacement proves a job run off the loop that
// meets a worker already closing down waits for it and uses a fresh one.
func TestPartFetchDuringTeardownUsesReplacement(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	g := newGate(t)
	h.mgr.cfg.Opener = &gatedOpener{Opener: h.mail, close: g}
	h.start()

	h.clock.Advance(defaultIdleStop)
	testsupport.Await(t, g.entered, testsupport.DefaultTimeout)

	done := submitWaiting(t, h, NewFetchPartJob(999, ""))

	g.open()

	got := testsupport.Await(t, done, testsupport.DefaultTimeout)
	if got.err != nil || !errors.Is(got.res.Err, ErrMessageNotFound) {
		t.Fatalf("Submit = %v / %v, want a reply carrying ErrMessageNotFound", got.err, got.res.Err)
	}
}

// TestSearchIngestRefusedByStoppedWorker proves a search pass does not wait on a
// loop that has gone.
func TestSearchIngestRefusedByStoppedWorker(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.start()

	w := h.mgr.lookup(h.userID)
	w.cancel()
	h.awaitDone(w)

	done := make(chan error, 1)

	go func() {
		_, err := w.ingestOnLoop(context.Background(), 1, []uint32{1})
		done <- err
	}()

	if err := testsupport.Await(t, done, testsupport.DefaultTimeout); !errors.Is(err, errWorkerStopped) {
		t.Fatalf("err = %v, want errWorkerStopped", err)
	}
}

// raceClock runs hook on the loop's next Now() once armed, then reads past the
// idle deadline: a job queued between the loop's check and its decision to stop.
type raceClock struct {
	Clock

	armed atomic.Bool
	skew  atomic.Int64
	hook  func()
}

func (c *raceClock) Now() time.Time {
	if c.armed.CompareAndSwap(true, false) {
		c.hook()
		c.skew.Store(int64(defaultIdleStop))
	}

	return c.Clock.Now().Add(time.Duration(c.skew.Load()))
}

// TestSendQueuedAtIdleStopKeepsItsUndoWindow proves a send that lands as the
// worker is about to idle-stop is armed as usual, not flushed at once.
func TestSendQueuedAtIdleStopKeepsItsUndoWindow(t *testing.T) {
	t.Parallel()

	var clock *raceClock

	h, smtp := sendHarness(t, sendOptions{seed: func(h *harness) {
		clock = &raceClock{Clock: h.mgr.cfg.Clock}
		h.mgr.cfg.Clock = clock
	}})
	h.settle()
	w := h.mgr.lookup(h.userID)

	j := NewSendJob(&DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, 5*time.Second)
	clock.hook = func() {
		if err := w.enqueue(context.Background(), j); err != nil {
			t.Errorf("enqueue: %v", err)
		}
	}
	clock.armed.Store(true)
	w.signal(w.touchCh)

	res := testsupport.Await(t, j.result, testsupport.DefaultTimeout)
	if res.Err != nil || res.Send == nil {
		t.Fatalf("send = %+v", res)
	}

	undo, err := h.mgr.Submit(context.Background(), h.userID, NewSendUndoJob(res.Send.SendID), nil)
	if err != nil || undo.Err != nil {
		t.Fatalf("undo = %v / %v, want the send still undoable", err, undo.Err)
	}

	if n := len(smtp.Sent()); n != 0 {
		t.Errorf("SMTP received %d messages, want none", n)
	}
}
