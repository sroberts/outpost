package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/sroberts/outpost/internal/config"
	"github.com/sroberts/outpost/internal/gateway"
	"github.com/sroberts/outpost/internal/theme"
)

// themeChoice keeps the theme an admin picks on the portal's Theme page. It
// lives in its own file rather than in config.toml, which is the operator's
// own and keeps their comments, and it wins over the file's name and mode the
// way the Internet access page wins over a manifest. The file's token
// overrides still apply over whichever preset is picked, and so does its
// density unless the pick names one.
type themeChoice struct {
	path string
	cfg  config.Theme // config.toml's [theme], as the daemon loaded it

	mu sync.Mutex
}

// The Theme page offers a density only to a chooser that can keep one.
var _ gateway.DensityChooser = (*themeChoice)(nil)

// themePick is the file's contents.
type themePick struct {
	Name string `json:"name"`
	Mode string `json:"mode,omitempty"`
	// Density is "" to leave the sizes to config.toml, and so to the preset.
	// Picks kept before there was a density have none, and mean that.
	Density string    `json:"density,omitempty"`
	By      string    `json:"by,omitempty"`
	At      time.Time `json:"at"`
}

func (a *app) themeChoicePath() string { return filepath.Join(a.home, "portal-theme.json") }

func newThemeChoice(path string, cfg config.Theme) *themeChoice {
	return &themeChoice{path: path, cfg: cfg}
}

// Current is the theme to serve: the pick over config.toml, or config.toml's
// alone when there's no pick. A pick that no longer resolves, such as a
// preset a downgrade doesn't have, is reported and set aside rather than
// keeping the gateway from starting.
func (c *themeChoice) Current() (theme.Theme, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok, err := c.read()
	if err != nil || !ok {
		t, cerr := c.cfg.Resolved()
		if cerr != nil {
			return theme.Default(), cerr
		}
		return t, err
	}
	t, err := c.resolve(p.Name, p.Mode, p.Density)
	if err != nil {
		fallback, cerr := c.cfg.Resolved()
		if cerr != nil {
			fallback = theme.Default()
		}
		return fallback, fmt.Errorf("the theme picked on the portal: %w", err)
	}
	return t, nil
}

func (c *themeChoice) resolve(name, mode, density string) (theme.Theme, error) {
	if density == "" {
		density = c.cfg.Density
	}
	return theme.Choice{Name: name, Mode: mode, Density: density, Light: c.cfg.Light, Dark: c.cfg.Dark}.Resolve()
}

// Choose keeps name and mode as the pick, leaving the sizes to config.toml.
func (c *themeChoice) Choose(name, mode, by string) (theme.Theme, error) {
	return c.ChooseWithDensity(name, mode, "", by)
}

// ChooseWithDensity keeps name, mode and density as the pick.
func (c *themeChoice) ChooseWithDensity(name, mode, density, by string) (theme.Theme, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, err := c.resolve(name, mode, density)
	if err != nil {
		return theme.Theme{}, err
	}
	body, err := json.MarshalIndent(themePick{Name: name, Mode: mode, Density: density, By: by, At: time.Now().UTC()}, "", "  ")
	if err != nil {
		return theme.Theme{}, err
	}
	if err := writeFileAtomic(c.path, append(body, '\n')); err != nil {
		return theme.Theme{}, fmt.Errorf("couldn't keep the theme: %w", err)
	}
	return t, nil
}

// Reset forgets the pick.
func (c *themeChoice) Reset() (theme.Theme, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.Remove(c.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return theme.Theme{}, fmt.Errorf("couldn't forget the theme picked here: %w", err)
	}
	return c.cfg.Resolved()
}

// FromPortal reports whether there's a pick, and the mode it chose.
func (c *themeChoice) FromPortal() (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok, err := c.read()
	if err != nil || !ok {
		return "", false
	}
	return p.Mode, true
}

// Densities reports the pick's density ("" when there's no pick or it leaves
// the sizes to config.toml) and config.toml's own ("" for the preset's).
func (c *themeChoice) Densities() (picked, configured string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p, ok, err := c.read(); err == nil && ok {
		picked = p.Density
	}
	return picked, c.cfg.Density
}

func (c *themeChoice) read() (themePick, bool, error) {
	body, err := os.ReadFile(c.path)
	if errors.Is(err, os.ErrNotExist) {
		return themePick{}, false, nil
	}
	if err != nil {
		return themePick{}, false, err
	}
	var p themePick
	if err := json.Unmarshal(body, &p); err != nil {
		return themePick{}, false, fmt.Errorf("%s: %w", c.path, err)
	}
	return p, true, nil
}

// writeFileAtomic replaces path with body, owner-only, so a crash mid-write
// leaves the old file or the new one and never half of either.
func writeFileAtomic(path string, body []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	// Gone already once renamed, so the error then is expected; this only
	// cleans up after a failure.
	defer func() { _ = os.Remove(tmp) }()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close() // the chmod failure is the one to report
		return err
	}
	if _, err := f.Write(body); err != nil {
		_ = f.Close() // the write failure is the one to report
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close() // the sync failure is the one to report
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
