package config

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

// exampleConfigPath is the operator-copyable file at the repository root. The
// test resolves it from this package's directory so it does not depend on the
// process working directory.
func exampleConfigPath(t *testing.T) string {
	t.Helper()

	return filepath.Join("..", "..", "velo.toml.example")
}

// TestExampleConfigIsValid loads the shipped example after filling its
// placeholder mail servers, proving an operator can start from it unchanged
// (plan §5).
func TestExampleConfigIsValid(t *testing.T) {
	t.Parallel()

	path := exampleConfigPath(t)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	c, err := Decode(data, path, nil)
	if err != nil {
		t.Fatalf("example config does not validate: %v", err)
	}

	if c.DataDir != "/var/lib/velo" {
		t.Errorf("data_dir = %q, want the documented /var/lib/velo", c.DataDir)
	}
	if c.PublicURL != "https://mail.example.com" {
		t.Errorf("public_url = %q, want the documented HTTPS origin", c.PublicURL)
	}
	if c.IMAP.Host != "imap.example.com" || c.SMTP.Host != "smtp.example.com" {
		t.Errorf("example servers = %q/%q", c.IMAP.Host, c.SMTP.Host)
	}
	if w := c.Warnings(); len(w) != 0 {
		t.Errorf("example warnings = %v, want none", w)
	}
}

// TestExampleConfigReferencesSupportedKeys proves the example and the loader
// cannot drift: every table and key it uses exists in Config, and every
// VELO_* name in the operator docs is accepted. A removed or renamed field
// fails here instead of at an operator's first start.
func TestExampleConfigReferencesSupportedKeys(t *testing.T) {
	t.Parallel()

	path := exampleConfigPath(t)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	md, err := toml.Decode(string(data), &Config{})
	if err != nil {
		t.Fatalf("decode example: %v", err)
	}

	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, key := range undecoded {
			keys[i] = key.String()
		}
		t.Errorf("example uses unsupported keys: %s", strings.Join(keys, ", "))
	}

	docFiles := []string{filepath.Join("..", "..", "docs", "operator.md")}
	subDocs, err := filepath.Glob(filepath.Join("..", "..", "docs", "operator", "*.md"))
	if err != nil {
		t.Fatalf("glob operator docs: %v", err)
	}
	docFiles = append(docFiles, subDocs...)

	supported := make(map[string]bool)
	for _, name := range supportedEnv() {
		supported[name] = true
	}

	envName := regexp.MustCompile(`VELO_[A-Z0-9_]+`)

	var docNames []string
	for _, docPath := range docFiles {
		docs, err := os.ReadFile(docPath)
		if err != nil {
			t.Fatalf("read operator docs %s: %v", docPath, err)
		}
		docNames = append(docNames, envName.FindAllString(string(docs), -1)...)
	}
	if len(docNames) == 0 {
		t.Fatal("operator docs name no VELO_* overrides")
	}

	for _, name := range docNames {
		// Decode handles VELO_DEV=1 separately before applyEnv/setEnv.
		if name == "VELO_DEV" {
			continue
		}
		if !supported[name] {
			t.Errorf("operator docs name unsupported override %s", name)
		}
	}

	// The reverse direction catches an override added to the loader but never
	// documented; it is less important than the forward check, but keeps the
	// two surfaces one list.
	documented := make(map[string]bool)
	for _, name := range docNames {
		documented[name] = true
	}

	var missing []string
	for name := range supported {
		if !documented[name] {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)

	if len(missing) > 0 {
		t.Errorf("operator docs omit overrides: %s", strings.Join(missing, ", "))
	}
}

// TestExampleConfigDocumentedDataDir keeps the example, root README and
// operator guide pointing at the same path; the container mounts that path as
// its volume.
func TestExampleConfigDocumentedDataDir(t *testing.T) {
	t.Parallel()

	const want = "/var/lib/velo"

	for _, path := range []string{
		filepath.Join("..", "..", "README.md"),
		filepath.Join("..", "..", "docs", "operator.md"),
		exampleConfigPath(t),
	} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}

		if !strings.Contains(string(data), want) {
			t.Errorf("%s does not mention the documented data dir %s", path, want)
		}
	}

	t.Logf("checked %s in the example, README and operator guide", want)
}

// TestExampleConfigMatchesContainerQuickstart keeps the container quickstart
// and the example's trusted_proxies from drifting (review B4). The quickstart
// uses host networking, where the peer really is the loopback the proxy
// connects from; a port mapping's peer is runtime-dependent, so neither the
// example nor the docs may claim a fixed bridge gateway.
func TestExampleConfigMatchesContainerQuickstart(t *testing.T) {
	t.Parallel()

	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatalf("read README: %v", err)
	}

	if !strings.Contains(string(readme), "--network host") {
		t.Fatal("README's container quickstart no longer uses --network host; B4's fix depends on it")
	}

	data, err := os.ReadFile(exampleConfigPath(t))
	if err != nil {
		t.Fatalf("read example: %v", err)
	}

	c, err := Decode(data, exampleConfigPath(t), nil)
	if err != nil {
		t.Fatalf("decode example: %v", err)
	}

	if !slices.Contains(c.HTTP.TrustedProxies, "127.0.0.1") {
		t.Errorf("example trusted_proxies %v dropped loopback for the host-network container and binary path", c.HTTP.TrustedProxies)
	}

	// A hard-coded bridge gateway is the B4 defect: it is not the peer on every
	// runtime. The example and both docs must defer to peer discovery instead.
	for _, path := range []string{
		exampleConfigPath(t),
		filepath.Join("..", "..", "README.md"),
		filepath.Join("..", "..", "docs", "operator.md"),
		filepath.Join("..", "..", "docs", "operator", "installation.md"),
	} {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}

		if strings.Contains(string(body), "172.28.") {
			t.Errorf("%s hard-codes a bridge gateway; the container peer is runtime-dependent", path)
		}
	}
}
