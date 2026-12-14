package gateway

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/sroberts/outpost/internal/auth"
)

// personView is one person's page under People: everything an admin can do
// to someone's access, kept off the list so the list stays something to
// scan and the actions that shut someone out are a page away from a slip.
type personView struct {
	Username, Name, Email string
	EmailSelf             bool   // set by them, so not yet used on the tailnet
	Status                string // PersonStatus's words
	Admin, Disabled       bool
	HasPassword           bool
	Groups                string
	LastSeen              string
	// Require2FA is set for them by name; Everyone is [gateway] require_2fa,
	// which needs a key of them whatever this says.
	Require2FA, Everyone bool
	Keys                 int
	// DisplayName is the name as stored, for the edit form: Name falls back
	// on the username.
	DisplayName string
	// CanInvite and CanReset say which link they can be sent; MailReady
	// that Outpost can email it.
	CanInvite, CanReset, MailReady bool
	// EditName and EditEmail are what was typed into a failed edit, put
	// back in the form rather than lost.
	EditName, EditEmail string
	// HasKey is a key a reset still leaves them needing.
	HasKey  bool
	SignIns []signInView
	Tokens  int
	// Self is the admin looking at their own page. What they'd use to shut
	// themselves out, or change their own password and keys, is on their
	// account page instead.
	Self bool
	// Notice confirms what was just done and Error says what wasn't, each in
	// the section At names.
	Notice, NoticeAt string
	Error, ErrorAt   string
	// Action is the form that failed. One that asked for the admin's
	// password shows its error at that field, with its confirm left open.
	Action      string
	MinPassword int
	// Apps are the apps they can open and why, hidden ones too, for
	// someone who isn't an admin.
	Apps []openApp
	// KnownGroups are offered as the admin types one.
	KnownGroups []string
}

// Rechecked says the failed form asked for the admin's password, so its
// error belongs inside its own confirm rather than atop the section.
func (v personView) Rechecked() bool {
	switch v.Action {
	case "admin", "keys", "unrequire", "password", "remove":
		return true
	}
	return false
}

// personDone is what each change confirms after its redirect, and the
// section it's shown in. Only these fixed verbs come from the URL.
var personDone = map[string]struct{ at, words string }{
	"admin-on":    {"access", "%s is now an admin."},
	"admin-off":   {"access", "%s is no longer an admin."},
	"groups":      {"access", "Saved %s's groups."},
	"require-on":  {"keys", "%s now needs a security key. Until they add one, signing in reaches only their account page."},
	"require-off": {"keys", "%s no longer needs a security key. Any they have still ask to be used."},
	"disabled":    {"access", "%s is turned off: signed out everywhere, with their access tokens revoked and any invite or reset link cancelled."},
	"enabled":     {"access", "%s is turned back on. They sign in as before."},
	"signout":     {"signins", "%s is signed out everywhere, with their access tokens revoked."},
	"ended":       {"signins", "That sign-in is over, along with any app it opened."},
	"keys":        {"keys", "%s's security keys and recovery codes are removed, and they're signed out everywhere. They sign in with their password next and can add a key from their account page."},
	"password":    {"password", "%s's password is set. They're signed out everywhere; tell them the new one."},
	"edited":      {"details", "Saved %s's details."},
	"confirmed":   {"details", "%s's email is confirmed. Their apps see it now, and it recognises them on the tailnet."},
}

func personPath(username string) string { return peoplePath + "/" + url.PathEscape(username) }

// servePerson answers /people/<username>.
func (g *Gateway) servePerson(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method == http.MethodPost {
		g.personSubmit(w, r, name)
		return
	}
	u, ok := g.peopleUser(w, r)
	if !ok {
		return
	}
	p, ok := g.personFor(w, r, name)
	if !ok {
		return
	}
	v := g.personData(r, u, p)
	if d, ok := personDone[r.URL.Query().Get("done")]; ok {
		v.NoticeAt = d.at
		v.Notice = strings.Replace(d.words, "%s", v.Name, 1)
	}
	g.renderPerson(w, r, u, http.StatusOK, v)
}

// personFor finds the person a page is about, or says there's nobody.
func (g *Gateway) personFor(w http.ResponseWriter, r *http.Request, name string) (auth.User, bool) {
	name = strings.ToLower(name)
	// Anything that can't be a username is nobody too, and isn't repeated
	// back: the path is the requester's, and a crafted link shouldn't put
	// its own words on the portal's page.
	if auth.ValidUsername(name) != nil {
		g.message(w, r, http.StatusNotFound, "Nobody by that name",
			"There's nobody by that name here.", peoplePath, "Back to people")
		return auth.User{}, false
	}
	p, err := g.auth.GetUser(name)
	if err == nil {
		return p, true
	}
	if errors.Is(err, auth.ErrNoSuchUser) {
		g.message(w, r, http.StatusNotFound, "Nobody by that name",
			"There's nobody called "+name+" here.", peoplePath, "Back to people")
		return auth.User{}, false
	}
	g.lg("err", err).Errorf("gateway: read person: %v", err)
	g.message(w, r, http.StatusInternalServerError, "Something went wrong",
		"Outpost couldn't read that person. Try again.", peoplePath, "Back to people")
	return auth.User{}, false
}

