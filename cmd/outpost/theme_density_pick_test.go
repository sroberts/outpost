package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sroberts/outpost/internal/config"
)

// A density picked on the portal wins over config.toml's and survives a
// restart; leaving it unpicked hands the sizes back to config.toml.
func TestThemeChoice_PicksADensity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "portal-theme.json")
	cfg := config.Theme{Density: "compact"}
	c := newThemeChoice(path, cfg)
	if picked, configured := c.Densities(); picked != "" || configured != "compact" {
		t.Errorf("before a pick: %q, %q", picked, configured)
	}

	got, err := c.ChooseWithDensity("graphite", "", "comfortable", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got.Density != "comfortable" || got.Light["control-height"] != "2.75rem" {
		t.Errorf("picked comfortable graphite is %s, control-height %s", got.Density, got.Light["control-height"])
	}
	again := newThemeChoice(path, cfg)
	if cur, err := again.Current(); err != nil || cur.Density != "comfortable" {
		t.Errorf("after a restart: %s %v", cur.Density, err)
	}
	if picked, _ := again.Densities(); picked != "comfortable" {
		t.Errorf("Densities picked %q", picked)
	}

	got, err = again.ChooseWithDensity("paper", "", "", "alice")
	if err != nil || got.Density != "compact" {
		t.Errorf("no density picked: %s %v; want config's compact", got.Density, err)
	}
	if _, err := again.ChooseWithDensity("paper", "", "cosy", "alice"); err == nil {
		t.Error("an unknown density was kept")
	}
	if cur, _ := again.Current(); cur.Name != "paper" || cur.Density != "compact" {
		t.Errorf("a refused pick changed the theme to %s, %s", cur.Name, cur.Density)
	}
}

// A pick kept before there was a density leaves the sizes to config.toml,
// and to the preset when config.toml doesn't say.
func TestThemeChoice_OldPickFollowsConfigDensity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "portal-theme.json")
	if err := os.WriteFile(path, []byte(`{"name":"terminal","at":"2026-11-01T00:00:00Z"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cur, err := newThemeChoice(path, config.Theme{}).Current(); err != nil || cur.Density != "compact" {
		t.Errorf("terminal's own: %s %v", cur.Density, err)
	}
	if cur, err := newThemeChoice(path, config.Theme{Density: "comfortable"}).Current(); err != nil || cur.Density != "comfortable" {
		t.Errorf("config's: %s %v", cur.Density, err)
	}
}
