package gateway

import (
	"io"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/theme"
)

// The Theme page says which sizes are in use, and the stylesheet every app
// links carries them.
func TestThemePage_ShowsTheDensity(t *testing.T) {
	h, _, c := themeHarness(t)
	th, err := theme.Choice{Name: "graphite"}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	h.g.setTheme(th)
	page, _ := io.ReadAll(h.get(c, portal+"/theme").Body)
	if !strings.Contains(string(page), "Sizes are compact") {
		t.Errorf("the page doesn't say the sizes are compact:\n%s", page)
	}
	css, _ := io.ReadAll(h.get(h.client(false), yarr+themeCSSPath).Body)
	if !strings.Contains(string(css), "--op-control-height: 2rem;") || !strings.Contains(string(css), "--op-density: compact;") {
		t.Errorf("an app's host serves:\n%s", css)
	}
}
