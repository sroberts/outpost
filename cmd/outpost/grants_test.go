package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/log"

	"github.com/sroberts/outpost/internal/manifest"
	"github.com/sroberts/outpost/internal/secrets"
)

// Applying manifests hands each one's secrets to the store before anything
// starts, and warns once about what can't be given or isn't understood.
func TestManifestGrants_Apply(t *testing.T) {
	dir := t.TempDir()
	st, err := secrets.Open(filepath.Join(dir, "secrets.db"), filepath.Join(dir, "secrets.key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Create("openai-key", "OPENAI_API_KEY", "sk-1"); err != nil {
		t.Fatal(err)
	}
	svcDir := filepath.Join(dir, "services")
	if err := os.MkdirAll(svcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := "runtime = \"process\"\nbinary = \"/usr/bin/true\"\nport = 9500\nstorage = \"/tmp/x\"\nsecrets = [\"openai-key\", \"missing\"]\nfunel = true\n"
	if err := os.WriteFile(filepath.Join(svcDir, "app.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	svcs, err := manifest.LoadDir(svcDir)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	g := &manifestGrants{secrets: st, lg: log.New(&out)}

	g.apply(svcs)
	if vars, _ := st.Resolve("app"); vars["OPENAI_API_KEY"] != "sk-1" {
		t.Errorf("app's vars = %v; want its declared secret", vars)
	}
	said := out.String()
	if !strings.Contains(said, "missing") || !strings.Contains(said, "funel") {
		t.Errorf("warnings = %q; want the missing secret and the unknown key", said)
	}
	out.Reset()
	g.apply(svcs)
	if out.Len() != 0 {
		t.Errorf("an apply that changed nothing warned again: %q", out.String())
	}
}
