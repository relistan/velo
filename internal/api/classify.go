package api

import (
	"errors"

	"velo/internal/auth"
	"velo/internal/imapc"
	"velo/internal/netguard"
	"velo/internal/signin"
)

// Failure is one user-facing error response: an HTTP status, a stable machine
// code (the SPA and goldens bind to it) and a message written to be shown to the
// user (SPEC.md §14.1). A mail server's own error text is never forwarded.
type Failure struct {
	Status  int
	Code    string
	Message string
}

// Classify maps a sign-in error to the single response Velo returns for it. It
// is the only place that decides an error's status, code and message, so a new
// failure path elsewhere cannot invent its own (plan §2.3). It returns the
// internal-error row for anything it does not recognise.
//
// Every credential refusal from any server, for any reason, and a tripped
// failure limit all collapse to one opaque 401; only an exhausted IP request
// window is a 429. Connection, TLS, STARTTLS and capability failures are
// specific and safe to show, because they say nothing about the account
// (SPEC.md §5.1.5, §5.4).
func Classify(err error) Failure {
	switch {
	case errors.Is(err, signin.ErrWrongCredentials):
		return Failure{Status: 401, Code: "invalid_credentials", Message: "Wrong username or password"}
	case errors.Is(err, signin.ErrRateLimited):
		return Failure{Status: 429, Code: "rate_limited",
			Message: "Too many sign-in attempts. Please wait a few minutes and try again."}
	case errors.Is(err, signin.ErrCustomServersDisabled):
		return Failure{Status: 400, Code: "custom_servers_disabled",
			Message: "This Vélo does not allow custom mail servers."}
	case errors.Is(err, signin.ErrInvalidRequest):
		return Failure{Status: 400, Code: "invalid_request",
			Message: "Please fill in your username, password and server details."}
	case errors.Is(err, auth.ErrInvalidSMTPUsername):
		return Failure{Status: 400, Code: "invalid_request",
			Message: "That sending username isn't valid."}
	case errors.Is(err, netguard.ErrRefused):
		return Failure{Status: 400, Code: "server_refused",
			Message: "Vélo can't connect to that server."}
	case errors.Is(err, netguard.ErrCertificate):
		return Failure{Status: 502, Code: "certificate",
			Message: "Couldn't verify the server's certificate."}
	case errors.Is(err, imapc.ErrNoSTARTTLS):
		return Failure{Status: 502, Code: "starttls",
			Message: "This server doesn't support STARTTLS."}
	case errors.Is(err, imapc.ErrMissingCapability):
		return Failure{Status: 502, Code: "capabilities",
			Message: "This server is missing features Vélo needs to keep your mail safe (MOVE or UIDPLUS)."}
	case errors.Is(err, signin.ErrTimeout):
		return Failure{Status: 502, Code: "server_unreachable",
			Message: "The mail server took too long to respond."}
	case errors.Is(err, netguard.ErrDial):
		return Failure{Status: 502, Code: "server_unreachable",
			Message: "Couldn't connect to the mail server."}
	case errors.Is(err, netguard.ErrHandshake):
		return Failure{Status: 502, Code: "server_unreachable",
			Message: "Couldn't establish a secure connection to the server."}
	default:
		return Failure{Status: 500, Code: "internal", Message: "Something went wrong on Vélo's side."}
	}
}
