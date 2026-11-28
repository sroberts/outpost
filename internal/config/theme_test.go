package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheme_LoadsAndValidates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	body := `
[theme]
name = "paper"
mode = "light"

[theme.light]
accent = "#123456"
font-sans = '"Inter", system-ui'
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	th, err := cfg.Theme.Resolved()
	if err != nil {
		t.Fatal(err)
	}
	if th.Name != "paper" || th.Mode != "light" || th.Light["accent"] != "#123456" || th.Light["font-sans"] != `"Inter", system-ui` {
		t.Errorf("got %+v", th)
	}
}

func TestTheme_Refused(t *testing.T) {
	for _, th := range []Theme{
		{Name: "nope"},
		{Mode: "sepia"},
		{Light: map[string]string{"accent": "red;}"}},
		{Dark: map[string]string{"nope": "#fff"}},
	} {
		err := (Config{Theme: th}).Validate()
		if err == nil || !strings.HasPrefix(err.Error(), "theme: ") {
			t.Errorf("%+v: got %v", th, err)
		}
	}
}

// A saved theme reads back the same, and a file without one has no [theme].
func TestTheme_RoundTrips(t *testing.T) {
	if strings.Contains((Config{}).Render(), "[theme]") {
		t.Error("an unset theme was written")
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	want := Theme{Name: "graphite", Mode: "auto", Light: map[string]string{"radius": "0", "font-mono": `"JetBrains Mono", monospace`}, Dark: map[string]string{"accent": "#abcdef"}}
	if err := Save(path, Config{Theme: want}); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Theme
	if got.Name != want.Name || got.Mode != want.Mode || got.Light["radius"] != "0" || got.Light["font-mono"] != want.Light["font-mono"] || got.Dark["accent"] != "#abcdef" {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// The gateway reads the theme when it starts, so changing it marks a running
// daemon stale; leaving it unset fingerprints as before [theme] existed.
func TestTheme_Fingerprint(t *testing.T) {
	base := Config{}.Fingerprint()
	if (Config{Theme: Theme{}}).Fingerprint() != base {
		t.Error("an empty theme changed the fingerprint")
	}
	if (Config{Theme: Theme{Name: "paper"}}).Fingerprint() == base {
		t.Error("a theme didn't change the fingerprint")
	}
}
