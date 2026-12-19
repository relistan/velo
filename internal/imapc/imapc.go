// Package imapc is Velo's thin wrapper over go-imap (SPEC.md §2, §3): the one
// package that imports the IMAP library, so a library change touches only here.
//
// 005 uses it to sign a user in: dial through the network guard, secure the
// connection, LOGIN and read the server's capabilities, then close. Later items
// grow it (008 adds a connection pool and the full IMAP contract; 019 reuses
// CheckRequired for the action planner's capability predicate).
//
// The package never logs, and never forwards a mail server's own error text to
// the user: every failure is one of the sentinels here or a netguard sentinel,
// so a single classifier (signin.Classify) owns every user-facing message
// (TESTING.md §8.2, P2).
package imapc

import (
	"context"
	"errors"
	"sort"
)

// Security is a mail connection's transport mode (SPEC.md §6.1).
type Security string

const (
	// SecurityTLS is implicit TLS on connect (IMAP port 993).
	SecurityTLS Security = "tls"
	// SecurityStartTLS is a plaintext connection upgraded with STARTTLS
	// (port 143); authentication is never attempted before the upgrade.
	SecurityStartTLS Security = "starttls"
	// SecurityNone is plaintext, allowed only in dev on a loopback host
	// (SPEC.md §4). It is never offered in the UI.
	SecurityNone Security = "none"
)

// Valid reports whether s is one of the three known modes.
func (s Security) Valid() bool {
	return s == SecurityTLS || s == SecurityStartTLS || s == SecurityNone
}

// Config is one IMAP endpoint to dial. Trusted marks the operator's default
// server: it skips the network guard's host/port/address checks but is still
// verified (SPEC.md §6.3). A user-entered server is always untrusted.
type Config struct {
	Host     string
	Port     int
	Security Security
	Trusted  bool
}

// Factory dials an IMAP server and returns a connection whose greeting has been
// read. It is the boundary the sign-in service and its fakes share.
type Factory interface {
	Dial(ctx context.Context, cfg Config) (Conn, error)
}

// Conn is one IMAP connection. Close releases it; it is safe to call more than
// once.
type Conn interface {
	// Login authenticates with LOGIN. A server refusal is ErrAuthFailed; a
	// transport failure is returned unchanged so netguard sentinels survive.
	Login(ctx context.Context, username, password string) error
	// Capabilities returns the capabilities advertised after login. It is only
	// meaningful once Login has succeeded.
	Capabilities() Capabilities
	// Close closes the connection and its underlying socket.
	Close() error
}

// Capabilities is the SPEC.md §6.4 capability slice Velo reasons about, plus
// the raw advertised tokens. The booleans are the library's view: an
// IMAP4rev2 server implies MOVE and UIDPLUS even when it does not list them.
type Capabilities struct {
	Rev1       bool
	Rev2       bool
	Move       bool
	UIDPlus    bool
	Idle       bool
	Condstore  bool
	Qresync    bool
	SpecialUse bool
	// Raw is the advertised capability list, sorted, for diagnostics and for
	// later items (008) that need a token Velo does not model.
	Raw []string
}

var (
	// ErrAuthFailed reports that the server refused the credentials. Every
	// reason collapses to this one value: the response never says why
	// (SPEC.md §5.1.5).
	ErrAuthFailed = errors.New("imapc: authentication failed")
	// ErrMissingCapability reports that the server lacks a capability Velo
	// requires (SPEC.md §6.4).
	ErrMissingCapability = errors.New("imapc: server is missing a required capability")
	// ErrNoSTARTTLS reports that the server did not offer STARTTLS when it was
	// required (SPEC.md §6.1). Nothing is sent on the plaintext connection.
	ErrNoSTARTTLS = errors.New("imapc: server does not support STARTTLS")
	// ErrMalformedResponse reports that a server response could not be decoded
	// (a BODYSTRUCTURE with a NIL field where a list is required, for example).
	// The go-imap client tears the connection down on a decode error, so the
	// lane must be redialled before the next command (velo-4og).
	ErrMalformedResponse = errors.New("imapc: malformed server response")
)

// CheckRequired applies the SPEC.md §6.4 gate to a server's capabilities: it
// must speak IMAP4rev1 or IMAP4rev2, and it must support MOVE or UIDPLUS so a
// move cannot disturb other messages. IMAP4rev2 folds MOVE and UIDPLUS in (RFC
// 9051), so a rev2 server passes the second test regardless of the raw tokens.
// It is pure: 019 reuses it.
func CheckRequired(c Capabilities) error {
	if !c.Rev1 && !c.Rev2 {
		return ErrMissingCapability
	}

	if !c.Move && !c.UIDPlus && !c.Rev2 {
		return ErrMissingCapability
	}

	return nil
}

// fromRaw derives Capabilities from a bare advertised-token list. It applies
// the IMAP4rev2 implications (rev2 folds in MOVE and UIDPLUS) so a rev2-only
// server passes CheckRequired, and it sorts Raw for deterministic output.
func fromRaw(raw []string) Capabilities {
	set := make(map[string]struct{}, len(raw))
	for _, token := range raw {
		set[token] = struct{}{}
	}

	has := func(token string) bool {
		_, ok := set[token]

		return ok
	}

	caps := Capabilities{
		Rev1:       has("IMAP4rev1"),
		Rev2:       has("IMAP4rev2"),
		Move:       has("MOVE"),
		UIDPlus:    has("UIDPLUS"),
		Idle:       has("IDLE"),
		Condstore:  has("CONDSTORE"),
		Qresync:    has("QRESYNC"),
		SpecialUse: has("SPECIAL-USE"),
	}

	// IMAP4rev2 folds several extensions in; MOVE and UIDPLUS are the two the
	// gate cares about (RFC 9051).
	if caps.Rev2 {
		caps.Move = true
		caps.UIDPlus = true
	}

	sorted := append([]string(nil), raw...)
	sort.Strings(sorted)
	caps.Raw = sorted

	return caps
}
