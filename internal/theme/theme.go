// Package theme is the look an Outpost shares with its apps: a preset, each
// with a light and a dark rendition, optionally adjusted by the operator,
// resolved into a fixed set of tokens. The gateway serves the result on every
// app's host as CSS custom properties (--op-*) and as JSON, and the portal's
// own stylesheet is written against the same tokens. See
// docs/design/themes.md and outpost-service-spec.md §18.
//
// The package is pure: no I/O, so config can validate with it and the
// gateway can render with it.
package theme

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Modes. Auto follows the viewer's device, through prefers-color-scheme.
const (
	ModeAuto  = "auto"
	ModeLight = "light"
	ModeDark  = "dark"
)

// Densities. A density sets the body size, the spacing unit and the height of
// a control together, so a preset's whole character can be had at either.
const (
	DensityComfortable = "comfortable"
	DensityCompact     = "compact"
)

// DefaultName is the theme an Outpost has until its operator picks one: the
// portal's own Service Line, so nothing changes for anyone who doesn't.
const DefaultName = "night"

// kind is what a token's value has to be, which is also what keeps a value
// from closing the CSS declaration it's written into.
type kind int

const (
	kindColor kind = iota
	kindFont
	kindLength
	kindNumber   // unitless, like a line height or a ratio
	kindWeight   // a font weight, 1 to 1000
	kindDensity  // DensityComfortable or DensityCompact
	kindShadow   // a box-shadow: none, or offsets, blur, spread and a colour
	kindDuration // a time in ms or s
	kindEase     // a timing function: a keyword or cubic-bezier()
	kindJoin     // an icon's line join: round or miter
	kindCap      // an icon's line cap: round or square
)

// Tokens are the names an app can rely on, in the order they're written.
// Adding one is backward compatible; renaming or removing one is a change to
// the contract.
var Tokens = []string{
	"bg",             // the page's ground
	"surface",        // a panel or card set on the ground
	"surface-raised", // a control or chip lifted off a surface
	"rule",           // hairline dividers and quiet outlines
	"text",           // primary ink; also the primary button's fill
	"text-press",     // the primary button pressed or hovered
	"text-dim",       // secondary text
	"field-edge",     // an input's border at rest
	"layer-edge",     // a floating layer's edge: menus, popovers, dialogs
	"accent",         // the theme's colour of "working": links, the line, selection marks
	"on-accent",      // text on an accent fill
	"focus",          // focus ring, caret, selection: the operator's own instruments
	"focus-core",     // the hot centre of the portal's lamp
	"danger",         // something down
	"danger-plate",   // a fill behind a label that says down
	"on-danger",      // text on danger-plate
	"danger-ink",     // readable red text on bg: errors, destructive buttons
	"ok",             // a good outcome
	"warn",           // a warning
	"font-sans",      // what people read
	"font-mono",      // what machines read back
	"radius",         // buttons, inputs, cards
	"radius-pill",    // pill controls
	"text-base",      // body text; the scale steps from it
	"text-sm",        // captions, metadata: text-base / text-ratio
	"text-lg",        // a lead or a list item's title: text-base * text-ratio
	"text-xl",        // a section heading: text-base * text-ratio²
	"text-2xl",       // a page heading: text-base * text-ratio³
	"text-ratio",     // the scale's step, for an app that needs one more
	"leading",        // body line height, unitless
	"weight-strong",  // headings and emphasis
	"space",          // the spacing unit: multiply it, calc(var(--op-space) * 2)
	"control-height", // buttons and inputs, so a row of them lines up
	"density",        // the density these sizes come from, by name
	"border-width",   // the hairline's weight: borders and rules
	"shadow-1",       // a raised control; none in a flat theme
	"shadow-2",       // a floating layer: menus, popovers, dialogs; none in a flat theme
	"overlay",        // the scrim behind a dialog
	"focus-width",    // the focus ring's weight
	"focus-offset",   // the gap between the focus ring and what it rings
	"duration-fast",  // hover and press
	"duration",       // something entering or leaving: a menu, a toast, a panel
	"ease",           // the one curve both take
	"icon-size",      // an icon beside text, in em of that text
	"icon-stroke",    // an icon's line, in units of a 24-unit grid
	"icon-join",      // an icon's corners: round, or miter for a square theme
	"icon-cap",       // an icon's line ends: round, or square for a square theme
}

