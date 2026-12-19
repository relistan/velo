package auth

import (
	"crypto/sha256"
	"net/netip"
	"sync"
	"testing"
	"time"

	"velo/internal/testsupport"
)

// testLimits is the SPEC §5.4 budget with a short window so tests can step over
// it in whole seconds.
func testLimits() Limits {
	return Limits{AccountFailures: 5, IPFailures: 20, IPRequests: 60, Window: 15 * time.Minute}
}

func ip(t *testing.T, s string) netip.Addr {
	t.Helper()

	addr, err := netip.ParseAddr(s)
	if err != nil {
		t.Fatalf("ParseAddr(%q): %v", s, err)
	}

	return addr
}

// TestAccountFailureThreshold proves the 5th account failure blocks and the 4th
// does not, and that another server (account string) stays separate.
func TestAccountFailureThreshold(t *testing.T) {
	t.Parallel()

	clock := testsupport.NewClock(t)
	l := NewLimiter(clock, testLimits())
	client := ip(t, "203.0.113.7")

	for i := 0; i < 4; i++ {
		l.Failed("imap.example.com|ann", client)
	}

	if d := l.Admit("imap.example.com|ann", client); d != Allow {
		t.Errorf("after 4 failures = %v, want Allow", d)
	}

	l.Failed("imap.example.com|ann", client) // 5th

	if d := l.Admit("imap.example.com|ann", client); d != Refuse {
		t.Errorf("after 5 failures = %v, want Refuse", d)
	}

	if d := l.Admit("other.example.com|ann", client); d != Allow {
		t.Errorf("another server = %v, want Allow (separate account key)", d)
	}
}

// TestIPFailureThreshold proves the 20th failure from one IP blocks that IP for
// every account, while another IP is unaffected.
func TestIPFailureThreshold(t *testing.T) {
	t.Parallel()

	clock := testsupport.NewClock(t)
	l := NewLimiter(clock, testLimits())
	attacker := ip(t, "203.0.113.7")
	victim := ip(t, "198.51.100.9")

	for i := 0; i < 20; i++ {
		// Vary the account so only the IP counter can trip.
		l.Failed("server|user-"+string(rune('a'+i)), attacker)
	}

	if d := l.Admit("server|someone-else", attacker); d != Refuse {
		t.Errorf("attacker after 20 IP failures = %v, want Refuse", d)
	}

	if d := l.Admit("server|victim", victim); d != Allow {
		t.Errorf("victim = %v, want Allow (different IP)", d)
	}
}

// TestRequestWindow proves the 61st request is RateLimited and a fresh window
// allows again.
func TestRequestWindow(t *testing.T) {
	t.Parallel()

	clock := testsupport.NewClock(t)
	l := NewLimiter(clock, testLimits())
	client := ip(t, "203.0.113.7")

	for i := 0; i < 60; i++ {
		if d := l.Admit("server|ann", client); d != Allow {
			t.Fatalf("request %d = %v, want Allow", i+1, d)
		}
	}

	if d := l.Admit("server|ann", client); d != RateLimited {
		t.Errorf("61st request = %v, want RateLimited", d)
	}

	clock.Advance(15 * time.Minute)

	if d := l.Admit("server|ann", client); d != Allow {
		t.Errorf("fresh window = %v, want Allow", d)
	}
}

