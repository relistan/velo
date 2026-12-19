package auth

import "time"

// Clock is the slice of a clock the auth package needs: the current instant.
// It is satisfied by clockwork.Clock (production) and by testsupport.NewClock's
// FakeClock (tests), so nothing here reads wall-clock time (TESTING §4.5).
type Clock interface {
	Now() time.Time
}