// stillTokens are the durations the stylesheet sets to 0ms for a viewer who
// asked their device for reduced motion, so an app that times its motion
// with the tokens honours the setting with no work of its own.
var stillTokens = []string{"duration-fast", "duration"}

// steps are the type scale's derived sizes, as powers of text-ratio.
var steps = []struct {
	token string
	power float64
}{{"text-sm", -1}, {"text-lg", 1}, {"text-xl", 2}, {"text-2xl", 3}}

var tokenKind = map[string]kind{
	"font-sans": kindFont, "font-mono": kindFont,
	"radius": kindLength, "radius-pill": kindLength,
	"text-base": kindLength, "text-sm": kindLength, "text-lg": kindLength, "text-xl": kindLength, "text-2xl": kindLength,
	"space": kindLength, "control-height": kindLength,
	"text-ratio": kindNumber, "leading": kindNumber,
	"weight-strong": kindWeight,
	"density":       kindDensity,
	"border-width":  kindLength, "focus-width": kindLength, "focus-offset": kindLength,
	"shadow-1": kindShadow, "shadow-2": kindShadow,
	"duration-fast": kindDuration, "duration": kindDuration,
	"ease":      kindEase,
	"icon-size": kindLength, "icon-stroke": kindNumber,
	"icon-join": kindJoin, "icon-cap": kindCap,
}

// densities are the sizes each density sets. The comfortable control is 44px
// at the browser's default size, the touch target the portal already keeps;
// the compact one is 32px, for a desk.
var densities = map[string]Rendition{
	DensityComfortable: {"text-base": "1rem", "space": "0.5rem", "control-height": "2.75rem"},
	DensityCompact:     {"text-base": "0.875rem", "space": "0.375rem", "control-height": "2rem"},
}

// Rendition is one complete set of token values.
type Rendition map[string]string

// Theme is a resolved theme: every token set in both renditions.
type Theme struct {
	Name    string
	Mode    string
	Density string
	Light   Rendition
	Dark    Rendition
}

// Choice is what an operator can set: a preset ("" for the default), a mode
// and a density ("" for the preset's own), and overrides for each rendition,
// keyed by token name without the --op- prefix.
type Choice struct {
	Name, Mode, Density string
	Light, Dark         map[string]string
}

// Names lists the presets, the default first.
func Names() []string {
	out := []string{DefaultName}
	for _, n := range presetOrder {
		if n != DefaultName {
			out = append(out, n)
		}
	}
	return out
}

// Default is the theme with no settings.
func Default() Theme {
	t, _ := Resolve("", "", nil, nil) // the default preset always resolves
	return t
}

// Resolve builds a theme from a preset's name ("" for the default), a mode
// ("" for the preset's own), and the operator's overrides for each
// rendition, keyed by token name without the --op- prefix. The density is
// the preset's own; Choice.Resolve can set it.
func Resolve(name, mode string, light, dark map[string]string) (Theme, error) {
	return Choice{Name: name, Mode: mode, Light: light, Dark: dark}.Resolve()
}

// Resolve builds the theme c chooses. A size the operator overrides wins
// over the density's; the type scale's steps follow text-base and
// text-ratio, the overridden ones included, unless a step is set itself.
func (c Choice) Resolve() (Theme, error) {
	name, mode, density, light, dark := c.Name, c.Mode, c.Density, c.Light, c.Dark
	if name == "" {
		name = DefaultName
	}
	p, ok := presets[name]
	if !ok {
		return Theme{}, fmt.Errorf("name %q: no such theme; choose one of %s", name, strings.Join(Names(), ", "))
	}
	switch mode {
	case "":
		mode = p.mode
	case ModeAuto, ModeLight, ModeDark:
	default:
		return Theme{}, fmt.Errorf("mode %q: want auto, light or dark", mode)
	}
	if density == "" {
		density = p.density
	}
	if _, ok := densities[density]; !ok {
		return Theme{}, fmt.Errorf("density %q: want comfortable or compact", density)
	}
	t := Theme{Name: name, Mode: mode, Density: density, Light: p.with(p.light), Dark: p.with(p.dark)}
	for _, r := range []struct {
		r     Rendition
		over  map[string]string
		which string
	}{{t.Light, light, "light"}, {t.Dark, dark, "dark"}} {
		for k, v := range densities[density] {
			r.r[k] = v
		}
		r.r["density"] = density
		if err := apply(r.r, r.over, r.which); err != nil {
			return Theme{}, err
		}
		if err := scale(r.r, r.over, r.which); err != nil {
			return Theme{}, err
		}
	}
	return t, nil
}