// TestRefuseIsOpaque proves the account-limit and IP-limit answers are the same
// decision, and that a blocked failure limit beats an exhausted request window
// so the response never distinguishes them.
func TestRefuseIsOpaque(t *testing.T) {
	t.Parallel()

	clock := testsupport.NewClock(t)

	// Account-blocked limiter.
	byAccount := NewLimiter(clock, testLimits())
	client := ip(t, "203.0.113.7")

	for i := 0; i < 5; i++ {
		byAccount.Failed("server|ann", client)
	}

	// IP-blocked limiter (a different IP and account).
	byIP := NewLimiter(clock, testLimits())
	other := ip(t, "203.0.113.8")

	for i := 0; i < 20; i++ {
		byIP.Failed("server|user-"+string(rune('a'+i)), other)
	}

	if a, b := byAccount.Admit("server|ann", client), byIP.Admit("server|x", other); a != b || a != Refuse {
		t.Errorf("account-limit = %v, IP-limit = %v, want both Refuse", a, b)
	}

	// Exhaust the request window on an already-blocked account: still Refuse,
	// not RateLimited.
	exhausted := NewLimiter(clock, testLimits())

	for i := 0; i < 5; i++ {
		exhausted.Failed("server|ann", client)
	}

	for i := 0; i < 60; i++ {
		exhausted.Admit("server|ann", client)
	}

	if d := exhausted.Admit("server|ann", client); d != Refuse {
		t.Errorf("blocked account with exhausted window = %v, want Refuse", d)
	}
}

// TestSucceededClears proves a successful sign-in clears the account counter
// but not the IP counter.
func TestSucceededClears(t *testing.T) {
	t.Parallel()

	clock := testsupport.NewClock(t)
	l := NewLimiter(clock, testLimits())
	client := ip(t, "203.0.113.7")

	for i := 0; i < 4; i++ {
		l.Failed("server|ann", client)
	}

	l.Succeeded("server|ann", client)

	// Four more failures would have tripped the 5-limit had the counter not
	// cleared; instead it is four again.
	for i := 0; i < 4; i++ {
		l.Failed("server|ann", client)
	}

	if d := l.Admit("server|ann", client); d != Allow {
		t.Errorf("after Succeeded reset = %v, want Allow", d)
	}
}

// TestWindowRolls proves a failure window older than the window resets, so
// failures spread across windows do not accumulate.
func TestWindowRolls(t *testing.T) {
	t.Parallel()

	clock := testsupport.NewClock(t)
	l := NewLimiter(clock, testLimits())
	client := ip(t, "203.0.113.7")

	for i := 0; i < 4; i++ {
		l.Failed("server|ann", client)
	}

	clock.Advance(16 * time.Minute)

	for i := 0; i < 4; i++ {
		l.Failed("server|ann", client)
	}

	if d := l.Admit("server|ann", client); d != Allow {
		t.Errorf("after a window roll = %v, want Allow", d)
	}
}

// TestSweep proves Sweep drops elapsed request and failure entries and keeps
// live ones.
func TestSweep(t *testing.T) {
	t.Parallel()

	clock := testsupport.NewClock(t)
	l := NewLimiter(clock, testLimits())
	stale := ip(t, "203.0.113.7")
	fresh := ip(t, "203.0.113.8")

	l.Admit("server|stale", stale)
	l.Failed("server|stale", stale)
	l.Admit("server|fresh", fresh)
	l.Failed("server|fresh", fresh)

	// Drop only the stale entries by advancing past their window, then bumping
	// the fresh ones into a new window.
	clock.Advance(20 * time.Minute)
	l.Admit("server|fresh", fresh)
	l.Failed("server|fresh", fresh)

	l.Sweep(clock.Now())

	l.mu.Lock()
	defer l.mu.Unlock()

	if _, ok := l.requests[stale]; ok {
		t.Error("Sweep kept an elapsed request window")
	}

	if _, ok := l.accountFailures[accountKey("server|stale")]; ok {
		t.Error("Sweep kept an elapsed account failure window")
	}

	if _, ok := l.ipFailures[stale]; ok {
		t.Error("Sweep kept an elapsed IP failure window")
	}

	if _, ok := l.requests[fresh]; !ok {
		t.Error("Sweep dropped a live request window")
	}

	if _, ok := l.ipFailures[fresh]; !ok {
		t.Error("Sweep dropped a live IP failure window")
	}
}

