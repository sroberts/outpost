package theme

import (
	"strings"
	"testing"
)

// A text-base the length pattern accepts but whose steps overflow a float
// is refused, rather than writing "+Infpx" into theme.css.
func TestScale_RefusesABaseThatOverflows(t *testing.T) {
	huge := "15" + strings.Repeat("0", 307) + "px"
	if _, err := (Choice{Light: map[string]string{"text-base": huge}}).Resolve(); err == nil {
		t.Fatal("Resolve accepted a text-base whose steps overflow")
	}
}

// Whatever sizes an operator sets, every value written into theme.css stays
// inside its declaration: nothing that could close it, the rule or the
// element, and no url().
func TestCSS_SizeOverridesCannotBreakOut(t *testing.T) {
	for _, v := range []string{
		"1rem;}body{color:red", "1rem</style>", "url(x)", "1rem\n}", "1e3px", "Infpx", "NaN",
	} {
		for _, k := range []string{"text-base", "text-sm", "space", "control-height", "text-ratio", "leading", "weight-strong"} {
			if _, err := (Choice{Dark: map[string]string{k: v}}).Resolve(); err == nil {
				t.Errorf("dark.%s = %q was accepted", k, v)
			}
		}
		if _, err := (Choice{Density: v}).Resolve(); err == nil {
			t.Errorf("density %q was accepted", v)
		}
	}
}
