package config

import (
	"path/filepath"
	"strings"
	"testing"
)

// A density in [theme] is checked, written back, and read again.
func TestTheme_Density(t *testing.T) {
	if err := (Theme{Density: "cosy"}).validate(); err == nil || !strings.Contains(err.Error(), "density") {
		t.Errorf("an unknown density: %v", err)
	}
	if (Theme{Density: "compact"}).IsZero() {
		t.Error("a theme with only a density reads as unset")
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := Save(path, Config{Theme: Theme{Name: "paper", Density: "compact"}}); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Theme.Density != "compact" {
		t.Errorf("read back %+v", cfg.Theme)
	}
	th, err := cfg.Theme.Resolved()
	if err != nil || th.Density != "compact" || th.Light["control-height"] != "2rem" {
		t.Errorf("resolved %s, control-height %s, %v", th.Density, th.Light["control-height"], err)
	}
	if (Config{Theme: Theme{Density: "compact"}}).Fingerprint() == (Config{}).Fingerprint() {
		t.Error("a density didn't change the fingerprint")
	}
}
