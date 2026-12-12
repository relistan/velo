package testsupport

import (
	"log/slog"
	"sync"
	"testing"
)

func TestRecordingHandlerCaptures(t *testing.T) {
	t.Parallel()

	h := NewRecordingHandler()
	logger := slog.New(h)

	logger.Info("hello", "k", "v")
	logger.With("a", "b").Warn("second")
	logger.WithGroup("grp").Error("third", "x", "y")

	entries := h.Entries()
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(entries))
	}

	if entries[0].Level != slog.LevelInfo || entries[0].Message != "hello" {
		t.Errorf("first entry = %+v", entries[0])
	}
	if entries[0].Attrs["k"] != "v" {
		t.Errorf("first entry attrs = %+v", entries[0].Attrs)
	}

	if entries[1].Level != slog.LevelWarn || entries[1].Message != "second" {
		t.Errorf("second entry = %+v", entries[1])
	}
	if entries[1].Attrs["a"] != "b" {
		t.Errorf("With attrs not captured: %+v", entries[1].Attrs)
	}

	if entries[2].Attrs["grp.x"] != "y" {
		t.Errorf("WithGroup attr not captured: %+v", entries[2].Attrs)
	}
}

func TestRecordingHandlerConcurrent(t *testing.T) {
	t.Parallel()

	const n = 100

	h := NewRecordingHandler()
	logger := slog.New(h)

	var wg sync.WaitGroup
	wg.Add(n)

	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			logger.Info("concurrent")
		}()
	}

	wg.Wait()

	if got := len(h.Entries()); got != n {
		t.Fatalf("expected %d entries, got %d", n, got)
	}
}

func TestRecordingHandlerContains(t *testing.T) {
	t.Parallel()

	h := NewRecordingHandler()
	logger := slog.New(h)
	logger.Info("the canary is present", "field", "canary-value")

	if !h.Contains("canary-value") {
		t.Error("expected Contains to find the canary")
	}
	if h.Contains("absent-string") {
		t.Error("expected Contains to miss an absent string")
	}
}

func TestRecordingHandlerMessages(t *testing.T) {
	t.Parallel()

	h := NewRecordingHandler()
	logger := slog.New(h)
	logger.Info("first")
	logger.Info("second")

	msgs := h.Messages()
	if len(msgs) != 2 || msgs[0] != "first" || msgs[1] != "second" {
		t.Errorf("Messages() = %v, want [first second]", msgs)
	}
}

func TestRecordingHandlerWithEmptyGroup(t *testing.T) {
	t.Parallel()

	h := NewRecordingHandler()
	// WithGroup("") returns the same handler; a record still lands.
	if got := h.WithGroup(""); got != slog.Handler(h) {
		t.Error("WithGroup(\"\") should return the same handler")
	}
}
