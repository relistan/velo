//go:build integration

package integration

// This test proves the shipped artifact starts from an empty data directory and
// serves, using the operator-copyable velo.toml.example as its shape (SPEC §17,
// §20; TESTING §2.2, plan §5). The unit tier already proves the example loads;
// this exercises the real binary, an empty volume, the store's first-start
// files, the embedded SPA and SIGTERM drain.

import (
	"database/sql"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	_ "modernc.org/sqlite" // registers the sqlite driver for the store assertion

	"velo/internal/testsupport"
)

// TestDeploymentFromEmptyDataDir starts the built binary on the example config
// with only its path, listener and data directory adjusted, then asserts the
// first-start files, /healthz, the SPA shell and a clean SIGTERM exit.
func TestDeploymentFromEmptyDataDir(t *testing.T) {
	t.Parallel()

	bin := buildVelo(t)
	proc := startVeloWith(t, bin, exampleConfigFor(t))
	base := "http://" + proc.addr

	resp := mustGet(t, base+"/healthz")
	defer drain(t, resp)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz status = %d, want 200", resp.StatusCode)
	}

	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "ok") {
		t.Errorf("healthz body = %q, want ok", body)
	}

	shell := mustGet(t, base+"/")
	shellBody, _ := io.ReadAll(shell.Body)
	drain(t, shell)

	if shell.StatusCode != http.StatusOK {
		t.Fatalf("SPA status = %d, want 200", shell.StatusCode)
	}
	if !strings.Contains(string(shellBody), "<div id=\"app\">") {
		t.Errorf("SPA shell missing #app: %s", shellBody)
	}

	if err := proc.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM: %v", err)
	}

	if err := testsupport.Await(t, proc.wait, 30*time.Second); err != nil {
		t.Fatalf("child exited with error after SIGTERM: %v", err)
	}

	assertFirstStartFiles(t, proc.dataDir)
}

// exampleConfigFor returns the shipped example with only the fields a fresh
// deployment must adapt: the listener (port 0 for the test), the public URL and
// the data directory. Everything else is what the operator copies.
func exampleConfigFor(t *testing.T) func(dataDir string) string {
	t.Helper()

	path := filepath.Join(repoRoot(t), "velo.toml.example")

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	example := string(raw)

	replacements := map[string]string{
		`listen     = "127.0.0.1:8080"`:           `listen     = "127.0.0.1:0"`,
		`public_url = "https://mail.example.com"`: `public_url = "http://127.0.0.1:0"`,
		`data_dir   = "/var/lib/velo"`:            `data_dir   = ""`,
	}

	return func(dataDir string) string {
		cfg := example
		for old, replacement := range replacements {
			cfg = strings.ReplaceAll(cfg, old, replacement)
		}

		return strings.Replace(cfg, `data_dir   = ""`, `data_dir   = `+quoteTOML(dataDir), 1)
	}
}

// quoteTOML quotes a filesystem path for a TOML string, escaping the characters
// a temp directory can contain.
func quoteTOML(s string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`)

	return `"` + replacer.Replace(s) + `"`
}

// assertFirstStartFiles proves the empty data directory now holds velo.db,
// users/ and the image-proxy secret created on first start (SPEC §17).
func assertFirstStartFiles(t *testing.T, dataDir string) {
	t.Helper()

	dbPath := filepath.Join(dataDir, "velo.db")
	if info, err := os.Stat(dbPath); err != nil {
		t.Fatalf("velo.db not created: %v", err)
	} else if info.Size() == 0 {
		t.Error("velo.db is empty")
	}

	if info, err := os.Stat(filepath.Join(dataDir, "users")); err != nil {
		t.Fatalf("users/ not created: %v", err)
	} else if !info.IsDir() {
		t.Error("users/ is not a directory")
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open velo.db: %v", err)
	}
	defer func() { _ = db.Close() }()

	var count int
	if err := db.QueryRow(`SELECT count(*) FROM secrets WHERE name = 'image_proxy'`).Scan(&count); err != nil {
		t.Fatalf("query image_proxy secret: %v", err)
	}
	if count != 1 {
		t.Errorf("image_proxy secret rows = %d, want 1", count)
	}
}
