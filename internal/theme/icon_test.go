package theme

import (
	"strconv"
	"strings"
	"testing"
)

// Icons are sized to the text beside them, stroked within reason, the same
// by day and by night, and square only where the corners are.
func TestPresets_Icons(t *testing.T) {
	for _, name := range Names() {
		th := mustResolve(t, name)
		for _, k := range []string{"icon-size", "icon-stroke", "icon-join", "icon-cap"} {
			if th.Light[k] != th.Dark[k] {
				t.Errorf("%s: %s is %q by day and %q by night", name, k, th.Light[k], th.Dark[k])
			}
		}
		size, err := strconv.ParseFloat(strings.TrimSuffix(th.Light["icon-size"], "em"), 64)
		if err != nil || !strings.HasSuffix(th.Light["icon-size"], "em") || size < 1 || size > 1.5 {
			t.Errorf("%s: icon-size %q, want 1em to 1.5em", name, th.Light["icon-size"])
		}
		stroke, _ := strconv.ParseFloat(th.Light["icon-stroke"], 64)
		if stroke < 1 || stroke > 3 {
			t.Errorf("%s: icon-stroke %q, want 1 to 3 on the 24-unit grid", name, th.Light["icon-stroke"])
		}
		square := th.Light["radius"] == "0px"
		if square != (th.Light["icon-join"] == "miter") || square != (th.Light["icon-cap"] == "square") {
			t.Errorf("%s: radius %s, icon corners %s/%s", name, th.Light["radius"], th.Light["icon-join"], th.Light["icon-cap"])
		}
	}
	// night's stroke is the portal's own 1.5 on its 16-unit sprite.
	if d := Default(); d.Dark["icon-stroke"] != "2.25" {
		t.Errorf("night's icon-stroke is %s", d.Dark["icon-stroke"])
	}
}

func TestCheck_Icons(t *testing.T) {
	for _, c := range []struct {
		k      string
		ok, no []string
	}{
		{"icon-join", []string{"round", "miter"}, []string{"bevel", "Round", "round;", ""}},
		{"icon-cap", []string{"round", "square"}, []string{"butt", "square }", ""}},
		{"icon-stroke", []string{"1.5", "2"}, []string{"1.5px", "-1", "2;"}},
		{"icon-size", []string{"1em", "20px", "1.25rem"}, []string{"1", "1.25", "calc(1em)"}},
	} {
		for _, v := range c.ok {
			if err := check(tokenKind[c.k], v); err != nil {
				t.Errorf("%s = %q refused: %v", c.k, v, err)
			}
		}
		for _, v := range c.no {
			if err := check(tokenKind[c.k], v); err == nil {
				t.Errorf("%s = %q accepted", c.k, v)
			}
		}
	}
}
