package theme

// The presets are original palettes in the spirit of tools people already
// like working in, not copies of them, and they don't carry those tools'
// names. Each sets every token in both renditions; theme_test.go holds them
// to contrast floors, and keeps each one's focus (the lamp) a different hue
// from its accent (the line): DESIGN.md's One Lamp rule, which apps inherit
// along with the colours. A length is always written with its unit, even
// zero, so an app can calc() with it. Sizes are in rem, so a viewer who sets
// a larger default font in their browser gets larger everything.
//
// Elevation follows each preset's character. night and terminal are flat, as
// DESIGN.md's One Glow Rule has the portal: their shadows are none, and a
// floating layer stands off by surface-raised and a border-width line of
// layer-edge. ledger lifts only floating layers; paper and graphite lift
// both. Shadows differ by rendition, since one that reads on a light ground
// vanishes on a dark one; the hairline and the focus ring don't.
//
// layer-edge is halfway between rule and field-edge in every preset. rule is
// too close to surface-raised to see (1.07:1 on night's dark), and
// field-edge would draw a menu like a field; halfway is about 1.7 to 2:1,
// enough to read in a flat theme and quiet under a lifted one's shadow.
//
// Motion is night's own 0.2s on the station's curve, gentler and longer for
// paper, quicker for graphite and ledger, and none at all for terminal,
// which changes state the way a terminal does: at once.
//
// Icons are sized in em of the text beside them and stroked on a 24-unit
// grid. night's 2.25 is the portal's own 1.5 on its 16-unit sprite; paper
// and graphite draw finer, terminal heavier and square-cornered, to match
// its radius.

const (
	sansStack = `system-ui, -apple-system, "Segoe UI", Roboto, sans-serif`
	monoStack = `ui-monospace, "SF Mono", SFMono-Regular, Menlo, Consolas, monospace`
)

type preset struct {
	mode        string    // the mode when the operator doesn't choose one
	density     string    // the density when the operator doesn't choose one
	base        Rendition // what both renditions share: fonts, radii, the type scale's shape
	light, dark Rendition
}

// with is the base and r together, as a new map the caller may change.
func (p preset) with(r Rendition) Rendition {
	out := Rendition{}
	for k, v := range p.base {
		out[k] = v
	}
	for k, v := range r {
		out[k] = v
	}
	return out
}

var presetOrder = []string{"night", "paper", "graphite", "ledger", "terminal"}

