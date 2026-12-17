//go:build e2etest

package main

import (
	"bufio"
	"encoding/json"
	"os"
	"time"

	"github.com/jonboulle/clockwork"
)

// e2eClock is the controllable server clock the e2e tier uses (TESTING §12.6).
// The embedded FakeClock owns every timer and the current instant, so advancing
// it fires due deadlines in order and a callback observes the deadline's own
// time. The wrapper adds the control-pipe steps; the default build has neither.
type e2eClock struct {
	*clockwork.FakeClock
}

// e2eClockMarker is the tag-only string global-setup.go searches for. The release
// binary must never contain it (TESTING §12.6 build check).
const e2eClockMarker = "velo-e2e-clock-control"

// clockCommand is one newline-delimited control request. Exactly one field is
// set: advance by a Go duration, set the absolute RFC 3339 instant, or read the
// current instant back.
type clockCommand struct {
	Advance string `json:"advance,omitempty"`
	Set     string `json:"set,omitempty"`
	Read    bool   `json:"read,omitempty"`
}

// clockReply is the acknowledgment written back on the response pipe.
type clockReply struct {
	OK  bool   `json:"ok"`
	Now string `json:"now"`
	Err string `json:"error,omitempty"`
}

// newE2EClock returns a controllable clock pinned at start.
func newE2EClock(start time.Time) *e2eClock {
	return &e2eClock{FakeClock: clockwork.NewFakeClockAt(start)}
}

// newServerClock is the tag-only seam main.go calls. Only a binary built with
// the e2etest tag contains this function's control listener; the release build
// check strings the default binary for the marker below.
func newServerClock() clockwork.Clock {
	start := time.Now().UTC() //nolint:forbidigo // the e2e binary may read the wall clock (TESTING §12.6)
	c := newE2EClock(start)
	startClockControl(c)

	return c
}

// startClockControl listens on the harness pipes: commands arrive on fd 4 and
// acknowledgments leave on fd 5. The listener never binds a network address, so
// it cannot be reached from the public listener (TESTING §12.6).
func startClockControl(c *e2eClock) {
	commands := os.NewFile(4, e2eClockMarker+"-commands")
	replies := os.NewFile(5, e2eClockMarker+"-replies")
	if commands == nil || replies == nil {
		return
	}

	go func() {
		defer func() { _ = commands.Close() }()
		defer func() { _ = replies.Close() }()

		scanner := bufio.NewScanner(commands)
		scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
		encoder := json.NewEncoder(replies)

		for scanner.Scan() {
			var cmd clockCommand

			reply := clockReply{OK: true}

			if err := json.Unmarshal(scanner.Bytes(), &cmd); err != nil {
				reply.OK = false
				reply.Err = "invalid clock command"
			} else if err := applyClockCommand(c, cmd); err != nil {
				reply.OK = false
				reply.Err = err.Error()
			}

			reply.Now = c.Now().UTC().Format(time.RFC3339Nano)

			if err := encoder.Encode(reply); err != nil {
				return
			}
		}
	}()
}

// applyClockCommand executes one control request.
func applyClockCommand(c *e2eClock, cmd clockCommand) error {
	switch {
	case cmd.Read:
		return nil
	case cmd.Advance != "":
		d, err := time.ParseDuration(cmd.Advance)
		if err != nil {
			return err
		}

		c.Advance(d)

		return nil
	case cmd.Set != "":
		t, err := time.Parse(time.RFC3339Nano, cmd.Set)
		if err != nil {
			return err
		}

		if delta := t.Sub(c.Now()); delta > 0 {
			c.Advance(delta)
		}

		return nil
	default:
		return nil
	}
}
