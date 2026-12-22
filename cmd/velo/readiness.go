package main

import (
	"encoding/json"
	"os"
)

// readiness describes the announced listen address for tests and supervisors
// (TESTING.md §11.4).
type readiness struct {
	Addr string `json:"addr"`
	TLS  bool   `json:"tls"`
}

// readinessFD is the descriptor a supervisor passes the readiness pipe on
// (os/exec's first ExtraFiles entry).
const readinessFD = 3

// readinessPipe is the inherited readiness pipe, or nil when the process was not
// handed one. It is claimed during package initialisation, before the process
// opens any file of its own: descriptor 3 is the next free number, so asking
// later would find the database or a socket there instead of a pipe, and writing
// to or closing it would corrupt that file (the bug this guards against).
var readinessPipe = claimReadiness(readinessFD) //nolint:gochecknoglobals // claimed once during package initialisation before any file opens

// notReadiness keeps every file claimReadiness rejected reachable. os.NewFile
// closes its descriptor when the *os.File is collected, and a rejected number
// can by then belong to something else.
var notReadiness []*os.File //nolint:gochecknoglobals // prevents rejected descriptors from being closed by os.File finalizers

// claimReadiness returns fd as a file when it is open, and nil when nobody
// passed one.
func claimReadiness(fd uintptr) *os.File {
	f := os.NewFile(fd, "readiness")
	if f == nil {
		return nil
	}

	if _, err := f.Stat(); err != nil {
		notReadiness = append(notReadiness, f)

		return nil
	}

	return f
}

// announceReadiness writes one JSON line — {"addr":"HOST:PORT","tls":bool} — to
// the readiness pipe when one was passed, then closes it. Integration tests pass
// a pipe on os/exec's ExtraFiles and read the chosen port from it; a failed
// write is non-fatal (plan §2.5). Without a pipe it does nothing and, crucially,
// touches no descriptor.
func announceReadiness(addr string, secure bool) {
	announceTo(readinessPipe, addr, secure)
}

func announceTo(pipe *os.File, addr string, secure bool) {
	if pipe == nil {
		return
	}

	defer func() {
		_ = pipe.Close()
	}()

	_ = json.NewEncoder(pipe).Encode(readiness{Addr: addr, TLS: secure})
}
