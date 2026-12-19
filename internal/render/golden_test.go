package render_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexops/autogold/v2"

	"velo/internal/render"
	"velo/internal/render/rendertest"
)

// fixedResolver gives every resource reference a stable proxy URL so a golden
// is deterministic without a live proxy or HMAC. It normalizes the reference id
// to a placeholder the way the API goldens normalize IDs (TESTING §6.2).
type fixedResolver struct{}

func (fixedResolver) PartURL(contentID string) (string, bool) {
	return "/api/messages/1/parts/PART", true
}

func (fixedResolver) RemoteImage(string) (string, bool) {
	return "/api/img?u=PROXIED", true
}

// TestLayoutGoldens prove layout survival for hand-written HTML mail: tables,
// inline CSS, background images, cid: images, kept a[href] links and the quote
// marker all appear in the sanitized output, which a hostile sweep cannot show
// (plan §5). Regenerate with `go test ./internal/render -update`; review the
// diff like code (TESTING §6.2).
func TestLayoutGoldens(t *testing.T) {
	t.Parallel()

	dir := rendertest.MailGoldenDir()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read mail golden dir: %v", err)
	}

	var ran int

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".eml") {
			continue
		}

		ran++

		t.Run(strings.TrimSuffix(e.Name(), ".eml"), func(t *testing.T) {
			t.Parallel()

			raw, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
			if rerr != nil {
				t.Fatalf("read %s: %v", e.Name(), rerr)
			}

			out, rerr := render.Render(raw, render.Options{Resolver: fixedResolver{}})
			if rerr != nil {
				t.Fatalf("render %s: %v", e.Name(), rerr)
			}

			if bad := rendertest.CheckSafe(out.HTML, nil); len(bad) > 0 {
				t.Fatalf("unsafe layout output: %v", bad)
			}

			autogold.ExpectFile(t, autogold.Raw(out.HTML),
				autogold.Dir(rendertest.GoldensDir()), autogold.Name(strings.TrimSuffix(e.Name(), ".eml")))
		})
	}

	if ran == 0 {
		t.Fatal("no layout golden inputs found")
	}
}