func (g *Gateway) personData(r *http.Request, u, p auth.User) personView {
	now := g.now()
	v := personView{
		Username: p.Username, Name: displayName(p), Email: p.Email, EmailSelf: p.EmailSelfSet,
		Status: PersonStatus(p, now), Admin: p.Admin, Disabled: p.Disabled, HasPassword: p.HasPassword,
		Groups:     strings.Join(p.Groups, ", "),
		Require2FA: p.Require2FA, Everyone: g.cfg.Require2FA,
		Keys:        p.SecurityKeys,
		Self:        p.Username == u.Username,
		MinPassword: auth.MinPasswordLen,
		DisplayName: p.DisplayName,
		HasKey:      p.SecurityKeys > 0,
		CanInvite:   !p.HasPassword && !p.Disabled,
		CanReset:    p.HasPassword && !p.Disabled && p.Username != u.Username,
		MailReady:   MailReady(g.mail),
	}
	if !p.LastLoginAt.IsZero() {
		v.LastSeen = signedInAt(now, p.LastLoginAt)
	}
	if !p.Admin {
		v.Apps = g.appsOpenTo(p, true)
	}
	v.KnownGroups = g.readPeople().groups
	if !v.Self {
		// Theirs, not the admin's: none of them is "this one".
		v.SignIns = g.signIns(r, p)
		for i := range v.SignIns {
			v.SignIns[i].This = false
		}
		n, err := g.auth.CountAccessTokens(p.Username)
		if err != nil {
			g.lg("err", err).Errorf("gateway: count access tokens: %v", err)
		}
		v.Tokens = n
	}
	return v
}

func (g *Gateway) renderPerson(w http.ResponseWriter, r *http.Request, u auth.User, status int, v personView) {
	g.render(w, r, status, "person", pageData{
		Title:    v.Name,
		Who:      displayName(u),
		Admin:    u.Admin,
		Person:   &v,
		PeopleJS: peopleURL,
	})
}

// personSelfOnly are the changes an admin makes to themselves elsewhere:
// shutting yourself out, or your own password, keys and sign-ins, which
// your account page handles with the checks that suit them.
var personSelfOnly = map[string]bool{
	"admin": true, "disable": true, "enable": true, "signout": true, "end": true,
	"keys": true, "password": true, "remove": true, "reset": true,
}

