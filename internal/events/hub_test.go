package events

import (
	"testing"

	"velo/internal/testsupport"
)

// TestHubFanOutToTwoSubscribers proves one publish reaches every subscriber of
// the same user (plan §5).
func TestHubFanOutToTwoSubscribers(t *testing.T) {
	t.Parallel()

	h := New()

	a, cancelA := h.Subscribe(42)
	defer cancelA()

	b, cancelB := h.Subscribe(42)
	defer cancelB()

	h.Publish(42, Event{Name: NameCounts, Data: Counts{}})

	for name, ch := range map[string]<-chan Event{"a": a, "b": b} {
		got := testsupport.Await(t, ch, testsupport.DefaultTimeout)
		if got.Name != NameCounts {
			t.Errorf("subscriber %s got %q, want %q", name, got.Name, NameCounts)
		}
	}
}

// TestHubIsolatesUsers proves user A's publish is invisible to user B (P4). B
// receives only its own sentinel, and A's event never appears in B's queue.
func TestHubIsolatesUsers(t *testing.T) {
	t.Parallel()

	h := New()

	b, cancelB := h.Subscribe(7)
	defer cancelB()

	h.Publish(42, Event{Name: NameChanged})
	h.Publish(7, Event{Name: NameCounts})

	got := testsupport.Await(t, b, testsupport.DefaultTimeout)
	if got.Name != NameCounts {
		t.Fatalf("user B's first event = %q, want only its own %q", got.Name, NameCounts)
	}

	select {
	case ev := <-b:
		t.Fatalf("user B received an extra event: %+v", ev)
	default:
		// No second event: user A's publish never reached B.
	}
}

// TestHubDropsWhenFull proves a full buffer drops instead of blocking Publish
// (plan §2). Publish returns promptly for a subscriber that never reads.
func TestHubDropsWhenFull(t *testing.T) {
	t.Parallel()

	h := NewWithBuffer(1)

	ch, cancel := h.Subscribe(42)
	defer cancel()

	h.Publish(42, Event{Name: NameCounts})
	// The buffer is full; this second publish must not block.
	h.Publish(42, Event{Name: NameChanged})

	select {
	case ev := <-ch:
		if ev.Name != NameCounts {
			t.Errorf("first event = %q, want %q", ev.Name, NameCounts)
		}
	default:
		t.Fatal("Publish did not deliver into the buffer")
	}

	select {
	case ev := <-ch:
		t.Fatalf("unexpected second event: %+v", ev)
	default:
		// The over-cap event was dropped.
	}
}

// TestHubCancelDoesNotClose proves cancel removes a subscriber without closing
// its channel, and a later Close does not double-close (plan §2).
func TestHubCancelDoesNotClose(t *testing.T) {
	t.Parallel()

	h := New()

	_, cancel := h.Subscribe(42)
	cancel()
	cancel() // idempotent

	h.Publish(42, Event{Name: NameCounts})

	// Close must not panic on the removed (not closed) subscriber.
	h.Close()
}

// TestHubCloseClosesAndRejects proves Close closes every channel and rejects
// new subscriptions (plan §2/§5).
func TestHubCloseClosesAndRejects(t *testing.T) {
	t.Parallel()

	h := New()

	ch, cancel := h.Subscribe(42)
	defer cancel()

	h.Close()
	h.Close() // idempotent

	if _, ok := <-ch; ok {
		t.Fatal("channel still delivered a value after Close")
	}

	late, lateCancel := h.Subscribe(42)
	defer lateCancel()

	if _, ok := <-late; ok {
		t.Fatal("Subscribe after Close returned an open channel")
	}
}
