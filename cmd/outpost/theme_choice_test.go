package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sroberts/outpost/internal/config"
)

// A pick on the portal wins over config.toml's name and mode, keeps its
// token overrides, survives a restart, and Reset hands back config.toml's.
func TestThemeChoice_PickOverConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "portal-theme.json")
	cfg := config.Theme{Name: "ledger", Light: map[string]string{"accent": "#123456"}}
	c := newThemeChoice(path, cfg)

	if got, err := c.Current(); err != nil || got.Name != "ledger" {
		t.Fatalf("before a pick: %v %v", got.Name, err)
	}
	if _, ok := c.FromPortal(); ok {
		t.Error("a pick before anyone picked")
	}

	got, err := c.Choose("paper", "dark", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "paper" || got.Mode != "dark" || got.Light["accent"] != "#123456" {
		t.Errorf("chose %+v; want paper, dark, config's accent kept", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v; want 0600", info.Mode().Perm())
	}

	// A new daemon reads the same pick.
	again := newThemeChoice(path, cfg)
	if got, err := again.Current(); err != nil || got.Name != "paper" || got.Mode != "dark" {
		t.Errorf("after a restart: %+v %v", got, err)
	}
	if mode, ok := again.FromPortal(); !ok || mode != "dark" {
		t.Errorf("FromPortal = %q %v", mode, ok)
	}

	back, err := again.Reset()
	if err != nil || back.Name != "ledger" {
		t.Errorf("reset to %v %v; want ledger", back.Name, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the pick is still there: %v", err)
	}
	if _, err := again.Reset(); err != nil {
		t.Errorf("resetting twice: %v", err)
	}
}

func TestThemeChoice_RefusesABadPick(t *testing.T) {
	path := filepath.Join(t.TempDir(), "portal-theme.json")
	c := newThemeChoice(path, config.Theme{})
	for _, p := range [][2]string{{"nope", ""}, {"paper", "sepia"}} {
		if _, err := c.Choose(p[0], p[1], "alice"); err == nil {
			t.Errorf("%v was kept", p)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("a refused pick was written")
	}
}

// A pick that doesn't resolve any more, such as one a newer build wrote, is
// set aside: the gateway still starts, with config.toml's theme.
func TestThemeChoice_StalePickFallsBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "portal-theme.json")
	if err := os.WriteFile(path, []byte(`{"name":"from-the-future"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := newThemeChoice(path, config.Theme{Name: "graphite"}).Current()
	if err == nil {
		t.Error("a stale pick went unsaid")
	}
	if got.Name != "graphite" {
		t.Errorf("fell back to %q; want config.toml's graphite", got.Name)
	}
	if err := os.WriteFile(path, []byte(`not json`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := newThemeChoice(path, config.Theme{}).Current(); got.Name != "night" {
		t.Errorf("a broken file gave %q; want the default", got.Name)
	}
}
