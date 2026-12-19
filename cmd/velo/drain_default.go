//go:build !e2etest

package main

import (
	"context"

	"github.com/jonboulle/clockwork"
)

// drainContext bounds graceful shutdown on the process clock (SPEC §17). The
// release build has no clock-control pipe, so the drain budget is a real timer.
// The e2etest build replaces this with an unexpiring context (drain_e2e.go) so
// a harness-driven fake clock can never wedge teardown.
func drainContext(clock clockwork.Clock) (context.Context, context.CancelFunc) {
	return clockwork.WithTimeout(context.Background(), clock, drainTimeout)
}