func (g *Gateway) personSubmit(w http.ResponseWriter, r *http.Request, name string) {
	if !g.sameOrigin(r) {
		g.crossOrigin(w, r)
		return
	}
	u, ok := g.peopleUser(w, r)
	if !ok {
		return
	}
	p, ok := g.personFor(w, r, name)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		g.message(w, r, http.StatusBadRequest, "That didn't go through", "The form couldn't be read. Try again.", personPath(p.Username), "Back")
		return
	}
	f := r.PostForm
	action := f.Get("action")
	ip := g.clientIP(r)
	who := p.Username
	done := func(verb string) {
		http.Redirect(w, r, personPath(who)+"?done="+verb+"#"+personDone[verb].at, http.StatusSeeOther)
	}
	fail := func(status int, at, msg string) {
		v := g.personData(r, u, p)
		v.ErrorAt, v.Error, v.Action = at, msg, action
		g.renderPerson(w, r, u, status, v)
	}
	broke := func(at string, err error) {
		g.lg("err", err, "for", who).Errorf("gateway: %s %s: %v", action, who, err)
		fail(http.StatusInternalServerError, at, "Something went wrong. Try again.")
	}
	if personSelfOnly[action] && p.Username == u.Username {
		// Not a form on the page that failed: your own page has none of
		// these, so the refusal goes atop Access.
		action = ""
		fail(http.StatusBadRequest, "access", "That's you: change your own password, keys and sign-ins on your account page. Another admin can turn you off, remove you or change your admin rights.")
		return
	}
	// tokensGone notes access tokens ended along with something else, as
	// the daemon does for the same change from the CLI.
	tokensGone := func(n int, why string) {
		if n > 0 {
			g.activity.record(EventTokenRevoke, "%d access %s for %s revoked: %s", n, plural(n, "token"), who, why)
		}
	}
	liveTokens := func() int {
		n, err := g.auth.CountAccessTokens(who)
		if err != nil {
			g.lg("err", err).Errorf("gateway: count access tokens: %v", err)
		}
		return n
	}

	switch action {
	case "admin":
		on := f.Get("admin") == "on"
		if status, msg := g.recheck(r, u, f.Get("current")); msg != "" {
			fail(status, "access", msg)
			return
		}
		if err := g.auth.SetAdmin(who, on); err != nil {
			g.storeRefused(err, fail, broke, "access")
			return
		}
		if on {
			g.activity.record(EventPeople, "%s made %s an admin from %s", u.Username, who, ip)
			done("admin-on")
		} else {
			g.activity.record(EventPeople, "%s stopped %s being an admin from %s", u.Username, who, ip)
			done("admin-off")
		}

	case "groups":
		want := groupList(f.Get("groups"))
		for _, gr := range want {
			if err := auth.ValidGroup(gr); err != nil {
				fail(http.StatusBadRequest, "access", "A group is lowercase letters, numbers, dots, dashes and underscores, such as family. "+quoted(gr)+" isn't one.")
				return
			}
		}
		keep := map[string]bool{}
		for _, gr := range want {
			keep[gr] = true
		}
		var drop []string
		for _, gr := range p.Groups {
			if !keep[gr] {
				drop = append(drop, gr)
			}
		}
		groups, err := g.auth.UpdateGroups(who, want, drop)
		if err != nil {
			broke("access", err)
			return
		}
		list := "no groups"
		if len(groups) > 0 {
			list = strings.Join(groups, ", ")
		}
		g.activity.record(EventPeople, "%s set %s's groups to %s from %s", u.Username, who, list, ip)
		done("groups")

	case "require", "unrequire":
		on := action == "require" && f.Get("require") == "on"
		// Dropping the requirement leaves a password enough to sign in as
		// them, so like the other changes that weaken an account it asks
		// for the admin's own password: a session left open isn't enough.
		if !on {
			if status, msg := g.recheck(r, u, f.Get("current")); msg != "" {
				fail(status, "keys", msg)
				return
			}
		}
		// Requiring a key of yourself with none to use would hold you to
		// your account page, People included, until one is added, and
		// where a key can't be added that's the admin locked out of
		// Outpost's pages. Add one first, then require it.
		if on && p.Username == u.Username && p.SecurityKeys == 0 && !p.Require2FA {
			fail(http.StatusBadRequest, "keys", "Add a security key on your account page first, then require it here.")
			return
		}
		if err := g.auth.SetRequire2FA(who, on); err != nil {
			broke("keys", err)
			return
		}
		if on {
			g.activity.record(EventTwoFactor, "%s required a security key of %s from %s", u.Username, who, ip)
			done("require-on")
		} else {
			g.activity.record(EventTwoFactor, "%s stopped requiring a security key of %s from %s", u.Username, who, ip)
			done("require-off")
		}

	case "disable":
		n := liveTokens()
		if err := g.auth.SetDisabled(who, true); err != nil {
			g.storeRefused(err, fail, broke, "access")
			return
		}
		g.activity.record(EventPeople, "%s turned %s off from %s", u.Username, who, ip)
		tokensGone(n, "turned off")
		done("disabled")

	case "enable":
		if err := g.auth.SetDisabled(who, false); err != nil {
			broke("access", err)
			return
		}
		g.activity.record(EventPeople, "%s turned %s back on from %s", u.Username, who, ip)
		done("enabled")

	case "signout":
		n, tokens, err := g.auth.RevokeUserAccess(who)
		if err != nil {
			broke("signins", err)
			return
		}
		g.activity.record(EventSignOut, "%s signed %s out everywhere from %s, ending %d %s", u.Username, who, ip, n, plural(n, "session"))
		tokensGone(tokens, "signed out everywhere by "+u.Username)
		done("signout")

	case "end":
		err := g.auth.EndSignIn(who, f.Get("id"))
		if err != nil && !errors.Is(err, auth.ErrNoSuchSession) {
			broke("signins", err)
			return
		}
		// One already over reads the same: it's what was asked for.
		if err == nil {
			g.activity.record(EventSignOut, "%s ended one of %s's sign-ins from %s", u.Username, who, ip)
		}
		done("ended")

	case "keys":
		if status, msg := g.recheck(r, u, f.Get("current")); msg != "" {
			fail(status, "keys", msg)
			return
		}
		keys, sessions, tokens, err := g.auth.ResetSecondFactor(who)
		if err != nil {
			broke("keys", err)
			return
		}
		g.activity.record(EventTwoFactor, "%s reset %s's security keys from %s: %d %s and the recovery codes removed, %d %s ended",
			u.Username, who, ip, keys, plural(keys, "key"), sessions, plural(sessions, "sign-in"))
		tokensGone(tokens, "security keys reset")
		done("keys")

	case "password":
		next := f.Get("password")
		if next != f.Get("confirm") {
			fail(http.StatusBadRequest, "password", "The two passwords don't match.")
			return
		}
		if err := auth.ValidPassword(next); err != nil {
			fail(http.StatusBadRequest, "password", err.Error())
			return
		}
		if status, msg := g.recheck(r, u, f.Get("current")); msg != "" {
			fail(status, "password", msg)
			return
		}
		n := liveTokens()
		g.checks <- struct{}{}
		err := g.auth.SetPassword(who, next)
		<-g.checks
		if err != nil {
			broke("password", err)
			return
		}
		g.activity.record(EventPassword, "%s set a password for %s from %s", u.Username, who, ip)
		tokensGone(n, "password set by "+u.Username)
		done("password")

	case "remove":
		// Typed, not ticked, so removing the wrong person takes more than a
		// misplaced tap.
		if strings.ToLower(strings.TrimSpace(f.Get("confirm_username"))) != who {
			fail(http.StatusBadRequest, "remove", "Type "+who+" to confirm.")
			return
		}
		if status, msg := g.recheck(r, u, f.Get("current")); msg != "" {
			fail(status, "remove", msg)
			return
		}
		n := liveTokens()
		if err := g.auth.RemoveUser(who); err != nil {
			g.storeRefused(err, fail, broke, "remove")
			return
		}
		g.activity.record(EventPeople, "%s removed %s from %s", u.Username, who, ip)
		tokensGone(n, "removed")
		http.Redirect(w, r, peoplePath+"?"+url.Values{"done": {"removed"}, "user": {who}}.Encode(), http.StatusSeeOther)

	case "edit":
		name, email := f.Get("display_name"), f.Get("email")
		if _, err := g.editPerson(who, &name, &email, u.Username, "from "+ip); err != nil {
			if errors.Is(err, auth.ErrNoSuchUser) {
				broke("details", err)
				return
			}
			v := g.personData(r, u, p)
			v.ErrorAt, v.Error, v.Action = "details", sentence(strings.TrimSuffix(err.Error(), "."))+".", action
			v.EditName, v.EditEmail = name, email
			g.renderPerson(w, r, u, http.StatusBadRequest, v)
			return
		}
		done("edited")

	case "confirm":
		// Only the address the admin was shown: had they changed it since,
		// confirming would vouch for one nobody here has looked at.
		seen := f.Get("email")
		if !p.EmailSelfSet || p.Email == "" {
			done("confirmed")
			return
		}
		err := g.auth.EditProfile(who, auth.ProfileEdit{WasName: p.DisplayName, WasEmail: seen, Name: p.DisplayName, Email: seen})
		if errors.Is(err, auth.ErrProfileChanged) {
			fail(http.StatusConflict, "details", "Their email changed since this page loaded. Check the one shown now before you confirm it.")
			return
		}
		if err != nil {
			broke("details", err)
			return
		}
		g.activity.record(EventPeople, "%s confirmed %s's email from %s", u.Username, who, ip)
		done("confirmed")

	case "invite", "reset":
		// The same links the People list makes, shown on the same panel,
		// which comes back here when the admin is done.
		reset := action == "reset"
		var (
			link IssuedLink
			err  error
		)
		switch {
		case p.Disabled:
			fail(http.StatusBadRequest, "password", "Turn "+displayName(p)+" back on first: a link can't sign in someone who's turned off.")
			return
		case reset && !p.HasPassword, !reset && p.HasPassword:
			// The page changed under the admin: they've set a password since,
			// or never had one to reset.
			fail(http.StatusBadRequest, "password", "That link doesn't fit "+displayName(p)+" any more. Here's what they can be sent now.")
			return
		case reset:
			link, err = g.resetLink(who, u.Username, "from "+ip)
		default:
			p, link, err = g.invitePerson(Invite{Username: who}, u.Username, "from "+ip)
		}
		if err != nil {
			fail(http.StatusBadRequest, "password", sentence(strings.TrimSuffix(err.Error(), "."))+".")
			return
		}
		iv := g.mailIssued(r, u, p, link, reset, f.Get("send") != "", "from "+ip)
		iv.Done = personPath(who)
		g.showIssued(w, r, u, iv)

	default:
		g.message(w, r, http.StatusBadRequest, "That didn't go through", "Outpost didn't recognise that form.", personPath(who), "Back")
	}
}

// storeRefused answers a refusal from the store: the last-admin guard, the
// one an admin can expect to meet here, in the page's words, and anything
// else as a failure that's logged rather than shown, since the store's own
// words can carry database detail the page has no business repeating.
func (g *Gateway) storeRefused(err error, fail func(int, string, string), broke func(string, error), at string) {
	if strings.Contains(err.Error(), "last enabled admin") {
		fail(http.StatusBadRequest, at, "They're the only admin who can sign in. Make someone else an admin first, so someone can still manage Outpost.")
		return
	}
	broke(at, err)
}
