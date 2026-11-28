package config

import (
	"fmt"
	"slices"
	"strings"

	"github.com/sroberts/outpost/internal/theme"
)

// Theme is the look the portal and every app that follows it share. See
// docs/design/themes.md.
type Theme struct {
	// Name is a preset; unset is theme.DefaultName.
	Name string `toml:"name" json:"name,omitempty"`
	// Mode is auto, light or dark; unset is the preset's own.
	Mode string `toml:"mode" json:"mode,omitempty"`
	// Light and Dark override tokens in each rendition, keyed by token name
	// without the --op- prefix.
	Light map[string]string `toml:"light" json:"light,omitempty"`
	Dark  map[string]string `toml:"dark" json:"dark,omitempty"`
}

// IsZero reports whether nothing is set, so the theme is the default.
func (t Theme) IsZero() bool {
	return t.Name == "" && t.Mode == "" && len(t.Light) == 0 && len(t.Dark) == 0
}

// Resolved is the theme these settings make.
func (t Theme) Resolved() (theme.Theme, error) {
	return theme.Resolve(t.Name, t.Mode, t.Light, t.Dark)
}

func (t Theme) validate() error {
	_, err := t.Resolved()
	return err
}

// render writes [theme] only when something is set, so a file that never had
// one is written as it was.
func (t Theme) render(b *strings.Builder) {
	if t.IsZero() {
		return
	}
	b.WriteString("\n[theme]\n")
	b.WriteString("# The look the portal and its apps share: one of " + strings.Join(theme.Names(), ", ") + ".\n")
	b.WriteString("# mode is auto (follow each device), light or dark.\n")
	if t.Name != "" {
		fmt.Fprintf(b, "name = %q\n", t.Name)
	}
	if t.Mode != "" {
		fmt.Fprintf(b, "mode = %q\n", t.Mode)
	}
	renderTokens(b, "theme.light", t.Light)
	renderTokens(b, "theme.dark", t.Dark)
}

func renderTokens(b *strings.Builder, table string, m map[string]string) {
	if len(m) == 0 {
		return
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	fmt.Fprintf(b, "\n[%s]\n", table)
	for _, k := range keys {
		fmt.Fprintf(b, "%q = %q\n", k, m[k])
	}
}
