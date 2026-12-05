package gateway

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sroberts/outpost/internal/auth"
)

// tokensPath is the admin's list of everyone's access tokens (#105). Each
// user manages their own from the account page.
const tokensPath = "/tokens"

// tokenGrace is how long a rotated token goes on working, so whatever uses
// it can be moved to the new one without an outage.
const tokenGrace = 24 * time.Hour

// maxTokenName keeps a token's name to something a list can show.
const maxTokenName = 64

// tokenExpiry is one of the lifetimes the create form offers.
type tokenExpiry struct {
	Value, Label string
	TTL          time.Duration // zero is never
}

// tokenExpiries are the lifetimes on offer, shortest first. Never is last,
// and the form warns about it.
var tokenExpiries = []tokenExpiry{
	{"7d", "7 days", 7 * 24 * time.Hour},
	{"30d", "30 days", 30 * 24 * time.Hour},
	{"90d", "90 days", 90 * 24 * time.Hour},
	{"365d", "A year", 365 * 24 * time.Hour},
	{"never", "Never", 0},
}

// tokenExpiryDefault is the lifetime the create form starts on.
const tokenExpiryDefault = "30d"

// tokenView is one access token as a page shows it. It never holds a secret.
type tokenView struct {
	ID       int64
	Username string
	Name     string
	Apps     string // "Only …" in words; "" for every app the user can open
	Created  string
	Expires  string
	Used     string
	Internet bool
	Expired  bool
	// Replaced is set on a token a rotation has replaced, which only works
	// out its grace and can't be rotated again.
	Replaced bool
}

// tokenApp is one app the create form offers to scope a token to.
type tokenApp struct {
	Name, Title string
	Checked     bool
}

// tokensData is the account page's access tokens panel.
type tokensData struct {
	List     []tokenView
	Apps     []tokenApp
	Expiries []tokenExpiry
	// What the create form had, when it comes back with an error.
	Name, Expiry string
	Some         bool // "Only these apps" was chosen
	Notice       string
	Error        string
	ErrorIn      string // "create", "rotate" or "revoke"
	ErrorID      int64  // the token a rotate error is about
	GraceWords   string
}

// newToken is the page that shows a token's secret, the one time it's shown.
type newToken struct {
	Secret  string
	Name    string
	Apps    string
	Expires string
	Rotated string // when the token it replaced stops working, after a rotate
	Example string // an app's address, for the example request
}

// tokenWhen says when, to the day: tokens are made and expire in days.
func tokenWhen(now, at time.Time) string {
	now, at = now.Local(), at.Local()
	if now.Year() == at.Year() {
		return at.Format("2 Jan")
	}
	return at.Format("2 Jan 2006")
}

func (g *Gateway) tokenView(t auth.AccessToken, now time.Time) tokenView {
	v := tokenView{ID: t.ID, Username: t.Username, Name: t.Name, Internet: t.Internet, Expired: t.Expired(now), Replaced: t.RotatedTo != 0}
	if v.Name == "" {
		v.Name = "Token " + strconv.FormatInt(t.ID, 10)
	}
	if len(t.Apps) > 0 {
		titles := make([]string, 0, len(t.Apps))
		for _, a := range t.Apps {
			titles = append(titles, g.titleOf(a))
		}
		v.Apps = "Only " + strings.Join(titles, ", ")
	}
	v.Created = "Made " + tokenWhen(now, t.CreatedAt)
	switch {
	case t.ExpiresAt.IsZero():
		v.Expires = "never expires"
	case v.Expired:
		v.Expires = "expired " + tokenWhen(now, t.ExpiresAt)
	case v.Replaced:
		v.Expires = "replaced; works until " + t.ExpiresAt.Local().Format("2 Jan at 15:04")
	case t.ExpiresAt.Sub(now) < 48*time.Hour:
		v.Expires = "expires " + t.ExpiresAt.Local().Format("2 Jan at 15:04")
	default:
		v.Expires = "expires " + tokenWhen(now, t.ExpiresAt)
	}
	switch {
	case t.LastUsedAt.IsZero():
		v.Used = "Never used"
	case now.Sub(t.LastUsedAt) < auth.AccessTokenTouchEvery:
		v.Used = "Used in the last hour"
	default:
		v.Used = "Last used " + tokenWhen(now, t.LastUsedAt)
	}
	if t.LastUsedIP != "" && !t.LastUsedAt.IsZero() {
		v.Used += " from " + t.LastUsedIP
	}
	return v
}

