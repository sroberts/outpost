package gateway

import (
	"strings"
	"testing"
)

// A compact theme is set for the whole server, but a phone keeps the
// comfortable scale's text, and no field on a touch screen is under the
// 16px below which iOS Safari zooms in on focus.
func TestPortalCSS_TouchKeepsReadingSize(t *testing.T) {
	b, err := assets.ReadFile("static/portal.css")
	if err != nil {
		t.Fatal(err)
	}
	css := strings.ReplaceAll(string(b), "\r\n", "\n")
	for _, want := range []string{
		"--t16: max(var(--op-text-base, 1rem), 1rem);",
		"--t13: max(var(--op-text-sm, 0.8125rem), 0.8125rem);",
		"--t19: max(var(--op-text-lg, 1.1875rem), 1.1875rem);",
		"--t28: max(var(--op-text-2xl, 1.75rem), 1.75rem);",
		":root input, :root textarea, :root select { font-size: max(1rem, 1em); }",
	} {
		i := strings.Index(css, want)
		if i < 0 {
			t.Errorf("portal.css lacks %q", want)
			continue
		}
		if j := strings.LastIndex(css[:i], "@media"); j < 0 || !strings.HasPrefix(css[j:], "@media (pointer: coarse)") {
			t.Errorf("%q isn't inside a pointer: coarse block", want)
		}
	}
	// The field floor has to come after every field rule to win.
	if strings.LastIndex(css, ".log-filter select {") > strings.LastIndex(css, ":root input, :root textarea, :root select") {
		t.Error("the touch field floor comes before a field rule that would override it")
	}
}
