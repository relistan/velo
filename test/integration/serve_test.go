//go:build integration

package integration

// This test exercises the whole process as a real boundary (TESTING.md §2.2):
// the velo binary as a subprocess, a real listener, an OS signal and a real
// readiness pipe on fd 3. It proves the built-in HTTP edge from the outside:
// /healthz, the §16 headers, the §5.3 CSRF refusal, the SPA shell fallback and
// the immutable asset caching, then SIGTERM and exit 0 within budget.
//
// It runs against committed fixtures under testdata/serve/ overlaid onto
// web/dist (buildVelo), so a fresh clone with no `vite build` still passes and
// the working tree is never mutated (plan §5).

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"velo/internal/testsupport"
)

// readinessLine is the JSON the child writes once it is listening (plan §2.5).
type readinessLine struct {
	Addr string `json:"addr"`
	TLS  bool   `json:"tls"`
}

// veloProcess is a running child and the channel its exit code arrives on.
type veloProcess struct {
	cmd     *exec.Cmd
	wait    chan error
	addr    string
	dataDir string

	// stdout and stderr hold what the child wrote; read them only after wait
	// has delivered, when exec has finished copying.
	stdout, stderr *bytes.Buffer
}

// TestServeWholeProcess brings the binary up, proves the HTTP surface from the
// outside, and shuts it down with SIGTERM, asserting exit 0 (SPEC §17).
func TestServeWholeProcess(t *testing.T) {
	t.Parallel()

	bin := buildVelo(t)
	proc := startVelo(t, bin)

	base := "http://" + proc.addr

	t.Run("healthz", func(t *testing.T) {
		t.Parallel()

		resp := mustGet(t, base+"/healthz")
		defer drain(t, resp)

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		body, _ := io.ReadAll(resp.Body)
		if !strings.Contains(string(body), "ok") {
			t.Errorf("healthz body = %q, want ok", body)
		}
	})

	t.Run("security headers", func(t *testing.T) {
		t.Parallel()

		resp := mustGet(t, base+"/healthz")
		defer drain(t, resp)

		checks := map[string]string{
			"Referrer-Policy":        "no-referrer",
			"X-Content-Type-Options": "nosniff",
		}
		for header, want := range checks {
			if got := resp.Header.Get(header); got != want {
				t.Errorf("%s = %q, want %q", header, got, want)
			}
		}

		if resp.Header.Get("Content-Security-Policy") == "" {
			t.Error("Content-Security-Policy missing")
		}

		// public_url is plain HTTP here, so HSTS must not be sent (SPEC §16).
		if hsts := resp.Header.Get("Strict-Transport-Security"); hsts != "" {
			t.Errorf("HSTS = %q, want none under plain HTTP", hsts)
		}
	})

	t.Run("csrf refusal", func(t *testing.T) {
		t.Parallel()

		resp := mustPost(t, base+"/api/session", strings.NewReader(`{}`))
		defer drain(t, resp)

		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", resp.StatusCode)
		}

		var env struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
			t.Fatalf("decode envelope: %v", err)
		}

		if env.Error.Code != "request_refused" {
			t.Errorf("code = %q, want request_refused", env.Error.Code)
		}
	})

	t.Run("spa shell fallback", func(t *testing.T) {
		t.Parallel()

		resp := mustGet(t, base+"/inbox/some-key")
		defer drain(t, resp)

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		body, _ := io.ReadAll(resp.Body)
		html := string(body)
		if !strings.Contains(html, "<div id=\"app\">") {
			t.Errorf("nested path did not serve the shell: %s", html)
		}

		if strings.Contains(html, "__VELO_BOOTSTRAP__") {
			t.Error("shell still carries the bootstrap placeholder")
		}

		if !strings.Contains(html, "allowCustomServers") {
			t.Errorf("shell missing the injected bootstrap: %s", html)
		}
	})

	t.Run("asset caching", func(t *testing.T) {
		t.Parallel()

		resp := mustGet(t, base+"/assets/fixture.js")
		defer drain(t, resp)

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
			t.Errorf("Cache-Control = %q, want immutable", cc)
		}
	})
}