// tokensData builds u's panel. A failure to list leaves the list empty and
// says so, rather than losing the page.
func (g *Gateway) tokensData(u auth.User) *tokensData {
	d := &tokensData{Expiries: tokenExpiries, Expiry: tokenExpiryDefault, GraceWords: "a day"}
	list, err := g.auth.ListAccessTokens(u.Username)
	if err != nil {
		g.lg("err", err).Errorf("gateway: list access tokens: %v", err)
		d.Error, d.ErrorIn = "Your tokens couldn't be listed. Try again.", "revoke"
	}
	now := g.now()
	for _, t := range list {
		d.List = append(d.List, g.tokenView(t, now))
	}
	d.Apps = g.tokenApps(u)
	return d
}

// tokenApps is the apps u can open, by title, which a token can be scoped to.
func (g *Gateway) tokenApps(u auth.User) []tokenApp {
	var apps []tokenApp
	for _, rt := range g.routes.all() {
		if allowed(u, rt) {
			apps = append(apps, tokenApp{Name: rt.Name, Title: g.titleOf(rt.Name)})
		}
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].Title < apps[j].Title })
	return apps
}

// tokensSubmit handles the account page's token forms. Making a token, by
// creating or rotating one, asks for the password again, as changing it
// does, so a session left open can't be turned into a credential that
// outlives it. Revoking only takes something away, so it doesn't.
func (g *Gateway) tokensSubmit(w http.ResponseWriter, r *http.Request, u auth.User) {
	d := g.accountData(r, u)
	t := d.Tokens
	fail := func(status int, in string, id int64, msg string) {
		t.Error, t.ErrorIn, t.ErrorID = msg, in, id
		g.render(w, r, status, "account", d)
	}
	ip := g.clientIP(r)
	f := r.PostForm

	switch f.Get("action") {
	case "token-create":
		t.Name = strings.TrimSpace(f.Get("name"))
		t.Expiry = f.Get("expires")
		reach := map[string]bool{}
		for i := range t.Apps {
			reach[t.Apps[i].Name] = true
		}
		var apps []string
		for _, a := range f["app"] {
			if !reach[a] {
				fail(http.StatusBadRequest, "create", 0, "Pick apps from the list.")
				return
			}
			apps = append(apps, a)
		}
		for i := range t.Apps {
			for _, a := range apps {
				if t.Apps[i].Name == a {
					t.Apps[i].Checked = true
				}
			}
		}
		// The scope is chosen outright, so a token is never wider than the
		// person meant: apps ticked under "every app" are a mistake to say
		// so about, not a quiet widening. A form without the choice (no
		// script ever removes it, but an old page might) goes by the boxes.
		scope := f.Get("scope")
		t.Some = scope == "some" || (scope == "" && len(apps) > 0)
		var exp *tokenExpiry
		for i := range tokenExpiries {
			if tokenExpiries[i].Value == t.Expiry {
				exp = &tokenExpiries[i]
			}
		}
		switch {
		case t.Name == "":
			fail(http.StatusBadRequest, "create", 0, "Give the token a name, so you can tell what uses it.")
			return
		case len([]rune(t.Name)) > maxTokenName:
			fail(http.StatusBadRequest, "create", 0, fmt.Sprintf("Keep the name to %d characters.", maxTokenName))
			return
		case t.Some && len(apps) == 0:
			fail(http.StatusBadRequest, "create", 0, "Pick at least one app, or choose every app.")
			return
		case scope == "all" && len(apps) > 0:
			fail(http.StatusBadRequest, "create", 0, "You picked apps but chose every app. Choose only these apps to limit it, or clear the boxes.")
			return
		case exp == nil:
			fail(http.StatusBadRequest, "create", 0, "Pick when the token expires.")
			return
		}
		if status, msg := g.recheck(r, u, f.Get("current")); msg != "" {
			fail(status, "create", 0, msg)
			return
		}
		secret, tok, err := g.auth.CreateAccessToken(u.Username, t.Name, apps, exp.TTL)
		if err != nil {
			g.lg("err", err).Errorf("gateway: create access token: %v", err)
			fail(http.StatusBadRequest, "create", 0, "The token couldn't be made: "+strings.TrimSuffix(err.Error(), ".")+".")
			return
		}
		g.activity.record(EventTokenCreate, "access token %d created for %s from %s in the portal", tok.ID, u.Username, ip)
		g.renderNewToken(w, r, u, secret, tok, auth.AccessToken{})

	case "token-rotate":
		id, err := strconv.ParseInt(f.Get("id"), 10, 64)
		if err != nil {
			fail(http.StatusBadRequest, "rotate", 0, "That token couldn't be found.")
			return
		}
		if status, msg := g.recheck(r, u, f.Get("current")); msg != "" {
			fail(status, "rotate", id, msg)
			return
		}
		secret, tok, old, err := g.auth.RotateAccessToken(u.Username, id, tokenGrace)
		if errors.Is(err, auth.ErrTokenRotated) {
			fail(http.StatusConflict, "rotate", id, "That token has already been replaced. Rotate the new one instead.")
			return
		}
		if errors.Is(err, auth.ErrNoSuchAccessToken) {
			// Revoked or expired in another tab, or not theirs: all the same.
			fail(http.StatusNotFound, "rotate", id, "That token has expired or been revoked, so there's nothing to rotate. Make a new one instead.")
			return
		}
		if err != nil {
			g.lg("err", err).Errorf("gateway: rotate access token: %v", err)
			fail(http.StatusInternalServerError, "rotate", id, "Something went wrong. Try again.")
			return
		}
		g.activity.record(EventTokenCreate, "access token %d for %s rotated to %d from %s in the portal; the old one works until %s",
			old.ID, u.Username, tok.ID, ip, old.ExpiresAt.Local().Format("2 Jan 15:04"))
		g.renderNewToken(w, r, u, secret, tok, old)

	case "token-revoke":
		n, gone := 0, 0
		for _, s := range f["id"] {
			id, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				gone++
				continue
			}
			tok, err := g.auth.RevokeUserAccessToken(u.Username, id)
			if errors.Is(err, auth.ErrNoSuchAccessToken) {
				gone++
				continue
			}
			if err != nil {
				g.lg("err", err).Errorf("gateway: revoke access token: %v", err)
				// Some may have gone already; the list shouldn't still show them.
				d.Tokens = g.tokensData(u)
				t = d.Tokens
				fail(http.StatusInternalServerError, "revoke", 0, "Something went wrong, and not every token was revoked. Try again.")
				return
			}
			n++
			g.activity.record(EventTokenRevoke, "access token %d for %s revoked from %s in the portal", tok.ID, u.Username, ip)
		}
		d.Tokens = g.tokensData(u)
		switch {
		case n == 0 && gone == 0:
			d.Tokens.Notice = "Pick the tokens to revoke."
		case n == 0:
			d.Tokens.Notice = "That token was already gone."
		case n == 1:
			d.Tokens.Notice = "1 token revoked. Anything using it stops working now."
		default:
			d.Tokens.Notice = fmt.Sprintf("%d tokens revoked. Anything using them stops working now.", n)
		}
		g.render(w, r, http.StatusOK, "account", d)

	default:
		http.Redirect(w, r, "/account#tokens", http.StatusSeeOther)
	}
}

