package gateway

import (
	"net/http"
	"strings"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/theme"
)

// The Theme page: an admin picks the look the portal and its apps share. The
// pick takes effect at once, with no restart: the gateway swaps what it
// serves, the portal's next page links the new theme, and each app gets it
// the next time it revalidates /.outpost/theme.css.

const (
	themePagePath = "/theme"
	// swatchPath previews every preset for the picker, generated from the
	// presets once.
	swatchPath = "/.outpost/static/theme-swatches.css"
)

var (
	swatchCSS  = []byte(theme.SwatchCSS())
	swatchHash = assetHash(swatchCSS)
	swatchURL  = swatchPath + "?v=" + swatchHash
)

// themeView is what the Theme page shows.
type themeView struct {
	Options    []themeOption
	Modes      []themeMode
	FromPortal bool
	// Density is the sizes in use, comfortable or compact.
	Density string
	// Densities are offered when the chooser can keep one.
	Densities []themeMode
	Notice    string
	Error     string
}

type themeOption struct {
	Name, Title, Description string
	// Density is the preset's own sizes, named beside it so the Sizes
	// choice's "The theme's own" can be read off the list.
	Density string
	Current bool
}

type themeMode struct {
	Value, Label, Hint string
	Current            bool
}

func (g *Gateway) themePage(w http.ResponseWriter, r *http.Request) {
	u, ok := g.adminUser(w, r, themePagePath, "Only an admin can change the theme.")
	if !ok {
		return
	}
	v := themeView{}
	switch r.URL.Query().Get("done") {
	case "saved":
		v.Notice = "Saved. Apps that follow the theme show it the next time they load a page."
	case "reset":
		v.Notice = "Back to the theme config.toml names."
	}
	g.renderTheme(w, r, u, http.StatusOK, v)
}

func (g *Gateway) renderTheme(w http.ResponseWriter, r *http.Request, u auth.User, status int, v themeView) {
	cur := g.currentTheme().t
	chosenMode := cur.Mode
	if mode, ok := g.themes.FromPortal(); ok {
		v.FromPortal = true
		chosenMode = mode
	} else if cur.Mode == theme.DefaultMode(cur.Name) {
		// Whatever config.toml says, a mode that is the preset's own reads
		// as "the theme's own", so switching presets keeps meaning that.
		chosenMode = ""
	}
	v.Density = cur.Density
	// Each preset's own sizes are named beside it only while they're the ones
	// that apply; a picked or configured density overrides every preset, and
	// the list would then contradict the page.
	presetSizes := false
	if dc, ok := g.themes.(DensityChooser); ok {
		picked, configured := dc.Densities()
		presetSizes = picked == "" && configured == ""
		v.Densities = densityOptions(configured)
		for i := range v.Densities {
			v.Densities[i].Current = v.Densities[i].Value == picked
		}
	}
	for _, n := range theme.Names() {
		o := themeOption{Name: n, Title: titleCase(n), Description: theme.Describe(n), Current: n == cur.Name}
		if presetSizes {
			o.Density = titleCase(theme.DefaultDensity(n))
		}
		v.Options = append(v.Options, o)
	}
	v.Modes = []themeMode{
		{Value: "", Label: "The theme's own", Hint: "Dark for Night, Graphite and Terminal; each device's choice for Paper and Ledger."},
		{Value: theme.ModeAuto, Label: "Each device's choice", Hint: "Light or dark, as the phone or computer is set."},
		{Value: theme.ModeLight, Label: "Always light"},
		{Value: theme.ModeDark, Label: "Always dark"},
	}
	for i := range v.Modes {
		v.Modes[i].Current = v.Modes[i].Value == chosenMode
	}
	g.render(w, r, status, "theme", pageData{
		Title:     "Theme",
		Who:       displayName(u),
		Admin:     u.Admin,
		Theme:     &v,
		SwatchCSS: swatchURL,
	})
}

func (g *Gateway) themeSubmit(w http.ResponseWriter, r *http.Request) {
	if !g.sameOrigin(r) {
		g.crossOrigin(w, r)
		return
	}
	u, ok := g.adminUser(w, r, themePagePath, "Only an admin can change the theme.")
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		g.message(w, r, http.StatusBadRequest, "That didn't go through", "The form couldn't be read. Try again.", themePagePath, "Back to Theme")
		return
	}
	var (
		t    theme.Theme
		err  error
		done string
	)
	switch r.PostForm.Get("action") {
	case "choose":
		name, mode := r.PostForm.Get("name"), r.PostForm.Get("mode")
		if dc, ok := g.themes.(DensityChooser); ok {
			t, err = dc.ChooseWithDensity(name, mode, r.PostForm.Get("density"), u.Username)
		} else {
			t, err = g.themes.Choose(name, mode, u.Username)
		}
		done = "saved"
	case "reset":
		t, err = g.themes.Reset()
		done = "reset"
	default:
		g.message(w, r, http.StatusBadRequest, "That didn't go through", "The form couldn't be read. Try again.", themePagePath, "Back to Theme")
		return
	}
	if err != nil {
		g.renderTheme(w, r, u, http.StatusBadRequest, themeView{Error: sentence(err.Error())})
		return
	}
	g.setTheme(t)
	if done == "reset" {
		g.activity.record(EventTheme, "%s put the theme back to config.toml's, %s, %s sizes, from %s", u.Username, t.Header(), t.Density, g.clientIP(r))
	} else {
		g.activity.record(EventTheme, "%s chose the theme %s, %s sizes, from %s", u.Username, t.Header(), t.Density, g.clientIP(r))
	}
	http.Redirect(w, r, themePagePath+"?done="+done, http.StatusSeeOther)
}

// densityOptions are the Theme page's sizes. The first leaves them to
// config.toml, which says it by name when it sets one, and otherwise leaves
// them to each preset.
func densityOptions(configured string) []themeMode {
	first := themeMode{Value: "", Label: "The theme's own", Hint: presetDensities()}
	if configured != "" {
		first = themeMode{Value: "", Label: "config.toml's", Hint: titleCase(configured) + ", as density under [theme] there sets."}
	}
	return []themeMode{
		first,
		{Value: theme.DensityComfortable, Label: "Comfortable", Hint: "Full-size text and touch-sized controls."},
		{Value: theme.DensityCompact, Label: "Compact", Hint: "Smaller text and tighter rows, for a desk. The portal keeps its buttons touch-sized on a phone."},
	}
}

// presetDensities says which presets are which, as "Comfortable for Night
// and Paper; compact for Graphite, Ledger and Terminal."
func presetDensities() string {
	var parts []string
	for _, d := range []string{theme.DensityComfortable, theme.DensityCompact} {
		var names []string
		for _, n := range theme.Names() {
			if theme.DefaultDensity(n) == d {
				names = append(names, titleCase(n))
			}
		}
		if len(names) == 0 {
			continue
		}
		list := names[0]
		if len(names) > 1 {
			list = strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
		}
		parts = append(parts, d+" for "+list)
	}
	s := strings.Join(parts, "; ")
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:] + "."
}

// serveSwatches answers swatchPath. The bytes never change under a running
// gateway, so a request naming their hash may keep them for good.
func (g *Gateway) serveSwatches(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/css; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	if r.URL.Query().Get("v") == swatchHash {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "public, max-age=3600")
	}
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(swatchCSS) // a client that hung up has nothing to be told
}