// TestServeSIGTERM proves a clean shutdown: SIGTERM stops the server and the
// process exits 0 within budget (SPEC §17, plan §5).
func TestServeSIGTERM(t *testing.T) {
	t.Parallel()

	bin := buildVelo(t)
	proc := startVelo(t, bin)

	// Prove it is actually serving before signalling.
	resp := mustGet(t, "http://"+proc.addr+"/healthz")
	drain(t, resp)

	if err := proc.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM: %v", err)
	}

	err := testsupport.Await(t, proc.wait, 30*time.Second)
	if err != nil {
		t.Fatalf("child exited with error after SIGTERM: %v", err)
	}

	// The effective config is plain text on stdout; the JSON log is on stderr
	// (SPEC §17). Neither stream carries the other's format.
	out := proc.stdout.String()
	if !strings.HasPrefix(out, "Velo configuration ") {
		t.Errorf("stdout does not start with the config block: %q", out)
	}

	if strings.Contains(out, `"level"`) {
		t.Errorf("stdout carries JSON log records: %q", out)
	}

	logs := proc.stderr.String()
	if !strings.Contains(logs, `"level":"INFO"`) {
		t.Errorf("stderr carries no JSON log records: %q", logs)
	}

	if strings.Contains(logs, "Velo configuration") {
		t.Errorf("stderr carries the config block: %q", logs)
	}
}

// startVelo writes a config, starts the binary with a readiness pipe on fd 3,
// reads the announced address, and registers cleanup. It uses a plain-HTTP,
// no-mail-servers config sufficient for the HTTP-surface tests; the send tests
// call startVeloWith to point the child at in-process IMAP and SMTP servers.
func startVelo(t *testing.T, bin string) *veloProcess {
	t.Helper()

	return startVeloWith(t, bin, func(dataDir string) string {
		return fmt.Sprintf(`listen = "127.0.0.1:0"
public_url = "http://127.0.0.1:0"
data_dir = %q

[imap]
host = "imap.example.com"

[smtp]
host = "smtp.example.com"
`, dataDir)
	})
}

// startVeloWith starts the binary with a config built by configFor, which is
// handed the child's data directory. It is the general form so a test can point
// the child at its own servers (the §4 whole-process send fixtures).
func startVeloWith(t *testing.T, bin string, configFor func(dataDir string) string) *veloProcess {
	t.Helper()

	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	configPath := filepath.Join(dir, "velo.toml")

	cfg := configFor(dataDir)
	if err := os.WriteFile(configPath, []byte(cfg), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}

	cmd := exec.Command(bin, "-config", configPath)
	cmd.Dir = dir
	// Tee into buffers so a test can assert which stream carries what (SPEC §17).
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	cmd.Stdout = io.MultiWriter(os.Stdout, stdout)
	cmd.Stderr = io.MultiWriter(os.Stderr, stderr)
	// A minimal, explicit child environment with VELO_DEV=1 so a plaintext
	// (security="none") mail endpoint on loopback is accepted (SPEC §4). The
	// binary is invoked by absolute path and opens the data directory named in
	// its config, so it needs no inherited PATH or HOME. Reading the parent
	// environment here is forbidden by the ambient-configuration rule.
	cmd.Env = []string{"VELO_DEV=1"}
	cmd.ExtraFiles = []*os.File{writeEnd} // becomes fd 3 in the child

	if err := cmd.Start(); err != nil {
		_ = readEnd.Close()
		t.Fatalf("start velo: %v", err)
	}

	// The parent keeps only the read end; the child's copy closes on exec.
	_ = writeEnd.Close()

	wait := make(chan error, 1)
	go func() {
		wait <- cmd.Wait()
	}()

	proc := &veloProcess{cmd: cmd, wait: wait, dataDir: dataDir, stdout: stdout, stderr: stderr}

	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}

		_ = readEnd.Close()
	})

	line := testsupport.Await(t, readLines(readEnd), 30*time.Second)

	var ready readinessLine
	if err := json.Unmarshal([]byte(line), &ready); err != nil {
		t.Fatalf("decode readiness %q: %v", line, err)
	}

	if ready.Addr == "" {
		t.Fatal("readiness announced an empty address")
	}

	if ready.TLS {
		t.Error("readiness announced TLS for a plain-HTTP config")
	}

	proc.addr = ready.Addr

	return proc
}

// readLines reads one line from r and sends it on the returned channel, then
// closes it.
func readLines(r io.Reader) <-chan string {
	out := make(chan string, 1)

	go func() {
		defer close(out)

		buf := bufio.NewReader(r)

		line, err := buf.ReadString('\n')
		if err != nil && line == "" {
			return
		}

		out <- strings.TrimRight(line, "\r\n")
	}()

	return out
}

// mustGet issues a GET and fails on a transport error.
func mustGet(t *testing.T, url string) *http.Response {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}

	return resp
}

// mustPost issues a POST and fails on a transport error.
func mustPost(t *testing.T, url string, body io.Reader) *http.Response {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}

	return resp
}

// drain closes a response body.
func drain(t *testing.T, resp *http.Response) {
	t.Helper()

	if resp.Body != nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
}
