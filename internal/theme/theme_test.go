package theme

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"testing"
)

func TestPresets_SetEveryToken(t *testing.T) {
	for _, name := range Names() {
		th, err := Resolve(name, "", nil, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for which, r := range map[string]Rendition{"light": th.Light, "dark": th.Dark} {
			for _, k := range Tokens {
				if err := check(tokenKind[k], r[k]); err != nil {
					t.Errorf("%s %s %s = %q: %v", name, which, k, r[k], err)
				}
			}
			if len(r) != len(Tokens) {
				t.Errorf("%s %s has %d values for %d tokens", name, which, len(r), len(Tokens))
			}
		}
	}
}

// Every preset in both renditions has to be readable. The floors are WCAG's:
// 4.5:1 for text, 3:1 for the accent, which marks things beside text.
func TestPresets_Contrast(t *testing.T) {
	pairs := []struct {
		fg, bg string
		min    float64
	}{
		{"text", "bg", 7},
		{"text", "surface", 4.5},
		{"text-dim", "bg", 4.5},
		{"danger-ink", "bg", 4.5},
		{"on-accent", "accent", 4.5},
		{"on-danger", "danger-plate", 4.5},
		{"bg", "text", 7},         // the primary button: bg ink on a text fill
		{"bg", "text-press", 4.5}, // and pressed
		{"accent", "bg", 3},
		{"field-edge", "bg", 3},
		{"focus", "bg", 3},
	}
	for _, name := range Names() {
		th := mustResolve(t, name)
		for which, r := range map[string]Rendition{"light": th.Light, "dark": th.Dark} {
			for _, p := range pairs {
				if c := contrast(t, r[p.fg], r[p.bg]); c < p.min {
					t.Errorf("%s %s: %s on %s is %.2f:1, want %.1f", name, which, p.fg, p.bg, c, p.min)
				}
			}
		}
	}
}

// The default is the portal's own palette, dark, so an Outpost that never
// picks a theme looks exactly as it did.
func TestDefault_IsTheServiceLine(t *testing.T) {
	d := Default()
	if d.Name != "night" || d.Mode != ModeDark {
		t.Fatalf("default is %s/%s", d.Name, d.Mode)
	}
	for k, v := range map[string]string{"bg": "#141a21", "text": "#f3f1e9", "accent": "#79a59d", "focus": "#f1c191", "danger-ink": "#f29a85"} {
		if d.Dark[k] != v {
			t.Errorf("%s = %s, DESIGN.md has %s", k, d.Dark[k], v)
		}
	}
}

func TestResolve_Overrides(t *testing.T) {
	th, err := Resolve("paper", "light", map[string]string{"accent": " #123456 ", "radius": "0"}, map[string]string{"font-sans": `"Inter", system-ui`})
	if err != nil {
		t.Fatal(err)
	}
	if th.Light["accent"] != "#123456" || th.Light["radius"] != "0" || th.Dark["font-sans"] != `"Inter", system-ui` {
		t.Errorf("overrides not applied: %v / %v", th.Light, th.Dark)
	}
	// The preset itself is untouched.
	if mustResolve(t, "paper").Light["accent"] == "#123456" {
		t.Error("an override leaked into the preset")
	}
}

func TestResolve_Refuses(t *testing.T) {
	for _, c := range []struct {
		name, mode string
		light      map[string]string
		want       string
	}{
		{name: "nope", want: "no such theme"},
		{mode: "sepia", want: "mode"},
		{light: map[string]string{"bogus": "#fff"}, want: "no such token"},
		{light: map[string]string{"accent": "red; } body { display: none"}, want: "colour"},
		{light: map[string]string{"accent": "url(https://x)"}, want: "colour"},
		{light: map[string]string{"accent": "rgb(1,2,3);}"}, want: "colour"},
		{light: map[string]string{"radius": "6px;"}, want: "length"},
		{light: map[string]string{"radius": "calc(1px)"}, want: "length"},
		{light: map[string]string{"font-sans": `"Inter</style>"`}, want: "font"},
		{light: map[string]string{"font-sans": `"Inter`}, want: "font"},
		{light: map[string]string{"font-sans": `a\62`}, want: "font"},
	} {
		_, err := Resolve(c.name, c.mode, c.light, nil)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: got %v, want an error about %s", c, err, c.want)
		}
	}
}

