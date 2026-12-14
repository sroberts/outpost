package gateway

import (
	"errors"
	"net/http"
	"net/mail"
	"sort"
	"strings"

	"github.com/sroberts/outpost/internal/auth"
)

// profileView is the account page's form for its owner's name and email.
type profileView struct {
	Name, Email string
	Notice      string
	Error       string
	// Rechecked is an error from the password the form asks for, which
	// goes beside that field rather than atop the form.
	Rechecked bool
	// EmailTaken marks the email field as the one at fault.
	EmailTaken bool
	// Unconfirmed is a saved email they set themselves, which apps aren't
	// told until an admin confirms it (appEmail).
	Unconfirmed bool
	// Saved is the email as stored, so the page can ask for the password
	// only once the one typed differs from it.
	Saved string
}

// openApp is one app its viewer can open, with why, so someone can see what
// is theirs to use and ask the right person about the rest.
type openApp struct {
	Name  string
	Title string
	URL   string
	Why   string
}

// openApps lists the apps u can open, as the catalog does, with the allow
// entry that lets them in. Admins open everything, so the page says so
// instead of listing it.
func (g *Gateway) openApps(u auth.User) []openApp { return g.appsOpenTo(u, false) }

// appsOpenTo is openApps, or with aboutThem, the same for an admin looking
// at u's page: the apps hidden from the catalog too, since u can still open
// them, and the reasons said of u rather than to them.
func (g *Gateway) appsOpenTo(u auth.User, aboutThem bool) []openApp {
	var out []openApp
	for _, rt := range g.routes.all() {
		if !allowed(u, rt) || (rt.Hidden && !aboutThem) {
			continue
		}
		// Named as the catalog names it, so an untitled app reads the same
		// in both places.
		title := rt.Title
		if title == "" {
			title = titleCase(rt.Name)
		}
		out = append(out, openApp{Name: rt.Name, Title: title, URL: g.appOrigin(rt.Name) + "/", Why: whyAllowed(u, rt, aboutThem)})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title) })
	return out
}

// whyAllowed names what in an app's allow list lets u in, preferring their
// own name to a group, since that's the one that stays if groups change.
func whyAllowed(u auth.User, rt route, aboutThem bool) string {
	if len(rt.Allow) == 0 {
		return "Open to everyone here"
	}
	var group string
	for _, a := range rt.Allow {
		if a == u.Username {
			if aboutThem {
				return "Shared with them by name"
			}
			return "Shared with you"
		}
		if g, ok := strings.CutPrefix(a, "group:"); ok && group == "" {
			for _, mine := range u.Groups {
				if mine == g {
					group = g
				}
			}
		}
	}
	if group == "" {
		// Neither their name nor a group of theirs: only an admin, whom
		// allowed lets in regardless, gets here.
		return "Every app opens for an admin"
	}
	return "Through the " + group + " group"
}

// saveDetails changes the account owner's display name and email. A new
// email asks for the password again, as the design has it: reset links go
// there, so a session left open mustn't be able to redirect them. A name
// alone doesn't, since it changes nothing anyone can do.
func (g *Gateway) saveDetails(w http.ResponseWriter, r *http.Request, u auth.User) {
	name := strings.TrimSpace(r.PostForm.Get("name"))
	email := strings.TrimSpace(r.PostForm.Get("email"))
	fail := func(status int, msg string, rechecked bool) {
		d := g.accountData(r, u)
		d.Profile = &profileView{Name: name, Email: email, Error: msg, Rechecked: rechecked, Saved: u.Email}
		g.render(w, r, status, "account", d)
	}
	taken := func() {
		d := g.accountData(r, u)
		d.Profile = &profileView{Name: name, Email: email, EmailTaken: true, Saved: u.Email,
			Error: "Someone else here already has that email. Use one that's yours alone."}
		g.render(w, r, http.StatusBadRequest, "account", d)
	}
	if err := auth.ValidProfile(name, email); err != nil {
		fail(http.StatusBadRequest, sentence(err.Error())+".", false)
		return
	}
	if msg := ownDetailsProblem(name, email); msg != "" {
		fail(http.StatusBadRequest, msg, false)
		return
	}
	// Decided as the store decides it: a form that thought nothing changed
	// while the store saw a new address would skip the password for it.
	emailChanged := auth.NormEmail(email) != auth.NormEmail(u.Email)
	if emailChanged {
		if status, msg := g.recheck(r, u, r.PostForm.Get("current")); msg != "" {
			fail(status, msg, true)
			return
		}
	}
	// An admin's own email counts as confirmed: they'd only have to save
	// it again on the People page, where SetProfile vouches for it anyway.
	// Saved only over what this request read: an admin's change made since
	// would otherwise be written back over, and the password check above
	// was decided against it.
	err := g.auth.EditProfile(u.Username, auth.ProfileEdit{
		WasName: u.DisplayName, WasEmail: u.Email, Name: name, Email: email, Self: !u.Admin,
	})
	switch {
	case errors.Is(err, auth.ErrProfileChanged):
		cur, gerr := g.auth.GetUser(u.Username)
		if gerr != nil {
			g.lg("err", gerr).Errorf("gateway: save details for %s: %v", u.Username, gerr)
			fail(http.StatusInternalServerError, "Something went wrong. Try again.", false)
			return
		}
		d := g.accountData(r, cur)
		d.Profile = &profileView{Name: cur.DisplayName, Email: cur.Email, Saved: cur.Email,
			Error: "Your details were changed while you were saving. Here they are now; make your change again."}
		g.render(w, r, http.StatusConflict, "account", d)
		return
	case errors.Is(err, auth.ErrEmailTaken):
		// Not who has it: this page isn't an admin's, and that would say
		// which of the people here uses which address.
		taken()
		return
	case err != nil:
		g.lg("err", err).Errorf("gateway: save details for %s: %v", u.Username, err)
		fail(http.StatusInternalServerError, "Something went wrong. Try again.", false)
		return
	}
	var what []string
	if name != u.DisplayName {
		what = append(what, "name")
	}
	if emailChanged {
		what = append(what, "email")
	}
	if len(what) > 0 {
		g.activity.record(EventPeople, "%s changed their own %s from %s", u.Username, strings.Join(what, " and "), g.clientIP(r))
	}
	http.Redirect(w, r, "/account?saved=details#details", http.StatusSeeOther)
}

// ownDetailsProblem is what's wrong with a name and email someone gives
// themselves, beyond what the store checks for anyone, in words for the
// form; "" if nothing is. An admin's say-so stands behind an email set on
// the People page. One set here has only its owner's, and apps are handed
// it, so it must be one plain address rather than a list or a name and an
// address. And neither may carry the characters that reorder text, which
// would let a name read as someone else's on the People page.
func ownDetailsProblem(name, email string) string {
	if strings.ContainsFunc(name, bidiControl) {
		return "Your name can't contain characters that change the direction of text."
	}
	if email == "" {
		return ""
	}
	if strings.ContainsFunc(email, bidiControl) {
		return "That email contains characters that change the direction of text."
	}
	if a, err := mail.ParseAddress(email); err != nil || a.Name != "" || a.Address != email {
		return "Enter one email address, like name@example.com."
	}
	return ""
}

// bidiControl is a character that overrides or isolates text direction
// (U+202A–U+202E, U+2066–U+2069) or marks it (U+200E, U+200F, U+061C).
func bidiControl(r rune) bool {
	switch {
	case r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069:
		return true
	}
	return r == 0x200E || r == 0x200F || r == 0x061C
}
