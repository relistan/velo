package worker

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"

	"velo/internal/imapc"
	"velo/internal/testsupport"
)

// heldCreateOpener holds the CREATE of one folder until released, pinning the
// loop inside a foreground command.
type heldCreateOpener struct {
	inner   imapc.Opener
	name    string
	entered chan struct{}
	release chan struct{}
}

func (o *heldCreateOpener) Open(ctx context.Context, cfg imapc.Config) (imapc.Session, error) {
	sess, err := o.inner.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}

	return &heldCreateSession{Session: sess, opener: o}, nil
}

type heldCreateSession struct {
	imapc.Session
	opener *heldCreateOpener
}

func (s *heldCreateSession) Create(ctx context.Context, name string, specialUse []imapc.Flag) error {
	if name == s.opener.name {
		close(s.opener.entered)

		select {
		case <-s.opener.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	// The fake ignores its context; a real client refuses a cancelled command.
	if err := ctx.Err(); err != nil {
		return err
	}

	return s.Session.Create(ctx, name, specialUse)
}

func createJob(name string) *Job {
	j := NewJob(JobCreate)
	j.Name = name

	return j
}

// fillQueue wedges the loop inside a slow CREATE and fills the job queue behind
// it. The returned func lets the loop go.
func fillQueue(t *testing.T, h *harness) func() {
	t.Helper()

	held := &heldCreateOpener{
		inner:   h.mail,
		name:    "Slow",
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	h.mgr.cfg.Opener = held
	h.start()

	if err := h.mgr.Enqueue(t.Context(), h.userID, createJob("Slow"), nil); err != nil {
		t.Fatalf("Enqueue slow job: %v", err)
	}

	testsupport.Await(t, held.entered, testsupport.DefaultTimeout)

	w := h.mgr.lookup(h.userID)
	for range cap(w.jobs) {
		if err := h.mgr.Enqueue(t.Context(), h.userID, NewUndoJob("filler"), nil); err != nil {
			t.Fatalf("Enqueue filler: %v", err)
		}
	}

	return func() { close(held.release) }
}

// TestFullQueueHonoursCallerContext proves a caller of a full queue gives up
// with its context, and that the job it gave up on never runs.
func TestFullQueueHonoursCallerContext(t *testing.T) {
	t.Parallel()

	submit := func(h *harness, ctx context.Context, j *Job) error {
		_, err := h.mgr.Submit(ctx, h.userID, j, nil)

		return err
	}
	enqueue := func(h *harness, ctx context.Context, j *Job) error {
		return h.mgr.Enqueue(ctx, h.userID, j, nil)
	}
	deadline := func(h *harness) (context.Context, func()) {
		ctx, cancel := clockwork.WithTimeout(context.Background(), h.clock, 30*time.Second)
		t.Cleanup(cancel)

		return ctx, func() { h.clock.Advance(30 * time.Second) }
	}
	cancelled := func(*harness) (context.Context, func()) {
		ctx, cancel := context.WithCancel(context.Background())

		return ctx, cancel
	}

	for _, tc := range []struct {
		name   string
		call   func(*harness, context.Context, *Job) error
		expire func(*harness) (context.Context, func())
		want   error
	}{
		{"enqueue deadline", enqueue, deadline, context.DeadlineExceeded},
		{"submit deadline", submit, deadline, context.DeadlineExceeded},
		{"enqueue cancelled", enqueue, cancelled, context.Canceled},
		{"submit cancelled", submit, cancelled, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			release := fillQueue(t, h)
			ctx, expire := tc.expire(h)

			done := make(chan error, 1)
			go func() { done <- tc.call(h, ctx, createJob("Refused")) }()

			expire()

			if err := testsupport.Await(t, done, testsupport.DefaultTimeout); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}

			release()

			// The queue is first in, first out, so a later job's reply means
			// everything accepted before it has run.
			res, err := h.mgr.Submit(t.Context(), h.userID, createJob("After"), nil)
			if err != nil || res.Err != nil {
				t.Fatalf("Submit after release: %v / %v", err, res.Err)
			}

			if slices.ContainsFunc(h.mail.Commands(), func(c string) bool { return strings.Contains(c, "Refused") }) {
				t.Errorf("the refused job reached the server: %q", h.mail.Commands())
			}
		})
	}
}

// TestFullQueueAcceptsOnceRoomOpens proves a caller still inside its deadline
// waits for room rather than failing at once.
func TestFullQueueAcceptsOnceRoomOpens(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	release := fillQueue(t, h)

	done := make(chan error, 1)
	go func() {
		res, err := h.mgr.Submit(context.Background(), h.userID, createJob("Waited"), nil)
		done <- errors.Join(err, res.Err)
	}()

	release()

	if err := testsupport.Await(t, done, testsupport.DefaultTimeout); err != nil {
		t.Fatalf("Submit: %v", err)
	}
}

// TestFullQueueKeepsDraftSave proves a draft save is not dropped when its
// caller goes away while the queue is full.
func TestFullQueueKeepsDraftSave(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("Drafts", "\\Drafts")
	release := fillQueue(t, h)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = h.mgr.Submit(ctx, h.userID, NewDraftSaveJob(&DraftSave{Key: "k1", Message: draftMessage(), Full: true}), nil)
	}()

	release()
	testsupport.Await(t, done, testsupport.DefaultTimeout)

	if res, err := h.mgr.Submit(t.Context(), h.userID, createJob("After"), nil); err != nil || res.Err != nil {
		t.Fatalf("Submit after release: %v / %v", err, res.Err)
	}

	if !slices.ContainsFunc(h.mail.Commands(), func(c string) bool { return strings.HasPrefix(c, "APPEND") }) {
		t.Errorf("the draft never reached the server: %q", h.mail.Commands())
	}
}

// TestSendUndoDoesNotWaitForTheQueue proves an Undo Send is answered while the
// loop is stuck and the queue full, so it cannot miss the send's deadline.
func TestSendUndoDoesNotWaitForTheQueue(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	release := fillQueue(t, h)
	defer release()

	done := make(chan error, 1)
	go func() {
		res, err := h.mgr.Submit(context.Background(), h.userID, NewSendUndoJob("unknown"), nil)
		done <- errors.Join(err, res.Err)
	}()

	if err := testsupport.Await(t, done, testsupport.DefaultTimeout); !errors.Is(err, ErrSendNotFound) {
		t.Fatalf("err = %v, want ErrSendNotFound", err)
	}
}

// TestEnqueueRefusesStoppedWorker proves a stopped worker takes no job even
// though its queue has room, so Manager starts a fresh one instead.
func TestEnqueueRefusesStoppedWorker(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.start()

	w := h.mgr.lookup(h.userID)
	w.cancel()
	h.awaitDone(w)

	if err := w.enqueue(t.Context(), NewJob(JobCreate)); !errors.Is(err, errWorkerStopped) {
		t.Fatalf("err = %v, want errWorkerStopped", err)
	}

	if len(w.jobs) != 0 {
		t.Errorf("queued %d jobs on a stopped worker", len(w.jobs))
	}
}
