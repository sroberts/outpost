package gateway

import (
	"net/http"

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
	// Density is the sizes in use, comfortable or compact. It's the preset's
	// own unless config.toml's [theme] sets one, so it's shown, not picked.
	Density string
	Notice  string
	Error   string
}

type themeOption struct {
	Name, Title, Description string
	Current                  bool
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
	for _, n := range theme.Names() {
		v.Options = append(v.Options, themeOption{Name: n, Title: titleCase(n), Description: theme.Describe(n), Current: n == cur.Name})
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
		t, err = g.themes.Choose(r.PostForm.Get("name"), r.PostForm.Get("mode"), u.Username)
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
		g.activity.record(EventTheme, "%s put the theme back to config.toml's, %s, from %s", u.Username, t.Header(), g.clientIP(r))
	} else {
		g.activity.record(EventTheme, "%s chose the theme %s from %s", u.Username, t.Header(), g.clientIP(r))
	}
	http.Redirect(w, r, themePagePath+"?done="+done, http.StatusSeeOther)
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
