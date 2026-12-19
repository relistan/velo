package main

import (
	"encoding/json"
	"os"
	"testing"
)

func TestClaimReadinessIgnoresClosedDescriptor(t *testing.T) {
	// A descriptor number nothing has open: no pipe was passed.
	if got := claimReadiness(900); got != nil {
		t.Fatalf("claimReadiness(900) = %v, want nil", got)
	}
}

func TestClaimReadinessDoesNotCloseARejectedDescriptor(t *testing.T) {
	// Claim a number that is closed, then let that number become a real file.
	// The rejected claim must not close it when the claim is collected.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	fd := w.Fd()
	_ = w.Close()

	if got := claimReadiness(fd); got != nil {
		t.Fatalf("claimReadiness on a closed fd = %v, want nil", got)
	}

	reused, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = reused.Close() }()

	if _, err := reused.Stat(); err != nil {
		t.Fatalf("a file opened after a rejected claim was closed: %v", err)
	}

	_ = r.Close()
}

func TestAnnounceToWritesTheListenAddress(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = r.Close() }()

	announceTo(w, "127.0.0.1:8080", false)

	var got readiness
	if err := json.NewDecoder(r).Decode(&got); err != nil {
		t.Fatalf("decode readiness line: %v", err)
	}

	if got != (readiness{Addr: "127.0.0.1:8080", TLS: false}) {
		t.Fatalf("readiness = %+v", got)
	}
}

func TestAnnounceToWithoutAPipeIsANoOp(t *testing.T) {
	announceTo(nil, "127.0.0.1:8080", false)
}
