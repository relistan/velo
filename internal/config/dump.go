package config

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/relistan/rubberneck"
)

// LogStartup logs the effective configuration once, at Info, through l.
// Secret-named fields are masked (P2, SPEC §17). Nothing is written to stdout.
func (c Config) LogStartup(l *slog.Logger) {
	dump(l, "Velo configuration", c)
}

// dump logs v through l with secret-named fields masked. It is generic over the
// value so its masking can be tested with a synthetic struct.
func dump(l *slog.Logger, label string, v any) {
	show := func(format string, args ...any) {
		l.With("component", "config").Info(strings.TrimRight(fmt.Sprintf(format, args...), "\n"))
	}

	printer := rubberneck.NewPrinterWithKeyValueMasking(show, mask, rubberneck.NoAddLineFeed)
	printer.PrintWithLabel(label, v)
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
