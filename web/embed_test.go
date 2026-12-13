package web

import (
	"io/fs"
	"testing"
)

// TestFSIsReadable proves the embedded filesystem is present and listable. It
// asserts the committed placeholder specifically, so the test passes on a fresh
// clone where no `vite build` has run (plan §2.2).
func TestFSIsReadable(t *testing.T) {
	t.Parallel()

	root := FS()

	entries, err := fs.ReadDir(root, ".")
	if err != nil {
		t.Fatalf("ReadDir(.): %v", err)
	}

	if len(entries) == 0 {
		t.Fatal("embedded dist is empty; web/dist/.gitkeep is missing")
	}

	found := false

	for _, e := range entries {
		if e.Name() == ".gitkeep" {
			found = true
		}
	}

	if !found {
		t.Errorf("embedded dist entries = %v, want .gitkeep present", entries)
	}
}
