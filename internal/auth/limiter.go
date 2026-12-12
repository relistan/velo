package auth

import (
	"crypto/sha256"
	"net/netip"
	"sync"
	"time"
)

// Decision is the limiter's answer to Admit. Refuse is deliberately the same
// answer a wrong password produces, so the response never says which limit
// fired (SPEC §5.4); only an exhausted request window is distinguishable, as a
// 429 at the API edge.
type Decision int

const (
	// Allow lets the attempt through.
	Allow Decision = iota
	// Refuse blocks the attempt under a failure limit, with the generic message.
	Refuse
	// RateLimited blocks the attempt under the request window (HTTP 429).
	RateLimited
)

// Limits are the SPEC §5.4 budgets. Window is the fixed window for every count
// and the duration of a block.
type Limits struct {
	AccountFailures int
	IPFailures      int
	IPRequests      int
	Window          time.Duration
}

// DefaultLimits returns the SPEC §5.4 numbers: 5 account failures, 20 IP
// failures and 60 sign-in requests per 15 minutes.
func DefaultLimits() Limits {
	return Limits{
		AccountFailures: 5,
		IPFailures:      20,
		IPRequests:      60,
		Window:          15 * time.Minute,
	}
}

// failureWindow counts failures behind one key within a fixed window and,
// once the threshold is crossed, blocks the key for a full window from the
// breach.
type failureWindow struct {
	count        int
	start        time.Time
	blockedUntil time.Time
}

// requestWindow counts requests from one IP within a fixed window.
type requestWindow struct {
	count int
	start time.Time
}

// Limiter enforces the sign-in brute-force limits in memory (SPEC §5.4). It is
// safe for concurrent use (one mutex) and owns no goroutine: 005/007 call Sweep
// from a ticker, and a forgotten ticker costs memory, never correctness.
type Limiter struct {
	clock  Clock
	limits Limits

	mu              sync.Mutex
	accountFailures map[[sha256.Size]byte]*failureWindow
	ipFailures      map[netip.Addr]*failureWindow
	requests        map[netip.Addr]*requestWindow
}

// NewLimiter builds a limiter with the given clock and limits.
func NewLimiter(clock Clock, limits Limits) *Limiter {
	return &Limiter{
		clock:           clock,
		limits:          limits,
		accountFailures: make(map[[sha256.Size]byte]*failureWindow),
		ipFailures:      make(map[netip.Addr]*failureWindow),
		requests:        make(map[netip.Addr]*requestWindow),
	}
}

// Admit counts a sign-in request from ip against the request window, then
// refuses if either failure block is active (Refuse) or the request window is
// exhausted (RateLimited). A blocked failure limit wins over an exhausted
// request window, so the answer stays opaque.
func (l *Limiter) Admit(account string, ip netip.Addr) Decision {
	ip = ip.Unmap()

	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.clock.Now()

	exhausted := l.countRequest(ip, now)

	if l.blocked(l.accountFailures[accountKey(account)], now) ||
		l.blocked(l.ipFailures[ip], now) {
		return Refuse
	}

	if exhausted {
		return RateLimited
	}

	return Allow
}

// AdmitRequest counts a non-sign-in request from ip against the §5.4 per-IP
// request window and reports only whether it is exhausted. It never returns
// Refuse: RFC 6186 discovery authenticates nobody, so the account and IP
// failure limits do not apply (SPEC.md §5.4, §14.2). It shares the request map
// with Admit, so a discover call is also counted when the same browser then
// tries to sign in.
func (l *Limiter) AdmitRequest(ip netip.Addr) Decision {
	ip = ip.Unmap()

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.countRequest(ip, l.clock.Now()) {
		return RateLimited
	}

	return Allow
}

// Failed records one failed sign-in for the account and the IP, blocking each
// key for a full window once its threshold is crossed.
func (l *Limiter) Failed(account string, ip netip.Addr) {
	ip = ip.Unmap()

	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.clock.Now()

	l.bump(l.accountFailures, accountKey(account), l.limits.AccountFailures, now)
	l.bumpIP(l.ipFailures, ip, l.limits.IPFailures, now)
}

// Succeeded clears the account's failure counter (a successful sign-in is not
// held hostage by earlier failures); the IP counter is left alone, since it
// spans many accounts.
func (l *Limiter) Succeeded(account string, ip netip.Addr) {
	l.mu.Lock()
	defer l.mu.Unlock()

	delete(l.accountFailures, accountKey(account))
}

// Sweep drops request and failure entries that are past their window and no
// longer blocked, keeping the maps bounded (SPEC §5.4).
func (l *Limiter) Sweep(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()

	for ip, w := range l.requests {
		if !now.Before(w.start.Add(l.limits.Window)) {
			delete(l.requests, ip)
		}
	}

	for k, w := range l.accountFailures {
		if !now.Before(w.start.Add(l.limits.Window)) && !w.blockedUntil.After(now) {
			delete(l.accountFailures, k)
		}
	}

	for ip, w := range l.ipFailures {
		if !now.Before(w.start.Add(l.limits.Window)) && !w.blockedUntil.After(now) {
			delete(l.ipFailures, ip)
		}
	}
}

// countRequest rolls the IP's request window if needed, increments it and
// reports whether it is now exhausted. A zero IPRequests limit disables the
// request window.
func (l *Limiter) countRequest(ip netip.Addr, now time.Time) bool {
	if l.limits.IPRequests <= 0 {
		return false
	}

	w := l.requests[ip]
	if w == nil || !now.Before(w.start.Add(l.limits.Window)) {
		w = &requestWindow{start: now}
		l.requests[ip] = w
	}

	w.count++

	return w.count > l.limits.IPRequests
}

// bump increments one account failure window. A zero threshold disables it.
func (l *Limiter) bump(
	m map[[sha256.Size]byte]*failureWindow, key [sha256.Size]byte, threshold int, now time.Time,
) {
	if threshold <= 0 {
		return
	}

	w := m[key]
	if w == nil {
		w = &failureWindow{}
		m[key] = w
	}

	l.advance(w, threshold, now)
}

// bumpIP increments one IP failure window.
func (l *Limiter) bumpIP(m map[netip.Addr]*failureWindow, key netip.Addr, threshold int, now time.Time) {
	if threshold <= 0 {
		return
	}

	w := m[key]
	if w == nil {
		w = &failureWindow{}
		m[key] = w
	}

	l.advance(w, threshold, now)
}

// advance rolls a fixed window anchored at its first event, counts the new
// failure, and blocks the key for a full window once the threshold is reached.
// An existing block is left to expire by time, never cleared by a window roll.
func (l *Limiter) advance(w *failureWindow, threshold int, now time.Time) {
	if !now.Before(w.start.Add(l.limits.Window)) {
		w.count = 0
		w.start = now
	}

	w.count++

	if w.count >= threshold {
		w.blockedUntil = now.Add(l.limits.Window)
	}
}

// blocked reports whether w exists and is still blocked at now.
func (l *Limiter) blocked(w *failureWindow, now time.Time) bool {
	return w != nil && now.Before(w.blockedUntil)
}

// accountKey is sha256(account), so no username or server identity is held in
// the map (P2/P4). The caller passes "server identity + username".
func accountKey(account string) [sha256.Size]byte {
	return sha256.Sum256([]byte(account))
}
