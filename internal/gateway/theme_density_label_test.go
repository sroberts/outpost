package gateway

import (
	"io"
	"net/url"
	"strings"
	"testing"
)

// Each theme names its own sizes while those are what apply, and stops once
// a density is picked or configured, so the list never contradicts the page.
func TestThemePage_PresetSizesOnlyWhenTheyApply(t *testing.T) {
	h, _, c := densityHarness(t, "")
	page, _ := io.ReadAll(h.get(c, portal+"/theme").Body)
	for _, want := range []string{`<span class="density">Comfortable sizes.</span>`, `<span class="density">Compact sizes.</span>`} {
		if !strings.Contains(string(page), want) {
			t.Errorf("the theme list lacks %q", want)
		}
	}

	h.post(c, portal+"/theme", portal, url.Values{"action": {"choose"}, "name": {"night"}, "density": {"compact"}})
	page, _ = io.ReadAll(h.get(c, portal+"/theme").Body)
	if strings.Contains(string(page), `class="density"`) {
		t.Errorf("with compact picked, the theme list still names preset sizes:\n%s", page)
	}

	h, _, c = densityHarness(t, "compact")
	page, _ = io.ReadAll(h.get(c, portal+"/theme").Body)
	if strings.Contains(string(page), `class="density"`) {
		t.Errorf("with config.toml's density, the theme list still names preset sizes:\n%s", page)
	}
}
