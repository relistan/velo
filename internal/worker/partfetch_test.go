package worker

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"velo/internal/imapc"
	"velo/internal/testsupport"
)

// partGate wraps the fake mail server so part fetches hold inside the server
// until the test releases them, and counts connections and concurrency. Only a
// Fetch that asks for a MIME part is held: syncs, body fetches and every other
// command pass straight through.
type partGate struct {
	inner imapc.Opener

	// entered receives one value as each part fetch reaches the server, and
	// closed one as each connection is closed.
	entered chan struct{}
	closed  chan struct{}
	// release lets one held part fetch go per value; closing it frees them all.
	release chan struct{}

	opens    atomic.Int32
	inFlight atomic.Int32
	peak     atomic.Int32
	// refuse, when set, fails every Open: a server that will not take another
	// connection.
	refuse atomic.Bool
}

func newPartGate(inner imapc.Opener) *partGate {
	return &partGate{
		inner:   inner,
		entered: make(chan struct{}, 64),
		closed:  make(chan struct{}, 64),
		release: make(chan struct{}),
	}
}

var errGateRefused = errors.New("partGate: connection refused")

func (g *partGate) Open(ctx context.Context, cfg imapc.Config) (imapc.Session, error) {
	if g.refuse.Load() {
		return nil, errGateRefused
	}

	sess, err := g.inner.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}

	g.opens.Add(1)

	return &gatedSession{Session: sess, gate: g}, nil
}

// gatedSession holds part fetches until the gate releases them or ctx ends.
type gatedSession struct {
	imapc.Session
	gate *partGate
}

func (s *gatedSession) Close() error {
	select {
	case s.gate.closed <- struct{}{}:
	default:
	}

	return s.Session.Close()
}

func (s *gatedSession) Fetch(ctx context.Context, uids imapc.UIDSet, opts *imapc.FetchOptions) ([]imapc.Message, error) {
	if opts == nil || len(opts.Part) == 0 {
		return s.Session.Fetch(ctx, uids, opts)
	}

	g := s.gate
	now := g.inFlight.Add(1)

	defer g.inFlight.Add(-1)

	for {
		old := g.peak.Load()
		if now <= old || g.peak.CompareAndSwap(old, now) {
			break
		}
	}

	g.entered <- struct{}{}

	select {
	case <-g.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	return s.Session.Fetch(ctx, uids, opts)
}

// partOutcome is one submitted part fetch's reply.
type partOutcome struct {
	res JobResult
	err error
}

// partHarness is a started worker holding one message with a PDF attachment
// (part "2"), whose server connections go through a partGate.
type partHarness struct {
	*harness
	gate  *partGate
	msgID int64
}

func newPartHarness(t *testing.T) *partHarness {
	t.Helper()

	h := newHarness(t)
	gate := newPartGate(h.mail)
	h.mgr.cfg.Opener = gate

	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawWithAttachment("<att@test>", "Attachment"))
	h.start()

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		t.Fatalf("cached %d messages, want 1", len(msgs))
	}

	return &partHarness{harness: h, gate: gate, msgID: msgs[0].ID}
}

// submitPart submits one part fetch from its own goroutine and returns the
// channel its reply arrives on.
func (h *partHarness) submitPart(ctx context.Context) <-chan partOutcome {
	out := make(chan partOutcome, 1)

	go func() {
		res, err := h.mgr.Submit(ctx, h.userID, NewFetchPartJob(h.msgID, "2"), func(ctx context.Context) error {
			return h.mgr.Ensure(ctx, h.params())
		})
		out <- partOutcome{res: res, err: err}
	}()

	return out
}

// requireOK fails unless the outcome is the attachment's decoded bytes.
func requireOK(t *testing.T, o partOutcome) {
	t.Helper()

	if o.err != nil || o.res.Err != nil {
		t.Fatalf("part fetch = %v / %v, want success", o.res.Err, o.err)
	}

	if !strings.HasPrefix(string(o.res.Bytes), "%PDF-1.4") {
		t.Fatalf("part bytes = %q, want the decoded PDF header", o.res.Bytes)
	}
}