// renderNewToken shows a token's secret, the only time it's shown: it's
// kept hashed, so nothing can show it again. The page is the answer to the
// form, never a redirect, so the secret is in no address or history.
func (g *Gateway) renderNewToken(w http.ResponseWriter, r *http.Request, u auth.User, secret string, t, old auth.AccessToken) {
	now := g.now()
	v := g.tokenView(t, now)
	nt := &newToken{Secret: secret, Name: v.Name, Apps: v.Apps, Expires: v.Expires}
	if nt.Apps == "" {
		nt.Apps = "every app you can open"
	} else {
		nt.Apps = "only " + strings.TrimPrefix(nt.Apps, "Only ")
	}
	if old.ID != 0 {
		nt.Rotated = old.ExpiresAt.Local().Format("2 Jan at 15:04")
	}
	name := ""
	if len(t.Apps) > 0 {
		name = t.Apps[0]
	} else if apps := g.tokenApps(u); len(apps) > 0 {
		name = apps[0].Name
	}
	if name != "" {
		nt.Example = g.appOrigin(name)
	}
	g.render(w, r, http.StatusOK, "token", pageData{
		Title: "Your new access token", Who: displayName(u), Username: u.Username, Admin: u.Admin,
		NewToken: nt, KeysJS: keysURL,
	})
}

