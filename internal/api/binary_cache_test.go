package api

import (
	"net/http"
	"strings"
	"testing"

	"velo/internal/store"
)

// TestPartEndpointCaching proves only an inline image part may be cached by the
// browser, and then only privately, briefly and per session; downloads and
// non-image parts stay no-store (velo-1vh).
func TestPartEndpointCaching(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, partBytesWorker(map[string][]byte{
		"1": []byte("plain text body"),
		"2": []byte("\x89PNG\r\n\x1a\n...."),
	}, false))

	msg := seedPartInCache(t, c,
		store.Part{Part: "1", Filename: "notes.txt", ContentType: "text/plain"},
		store.Part{Part: "2", Filename: "photo.png", ContentType: "image/png", ContentID: "img1", Inline: true},
	)

	base := "/api/messages/" + itoa(msg.ID) + "/parts/"

	tests := []struct {
		name      string
		path      string
		wantCache string
		wantVary  bool
	}{
		{name: "inline image", path: base + "2", wantCache: inlineImageCacheControl, wantVary: true},
		{name: "inline image download", path: base + "2?download=1", wantCache: "no-store"},
		{name: "text attachment", path: base + "1", wantCache: "no-store"},
	}

	// The cases share one handler and cache, so they run in turn, not as
	// parallel subtests.
	for _, tc := range tests {
		rec := authedRequest(t, h, http.MethodGet, tc.path, "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d (%s)", tc.name, rec.Code, rec.Body.String())
		}

		if got := rec.Header().Get("Cache-Control"); got != tc.wantCache {
			t.Errorf("%s: Cache-Control = %q, want %q", tc.name, got, tc.wantCache)
		}

		vary := strings.Contains(rec.Header().Get("Vary"), "Cookie")
		if vary != tc.wantVary {
			t.Errorf("%s: Vary = %q, mentions Cookie = %v, want %v", tc.name, rec.Header().Get("Vary"), vary, tc.wantVary)
		}
	}

	// A cacheable image is private to the browser and short-lived.
	if !strings.Contains(inlineImageCacheControl, "private") || strings.Contains(inlineImageCacheControl, "public") {
		t.Errorf("inline image Cache-Control = %q, want private", inlineImageCacheControl)
	}

	// The raw message is never cached.
	raw := authedRequest(t, h, http.MethodGet, "/api/messages/"+itoa(msg.ID)+"/raw", "", nil)
	if got := raw.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("raw Cache-Control = %q, want no-store", got)
	}
}