// pool returns the worker's pool.
func (h *partHarness) pool() *imapc.Pool {
	h.t.Helper()

	w := h.mgr.lookup(h.userID)
	if w == nil {
		h.t.Fatal("no live worker")
	}

	p, err := w.connPool()
	if err != nil {
		h.t.Fatalf("connPool: %v", err)
	}

	return p
}

// TestPartFetchesRunSixAtATime proves six part fetches for one user are in the
// server at once and a seventh waits until one finishes (SPEC §6.5, velo-1vh).
func TestPartFetchesRunSixAtATime(t *testing.T) {
	t.Parallel()

	h := newPartHarness(t)
	baseOpens := h.gate.opens.Load()

	const total = imapc.MaxPartConns + 1

	outcomes := make([]<-chan partOutcome, 0, total)

	for i := 0; i < total; i++ {
		outcomes = append(outcomes, h.submitPart(context.Background()))
	}

	for i := 0; i < imapc.MaxPartConns; i++ {
		testsupport.Await(t, h.gate.entered, testsupport.DefaultTimeout)
	}

	if got := h.gate.inFlight.Load(); got != imapc.MaxPartConns {
		t.Fatalf("in flight = %d, want %d", got, imapc.MaxPartConns)
	}

	// One finishing admits the seventh, which reuses its connection.
	h.gate.release <- struct{}{}

	testsupport.Await(t, h.gate.entered, testsupport.DefaultTimeout)

	close(h.gate.release)

	for _, out := range outcomes {
		requireOK(t, testsupport.Await(t, out, testsupport.DefaultTimeout))
	}

	if got := h.gate.peak.Load(); got != imapc.MaxPartConns {
		t.Fatalf("peak concurrent part fetches = %d, want %d", got, imapc.MaxPartConns)
	}

	if got := h.gate.opens.Load() - baseOpens; got != imapc.MaxPartConns {
		t.Fatalf("part connections dialled = %d, want %d", got, imapc.MaxPartConns)
	}
}

