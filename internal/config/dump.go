package config

import (
	"fmt"
	"io"
	"strings"

	"github.com/relistan/rubberneck"
)

// PrintStartup writes the effective configuration to w as plain multi-line
// text, once at startup. Secret-named fields are masked (P2, SPEC §17). The
// caller passes stdout; the structured slog JSON log stays on stderr, so the
// block is not split into one JSON record per line. It returns the first write
// error, if any.
func (c Config) PrintStartup(w io.Writer) error {
	return dump(w, "Velo configuration", c)
}

// dump writes v to w with secret-named fields masked. It is generic over the
// value so its masking can be tested with a synthetic struct.
func dump(w io.Writer, label string, v any) error {
	var firstErr error

	show := func(format string, args ...any) {
		if firstErr != nil {
			return
		}

		_, firstErr = fmt.Fprintf(w, format, args...)
	}

	printer := rubberneck.NewPrinterWithKeyValueMasking(show, mask, rubberneck.AddLineFeed)
	printer.PrintWithLabel(label, v)

	return firstErr
}

// mask returns "(masked)" for fields whose name looks secret. tls.key is a file
// path, not secret material, so "key" alone is not masked; the name-based rule
// catches future password/secret/token fields by construction.
func mask(name string, _ any) *string {
	lower := strings.ToLower(name)
	if strings.Contains(lower, "password") ||
		strings.Contains(lower, "secret") ||
		strings.Contains(lower, "token") {
		masked := "(masked)"

		return &masked
	}

	return nil
}
