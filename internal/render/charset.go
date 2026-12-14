package render

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"github.com/emersion/go-message/charset"
	"github.com/gogs/chardet"
)

// maxSniffSample bounds how many bytes the charset detector sees. A charset is
// decided from a small prefix; reading the whole body to guess is wasteful and
// lets an attacker steer detection with a long tail.
const maxSniffSample = 4096

// decodeText turns one text part's bytes into valid UTF-8.
//
// go-message decodes a declared charset to UTF-8 for us (the go-message/charset
// package is imported for exactly this). So by the time a part's body reaches
// here it is normally already UTF-8: valid UTF-8 passes straight through, with
// no second decode that would mojibake it. The only bodies that are not valid
// UTF-8 are those whose declared charset was unknown (go-message left the raw
// bytes) or absent on non-UTF-8 bytes; those fall back to a bounded chardet
// sniff (SPEC §13.1). A body that still cannot be decoded is made valid UTF-8
// with replacement characters rather than rejected: an unknown charset is
// renderable, not an error.
func decodeText(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}

	if utf8.Valid(raw) {
		return string(raw)
	}

	return sniffAndDecode(raw)
}

// sniffAndDecode detects the charset from a bounded prefix and decodes the
// whole body with it. It never fails: an undetectable or undecodable body is
// returned as valid UTF-8 with replacement characters.
func sniffAndDecode(raw []byte) string {
	sample := raw
	if len(sample) > maxSniffSample {
		sample = sample[:maxSniffSample]
	}

	if res, err := chardet.NewTextDetector().DetectBest(sample); err == nil && res != nil && res.Charset != "" {
		if decoded, ok := decodeWith(res.Charset, raw); ok {
			return decoded
		}
	}

	return strings.ToValidUTF8(string(raw), "\uFFFD")
}

// decodeWith decodes raw using the named charset's reader. It returns ok=false
// when the charset is unknown or the decoder errors.
func decodeWith(name string, raw []byte) (string, bool) {
	r, err := charset.Reader(name, bytes.NewReader(raw))
	if err != nil {
		return "", false
	}

	out, err := readAllString(r)
	if err != nil {
		return "", false
	}

	return out, true
}