// TestDisabledLimits proves a zero threshold disables that limit.
func TestDisabledLimits(t *testing.T) {
	t.Parallel()

	clock := testsupport.NewClock(t)
	l := NewLimiter(clock, Limits{Window: time.Minute})
	client := ip(t, "203.0.113.7")

	for i := 0; i < 100; i++ {
		l.Failed("server|ann", client)
	}

	if d := l.Admit("server|ann", client); d != Allow {
		t.Errorf("all limits disabled = %v, want Allow", d)
	}
}

// TestLimiterConcurrent proves concurrent Admit/Failed/Succeeded are race-free
// and keep the maps consistent (run under -race).
func TestLimiterConcurrent(t *testing.T) {
	t.Parallel()

	clock := testsupport.NewClock(t)
	l := NewLimiter(clock, testLimits())

	var wg sync.WaitGroup

	for i := 0; i < 40; i++ {
		wg.Add(1)

		go func(n int) {
			defer wg.Done()

			client := ip(t, "203.0.113."+string(rune('0'+n%10)))
			l.Admit("server|ann", client)
			l.Failed("server|ann", client)
			l.Succeeded("server|ann", client)
			l.Sweep(clock.Now())
		}(i)
	}

	wg.Wait()
}

// TestAdmitRequest proves the discover-facing limiter counts only the per-IP
// request window, rolls it on the injected clock, and never returns Refuse
// (SPEC.md §5.4, §14.2).
func TestAdmitRequest(t *testing.T) {
	t.Parallel()

	clock := testsupport.NewClock(t)
	l := NewLimiter(clock, testLimits())
	client := ip(t, "203.0.113.7")

	for i := 0; i < 60; i++ {
		if d := l.AdmitRequest(client); d != Allow {
			t.Fatalf("request %d = %v, want Allow", i+1, d)
		}
	}

	if d := l.AdmitRequest(client); d != RateLimited {
		t.Errorf("61st request = %v, want RateLimited", d)
	}

	clock.Advance(15 * time.Minute)

	if d := l.AdmitRequest(client); d != Allow {
		t.Errorf("fresh window = %v, want Allow", d)
	}

	// A failure limit tripped on the same IP must not turn AdmitRequest into a
	// Refuse: discover has no account to protect.
	for i := 0; i < 20; i++ {
		l.Failed("server|user", client)
	}

	if d := l.AdmitRequest(client); d == Refuse {
		t.Errorf("AdmitRequest = Refuse after failures, want only Allow/RateLimited")
	}

	// Another IP is untouched by the first IP's request window.
	if d := l.AdmitRequest(ip(t, "198.51.100.9")); d != Allow {
		t.Errorf("other IP = %v, want Allow", d)
	}
}

// TestAdmitRequestDisabled proves a zero IPRequests limit disables the discover
// window, mirroring Admit.
func TestAdmitRequestDisabled(t *testing.T) {
	t.Parallel()

	clock := testsupport.NewClock(t)
	l := NewLimiter(clock, Limits{Window: time.Minute})
	client := ip(t, "203.0.113.7")

	for i := 0; i < 100; i++ {
		if d := l.AdmitRequest(client); d != Allow {
			t.Fatalf("request %d = %v, want Allow (disabled window)", i+1, d)
		}
	}
}

// sessionKey builds a deterministic session key for the per-session limiter.
func sessionKey(b byte) [sha256.Size]byte {
	var k [sha256.Size]byte
	for i := range k {
		k[i] = b
	}

	return k
}

// sessionLimits is the SPEC §16 per-session allowance: 50 requests/s, bursts of
// 100.
func sessionLimits() Limits {
	l := testLimits()
	l.SessionRate = 50
	l.SessionBurst = 100

	return l
}

