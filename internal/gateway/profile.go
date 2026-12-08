package gateway

import (
	"errors"
	"net/http"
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
}

// openApp is one app its viewer can open, with why, so someone can see what
// is theirs to use and ask the right person about the rest.
type openApp struct {
	Title string
	URL   string
	Why   string
}

// openApps lists the apps u can open, as the catalog does, with the allow
// entry that lets them in. Admins open everything, so the page says so
// instead of listing it.
func (g *Gateway) openApps(u auth.User) []openApp {
	var out []openApp
	for _, rt := range g.routes.all() {
		if !allowed(u, rt) || rt.Hidden {
			continue
		}
		out = append(out, openApp{Title: g.titleOf(rt.Name), URL: g.appOrigin(rt.Name) + "/", Why: whyAllowed(u, rt)})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title) })
	return out
}

// whyAllowed names what in an app's allow list lets u in, preferring their
// own name to a group, since that's the one that stays if groups change.
func whyAllowed(u auth.User, rt route) string {
	if len(rt.Allow) == 0 {
		return "Open to everyone here"
	}
	var group string
	for _, a := range rt.Allow {
		if a == u.Username {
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
		d.Profile = &profileView{Name: name, Email: email, Error: msg, Rechecked: rechecked}
		g.render(w, r, status, "account", d)
	}
	taken := func() {
		d := g.accountData(r, u)
		d.Profile = &profileView{Name: name, Email: email, EmailTaken: true,
			Error: "Someone else here already has that email. Use one that's yours alone."}
		g.render(w, r, http.StatusBadRequest, "account", d)
	}
	if err := auth.ValidProfile(name, email); err != nil {
		fail(http.StatusBadRequest, sentence(err.Error())+".", false)
		return
	}
	emailChanged := !strings.EqualFold(email, strings.TrimSpace(u.Email))
	if emailChanged {
		if status, msg := g.recheck(r, u, r.PostForm.Get("current")); msg != "" {
			fail(status, msg, true)
			return
		}
	}
	err := g.auth.SetOwnProfile(u.Username, name, email)
	switch {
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
