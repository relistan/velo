package compose

import (
	"encoding/hex"
	"io"
	"strconv"
	"sync"
)

// ids is the production IDSource: it draws bytes from an injected io.Reader
// (the process random source, filled by cmd/velo) for Message-IDs and
// boundaries. It never reads crypto/rand directly and never reads the clock
// (depguard's no-direct-randomness and the injected-dependencies rule).
type ids struct {
	mu  sync.Mutex
	r   io.Reader
	seq uint64
}

// NewIDs returns an IDSource that reads randomness from r. It is the only
// constructor production uses; tests inject their own deterministic IDSource
// rather than reaching into this one.
func NewIDs(r io.Reader) IDSource {
	return &ids{r: r}
}

// token returns n bytes of hex, or a per-instance counter if the reader ran
// dry or errored. The counter keeps a degenerate reader from producing a
// Message-ID collision or an empty boundary.
func (s *ids) token(n int) string {
	buf := make([]byte, n)
	if _, err := io.ReadFull(s.r, buf); err == nil {
		return hex.EncodeToString(buf)
	}

	s.seq++

	return "fallback" + strconv.FormatUint(s.seq, 10)
}

// MessageID returns a Message-ID local part plus the sender's domain, without
// angle brackets ("<random@from-domain>", SPEC §12.2). The domain comes from
// the From address so the id names a host that can be resolved.
func (s *ids) MessageID(domain string) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	// A bare id ("token@") is rejected by every parser, so an empty domain
	// falls back to the reserved name Build itself uses.
	if domain == "" {
		domain = "localhost"
	}

	return s.token(16) + "@" + domain
}

// Boundary returns a multipart boundary token.
func (s *ids) Boundary() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return "velo-" + s.token(12)
}
