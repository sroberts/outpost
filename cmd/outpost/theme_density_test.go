package main

import (
	"path/filepath"
	"testing"

	"github.com/sroberts/outpost/internal/config"
)

// config.toml's density holds over a preset picked on the portal, as its
// token overrides do.
func TestThemeChoice_KeepsConfigDensity(t *testing.T) {
	c := newThemeChoice(filepath.Join(t.TempDir(), "portal-theme.json"), config.Theme{Density: "compact"})
	got, err := c.Choose("paper", "", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got.Density != "compact" || got.Light["text-base"] != "0.875rem" {
		t.Errorf("picked paper is %s with text-base %s; want config's compact", got.Density, got.Light["text-base"])
	}
}
