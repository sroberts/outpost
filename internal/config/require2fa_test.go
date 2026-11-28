package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Browsers only let a page use a security key in a secure context, which
// plain http is only on localhost, so requiring keys anywhere else would
// lock everyone out.
func TestGateway_Require2FANeedsASecureContext(t *testing.T) {
	cases := map[string]struct {
		url  string
		want string // "" means valid
	}{
		"https":         {"https://outpost.example", ""},
		"https on port": {"https://outpost.example:8443", ""},
		"localhost":     {"http://localhost:18471", ""},
		"plain http":    {"http://outpost.example", "secure context"},
		"http tailnet":  {"http://outpost.tail1234.ts.net", "secure context"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := Config{Gateway: Gateway{Enabled: true, PublicURL: tc.url, Require2FA: true}}.Validate()
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("rejected: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "require_2fa")):
				t.Errorf("error = %v; want one naming require_2fa and %q", err, tc.want)
			}
		})
	}
	// Without the requirement, plain http on loopback stays fine.
	if err := (Config{Gateway: Gateway{Enabled: true, PublicURL: "http://outpost.example"}}).Validate(); err != nil {
		t.Errorf("plain http without require_2fa: %v", err)
	}
}

func TestGateway_Require2FARoundTrips(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[gateway]\nenabled = true\npublic_url = \"https://outpost.example\"\nrequire_2fa = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Gateway.Require2FA {
		t.Fatal("require_2fa wasn't read")
	}
	if !strings.Contains(c.Render(), "\nrequire_2fa = true\n") {
		t.Errorf("Render drops it:\n%s", c.Render())
	}
	c.Gateway.Require2FA = false
	if strings.Contains(c.Render(), "require_2fa") {
		t.Error("Render writes require_2fa when it's off")
	}
}
