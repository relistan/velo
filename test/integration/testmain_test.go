//go:build integration

package integration

import (
	"testing"

	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	// Listener accept loops and per-connection handlers are all joined in the
	// servers' Close, so a lingering goroutine here is a real leak.
	goleak.VerifyTestMain(m)
}
