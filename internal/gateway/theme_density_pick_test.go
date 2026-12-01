package gateway

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/theme"
)

// fakeDensityThemes is a chooser that keeps a density too.
type fakeDensityThemes struct {
	*fakeThemes
	density, configured string
}

func (f *fakeDensityThemes) ChooseWithDensity(name, mode, density, by string) (theme.Theme, error) {
	d := density
	if d == "" {
		d = f.configured
	}
	t, err := theme.Choice{Name: name, Mode: mode, Density: d}.Resolve()
	if err != nil {
		return t, err
	}
	f.picked, f.name, f.mode, f.by, f.density = true, name, mode, by, density
	return t, nil
}

func (f *fakeDensityThemes) Densities() (string, string) {
	if !f.picked {
		return "", f.configured
	}
	return f.density, f.configured
}

func densityHarness(t *testing.T, configured string) (*harness, *fakeDensityThemes, *http.Client) {
	t.Helper()
	h, base, c := themeHarness(t)
	f := &fakeDensityThemes{fakeThemes: base, configured: configured}
	h.g.themes = f
	return h, f, c
}

// An admin picks the sizes with the theme, and every app is served them.
func TestThemePage_PicksADensity(t *testing.T) {
	h, f, c := densityHarness(t, "")
	page, _ := io.ReadAll(h.get(c, portal+"/theme").Body)
	for _, want := range []string{
		`<legend>Sizes</legend>`,
		`name="density" value="" checked`,
		"Comfortable for Night and Paper; compact for Graphite, Ledger and Terminal.",
	} {
		if !strings.Contains(string(page), want) {
			t.Errorf("the page lacks %q", want)
		}
	}

	resp := h.post(c, portal+"/theme", portal, url.Values{"action": {"choose"}, "name": {"night"}, "density": {"compact"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if f.density != "compact" || f.name != "night" {
		t.Errorf("kept %q, %q", f.name, f.density)
	}
	css, _ := io.ReadAll(h.get(h.client(false), yarr+themeCSSPath).Body)
	if !strings.Contains(string(css), "--op-density: compact;") {
		t.Errorf("an app's host serves:\n%s", css)
	}
	page, _ = io.ReadAll(h.get(c, portal+"/theme").Body)
	if !strings.Contains(string(page), `name="density" value="compact" checked`) || !strings.Contains(string(page), "Sizes are compact") {
		t.Errorf("the page doesn't show compact picked:\n%s", page)
	}

	resp = h.post(c, portal+"/theme", portal, url.Values{"action": {"choose"}, "name": {"night"}, "density": {"cosy"}})
	if resp.StatusCode != http.StatusBadRequest || f.density != "compact" {
		t.Errorf("an unknown density: status %d, kept %q", resp.StatusCode, f.density)
	}
}

// When config.toml sets the sizes, the page says so instead of naming the
// presets' own.
func TestThemePage_NamesConfigDensity(t *testing.T) {
	h, _, c := densityHarness(t, "compact")
	page, _ := io.ReadAll(h.get(c, portal+"/theme").Body)
	if !strings.Contains(string(page), "config.toml&#39;s") || !strings.Contains(string(page), "Compact, as density under [theme] there sets.") {
		t.Errorf("the page doesn't name config.toml's density:\n%s", page)
	}
}

// A chooser that can't keep a density gets no picker, and the page still
// says which sizes are in use.
func TestThemePage_NoDensityPickerWithoutOne(t *testing.T) {
	h, _, c := themeHarness(t)
	page, _ := io.ReadAll(h.get(c, portal+"/theme").Body)
	if strings.Contains(string(page), `name="density"`) || !strings.Contains(string(page), "Sizes are comfortable") {
		t.Errorf("page:\n%s", page)
	}
}
