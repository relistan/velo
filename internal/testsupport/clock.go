package testsupport

import (
	"time"

	"github.com/jonboulle/clockwork"
)

// NewClock returns a clockwork.FakeClock at a fixed instant
// (2024-01-02T03:04:05Z) so every time-dependent test starts from the same
// place.
func NewClock(t TB) *clockwork.FakeClock {
	t.Helper()

	fixedInstant := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)

	return clockwork.NewFakeClockAt(fixedInstant)
}
