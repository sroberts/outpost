package theme

import (
	"strings"
	"testing"
)

// Flat presets stay flat, the others lift a floating layer, and a theme that
// lifts a control lifts a floating layer too.
func TestPresets_Elevation(t *testing.T) {
	flat := map[string]bool{"night": true, "terminal": true}
	for _, name := range Names() {
		th := mustResolve(t, name)
		for which, r := range map[string]Rendition{"light": th.Light, "dark": th.Dark} {
			if flat[name] {
				if r["shadow-1"] != "none" || r["shadow-2"] != "none" {
					t.Errorf("%s %s isn't flat: %q, %q", name, which, r["shadow-1"], r["shadow-2"])
				}
				continue
			}
			if r["shadow-2"] == "none" {
				t.Errorf("%s %s: a floating layer has no shadow", name, which)
			}
		}
	}
}

// The ring and the hairline don't change with the light, and the ring is
// never thinner than WCAG 2.2's 2px focus appearance.
func TestPresets_RingAndHairline(t *testing.T) {
	for _, name := range Names() {
		th := mustResolve(t, name)
		for _, k := range []string{"border-width", "focus-width", "focus-offset"} {
			if th.Light[k] != th.Dark[k] {
				t.Errorf("%s: %s is %q by day and %q by night", name, k, th.Light[k], th.Dark[k])
			}
			if !strings.HasSuffix(th.Light[k], "px") {
				t.Errorf("%s: %s = %q, want px", name, k, th.Light[k])
			}
		}
		if w, _, _ := splitLength(th.Light["focus-width"]); w < 2 {
			t.Errorf("%s: focus-width %s is under 2px", name, th.Light["focus-width"])
		}
	}
}

func TestCheck_Shadow(t *testing.T) {
	for _, v := range []string{
		"none",
		"0 1px 2px rgb(0 0 0 / 0.2)",
		"0 1px 2px 0 #000",
		"inset 0 -1px 0 #00000033",
		"0 8px 24px rgb(29 33 39 / 0.14), 0 2px 6px rgb(29 33 39 / 0.08)",
		"-2px -2px 0.5rem oklch(0.2 0.02 250 / 0.4)",
	} {
		if err := check(kindShadow, v); err != nil {
			t.Errorf("%q refused: %v", v, err)
		}
	}
	for _, v := range []string{
		"",
		"0 1px rgb(0 0 0)x",            // trailing junk
		"0 1px 2px",                    // no colour
		"1px rgb(0 0 0)",               // one length
		"0 1px 2px 3px 4px rgb(0 0 0)", // five lengths
		"0 1px 2px red",                // a keyword colour: not in the grammar
		"0 1px 2px #12345",             // not a hex length
		"0 1px 2px rgb(0 0 0); color: red",
		"0 1px 2px rgb(0 0 0)}",
		"0 1px 2px rgb(0 0 0) } body { x: y",
		"0 1px 2px url(x)",
		"0 1px 2px rgb(0 0 0 \\) )",
		"0 1px 2px rgb(0 0 0)</style>",
		"none, 0 1px 2px #000",
		"0 1px 2px var(--x)",
	} {
		if err := check(kindShadow, v); err == nil {
			t.Errorf("%q accepted", v)
		}
	}
}

func TestResolve_ElevationOverrides(t *testing.T) {
	th, err := Resolve("night", ModeLight, map[string]string{"shadow-2": "0 4px 12px rgb(0 0 0 / 0.2)", "border-width": "0px", "overlay": "rgb(0 0 0 / 0.5)"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if th.Light["shadow-2"] != "0 4px 12px rgb(0 0 0 / 0.2)" || th.Light["border-width"] != "0px" || th.Dark["shadow-2"] != "none" {
		t.Errorf("light %q %q, dark %q", th.Light["shadow-2"], th.Light["border-width"], th.Dark["shadow-2"])
	}
	for _, c := range []struct{ k, v, want string }{
		{"shadow-1", "0 1px 2px #000;", "shadow"},
		{"overlay", "black", "colour"},
		{"focus-width", "2", "length"},
	} {
		if _, err := Resolve("night", "", map[string]string{c.k: c.v}, nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s = %q: %v", c.k, c.v, err)
		}
	}
	if !strings.Contains(th.CSS(), "--op-shadow-2: 0 4px 12px rgb(0 0 0 / 0.2);") {
		t.Error("the stylesheet doesn't carry the override")
	}
}
