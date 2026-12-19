//go:build !e2etest

package main

import "github.com/jonboulle/clockwork"

// newServerClock returns the production clock. The e2etest build replaces this
// file with a controllable clock and its control pipe (TESTING §12.6); neither
// exists in a release binary.
func newServerClock() clockwork.Clock {
	return clockwork.NewRealClock()
}

