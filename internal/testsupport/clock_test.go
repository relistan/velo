package testsupport

import (
	"testing"
	"time"
)

func TestNewClockStartsFixed(t *testing.T) {
	t.Parallel()

	clock := NewClock(t)
	want := "2024-01-02T03:04:05Z"
	if got := clock.Now().UTC().Format("2006-01-02T15:04:05Z"); got != want {
		t.Fatalf("NewClock Now = %s, want %s", got, want)
	}

	clock.Advance(90 * time.Second)
	want2 := "2024-01-02T03:05:35Z"
	if got := clock.Now().UTC().Format("2006-01-02T15:04:05Z"); got != want2 {
		t.Fatalf("after Advance Now = %s, want %s", got, want2)
	}
}
