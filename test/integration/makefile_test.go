//go:build integration

package integration

// Boundary: the real make and shell running the repository Makefile, with fake
// npm and npx in a throwaway tree, so a failing web step must fail the target.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"velo/internal/testsupport"
)

// fakeTool fails the step named in VELO_FAKE_FAIL. Like the real vite build, a
// failing or passing `npx vite build` empties dist first.
const fakeTool = `#!/bin/sh
step="$(basename "$0") $*"
if [ "$step" = "npx vite build" ]; then rm -f dist/.gitkeep; fi
if [ "$step" = "$VELO_FAKE_FAIL" ]; then exit 1; fi
`

func TestMakeWebStepFailureFailsTarget(t *testing.T) {
	t.Parallel()

	cases := []struct {
		target      string
		fail        string
		nodeModules bool
	}{
		{target: "lint", fail: "", nodeModules: true},
		{target: "lint", fail: "npm ci"},
		{target: "lint", fail: "npm run lint", nodeModules: true},
		{target: "lint", fail: "npx tsc --noEmit", nodeModules: true},
		{target: "lint", fail: "npx vite build", nodeModules: true},
		{target: "web", fail: ""},
		{target: "web", fail: "npm ci"},
		{target: "web", fail: "npx vite build"},
		{target: "test-web", fail: "npm ci"},
	}

	for _, tc := range cases {
		t.Run(tc.target+"/"+tc.fail, func(t *testing.T) {
			t.Parallel()

			dir := fakeWebTree(t, tc.nodeModules)
			bin := filepath.Join(dir, "fakebin")

			cmd := exec.CommandContext(t.Context(), "make", "-f", filepath.Join(repoRoot(t), "Makefile"),
				tc.target, "GO=true", "NPM="+filepath.Join(bin, "npm"))
			cmd.Dir = dir
			// An outer `make test-integration` must not pass its flags down.
			env := append(cmd.Environ(), "MAKEFLAGS=", "MFLAGS=", "VELO_FAKE_FAIL="+tc.fail)
			for _, kv := range cmd.Environ() {
				if path, ok := strings.CutPrefix(kv, "PATH="); ok {
					env = append(env, "PATH="+bin+string(os.PathListSeparator)+path)
				}
			}
			cmd.Env = env

			var (
				out  []byte
				err  error
				done = make(chan struct{})
			)
			go func() {
				defer close(done)
				out, err = cmd.CombinedOutput()
			}()
			testsupport.Await(t, done, 30*time.Second)

			if failed, want := err != nil, tc.fail != ""; failed != want {
				t.Errorf("make %s with failing %q: err = %v\n%s", tc.target, tc.fail, err, out)
			}

			if _, err := os.Stat(filepath.Join(dir, "web", "dist", ".gitkeep")); err != nil {
				t.Errorf("web/dist/.gitkeep not restored: %v\n%s", err, strings.TrimSpace(string(out)))
			}
		})
	}
}

func fakeWebTree(t *testing.T, nodeModules bool) string {
	t.Helper()

	dir := t.TempDir()
	dirs := []string{"fakebin", "web/dist"}
	if nodeModules {
		dirs = append(dirs, "web/node_modules")
	}

	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	files := map[string]string{
		"web/package.json":  "{}\n",
		"web/dist/.gitkeep": "",
		"fakebin/npm":       fakeTool,
		"fakebin/npx":       fakeTool,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	return dir
}
