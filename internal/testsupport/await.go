package testsupport

import "time"

// DefaultTimeout is a generous watchdog deadline (TESTING.md §3.3): it should
// never be reached in a passing run.
const DefaultTimeout = 5 * time.Second

// Fatalf is the slice of testing.TB that Await needs. Taking the interface
// rather than *testing.T lets a helper's own test assert the timeout path with
// a stub instead of failing the suite.
type Fatalf interface {
	Helper()
	Fatalf(format string, args ...any)
}

// Await returns the next value from ch, or fails t if timeout passes first.
//
// The only real-time call in the helper is the deadline timer; it is a failure
// guard, not a delay (TESTING.md §3.3, §11.4).
func Await[T any](t Fatalf, ch <-chan T, timeout time.Duration) T {
	t.Helper()

	select {
	case v := <-ch:
		return v
	case <-time.After(timeout):
		var zero T
		t.Fatalf("Await: no value received within %s", timeout)

		return zero
	}
}
