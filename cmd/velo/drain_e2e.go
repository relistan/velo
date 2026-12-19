//go:build e2etest

package main

import (
	"context"
	"os"
	"time"

	"github.com/jonboulle/clockwork"
)

// drainContext is the e2etest build's shutdown bound. The controllable server
// clock only advances when the harness says so, so a drain deadline armed on it
// can never fire on its own; a shutdown that waited on those timer-driven paths
// would hang the tier forever (TESTING §12.6). The test binary therefore exits
// as soon as its signal arrives: in-flight requests simply end with the process,
// and the harness kills it by wall clock regardless. The release build keeps the
// real timer in drain_default.go (SPEC §17).
func drainContext(clock clockwork.Clock) (context.Context, context.CancelFunc) {
	_ = clock

	exitAfter(shutdownGrace)

	return context.WithCancel(context.Background())
}

// shutdownGrace is the wall-clock pause the tagged binary allows in-flight
// requests before it forces exit. It is not a test sleep: it runs inside the
// server process, not the Playwright spec.
const shutdownGrace = 5 * time.Second

// exitAfter ends the process after the grace period, so a stuck drain can never
// outlive the teardown budget.
func exitAfter(d time.Duration) {
	time.AfterFunc(d, func() { os.Exit(0) }) //nolint:forbidigo // the tagged test binary may read the wall clock (TESTING §12.6)
}