var presets = map[string]preset{
	// night is the Service Line, DESIGN.md's palette. Dark by default, so an
	// Outpost that never picks a theme looks as it always has; its light
	// rendition is the same enamel read by day.
	"night": {
		mode:    ModeDark,
		density: DensityComfortable,
		base:    Rendition{"font-sans": sansStack, "font-mono": monoStack, "radius": "6px", "radius-pill": "999px", "text-ratio": "1.2", "leading": "1.4", "weight-strong": "650", "border-width": "1px", "focus-width": "2px", "focus-offset": "3px", "duration-fast": "120ms", "duration": "200ms", "ease": "cubic-bezier(0.16, 1, 0.3, 1)", "icon-size": "1em", "icon-stroke": "2.25", "icon-join": "round", "icon-cap": "round"},
		dark: Rendition{
			"bg": "#141a21", "surface": "#1a222a", "surface-raised": "#222c36", "rule": "#26313b",
			"text": "#f3f1e9", "text-press": "#d9d6cc", "text-dim": "#a3abb1", "field-edge": "#6f7c87", "layer-edge": "#4a5661",
			"accent": "#79a59d", "on-accent": "#141a21", "focus": "#f1c191", "focus-core": "#fff3df",
			"danger": "#d9583b", "danger-plate": "#b8402a", "on-danger": "#f3f1e9", "danger-ink": "#f29a85",
			"ok": "#8fbf6a", "warn": "#e2cf4f",
			"shadow-1": "none", "shadow-2": "none", "overlay": "rgb(10 13 17 / 0.72)",
		},
		light: Rendition{
			"bg": "#f3f1e9", "surface": "#ebe8de", "surface-raised": "#e2dfd4", "rule": "#d6d2c6",
			"text": "#141a21", "text-press": "#2a333d", "text-dim": "#525d67", "field-edge": "#76818b", "layer-edge": "#a6aaa8",
			"accent": "#3b7268", "on-accent": "#ffffff", "focus": "#b06a22", "focus-core": "#f1c191",
			"danger": "#c2462b", "danger-plate": "#b8402a", "on-danger": "#ffffff", "danger-ink": "#a3341d",
			"ok": "#47702a", "warn": "#7a6a00",
			"shadow-1": "none", "shadow-2": "none", "overlay": "rgb(20 26 33 / 0.45)",
		},
	},
	// paper: bright and airy, a calm blue, soft corners, a warm yellow for
	// focus.
	"paper": {
		mode:    ModeAuto,
		density: DensityComfortable,
		base:    Rendition{"font-sans": sansStack, "font-mono": monoStack, "radius": "10px", "radius-pill": "999px", "text-ratio": "1.25", "leading": "1.55", "weight-strong": "600", "border-width": "1px", "focus-width": "2px", "focus-offset": "2px", "duration-fast": "150ms", "duration": "250ms", "ease": "cubic-bezier(0.2, 0, 0, 1)", "icon-size": "1.25em", "icon-stroke": "1.75", "icon-join": "round", "icon-cap": "round"},
		light: Rendition{
			"bg": "#ffffff", "surface": "#f6f7f9", "surface-raised": "#eef0f3", "rule": "#e3e6ea",
			"text": "#1d2127", "text-press": "#3a414b", "text-dim": "#5f6873", "field-edge": "#858d97", "layer-edge": "#b4bac0",
			"accent": "#2a64cf", "on-accent": "#ffffff", "focus": "#b5760a", "focus-core": "#fff1cc",
			"danger": "#d6453a", "danger-plate": "#b9352b", "on-danger": "#ffffff", "danger-ink": "#b0302a",
			"ok": "#2c8a57", "warn": "#b04d0c",
			"shadow-1": "0 1px 2px rgb(29 33 39 / 0.08)", "shadow-2": "0 8px 24px rgb(29 33 39 / 0.14), 0 2px 6px rgb(29 33 39 / 0.08)", "overlay": "rgb(29 33 39 / 0.4)",
		},
		dark: Rendition{
			"bg": "#1c1e22", "surface": "#23262b", "surface-raised": "#2b2f35", "rule": "#33373e",
			"text": "#eef0f3", "text-press": "#cfd3d9", "text-dim": "#9aa2ad", "field-edge": "#6e7681", "layer-edge": "#505660",
			"accent": "#6b9df2", "on-accent": "#0d1420", "focus": "#f2b53a", "focus-core": "#fff4d6",
			"danger": "#e5554a", "danger-plate": "#b8352b", "on-danger": "#ffffff", "danger-ink": "#f39188",
			"ok": "#4fb37a", "warn": "#f08a3c",
			"shadow-1": "0 1px 2px rgb(0 0 0 / 0.32)", "shadow-2": "0 12px 32px rgb(0 0 0 / 0.5), 0 2px 6px rgb(0 0 0 / 0.3)", "overlay": "rgb(0 0 0 / 0.6)",
		},
	},
	// graphite: dense and cool, a violet accent, tight corners, an amber lamp.
	// Dark first.
	"graphite": {
		mode:    ModeDark,
		density: DensityCompact,
		base:    Rendition{"font-sans": `"Inter", ` + sansStack, "font-mono": monoStack, "radius": "6px", "radius-pill": "6px", "text-ratio": "1.15", "leading": "1.4", "weight-strong": "600", "border-width": "1px", "focus-width": "2px", "focus-offset": "2px", "duration-fast": "100ms", "duration": "160ms", "ease": "cubic-bezier(0.2, 0, 0, 1)", "icon-size": "1em", "icon-stroke": "1.75", "icon-join": "round", "icon-cap": "round"},
		dark: Rendition{
			"bg": "#0f1012", "surface": "#16171a", "surface-raised": "#1d1e22", "rule": "#26272c",
			"text": "#e6e6ea", "text-press": "#c4c4cc", "text-dim": "#8d929b", "field-edge": "#676b74", "layer-edge": "#464950",
			"accent": "#8f81f7", "on-accent": "#0f1012", "focus": "#f5b14c", "focus-core": "#fff1d6",
			"danger": "#eb5757", "danger-plate": "#b83434", "on-danger": "#ffffff", "danger-ink": "#f29191",
			"ok": "#4cb782", "warn": "#f07f3a",
			"shadow-1": "0 1px 2px rgb(0 0 0 / 0.5)", "shadow-2": "0 10px 28px rgb(0 0 0 / 0.6)", "overlay": "rgb(0 0 0 / 0.65)",
		},
		light: Rendition{
			"bg": "#fbfbfc", "surface": "#f4f4f6", "surface-raised": "#ececf0", "rule": "#e1e1e6",
			"text": "#1b1c20", "text-press": "#3a3b42", "text-dim": "#61656e", "field-edge": "#878b94", "layer-edge": "#b4b6bd",
			"accent": "#5a4bd3", "on-accent": "#ffffff", "focus": "#a35f00", "focus-core": "#ffe2b0",
			"danger": "#d23f3f", "danger-plate": "#b83232", "on-danger": "#ffffff", "danger-ink": "#b32e2e",
			"ok": "#2b8659", "warn": "#c04a10",
			"shadow-1": "0 1px 2px rgb(27 28 32 / 0.1)", "shadow-2": "0 10px 28px rgb(27 28 32 / 0.16)", "overlay": "rgb(27 28 32 / 0.4)",
		},
	},
	// ledger: neutral greys, a clear blue, modest corners, an orange lamp;
	// made for reading lists and diffs all day.
	"ledger": {
		mode:    ModeAuto,
		density: DensityCompact,
		base:    Rendition{"font-sans": sansStack, "font-mono": monoStack, "radius": "6px", "radius-pill": "999px", "text-ratio": "1.2", "leading": "1.5", "weight-strong": "600", "border-width": "1px", "focus-width": "2px", "focus-offset": "2px", "duration-fast": "120ms", "duration": "180ms", "ease": "cubic-bezier(0.2, 0, 0, 1)", "icon-size": "1.125em", "icon-stroke": "2", "icon-join": "round", "icon-cap": "round"},
		light: Rendition{
			"bg": "#ffffff", "surface": "#f5f7f9", "surface-raised": "#edf0f3", "rule": "#d3d9df",
			"text": "#1e2227", "text-press": "#3b424a", "text-dim": "#56606b", "field-edge": "#7f8995", "layer-edge": "#a9b1ba",
			"accent": "#1463d1", "on-accent": "#ffffff", "focus": "#b35900", "focus-core": "#ffe0c2",
			"danger": "#cc2b35", "danger-plate": "#b2262d", "on-danger": "#ffffff", "danger-ink": "#b2262d",
			"ok": "#21803b", "warn": "#7a6b00",
			"shadow-1": "none", "shadow-2": "0 4px 16px rgb(30 34 39 / 0.14)", "overlay": "rgb(30 34 39 / 0.4)",
		},
		dark: Rendition{
			"bg": "#0e1217", "surface": "#151a21", "surface-raised": "#1f262e", "rule": "#363e47",
			"text": "#eef3f8", "text-press": "#cfd6de", "text-dim": "#959da6", "field-edge": "#66707a", "layer-edge": "#4e5760",
			"accent": "#4f97f5", "on-accent": "#0e1217", "focus": "#f0883e", "focus-core": "#ffe0c7",
			"danger": "#f2564e", "danger-plate": "#c43630", "on-danger": "#ffffff", "danger-ink": "#ff8379",
			"ok": "#45b556", "warn": "#dcc23e",
			"shadow-1": "none", "shadow-2": "0 4px 16px rgb(0 0 0 / 0.55)", "overlay": "rgb(0 0 0 / 0.6)",
		},
	},
	// terminal: monospace everywhere, phosphor on black, square corners. Its
	// light rendition is green ink on pale paper.
	"terminal": {
		mode:    ModeDark,
		density: DensityCompact,
		base:    Rendition{"font-sans": monoStack, "font-mono": monoStack, "radius": "0px", "radius-pill": "0px", "text-ratio": "1.125", "leading": "1.45", "weight-strong": "700", "border-width": "1px", "focus-width": "2px", "focus-offset": "2px", "duration-fast": "0ms", "duration": "0ms", "ease": "linear", "icon-size": "1em", "icon-stroke": "2.5", "icon-join": "miter", "icon-cap": "square"},
		dark: Rendition{
			"bg": "#0a0d0a", "surface": "#0f140f", "surface-raised": "#162016", "rule": "#1f2b1f",
			"text": "#c8f7c5", "text-press": "#a6e3a1", "text-dim": "#7fae7c", "field-edge": "#4f7a4d", "layer-edge": "#375236",
			"accent": "#5fd35a", "on-accent": "#0a0d0a", "focus": "#ffcc66", "focus-core": "#fff0c2",
			"danger": "#ff5f56", "danger-plate": "#b8302a", "on-danger": "#ffffff", "danger-ink": "#ff8f88",
			"ok": "#b5e853", "warn": "#ff944a",
			"shadow-1": "none", "shadow-2": "none", "overlay": "rgb(10 13 10 / 0.8)",
		},
		light: Rendition{
			"bg": "#f7f6ee", "surface": "#efeee3", "surface-raised": "#e6e4d6", "rule": "#d6d3c1",
			"text": "#1d2a1c", "text-press": "#33452f", "text-dim": "#52644f", "field-edge": "#75846f", "layer-edge": "#a6ac98",
			"accent": "#2a7326", "on-accent": "#ffffff", "focus": "#9a5c08", "focus-core": "#ffe0a6",
			"danger": "#c0352b", "danger-plate": "#a92e25", "on-danger": "#ffffff", "danger-ink": "#a92e25",
			"ok": "#55680c", "warn": "#a8480f",
			"shadow-1": "none", "shadow-2": "none", "overlay": "rgb(29 42 28 / 0.45)",
		},
	},
}