// tokensAdmin is the admin's page of every user's tokens, filtered by user
// and app, with revoke.
type tokensAdmin struct {
	List      []tokenView
	Users     []string
	Apps      []tokenApp
	User, App string
	Filtered  bool
	Total     int
	Notice    string
	Error     string
}

func (g *Gateway) tokensPage(w http.ResponseWriter, r *http.Request) {
	u, ok := g.adminUser(w, r, tokensPath, "Only an admin can see everyone's access tokens.")
	if !ok {
		return
	}
	q := r.URL.Query()
	g.renderTokensAdmin(w, r, u, http.StatusOK, q.Get("user"), q.Get("app"), "", "")
}

func (g *Gateway) renderTokensAdmin(w http.ResponseWriter, r *http.Request, u auth.User, status int, user, app, notice, errMsg string) {
	v := &tokensAdmin{User: user, App: app, Filtered: user != "" || app != "", Notice: notice, Error: errMsg}
	list, err := g.auth.ListAccessTokens("")
	if err != nil {
		g.lg("err", err).Errorf("gateway: list access tokens: %v", err)
		v.Error = "The tokens couldn't be listed. Try again."
	}
	v.Total = len(list)
	now := g.now()
	users := map[string]bool{}
	for _, t := range list {
		users[t.Username] = true
		if user != "" && t.Username != user {
			continue
		}
		// A token for every app reaches this one too.
		if app != "" && !t.Reaches(app) {
			continue
		}
		v.List = append(v.List, g.tokenView(t, now))
	}
	// A user filtered on keeps their place in the list after their last
	// token goes, so the filter still reads as what the page shows.
	if user != "" {
		users[user] = true
	}
	for name := range users {
		v.Users = append(v.Users, name)
	}
	sort.Strings(v.Users)
	for _, rt := range g.routes.all() {
		v.Apps = append(v.Apps, tokenApp{Name: rt.Name, Title: g.titleOf(rt.Name), Checked: rt.Name == app})
	}
	sort.Slice(v.Apps, func(i, j int) bool { return v.Apps[i].Title < v.Apps[j].Title })
	g.render(w, r, status, "tokens", pageData{
		Title: "Access tokens", Who: displayName(u), Username: u.Username, Admin: u.Admin, AllTokens: v, KeysJS: keysURL,
	})
}

// tokensAdminSubmit revokes the tokens an admin picked, any user's.
func (g *Gateway) tokensAdminSubmit(w http.ResponseWriter, r *http.Request) {
	if !g.sameOrigin(r) {
		g.crossOrigin(w, r)
		return
	}
	u, ok := g.adminUser(w, r, tokensPath, "Only an admin can see everyone's access tokens.")
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		g.message(w, r, http.StatusBadRequest, "That didn't go through", "The form couldn't be read. Try again.", tokensPath, "Back to access tokens")
		return
	}
	f := r.PostForm
	user, app := f.Get("user"), f.Get("app")
	n := 0
	for _, s := range f["id"] {
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			continue
		}
		t, err := g.auth.RevokeAccessToken(id)
		if errors.Is(err, auth.ErrNoSuchAccessToken) {
			continue
		}
		if err != nil {
			g.lg("err", err).Errorf("gateway: revoke access token: %v", err)
			g.renderTokensAdmin(w, r, u, http.StatusInternalServerError, user, app, "", "Something went wrong, and not every token was revoked. Try again.")
			return
		}
		n++
		g.activity.record(EventTokenRevoke, "access token %d for %s revoked by %s from %s in the portal", t.ID, t.Username, u.Username, g.clientIP(r))
	}
	notice := "Pick the tokens to revoke."
	switch {
	case n == 1:
		notice = "1 token revoked."
	case n > 1:
		notice = fmt.Sprintf("%d tokens revoked.", n)
	case len(f["id"]) > 0:
		notice = "Those tokens were already gone."
	}
	g.renderTokensAdmin(w, r, u, http.StatusOK, user, app, notice, "")
}
