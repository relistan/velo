package render

// Kind reports which source the HTML came from, so the caller knows whether it
// is sanitized sender HTML or a converted plain-text body.
type Kind int

const (
	// KindHTML is a body that was HTML in the message (after sanitizing).
	KindHTML Kind = iota
	// KindPlain is a text/plain body converted to HTML.
	KindPlain
)

// String returns a stable name for logging and goldens.
func (k Kind) String() string {
	switch k {
	case KindPlain:
		return "plain"
	case KindHTML:
		return "html"
	default:
		return "unknown"
	}
}

// LinkResolver is the single URL seam between render and the HTTP layer
// (SPEC §13.3). Render asks; it never builds a URL. 017 supplies the real one
// (an HMAC image proxy for RemoteImage and /api/messages/{id}/parts/{part} for
// PartURL) without any change here.
type LinkResolver interface {
	// PartURL returns the URL that serves the inline part with this
	// Content-ID (a cid: reference). ok is false when the part is unknown;
	// the reference is then removed and counted as hidden.
	PartURL(contentID string) (url string, ok bool)

	// RemoteImage returns the image-proxy URL for an http(s) image, or ok
	// false when images are hidden for this message; the reference is then
	// removed and counted as hidden.
	RemoteImage(raw string) (url string, ok bool)
}

// Options are the inputs Render needs that are not the message itself.
type Options struct {
	// Resolver is required; a nil resolver is an error, because rendering
	// without a way to rewrite resource URLs would emit sender-controlled
	// URLs straight into the frame.
	Resolver LinkResolver
}

// Result is the safe HTML fragment and what Render chose along the way.
type Result struct {
	// HTML is a sanitized fragment, not a document. 016 owns the
	// doctype/head/CSP wrapper.
	HTML string
	// Kind is KindHTML for a sanitized HTML body or KindPlain for a
	// converted plain-text body.
	Kind Kind
	// HiddenImages counts the resource references (img[src], background,
	// CSS url()) the resolver declined. Each reference counts once; there is
	// no dedupe. 016 shows the hidden-images banner when it is above zero.
	HiddenImages int
	// HasQuotes reports that quoted history was wrapped in the stable
	// velo-quote marker that 018 collapses.
	HasQuotes bool
}

// ErrNoResolver is returned when Options.Resolver is nil.
type ErrNoResolver struct{}

func (ErrNoResolver) Error() string { return "render: nil LinkResolver" }

// ErrTooLarge is returned when the raw message exceeds the 2 MiB cap
// (SPEC §9.4, aligning 016's fetch limit).
type ErrTooLarge struct{}

func (ErrTooLarge) Error() string { return "render: message exceeds 2 MiB" }

// ErrUnparseable is returned when the message cannot be parsed as MIME.
type ErrUnparseable struct{ cause error }

func (e ErrUnparseable) Error() string { return "render: unparseable message: " + e.cause.Error() }

// Unwrap exposes the parser error.
func (e ErrUnparseable) Unwrap() error { return e.cause }

// errInvariant reports a stage invariant that, if violated, would emit
// unsanitized markup. Render errors rather than emit such HTML.
type errInvariant struct{ what string }

func (e errInvariant) Error() string { return "render: invariant violated: " + e.what }