// TestPartFetchesDoNotBlockOtherWork proves a full set of in-flight part fetches
// delays neither the job loop nor the foreground lane, and that the loop being
// busy on the foreground lane does not delay a part fetch.
func TestPartFetchesDoNotBlockOtherWork(t *testing.T) {
	t.Parallel()

	h := newPartHarness(t)

	outcomes := make([]<-chan partOutcome, 0, imapc.MaxPartConns)

	for i := 0; i < imapc.MaxPartConns; i++ {
		outcomes = append(outcomes, h.submitPart(context.Background()))
	}

	for i := 0; i < imapc.MaxPartConns; i++ {
		testsupport.Await(t, h.gate.entered, testsupport.DefaultTimeout)
	}

	// A loop job (a body fetch on the foreground lane) completes while all six
	// part fetches are still held.
	body, err := h.mgr.Submit(context.Background(), h.userID, NewFetchBodyJob(h.msgID), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil || body.Err != nil {
		t.Fatalf("body job with six part fetches in flight = %v / %v", body.Err, err)
	}

	// The lanes are free for direct use as well.
	pool := h.pool()

	for _, role := range []imapc.Role{imapc.RoleForeground, imapc.RoleBackground} {
		lease, aerr := pool.Acquire(context.Background(), role)
		if aerr != nil {
			t.Fatalf("Acquire(%s) with six part fetches in flight: %v", role, aerr)
		}

		lease.Release()
	}

	// And the other way round: with the foreground and background lanes both
	// leased, a part fetch still runs.
	fg, err := pool.Acquire(context.Background(), imapc.RoleForeground)
	if err != nil {
		t.Fatalf("Acquire foreground: %v", err)
	}

	defer fg.Release()

	bg, err := pool.Acquire(context.Background(), imapc.RoleBackground)
	if err != nil {
		t.Fatalf("Acquire background: %v", err)
	}

	defer bg.Release()

	close(h.gate.release)

	for _, out := range outcomes {
		requireOK(t, testsupport.Await(t, out, testsupport.DefaultTimeout))
	}

	requireOK(t, testsupport.Await(t, h.submitPart(context.Background()), testsupport.DefaultTimeout))
}

// TestPartConnectionsCloseWhenIdle proves parked part connections are reused
// inside the idle window and closed by the worker loop once the injected clock
// passes it.
func TestPartConnectionsCloseWhenIdle(t *testing.T) {
	t.Parallel()

	h := newPartHarness(t)
	close(h.gate.release)

	requireOK(t, testsupport.Await(t, h.submitPart(context.Background()), testsupport.DefaultTimeout))

	pool := h.pool()

	if leased, idle := pool.PartConns(); leased != 0 || idle != 1 {
		t.Fatalf("PartConns after a fetch = %d leased, %d idle, want 0, 1", leased, idle)
	}

	// A second fetch inside the window reuses the parked connection.
	opens := h.gate.opens.Load()

	requireOK(t, testsupport.Await(t, h.submitPart(context.Background()), testsupport.DefaultTimeout))

	if got := h.gate.opens.Load(); got != opens {
		t.Fatalf("dials = %d, want %d (parked connection reused)", got, opens)
	}

	// The loop closes it once the clock passes the deadline.
	h.clock.Advance(partIdleClose)

	testsupport.Await(t, h.gate.closed, testsupport.DefaultTimeout)

	if leased, idle := pool.PartConns(); leased != 0 || idle != 0 {
		t.Fatalf("PartConns after the idle window = %d leased, %d idle, want 0, 0", leased, idle)
	}

	// The next fetch dials a fresh connection.
	requireOK(t, testsupport.Await(t, h.submitPart(context.Background()), testsupport.DefaultTimeout))

	if got := h.gate.opens.Load(); got != opens+1 {
		t.Fatalf("dials = %d, want %d (a new part connection)", got, opens+1)
	}
}

// TestReapIdlePartsHonoursItsDeadline proves the idle close is exact: nothing
// closes one tick early, and nothing closes while a fetch is in flight.
func TestReapIdlePartsHonoursItsDeadline(t *testing.T) {
	t.Parallel()

	h := newPartHarness(t)
	close(h.gate.release)

	requireOK(t, testsupport.Await(t, h.submitPart(context.Background()), testsupport.DefaultTimeout))

	w := h.mgr.lookup(h.userID)
	pool := h.pool()
	deadline := w.partIdleDeadline()

	if want := h.clock.Now().Add(partIdleClose); !deadline.Equal(want) {
		t.Fatalf("idle deadline = %v, want %v", deadline, want)
	}

	w.reapIdleParts(deadline.Add(-1))

	if _, idle := pool.PartConns(); idle != 1 {
		t.Fatalf("idle = %d one tick before the deadline, want 1", idle)
	}

	// A fetch in flight defers the close even past the deadline.
	if !w.beginPart() {
		t.Fatal("beginPart refused on a live worker")
	}

	if !w.partIdleDeadline().IsZero() {
		t.Fatal("a fetch in flight left an idle deadline armed")
	}

	w.reapIdleParts(deadline)

	if _, idle := pool.PartConns(); idle != 1 {
		t.Fatalf("idle = %d with a fetch in flight, want 1", idle)
	}

	w.endPart()
	w.reapIdleParts(w.partIdleDeadline())

	if _, idle := pool.PartConns(); idle != 0 {
		t.Fatalf("idle = %d at the deadline, want 0", idle)
	}

	if !w.partIdleDeadline().IsZero() {
		t.Fatal("the idle deadline stayed armed after the close")
	}
}

// TestPartFetchFallsBackToForegroundWhenDialRefused proves a server that will
// not take another connection still serves part fetches, over the foreground
// lane, and that with no lane connection either the fetch fails promptly rather
// than hanging.
func TestPartFetchFallsBackToForegroundWhenDialRefused(t *testing.T) {
	t.Parallel()

	t.Run("foreground lane serves it", func(t *testing.T) {
		t.Parallel()

		h := newPartHarness(t)
		close(h.gate.release)

		// Open the foreground lane, then refuse every further connection.
		body, err := h.mgr.Submit(context.Background(), h.userID, NewFetchBodyJob(h.msgID), func(ctx context.Context) error {
			return h.mgr.Ensure(ctx, h.params())
		})
		if err != nil || body.Err != nil {
			t.Fatalf("body job = %v / %v", body.Err, err)
		}

		h.gate.refuse.Store(true)

		requireOK(t, testsupport.Await(t, h.submitPart(context.Background()), testsupport.DefaultTimeout))
	})

	t.Run("no connection at all is an error", func(t *testing.T) {
		t.Parallel()

		h := newPartHarness(t)
		close(h.gate.release)
		h.gate.refuse.Store(true)

		out := testsupport.Await(t, h.submitPart(context.Background()), testsupport.DefaultTimeout)
		if out.err != nil || !errors.Is(out.res.Err, ErrMailServer) {
			t.Fatalf("part fetch = %v / %v, want ErrMailServer", out.res.Err, out.err)
		}

		if leased, _ := h.pool().PartConns(); leased != 0 {
			t.Fatalf("leased = %d after a failed dial, want 0", leased)
		}
	})
}

// TestPartFetchCancelledCallerFreesItsSlot proves a caller that gives up
// mid-fetch gets its context error back, abandons the connection, and leaves the
// slot usable.
func TestPartFetchCancelledCallerFreesItsSlot(t *testing.T) {
	t.Parallel()

	h := newPartHarness(t)

	ctx, cancel := context.WithCancel(context.Background())
	out := h.submitPart(ctx)

	testsupport.Await(t, h.gate.entered, testsupport.DefaultTimeout)
	cancel()

	got := testsupport.Await(t, out, testsupport.DefaultTimeout)
	if !errors.Is(got.err, context.Canceled) {
		t.Fatalf("cancelled part fetch = %v / %v, want context.Canceled", got.res.Err, got.err)
	}

	if leased, idle := h.pool().PartConns(); leased != 0 || idle != 0 {
		t.Fatalf("PartConns after cancel = %d leased, %d idle, want 0, 0", leased, idle)
	}

	close(h.gate.release)

	requireOK(t, testsupport.Await(t, h.submitPart(context.Background()), testsupport.DefaultTimeout))
}

// TestStoppingAWorkerEndsInFlightPartFetches proves stopping a worker aborts its
// held part fetches, joins them, closes every part connection, and refuses
// further part leases, with no goroutine left behind.
func TestStoppingAWorkerEndsInFlightPartFetches(t *testing.T) {
	t.Parallel()

	h := newPartHarness(t)
	pool := h.pool()

	outcomes := make([]<-chan partOutcome, 0, 3)

	for i := 0; i < 3; i++ {
		outcomes = append(outcomes, h.submitPart(context.Background()))
	}

	for i := 0; i < 3; i++ {
		testsupport.Await(t, h.gate.entered, testsupport.DefaultTimeout)
	}

	if err := h.mgr.Stop(context.Background(), h.userID); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	for _, out := range outcomes {
		got := testsupport.Await(t, out, testsupport.DefaultTimeout)
		if !errors.Is(got.err, ErrNoWorker) {
			t.Fatalf("part fetch during stop = %v / %v, want ErrNoWorker", got.res.Err, got.err)
		}
	}

	if got := h.gate.inFlight.Load(); got != 0 {
		t.Fatalf("in flight after stop = %d, want 0", got)
	}

	if _, err := pool.AcquirePart(context.Background()); !errors.Is(err, imapc.ErrPoolClosed) {
		t.Fatalf("AcquirePart after stop = %v, want ErrPoolClosed", err)
	}
}
