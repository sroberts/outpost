package theme

import "testing"

// A floating layer is drawn on surface-raised with a line of layer-edge, and
// in a flat theme that line is all that sets it off from the page. rule was
// the edge before, at 1.07:1 on night's dark, which nobody could see. Hold
// every preset to a line that reads on the layer and on the ground beneath it,
// yet stays quieter than a field's edge, so a menu isn't mistaken for one.
func TestPresets_LayerEdge(t *testing.T) {
	for _, name := range Names() {
		p := presets[name]
		for which, r := range map[string]Rendition{"light": p.light, "dark": p.dark} {
			edge := r["layer-edge"]
			if edge == "" {
				t.Errorf("%s %s has no layer-edge", name, which)
				continue
			}
			for _, on := range []string{"surface-raised", "bg"} {
				if c := contrast(t, edge, r[on]); c < 1.6 {
					t.Errorf("%s %s: layer-edge %s on %s is %.2f:1, want at least 1.6:1", name, which, edge, on, c)
				}
			}
			if contrast(t, edge, r["surface-raised"]) >= contrast(t, r["field-edge"], r["surface-raised"]) {
				t.Errorf("%s %s: layer-edge is as strong as field-edge", name, which)
			}
		}
	}
}
