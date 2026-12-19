//go:build !integration && !interop

package netguard

import (
	"context"
	"strings"
	"testing"

	"velo/internal/netguard/netguardtest"
)

// TestDefaultDialerRefusesInTestBinary proves the default dialer refuses in the
// unit-test binary while an injected fake still dials (TESTING.md §11.5). It
// carries the same !integration && !interop tag as the code it checks, so it
// compiles out under the slow-tier tags where dialing is allowed.
func TestDefaultDialerRefusesInTestBinary(t *testing.T) {
	t.Parallel()

	c := New(Config{Resolver: netguardtest.NewFakeResolver(), Policy: Policy{}})
	_, err := c.dialer.DialContext(context.Background(), "tcp", "127.0.0.1:1")
	if err == nil {
		t.Fatal("DefaultDialer dialed in a unit-test binary; it must refuse")
	}
	if !strings.Contains(err.Error(), "inject a Dialer") {
		t.Errorf("refusal message %q does not name the fix", err.Error())
	}

	// An injected fake still dials, so tests are never blocked by the guard.
	fake := netguardtest.NewFakeDialer()
	if _, err := fake.DialContext(context.Background(), "tcp", "127.0.0.1:1"); err != nil {
		t.Fatalf("injected FakeDialer failed: %v", err)
	}
	if len(fake.Dialed()) != 1 {
		t.Errorf("FakeDialer recorded %d dials, want 1", len(fake.Dialed()))
	}
}
