package theme

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// sizeTokens are the lengths a density and the type scale set.
var sizeTokens = []string{"text-sm", "text-base", "text-lg", "text-xl", "text-2xl", "space", "control-height"}

// rem is a preset's size in rem; presets write every size in rem, so a viewer
// who sets a larger default font in their browser gets larger everything.
func rem(t *testing.T, v string) float64 {
	t.Helper()
	if !strings.HasSuffix(v, "rem") {
		t.Fatalf("%q isn't in rem", v)
	}
	n, err := strconv.ParseFloat(strings.TrimSuffix(v, "rem"), 64)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// Every preset, at either density, stays readable and usable: the floors
// play the part the contrast test plays for colour.
func TestPresets_SizeFloors(t *testing.T) {
	for _, name := range Names() {
		for _, density := range []string{DensityComfortable, DensityCompact} {
			th, err := Choice{Name: name, Density: density}.Resolve()
			if err != nil {
				t.Fatalf("%s/%s: %v", name, density, err)
			}
			r, at := th.Light, name+"/"+density
			if v := rem(t, r["text-sm"]); v < 0.75 {
				t.Errorf("%s: text-sm %s is under 12px", at, r["text-sm"])
			}
			if v := rem(t, r["text-base"]); v < 0.875 {
				t.Errorf("%s: text-base %s is under 14px", at, r["text-base"])
			}
			if v := rem(t, r["control-height"]); v < 2 {
				t.Errorf("%s: control-height %s is under 32px", at, r["control-height"])
			}
			if density == DensityComfortable && rem(t, r["control-height"]) < 2.75 {
				t.Errorf("%s: a comfortable control-height %s is under the 44px touch target", at, r["control-height"])
			}
			prev := 0.0
			for _, k := range []string{"text-sm", "text-base", "text-lg", "text-xl", "text-2xl"} {
				v := rem(t, r[k])
				if v <= prev {
					t.Errorf("%s: %s %s isn't larger than the step below it", at, k, r[k])
				}
				prev = v
			}
			leading, _ := strconv.ParseFloat(r["leading"], 64)
			if leading < 1.3 || leading > 1.7 {
				t.Errorf("%s: leading %s is outside 1.3 to 1.7", at, r["leading"])
			}
			ratio, _ := strconv.ParseFloat(r["text-ratio"], 64)
			if ratio < 1.1 || ratio > 1.35 {
				t.Errorf("%s: text-ratio %s is outside 1.1 to 1.35", at, r["text-ratio"])
			}
		}
	}
}

// Sizes don't change with the light: both renditions carry the same ones.
func TestPresets_SizesMatchAcrossRenditions(t *testing.T) {
	for _, name := range Names() {
		th := mustResolve(t, name)
		for _, k := range append(sizeTokens, "text-ratio", "leading", "weight-strong", "density") {
			if th.Light[k] != th.Dark[k] {
				t.Errorf("%s: %s is %q by day and %q by night", name, k, th.Light[k], th.Dark[k])
			}
		}
		if th.Density != DefaultDensity(name) || th.Light["density"] != th.Density {
			t.Errorf("%s: density %q, token %q, preset's own %q", name, th.Density, th.Light["density"], DefaultDensity(name))
		}
	}
}

// The default looks as the portal always has: 16px text, 44px controls.
func TestDefault_SizesAreThePortals(t *testing.T) {
	d := Default()
	if d.Density != DensityComfortable || d.Dark["text-base"] != "1rem" || d.Dark["control-height"] != "2.75rem" {
		t.Errorf("default is %s, text-base %s, control-height %s", d.Density, d.Dark["text-base"], d.Dark["control-height"])
	}
}

// Choosing a density changes a preset's sizes and nothing else.
func TestChoice_Density(t *testing.T) {
	airy := mustResolve(t, "paper")
	dense, err := Choice{Name: "paper", Density: DensityCompact}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	if dense.Density != DensityCompact || dense.Light["text-base"] != "0.875rem" || dense.Light["control-height"] != "2rem" || dense.Light["space"] != "0.375rem" {
		t.Errorf("compact paper: %+v", dense.Light)
	}
	if rem(t, dense.Light["text-lg"]) >= rem(t, airy.Light["text-lg"]) {
		t.Error("the scale didn't follow the smaller base")
	}
	for _, k := range []string{"bg", "accent", "radius", "text-ratio", "leading"} {
		if dense.Light[k] != airy.Light[k] {
			t.Errorf("%s changed with the density: %s → %s", k, airy.Light[k], dense.Light[k])
		}
	}
	if _, err := (Choice{Name: "paper", Density: "cosy"}).Resolve(); err == nil || !strings.Contains(err.Error(), "density") {
		t.Errorf("an unknown density: %v", err)
	}
}

// The scale follows an overridden base or ratio, in the base's unit, and a
// step the operator sets stays as set.
func TestScale_FollowsOverrides(t *testing.T) {
	th, err := Resolve("ledger", "", map[string]string{"text-base": "18px", "text-lg": "1.5rem"}, map[string]string{"text-ratio": "1.5"})
	if err != nil {
		t.Fatal(err)
	}
	if th.Light["text-sm"] != "15px" || th.Light["text-xl"] != "26px" || th.Light["text-lg"] != "1.5rem" {
		t.Errorf("light scale: sm %s, lg %s, xl %s", th.Light["text-sm"], th.Light["text-lg"], th.Light["text-xl"])
	}
	if th.Dark["text-lg"] != "1.3125rem" || th.Dark["text-2xl"] != "2.9375rem" {
		t.Errorf("dark scale at 1.5: lg %s, 2xl %s", th.Dark["text-lg"], th.Dark["text-2xl"])
	}
}

func TestResolve_RefusesBadSizes(t *testing.T) {
	for _, c := range []struct {
		light map[string]string
		want  string
	}{
		{map[string]string{"text-ratio": "1.2;"}, "number"},
		{map[string]string{"text-ratio": "1.2) }"}, "number"},
		{map[string]string{"text-ratio": "3"}, "1 to 2"},
		{map[string]string{"leading": "calc(1)"}, "number"},
		{map[string]string{"weight-strong": "bold"}, "weight"},
		{map[string]string{"weight-strong": "1200"}, "weight"},
		{map[string]string{"space": "8"}, "length"},
		{map[string]string{"control-height": "2rem;"}, "length"},
		{map[string]string{"density": "compact"}, "[theme]"},
	} {
		_, err := Resolve("paper", "", c.light, nil)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: got %v, want an error about %s", c.light, err, c.want)
		}
	}
}

func TestJSON_NamesTheDensity(t *testing.T) {
	th, err := Choice{Name: "night", Density: DensityCompact}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Density string
		Light   map[string]string
	}
	if err := json.Unmarshal(th.JSON(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Density != DensityCompact || doc.Light["control-height"] != "2rem" {
		t.Errorf("got %+v", doc)
	}
	if css := th.CSS(); !strings.Contains(css, "--op-density: compact;") || !strings.Contains(css, "--op-text-base: 0.875rem;") {
		t.Errorf("CSS:\n%s", css)
	}
}