func TestCSS_Modes(t *testing.T) {
	auto := mustResolveMode(t, "paper", ModeAuto).CSS()
	if !strings.Contains(auto, "color-scheme: light dark;") || !strings.Contains(auto, "@media (prefers-color-scheme: dark)") {
		t.Errorf("auto CSS doesn't follow the device:\n%s", auto)
	}
	if !strings.Contains(auto, "--op-bg: #ffffff;") || !strings.Contains(auto, "--op-bg: #1c1e22;") {
		t.Errorf("auto CSS lacks a rendition:\n%s", auto)
	}
	dark := mustResolveMode(t, "paper", ModeDark).CSS()
	if strings.Contains(dark, "prefers-color-scheme") || !strings.Contains(dark, "color-scheme: dark;") || strings.Contains(dark, "#ffffff;\n  --op-surface") {
		t.Errorf("dark CSS:\n%s", dark)
	}
	// The reduced-motion block after the rendition sets durations again.
	rendition, _, _ := strings.Cut(dark, "@media (prefers-reduced-motion")
	if strings.Count(rendition, "--op-") != len(Tokens) {
		t.Errorf("dark CSS has %d tokens, want %d", strings.Count(rendition, "--op-"), len(Tokens))
	}
}

func TestJSON_CarriesBothRenditions(t *testing.T) {
	var doc struct {
		Name, Mode  string
		Tokens      []string
		Light, Dark map[string]string
	}
	if err := json.Unmarshal(mustResolveMode(t, "ledger", ModeLight).JSON(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Name != "ledger" || doc.Mode != ModeLight || len(doc.Tokens) != len(Tokens) || doc.Dark["bg"] == "" || doc.Light["bg"] == "" {
		t.Errorf("got %+v", doc)
	}
}

func TestHeader(t *testing.T) {
	if got := mustResolve(t, "terminal").Header(); got != "terminal; mode=dark" {
		t.Errorf("got %q", got)
	}
}

func mustResolve(t *testing.T, name string) Theme { return mustResolveMode(t, name, "") }

func mustResolveMode(t *testing.T, name, mode string) Theme {
	t.Helper()
	th, err := Resolve(name, mode, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return th
}

func contrast(t *testing.T, a, b string) float64 {
	t.Helper()
	la, lb := luminance(t, a), luminance(t, b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func luminance(t *testing.T, hex string) float64 {
	t.Helper()
	if len(hex) != 7 {
		t.Fatalf("presets use #rrggbb; got %q", hex)
	}
	var ch [3]float64
	for i := range ch {
		v, err := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		if err != nil {
			t.Fatal(err)
		}
		c := float64(v) / 255
		if c <= 0.03928 {
			ch[i] = c / 12.92
		} else {
			ch[i] = math.Pow((c+0.055)/1.055, 2.4)
		}
	}
	return 0.2126*ch[0] + 0.7152*ch[1] + 0.0722*ch[2]
}

func TestEveryPresetIsDescribed(t *testing.T) {
	for _, n := range Names() {
		if Describe(n) == "" || DefaultMode(n) == "" {
			t.Errorf("%s has no description or default mode", n)
		}
	}
}

func TestSwatchCSS_PreviewsEveryRendition(t *testing.T) {
	css := SwatchCSS()
	for _, n := range Names() {
		for _, m := range []string{"light", "dark"} {
			if !strings.Contains(css, `[data-sw="`+n+`-`+m+`"]`) {
				t.Errorf("no preview for %s-%s", n, m)
			}
		}
	}
	if strings.Count(css, "--sw-bg:") != 2*len(Names()) {
		t.Errorf("want one --sw-bg per rendition:\n%s", css)
	}
}

// The lamp isn't the line: in every rendition focus is a different hue from
// the accent, so an app that draws focus with --op-focus can't confuse it with
// a link or a selection. Luminance alone can't tell blue from orange, so this
// measures hue.
func TestPresets_FocusIsNotTheAccent(t *testing.T) {
	for _, name := range Names() {
		th := mustResolve(t, name)
		for which, r := range map[string]Rendition{"light": th.Light, "dark": th.Dark} {
			if d := hueDistance(t, r["focus"], r["accent"]); d < 60 {
				t.Errorf("%s %s: focus %s and accent %s are %.0f° apart, want 60°", name, which, r["focus"], r["accent"], d)
			}
		}
	}
}

// Lengths carry their unit even at zero: calc(0 * 2) is a number, which
// border-radius refuses.
func TestPresets_LengthsHaveUnits(t *testing.T) {
	for _, name := range Names() {
		th := mustResolve(t, name)
		for _, k := range []string{"radius", "radius-pill"} {
			if v := th.Light[k]; !strings.HasSuffix(v, "px") && !strings.HasSuffix(v, "em") {
				t.Errorf("%s %s = %q has no unit", name, k, v)
			}
		}
	}
}

// An app may read the computed color-scheme to learn which rendition it has,
// so under auto the dark rendition says it's dark.
func TestCSS_AutoNamesTheDarkRendition(t *testing.T) {
	css := mustResolveMode(t, "paper", ModeAuto).CSS()
	_, dark, ok := strings.Cut(css, "@media (prefers-color-scheme: dark)")
	if !ok || !strings.Contains(dark, "color-scheme: dark;") {
		t.Errorf("the dark rendition under auto doesn't set color-scheme:\n%s", css)
	}
}

func hueDistance(t *testing.T, a, b string) float64 {
	t.Helper()
	d := math.Abs(hue(t, a) - hue(t, b))
	return math.Min(d, 360-d)
}

func hue(t *testing.T, hex string) float64 {
	t.Helper()
	var c [3]float64
	for i := range c {
		v, err := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		if err != nil {
			t.Fatal(err)
		}
		c[i] = float64(v) / 255
	}
	hi, lo := math.Max(c[0], math.Max(c[1], c[2])), math.Min(c[0], math.Min(c[1], c[2]))
	if hi == lo {
		return 0
	}
	var h float64
	switch hi {
	case c[0]:
		h = math.Mod((c[1]-c[2])/(hi-lo), 6)
	case c[1]:
		h = (c[2]-c[0])/(hi-lo) + 2
	default:
		h = (c[0]-c[1])/(hi-lo) + 4
	}
	h *= 60
	if h < 0 {
		h += 360
	}
	return h
}

// A good outcome isn't the accent: an app showing "done" beside a link, or
// numbers beside keywords, needs the two told apart. And no two roles share
// one exact colour.
func TestPresets_OkIsNotTheAccent(t *testing.T) {
	for _, name := range Names() {
		th := mustResolve(t, name)
		for which, r := range map[string]Rendition{"light": th.Light, "dark": th.Dark} {
			if d := hueDistance(t, r["ok"], r["accent"]); d < 30 {
				t.Errorf("%s %s: ok %s and accent %s are %.0f° apart, want 30°", name, which, r["ok"], r["accent"], d)
			}
			if r["warn"] == r["focus"] {
				t.Errorf("%s %s: warn and focus are both %s", name, which, r["warn"])
			}
		}
	}
}

// A warning is neither the lamp, nor down, nor fine: in every rendition warn
// stands a clear perceptual distance (CIE76 ΔE) from focus, danger and ok,
// and reads as text on the ground. Amber lamps get an orange warning, and the
// peach and orange lamps a yellow one.
func TestPresets_WarnStandsApart(t *testing.T) {
	for _, name := range Names() {
		th := mustResolve(t, name)
		for which, r := range map[string]Rendition{"light": th.Light, "dark": th.Dark} {
			for _, other := range []string{"focus", "danger", "ok"} {
				if d := deltaE(t, r["warn"], r[other]); d < 15 {
					t.Errorf("%s %s: warn %s and %s %s are ΔE %.1f apart, want 15", name, which, r["warn"], other, r[other], d)
				}
			}
			if c := contrast(t, r["warn"], r["bg"]); c < 4.5 {
				t.Errorf("%s %s: warn on bg is %.2f:1, want 4.5", name, which, c)
			}
		}
	}
}

func deltaE(t *testing.T, a, b string) float64 {
	t.Helper()
	la, lb := cieLab(t, a), cieLab(t, b)
	return math.Sqrt((la[0]-lb[0])*(la[0]-lb[0]) + (la[1]-lb[1])*(la[1]-lb[1]) + (la[2]-lb[2])*(la[2]-lb[2]))
}

func cieLab(t *testing.T, hex string) [3]float64 {
	t.Helper()
	var c [3]float64
	for i := range c {
		v, err := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		if err != nil {
			t.Fatal(err)
		}
		x := float64(v) / 255
		if x <= 0.04045 {
			c[i] = x / 12.92
		} else {
			c[i] = math.Pow((x+0.055)/1.055, 2.4)
		}
	}
	f := func(v float64) float64 {
		if v > 0.008856 {
			return math.Cbrt(v)
		}
		return 7.787*v + 16.0/116
	}
	x := f((0.4124*c[0] + 0.3576*c[1] + 0.1805*c[2]) / 0.95047)
	y := f(0.2126*c[0] + 0.7152*c[1] + 0.0722*c[2])
	z := f((0.0193*c[0] + 0.1192*c[1] + 0.9505*c[2]) / 1.08883)
	return [3]float64{116*y - 16, 500 * (x - y), 200 * (y - z)}
}
