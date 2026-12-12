// Package discover answers the pre-auth server prefill (SPEC.md §5.1.2,
// §14.2) from RFC 6186 SRV records. It performs no dialing and no HTTP: the
// resolver is injected (TESTING.md §4.5), so the unit tier scripts DNS
// without touching the network.
//
// It is deliberately small and total: every malformed input, DNS error or
// empty answer collapses to "nothing found", because §14.2 promises an answer
// that never distinguishes an unknown domain from a domain with no records.
package discover

import (
	"context"
	"net"
	"sort"
	"strings"
)

// Security is the connection mode implied by the SRV record that answered. It
// is part of the response (plan §2.5) so the browser never has to guess the
// mode from a port.
type Security string

const (
	// SecurityTLS is implicit TLS, from an `_imaps` or `_submissions` record.
	SecurityTLS Security = "tls"
	// SecurityStartTLS is a plaintext connection upgraded with STARTTLS, from
	// an `_imap` or `_submission` record.
	SecurityStartTLS Security = "starttls"
)

// Resolver is the slice of DNS discovery needs, satisfied by *net.Resolver and
// by a fake. It matches net.Resolver.LookupSRV.
type Resolver interface {
	LookupSRV(ctx context.Context, service, proto, name string) (cname string, addrs []*net.SRV, err error)
}

// Endpoint is one resolved mail server.
type Endpoint struct {
	Host     string
	Port     int
	Security Security
}

// Result is the prefill answer: either endpoint may be nil when no record
// resolved.
type Result struct {
	IMAP *Endpoint
	SMTP *Endpoint
}

// Service resolves RFC 6186 SRV records.
type Service struct {
	resolver Resolver
}

// New builds a discovery service over the given resolver.
func New(resolver Resolver) *Service {
	return &Service{resolver: resolver}
}

// serviceSpec is one RFC 6186 lookup: the service label and the connection
// mode it implies.
type serviceSpec struct {
	service  string
	security Security
}

// Lookup resolves the IMAP and SMTP endpoints for email's domain. The secure
// (implicit-TLS) record is preferred over its STARTTLS sibling, so record
// ordering can never downgrade the mode (SPEC.md §5.1.2, §6.1). A malformed
// email or single-label domain yields an empty Result without any lookup.
func (s *Service) Lookup(ctx context.Context, email string) Result {
	domain, ok := domainOf(email)
	if !ok {
		return Result{}
	}

	return Result{
		IMAP: s.find(ctx, domain, []serviceSpec{
			{service: "_imaps", security: SecurityTLS},
			{service: "_imap", security: SecurityStartTLS},
		}),
		SMTP: s.find(ctx, domain, []serviceSpec{
			{service: "_submissions", security: SecurityTLS},
			{service: "_submission", security: SecurityStartTLS},
		}),
	}
}

// find walks specs in order and returns the first endpoint a lookup resolves.
// A lookup error is treated as "no records here" and the next spec is tried,
// so a missing `_imaps` record still finds `_imap`.
func (s *Service) find(ctx context.Context, domain string, specs []serviceSpec) *Endpoint {
	for _, spec := range specs {
		_, addrs, err := s.resolver.LookupSRV(ctx, spec.service, "tcp", domain)
		if err != nil || len(addrs) == 0 {
			continue
		}

		rec := pick(addrs)
		if rec == nil {
			continue
		}

		host := strings.TrimSuffix(rec.Target, ".")
		if host == "" || rec.Port == 0 {
			continue
		}

		return &Endpoint{Host: host, Port: int(rec.Port), Security: spec.security}
	}

	return nil
}

// pick chooses a record deterministically: lowest priority first, then highest
// weight, then target and port, so a shuffled or map-ordered answer always
// yields the same endpoint.
func pick(addrs []*net.SRV) *net.SRV {
	sorted := make([]*net.SRV, 0, len(addrs))

	for _, addr := range addrs {
		if addr != nil {
			sorted = append(sorted, addr)
		}
	}

	if len(sorted) == 0 {
		return nil
	}

	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}

		if a.Weight != b.Weight {
			return a.Weight > b.Weight
		}

		if a.Target != b.Target {
			return a.Target < b.Target
		}

		return a.Port < b.Port
	})

	return sorted[0]
}

// domainOf extracts the lower-cased domain from a bare email address, or
// reports false for anything that is not "local@domain.tld". A single-label
// domain is refused: it is not a plausible mail domain and would turn the
// prefill into a resolver probe of local names. IDN normalisation is not done
// here; an unnormalised name simply fails to resolve.
func domainOf(email string) (string, bool) {
	email = strings.TrimSpace(email)

	at := strings.LastIndexByte(email, '@')
	if at <= 0 || at == len(email)-1 {
		return "", false
	}

	local, domain := email[:at], strings.ToLower(email[at+1:])
	if strings.ContainsRune(local, '@') || strings.ContainsAny(local, " \t\r\n") ||
		strings.ContainsAny(domain, " \t\r\n") {
		return "", false
	}

	if !strings.Contains(domain, ".") {
		return "", false
	}

	for _, label := range strings.Split(domain, ".") {
		if label == "" {
			return "", false
		}
	}

	return domain, true
}
