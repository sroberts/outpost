package gateway

import (
	"regexp"
	"strings"
	"testing"
)

// The portal takes its sizes from the theme, as its colours: no text size
// or control height of its own is left in pixels, and a compact theme can't
// shrink a control under a finger's 44px on a touch screen.
func TestPortalCSS_SizesComeFromTheTheme(t *testing.T) {
	b, err := assets.ReadFile("static/portal.css")
	if err != nil {
		t.Fatal(err)
	}
	css := strings.ReplaceAll(string(b), "\r\n", "\n")
	if m := regexp.MustCompile(`font-size: [0-9.]+px`).FindAllString(css, -1); len(m) > 0 {
		t.Errorf("text sized in pixels, not from the theme: %v", m)
	}
	if m := regexp.MustCompile(`min-height: (44|46|72)px`).FindAllString(css, -1); len(m) > 0 {
		t.Errorf("controls sized in pixels, not from the theme: %v", m)
	}
	for _, want := range []string{
		"--t16: var(--op-text-base, 1rem);",
		"--control: var(--op-control-height, 2.75rem);",
		"@media (pointer: coarse) {\n  :root { --control: max(var(--op-control-height, 2.75rem), 2.75rem); }",
		"font: var(--t16)/var(--leading) var(--sans);",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("portal.css lacks %q", want)
		}
	}
}
