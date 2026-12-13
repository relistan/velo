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

// announceReadiness writes one JSON line — {"addr":"HOST:PORT","tls":bool} — to
// file descriptor 3 when it is writable, then closes it. Integration tests pass
// a pipe on os/exec's ExtraFiles and read the chosen port from it; a failed
// write is non-fatal (plan §2.5).
func announceReadiness(addr string, secure bool) {
	fd3 := os.NewFile(3, "readiness")
	if fd3 == nil {
		return
	}

	defer func() {
		_ = fd3.Close()
	}()

	// A non-writable fd 3 (the ordinary case when nobody passed a pipe) simply
	// fails the write; that is not an error worth surfacing.
	_ = json.NewEncoder(fd3).Encode(readiness{Addr: addr, TLS: secure})
}
