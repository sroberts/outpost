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
	"regexp"
	"slices"
	"strings"
)

// Modes. Auto follows the viewer's device, through prefers-color-scheme.
const (
	ModeAuto  = "auto"
	ModeLight = "light"
	ModeDark  = "dark"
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
}

var tokenKind = map[string]kind{
	"font-sans": kindFont, "font-mono": kindFont,
	"radius": kindLength, "radius-pill": kindLength,
}

// Rendition is one complete set of token values.
type Rendition map[string]string

// Theme is a resolved theme: every token set in both renditions.
type Theme struct {
	Name  string
	Mode  string
	Light Rendition
	Dark  Rendition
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
// rendition, keyed by token name without the --op- prefix.
func Resolve(name, mode string, light, dark map[string]string) (Theme, error) {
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
	t := Theme{Name: name, Mode: mode, Light: p.with(p.light), Dark: p.with(p.dark)}
	if err := apply(t.Light, light, "light"); err != nil {
		return Theme{}, err
	}
	if err := apply(t.Dark, dark, "dark"); err != nil {
		return Theme{}, err
	}
	return t, nil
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
		if err := check(tokenKind[k], v); err != nil {
			return fmt.Errorf("%s.%s = %q: %w", which, k, over[k], err)
		}
		r[k] = v
	}
	return nil
}

var (
	hexColor  = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)
	funcColor = regexp.MustCompile(`^(rgb|rgba|hsl|hsla|oklch|oklab|lab|lch)\([0-9a-zA-Z.%+\-/ ,]+\)$`)
	length    = regexp.MustCompile(`^(0|[0-9]+(\.[0-9]+)?(px|rem|em))$`)
	// A font list: names, quoted or not, separated by commas. Quotes must
	// pair up, and nothing that could end the declaration gets through.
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
	fmt.Fprintf(&b, "/* Outpost theme %q, mode %s. outpost-service-spec.md §18. */\n", t.Name, t.Mode)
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
	Name   string    `json:"name"`
	Mode   string    `json:"mode"`
	Tokens []string  `json:"tokens"`
	Light  Rendition `json:"light"`
	Dark   Rendition `json:"dark"`
}

// JSON is the theme as a document for apps that don't read CSS.
func (t Theme) JSON() []byte {
	body, err := json.MarshalIndent(jsonDoc{t.Name, t.Mode, Tokens, t.Light, t.Dark}, "", "  ")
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
