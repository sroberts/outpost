package gateway

import (
	"net/http"

	"github.com/sroberts/outpost/internal/theme"
)

// The theme is served from the gateway's own corner of every host, the
// portal's and each app's, so an app links it from its own origin and its
// CSP needs nothing beyond 'self'. Outpost never puts it into an app's pages
// itself: rewriting what an app sent would break its CSP and integrity
// checks, so following the theme is the app's choice. See
// outpost-service-spec.md §18.
const (
	themeCSSPath  = "/.outpost/theme.css"
	themeJSONPath = "/.outpost/theme.json"
	// ThemeHeader tells an app the theme on each request it gets with an
	// identity, so a server rendering pages can choose before it answers.
	ThemeHeader = "X-Outpost-Theme"
)

// themeFiles is the resolved theme as it's served, rendered once: it can't
// change under a running gateway.
type themeFiles struct {
	t              theme.Theme
	css, json      []byte
	cssTag, jsTag  string // the ETags, hashes of the bytes
	cssURL         string // the portal's own link, carrying the hash
	header         string
	colorLight     string
	colorDark      string
	colorSchemeTag string // the color-scheme meta's content
}

func newThemeFiles(t theme.Theme) *themeFiles {
	css := []byte(t.CSS())
	js := t.JSON()
	f := &themeFiles{
		t: t, css: css, json: js,
		cssTag:     assetHash(css),
		jsTag:      assetHash(js),
		header:     t.Header(),
		colorLight: t.ThemeColor(false),
		colorDark:  t.ThemeColor(true),
	}
	f.cssURL = themeCSSPath + "?v=" + f.cssTag
	switch t.Mode {
	case theme.ModeLight:
		f.colorSchemeTag = "light"
	case theme.ModeDark:
		f.colorSchemeTag = "dark"
	default:
		f.colorSchemeTag = "light dark"
	}
	return f
}

// serveTheme answers themeCSSPath and themeJSONPath. Anyone may have them:
// they're colours and fonts, and a sign-in page needs them before there's a
// session. They're revalidated on every load, cheaply, by ETag, so a theme
// changed at a restart reaches every app without anyone clearing a cache;
// the portal's own link names the bytes by hash and may keep them.
func (g *Gateway) serveTheme(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	th := g.currentTheme()
	body, tag, ctype := th.css, th.cssTag, "text/css; charset=utf-8"
	if r.URL.Path == themeJSONPath {
		body, tag, ctype = th.json, th.jsTag, "application/json"
	}
	h := w.Header()
	etag := `"` + tag + `"`
	h.Set("ETag", etag)
	h.Set("X-Content-Type-Options", "nosniff")
	// Apps on other hosts may read the JSON from script; it holds nothing
	// that isn't already public here.
	h.Set("Access-Control-Allow-Origin", "*")
	if r.URL.Query().Get("v") == tag {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "no-cache")
	}
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", ctype)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body) // a client that hung up has nothing to be told
}

// ThemeChooser keeps the theme an admin picks on the portal. The daemon keeps
// the pick apart from config.toml, which is the operator's own file, and the
// pick wins over the file's name and mode; the file's token overrides still
// apply.
type ThemeChooser interface {
	// Choose keeps name and mode ("" for the preset's own) as the portal's
	// pick, and returns the theme they make.
	Choose(name, mode, by string) (theme.Theme, error)
	// Reset forgets the pick and returns config.toml's theme.
	Reset() (theme.Theme, error)
	// FromPortal reports whether there's a pick, and the mode it chose.
	FromPortal() (mode string, ok bool)
}

// DensityChooser is a ThemeChooser that keeps a density with the pick. It's
// apart so a chooser without one still serves; the Theme page then shows the
// sizes in use without offering a choice.
type DensityChooser interface {
	ThemeChooser
	// ChooseWithDensity is Choose with a density too: comfortable, compact,
	// or "" to leave the sizes to config.toml, and so to the preset.
	ChooseWithDensity(name, mode, density, by string) (theme.Theme, error)
	// Densities reports the pick's density ("" when there's no pick or it
	// leaves the sizes to config.toml) and config.toml's ("" for the
	// preset's own).
	Densities() (picked, configured string)
}

// currentTheme is the theme being served.
func (g *Gateway) currentTheme() *themeFiles { return g.themeNow.Load() }

// setTheme serves t from now on, everywhere at once: the portal's next page
// links it, and every app's next revalidation of theme.css gets it.
func (g *Gateway) setTheme(t theme.Theme) { g.themeNow.Store(newThemeFiles(t)) }

func themeOrDefault(t theme.Theme) theme.Theme {
	if t.Name == "" {
		return theme.Default()
	}
	return t
}

// primaryColor is the ground of the rendition a viewer most likely sees: the
// one the mode names, or light when the device chooses. It's for places that
// take one colour, like the web app manifest.
func (f *themeFiles) primaryColor() string {
	if f.t.Mode == theme.ModeDark {
		return f.colorDark
	}
	return f.colorLight
}