// TestSessionLimiterAllowsBurstThenRefuses proves the first burst of 100 is
// allowed and the next request in the same instant is refused.
func TestSessionLimiterAllowsBurstThenRefuses(t *testing.T) {
	t.Parallel()

	clock := testsupport.NewClock(t)
	l := NewLimiter(clock, sessionLimits())
	key := sessionKey(0x01)

	for i := 0; i < 100; i++ {
		if !l.AdmitSession(key) {
			t.Fatalf("request %d = refused, want allowed within the burst", i+1)
		}
	}

	if l.AdmitSession(key) {
		t.Error("101st request in the same instant = allowed, want refused")
	}
}

// TestSessionLimiterRefills proves a drained bucket stays drained until the
// clock advances, then refills exactly at the sustained rate.
func TestSessionLimiterRefills(t *testing.T) {
	t.Parallel()

	clock := testsupport.NewClock(t)
	l := NewLimiter(clock, sessionLimits())
	key := sessionKey(0x02)

	for i := 0; i < 100; i++ {
		l.AdmitSession(key)
	}

	if l.AdmitSession(key) {
		t.Fatal("drained bucket allowed a request with no time passing")
	}

	// 200 ms at 50/s refills exactly 10 tokens.
	clock.Advance(200 * time.Millisecond)

	for i := 0; i < 10; i++ {
		if !l.AdmitSession(key) {
			t.Fatalf("refilled request %d = refused, want allowed", i+1)
		}
	}

	if l.AdmitSession(key) {
		t.Error("11th refilled request = allowed, want refused (only 10 refilled)")
	}

	// The bucket never refills beyond its burst.
	clock.Advance(time.Hour)

	for i := 0; i < 100; i++ {
		if !l.AdmitSession(key) {
			t.Fatalf("post-hour request %d = refused, want allowed up to the burst", i+1)
		}
	}

	if l.AdmitSession(key) {
		t.Error("post-hour 101st request = allowed, want refused (burst is the cap)")
	}
}

// TestSessionLimiterPerSessionIsolation proves one session's exhaustion never
// refuses another session, including a second session of the same user.
func TestSessionLimiterPerSessionIsolation(t *testing.T) {
	t.Parallel()

	clock := testsupport.NewClock(t)
	l := NewLimiter(clock, sessionLimits())
	exhausted := sessionKey(0x03)
	other := sessionKey(0x04)

	for i := 0; i < 101; i++ {
		l.AdmitSession(exhausted)
	}

	if l.AdmitSession(exhausted) {
		t.Fatal("exhausted session = allowed, want refused")
	}

	if !l.AdmitSession(other) {
		t.Error("a different session = refused, want allowed (independent buckets)")
	}
}

// TestSessionLimiterSweep proves Sweep drops a bucket that has had long enough to
// refill to full, and keeps a recently used one.
func TestSessionLimiterSweep(t *testing.T) {
	t.Parallel()

	clock := testsupport.NewClock(t)
	l := NewLimiter(clock, sessionLimits())
	stale := sessionKey(0x05)
	fresh := sessionKey(0x06)

	l.AdmitSession(stale)

	// Two seconds fully refills a 100/50 bucket; keep the fresh one recent.
	clock.Advance(2 * time.Second)
	l.AdmitSession(fresh)

	l.Sweep(clock.Now())

	l.mu.Lock()
	defer l.mu.Unlock()

	if _, ok := l.sessions[stale]; ok {
		t.Error("Sweep kept a fully refilled session bucket")
	}

	if _, ok := l.sessions[fresh]; !ok {
		t.Error("Sweep dropped a just-used session bucket")
	}
}

// TestSessionLimiterDisabled proves a zero rate disables the allowance, so the
// sign-in-only limits stay usable without a bucket.
func TestSessionLimiterDisabled(t *testing.T) {
	t.Parallel()

	clock := testsupport.NewClock(t)
	l := NewLimiter(clock, testLimits())
	key := sessionKey(0x07)

	for i := 0; i < 1000; i++ {
		if !l.AdmitSession(key) {
			t.Fatalf("request %d = refused with a disabled session allowance", i+1)
		}
	}
}