// scale works out the type scale's steps from text-base and text-ratio,
// leaving any step the operator set. Each is rounded to a whole pixel at the
// browser's default size, so text lands on the pixel grid, and none worked
// out is under 12px, so a small base and a steep ratio can't make captions
// unreadable.
func scale(r Rendition, over map[string]string, which string) error {
	base, unit, err := splitLength(r["text-base"])
	if err != nil {
		return fmt.Errorf("%s.text-base = %q: %w", which, r["text-base"], err)
	}
	ratio, err := strconv.ParseFloat(r["text-ratio"], 64)
	if err != nil || ratio < 1 || ratio > 2 {
		return fmt.Errorf("%s.text-ratio = %q: want a number from 1 to 2, like 1.2", which, r["text-ratio"])
	}
	for _, s := range steps {
		if _, set := over[s.token]; set {
			continue
		}
		v := base * math.Pow(ratio, s.power)
		if unit == "px" {
			v = max(math.Round(v), 12)
		} else {
			v = max(math.Round(v*16)/16, 0.75)
		}
		// A base the length pattern lets through can still be large enough
		// that a step overflows, and FormatFloat would write "+Infpx" into
		// theme.css: not an escape, but not a length an app can use either.
		if math.IsInf(v, 0) || math.IsNaN(v) {
			return fmt.Errorf("%s.text-base = %q: too large for the type scale", which, r["text-base"])
		}
		r[s.token] = strconv.FormatFloat(v, 'f', -1, 64) + unit
	}
	return nil
}

// splitLength is a length's number and unit; a bare 0 is 0px.
func splitLength(v string) (float64, string, error) {
	m := length.FindStringSubmatch(v)
	if m == nil {
		return 0, "", fmt.Errorf("want a length in px, rem or em")
	}
	if v == "0" {
		return 0, "px", nil
	}
	n, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(v, "px"), "rem"), "em"), 64)
	if err != nil {
		return 0, "", err
	}
	return n, m[3], nil
}

func apply(r Rendition, over map[string]string, which string) error {
	keys := make([]string, 0, len(over))
	for k := range over {
		keys = append(keys, k)
	}
	slices.Sort(keys) // so the first error reported is the same every time
	for _, k := range keys {
		v := strings.TrimSpace(over[k])
		if !slices.Contains(Tokens, k) {
			return fmt.Errorf("%s.%s: no such token; the tokens are %s", which, k, strings.Join(Tokens, ", "))
		}
		if k == "density" {
			return fmt.Errorf("%s.density: set density in [theme], for both renditions at once", which)
		}
		if err := check(tokenKind[k], v); err != nil {
			return fmt.Errorf("%s.%s = %q: %w", which, k, over[k], err)
		}
		r[k] = v
	}
	return nil
}

const (
	shadowLength = `-?(0|[0-9]+(\.[0-9]+)?(px|rem|em))`
	shadowColor  = `(#([0-9a-fA-F]{3,4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})|(rgb|rgba|hsl|hsla|oklch|oklab|lab|lch)\([0-9a-zA-Z.%+\-/ ,]+\))`
	unit         = `(0|1|0?\.[0-9]+|1\.0+)`
	signed       = `(-?[0-9]+(\.[0-9]+)?|-?\.[0-9]+)`
	oneShadow    = `(inset )?` + shadowLength + `( ` + shadowLength + `){1,3} ` + shadowColor
)

