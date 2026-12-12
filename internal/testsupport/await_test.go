package testsupport

import (
	"strings"
	"testing"
	"time"
)

// failingT records a Fatalf call instead of panicking, so Await's timeout path
// can be tested without failing the suite.
type failingT struct {
	failed bool
	msg    string
}

func (f *failingT) Helper() {}

func (f *failingT) Fatalf(format string, _ ...any) {
	f.failed = true
	f.msg = format
}

func TestAwaitReturnsValue(t *testing.T) {
	t.Parallel()

	ch := make(chan int, 1)
	ch <- 42
	close(ch)

	if got := Await[int](t, ch, DefaultTimeout); got != 42 {
		t.Fatalf("Await = %d, want 42", got)
	}
}

func TestAwaitFailsAtDeadline(t *testing.T) {
	t.Parallel()

	ch := make(chan int)
	ft := &failingT{}

	got := Await[int](ft, ch, 20*time.Millisecond)

	if !ft.failed {
		t.Fatal("expected Await to call Fatalf at the deadline")
	}
	if !strings.Contains(ft.msg, "no value received") {
		t.Errorf("failure message = %q, want it to name the timeout", ft.msg)
	}
	if got != 0 {
		t.Errorf("Await zero value = %d, want 0", got)
	}
}
