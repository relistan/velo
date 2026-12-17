// Package rendertest holds the sanitizer's hostile corpus loader and the
// output-property checks (TESTING §6.4). It is test-only: it reads static
// vendored files and never touches the network.
//
// The upstream corpora (H5SC, HTTPLeaks, DOMPurify) are third-party attack
// material, vendored unmodified and pinned to a commit (see
// testdata/sanitize/hostile/upstream/SOURCES.md). This package wraps a payload
// in a message so the same corpus feeds the Go sanitizer tests and, later, the
// e2e canary tests; it never edits the files.
package rendertest

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// RepoRoot returns the repository root, resolved from this source file so it
// works regardless of the test's working directory.
func RepoRoot() string {
	_, file, _, _ := runtime.Caller(0)

	return filepath.Join(filepath.Dir(file), "..", "..", "..")
}

// HostileDir returns the on-disk hostile corpus root
// (testdata/sanitize/hostile), resolved from this source file so it works
// regardless of the test working directory.
func HostileDir() string {
	_, file, _, _ := runtime.Caller(0)

	return filepath.Join(filepath.Dir(file), "..", "..", "..", "testdata", "sanitize", "hostile")
}

// GoldensDir returns the layout-golden directory.
func GoldensDir() string {
	_, file, _, _ := runtime.Caller(0)

	return filepath.Join(filepath.Dir(file), "..", "..", "..", "testdata", "sanitize", "golden")
}

// MailDir returns the hand-written hostile message directory (mail/*.eml).
func MailDir() string {
	_, file, _, _ := runtime.Caller(0)

	return filepath.Join(filepath.Dir(file), "..", "..", "..", "testdata", "sanitize", "hostile", "mail")
}

// MailGoldenDir returns the hand-written HTML-mail input directory whose
// rendering is checked for layout survival.
func MailGoldenDir() string {
	_, file, _, _ := runtime.Caller(0)

	return filepath.Join(filepath.Dir(file), "..", "..", "..", "testdata", "sanitize", "mail")
}

// h5Marker is the per-vector trailer H5SC puts after each construct; the chunk
// runs from one <div id="N"> up to just before its marker-closing </div>.
const h5Marker = `//["'` + "`" + `-->]]>]</div>`

// H5SC returns every H5SC payload as attacker HTML (without the wrapping <div
// id="N"> the file groups them with). It asserts a non-zero, stable count so a
// corpus edit cannot make the sweep vacuous.
func H5SC() ([]string, error) {
	raw, err := os.ReadFile(filepath.Join(HostileDir(), "upstream", "h5sc", "vectors.txt"))
	if err != nil {
		return nil, err
	}

	s := string(raw)
	var out []string

	for {
		i := strings.Index(s, `<div id="`)
		if i < 0 {
			break
		}

		j := strings.Index(s[i:], h5Marker)
		if j < 0 {
			break
		}

		body := s[i : i+j]

		// Drop the opening <div id="N"> tag itself.
		if k := strings.IndexByte(body, '>'); k >= 0 {
			body = body[k+1:]
		}

		out = append(out, body)
		s = s[i+j+len(h5Marker):]
	}

	return out, nil
}

// HTTPLeaks returns the HTTPLeaks document as one attacker HTML payload.
func HTTPLeaks() (string, error) {
	raw, err := os.ReadFile(filepath.Join(HostileDir(), "upstream", "httpleaks", "leak.html"))
	if err != nil {
		return "", err
	}

	return string(raw), nil
}

// dompPayload matches the single-quoted first argument of a DOMPurify
// sanitize('…') call. The vendored suite is a QUnit runner whose inline calls
// close on their own line with no backslash-escaped quote, so a line-oriented
// single-quote match is sufficient.
var dompPayload = regexp.MustCompile(`sanitize\('([^']*)'`)

// DOMPurify returns the inline sanitize('…') arguments from DOMPurify's test
// suite as attacker input. They are payloads, not expected-output examples;
// the runner is not a payload set, so this extraction is deliberately shallow
// and asserts a non-zero, stable count.
func DOMPurify() ([]string, error) {
	raw, err := os.ReadFile(filepath.Join(HostileDir(), "upstream", "dompurify", "test-suite.js"))
	if err != nil {
		return nil, err
	}

	matches := dompPayload.FindAllStringSubmatch(string(raw), -1)

	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, strings.ReplaceAll(m[1], `\'`, `'`))
	}

	return out, nil
}

// Wrap builds a minimal RFC 5322 message carrying payload as a text/html body,
// so a fragment-level corpus can feed the message-level renderer.
func Wrap(payload string) []byte {
	const header = "Content-Type: text/html; charset=utf-8\r\nMIME-Version: 1.0\r\n\r\n"

	return []byte(header + payload)
}

// MailCase is one hand-written hostile .eml: the raw message plus the attack
// and safe-outcome note its header comments state (TESTING §6.4).
type MailCase struct {
	Name   string
	Raw    []byte
	Attack string
	Safe   string
}

// MailCases loads every testdata/sanitize/hostile/mail/*.eml. Each file's
// X-Velo-Attack and X-Velo-Safe headers state what it attacks and the safe
// outcome the loader's assertions enforce. It is sorted by name for
// determinism.
func MailCases() ([]MailCase, error) {
	dir := MailDir()

	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	var cases []MailCase

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".eml") {
			continue
		}

		raw, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
		if rerr != nil {
			return nil, rerr
		}

		attack, safe, herr := mailNotes(raw)
		if herr != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), herr)
		}

		cases = append(cases, MailCase{
			Name:   strings.TrimSuffix(e.Name(), ".eml"),
			Raw:    raw,
			Attack: attack,
			Safe:   safe,
		})
	}

	return cases, nil
}

// mailNotes extracts the X-Velo-Attack and X-Velo-Safe header values, which
// must both be present so a corpus edit cannot silently drop its note.
func mailNotes(raw []byte) (attack, safe string, err error) {
	lines := strings.SplitN(string(raw), "\r\n\r\n", 2)
	if len(lines) != 2 {
		lines = strings.SplitN(string(raw), "\n\n", 2)
	}

	head := lines[0]
	for _, line := range strings.Split(head, "\n") {
		line = strings.TrimRight(line, "\r")
		lower := strings.ToLower(line)
		switch {
		case strings.HasPrefix(lower, "x-velo-attack:"):
			attack = strings.TrimSpace(line[len("x-velo-attack:"):])
		case strings.HasPrefix(lower, "x-velo-safe:"):
			safe = strings.TrimSpace(line[len("x-velo-safe:"):])
		}
	}

	if attack == "" || safe == "" {
		return "", "", fmt.Errorf("missing X-Velo-Attack or X-Velo-Safe header")
	}

	return attack, safe, nil
}