var (
	hexColor  = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)
	funcColor = regexp.MustCompile(`^(rgb|rgba|hsl|hsla|oklch|oklab|lab|lch)\([0-9a-zA-Z.%+\-/ ,]+\)$`)
	length    = regexp.MustCompile(`^(0|[0-9]+(\.[0-9]+)?(px|rem|em))$`)
	number    = regexp.MustCompile(`^[0-9](\.[0-9]+)?$`)
	weight    = regexp.MustCompile(`^([1-9][0-9]{0,2}|1000)$`)
	// A font list: names, quoted or not, separated by commas. Quotes must
	// pair up, and nothing that could end the declaration gets through.
	// A box-shadow: none, or a comma-separated list of shadows, each an
	// optional inset, two to four lengths (offsets may be negative) and a
	// colour, in that order. Built from the same narrow pieces as a colour and
	// a length, so it can't close the declaration either.
	shadow   = regexp.MustCompile(`^(none|` + oneShadow + `( *, *` + oneShadow + `)*)$`)
	duration = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?(ms|s)$`)
	// A keyword, or cubic-bezier() with x in 0 to 1 and y free, as CSS has it.
	ease     = regexp.MustCompile(`^(linear|ease|ease-in|ease-out|ease-in-out|cubic-bezier\(` + unit + ` *, *` + signed + ` *, *` + unit + ` *, *` + signed + `\))$`)
	fontList = regexp.MustCompile(`^("[A-Za-z0-9 \-]+"|[A-Za-z0-9\-]+( [A-Za-z0-9\-]+)*)( *, *("[A-Za-z0-9 \-]+"|[A-Za-z0-9\-]+( [A-Za-z0-9\-]+)*))*$`)
)

// check reports whether v is a value of the given kind. The patterns are
// deliberately narrow: whatever passes is written into a stylesheet every
// app links, so ";", "}", "<", "\" and the like never pass.
func check(k kind, v string) error {
	switch k {
	case kindFont:
		if !fontList.MatchString(v) {
			return fmt.Errorf("want a list of font names, like %s", `"Inter", system-ui, sans-serif`)
		}
	case kindLength:
		if !length.MatchString(v) {
			return fmt.Errorf("want a length in px, rem or em, like 6px")
		}
	case kindNumber:
		if !number.MatchString(v) {
			return fmt.Errorf("want a plain number, like 1.5")
		}
	case kindWeight:
		if !weight.MatchString(v) {
			return fmt.Errorf("want a font weight from 1 to 1000, like 600")
		}
	case kindShadow:
		if !shadow.MatchString(v) {
			return fmt.Errorf("want none or a shadow, like 0 1px 2px rgb(0 0 0 / 0.2)")
		}
	case kindDuration:
		if !duration.MatchString(v) {
			return fmt.Errorf("want a duration in ms or s, like 200ms")
		}
	case kindEase:
		if !ease.MatchString(v) {
			return fmt.Errorf("want a keyword like ease-out, or cubic-bezier(0.2, 0, 0, 1) with both x from 0 to 1")
		}
	case kindJoin:
		if v != "round" && v != "miter" {
			return fmt.Errorf("want round or miter")
		}
	case kindCap:
		if v != "round" && v != "square" {
			return fmt.Errorf("want round or square")
		}
	case kindDensity:
		if _, ok := densities[v]; !ok {
			return fmt.Errorf("want comfortable or compact")
		}
	default:
		if !hexColor.MatchString(v) && !funcColor.MatchString(v) {
			return fmt.Errorf("want a colour, like #3b6fd4 or oklch(0.6 0.15 250)")
		}
	}
	return nil
}

// CSS is the stylesheet: the tokens as --op-* custom properties on :root.
// With the mode on auto the light rendition is the base and the dark one
// takes over under prefers-color-scheme: dark, saying so with its own
// color-scheme, since an app may read the computed value to learn which
// rendition it got.
func (t Theme) CSS() string {
	var b strings.Builder
	fmt.Fprintf(&b, "/* Outpost theme %q, mode %s, %s. outpost-service-spec.md §18. */\n", t.Name, t.Mode, t.Density)
	switch t.Mode {
	case ModeLight:
		writeRoot(&b, "", "light", t.Light)
	case ModeDark:
		writeRoot(&b, "", "dark", t.Dark)
	default:
		writeRoot(&b, "", "light dark", t.Light)
		b.WriteString("@media (prefers-color-scheme: dark) {\n")
		writeRoot(&b, "  ", "dark", t.Dark)
		b.WriteString("}\n")
	}
	// Last, so it wins over the dark rendition's block too.
	b.WriteString("@media (prefers-reduced-motion: reduce) {\n  :root {")
	for _, k := range stillTokens {
		fmt.Fprintf(&b, " --op-%s: 0ms;", k)
	}
	b.WriteString(" }\n}\n")
	return b.String()
}

func writeRoot(b *strings.Builder, indent, scheme string, r Rendition) {
	b.WriteString(indent + ":root {\n")
	if scheme != "" {
		fmt.Fprintf(b, "%s  color-scheme: %s;\n", indent, scheme)
	}
	for _, k := range Tokens {
		fmt.Fprintf(b, "%s  --op-%s: %s;\n", indent, k, r[k])
	}
	b.WriteString(indent + "}\n")
}

// jsonDoc is the shape of JSON: both renditions, whatever the mode, so a
// native app or a terminal can follow its own platform's appearance.
type jsonDoc struct {
	Name    string    `json:"name"`
	Mode    string    `json:"mode"`
	Density string    `json:"density"`
	Tokens  []string  `json:"tokens"`
	Light   Rendition `json:"light"`
	Dark    Rendition `json:"dark"`
}

// JSON is the theme as a document for apps that don't read CSS.
func (t Theme) JSON() []byte {
	body, err := json.MarshalIndent(jsonDoc{t.Name, t.Mode, t.Density, Tokens, t.Light, t.Dark}, "", "  ")
	if err != nil {
		return nil // can't happen: plain strings
	}
	return append(body, '\n')
}

// Header is the value of X-Outpost-Theme on a request the gateway forwards.
func (t Theme) Header() string { return t.Name + "; mode=" + t.Mode }

// ThemeColor is the browser chrome colour for a rendition, for a page's
// theme-color meta.
func (t Theme) ThemeColor(dark bool) string {
	if dark {
		return t.Dark["bg"]
	}
	return t.Light["bg"]
}

// descriptions say in a few words what each preset is like, for the portal's
// picker.
var descriptions = map[string]string{
	"night":    "Enamel night and a teal line: Outpost's own.",
	"paper":    "Bright and airy, a calm blue, soft corners.",
	"graphite": "Dense and cool, a violet accent, tight corners.",
	"ledger":   "Neutral greys and a clear blue, for reading lists all day.",
	"terminal": "Monospace everywhere, phosphor green, square corners.",
}

// Describe is a preset's description, or "" for a name that isn't one.
func Describe(name string) string { return descriptions[name] }

// DefaultDensity is the density a preset takes when none is chosen, or "" for
// a name that isn't one.
func DefaultDensity(name string) string { return presets[name].density }

// DefaultMode is the mode a preset takes when none is chosen, or "" for a
// name that isn't one.
func DefaultMode(name string) string { return presets[name].mode }

// swatchTokens are what a preview needs: enough to recognise a theme by.
var swatchTokens = []string{"bg", "surface", "rule", "text", "text-dim", "accent", "focus", "danger", "font-sans", "radius"}

// SwatchCSS is a stylesheet that previews every preset, in both renditions
// and without anyone's overrides, as --sw-* properties on an element with
// data-sw="<name>-<light|dark>". It's a file because the portal's CSP refuses
// inline styles.
func SwatchCSS() string {
	var b strings.Builder
	b.WriteString("/* Outpost theme previews, for the portal's picker. */\n")
	for _, name := range Names() {
		p := presets[name]
		for _, which := range []string{ModeLight, ModeDark} {
			r := p.with(p.light)
			if which == ModeDark {
				r = p.with(p.dark)
			}
			fmt.Fprintf(&b, "[data-sw=\"%s-%s\"] {", name, which)
			for _, k := range swatchTokens {
				fmt.Fprintf(&b, " --sw-%s: %s;", k, r[k])
			}
			b.WriteString(" }\n")
		}
	}
	return b.String()
}
