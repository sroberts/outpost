package gateway

import (
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/sroberts/outpost/internal/auth"
)

// linkCookieMaxAge is how long a link's token waits in the browser between
// opening the link and choosing a password. It doesn't outlive the link,
// which the store checks anyway; it only has to cover someone who opens the
// link and comes back to it after lunch.
const linkCookieMaxAge = time.Hour

// linkView is the page a one-time link opens.
type linkView struct {
	Reset   bool   // a password reset, not an invite
	Name    string // who it's for, as they'd be greeted
	Expires string // when the link stops working, in words
}

func (g *Gateway) linkCookieName(p auth.LinkPurpose) string {
	return g.cookieName + "-" + string(p)
}

func (g *Gateway) setLinkCookie(w http.ResponseWriter, p auth.LinkPurpose, tok string) {
	http.SetCookie(w, &http.Cookie{
		Name:     g.linkCookieName(p),
		Value:    tok,
		Path:     "/", // a __Host- prefix requires it
		MaxAge:   int(linkCookieMaxAge.Seconds()),
		HttpOnly: true,
		Secure:   g.secure,
		// Lax, not Strict: the link is opened from a mail or messaging app,
		// and the redirect after it is still that cross-site navigation, so
		// a Strict cookie set on the way in wouldn't come back.
		SameSite: http.SameSiteLaxMode,
	})
}

func (g *Gateway) clearLinkCookie(w http.ResponseWriter, p auth.LinkPurpose) {
	http.SetCookie(w, &http.Cookie{
		Name: g.linkCookieName(p), Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: g.secure, SameSite: http.SameSiteLaxMode,
	})
}

// serveLinkPage answers /welcome and /reset.
func (g *Gateway) serveLinkPage(w http.ResponseWriter, r *http.Request, p auth.LinkPurpose) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		g.linkPage(w, r, p)
	case http.MethodPost:
		g.linkSubmit(w, r, p)
	default:
		w.Header().Set("Allow", "GET, HEAD, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func linkPath(p auth.LinkPurpose) string {
	if p == auth.LinkReset {
		return resetPath
	}
	return welcomePath
}

// linkPage greets the person a link is for. Arriving with the token in the
// address, it moves it into a cookie and drops it from the address, so the
// token isn't left in the browser's history, in a bookmark, or on a screen
// someone else can see.
func (g *Gateway) linkPage(w http.ResponseWriter, r *http.Request, p auth.LinkPurpose) {
	if tok := r.URL.Query().Get("t"); tok != "" {
		g.setLinkCookie(w, p, tok)
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, r, linkPath(p), http.StatusSeeOther)
		return
	}
	l, ok := g.lookupLinkCookie(w, r, p)
	if !ok {
		return
	}
	g.renderLink(w, r, http.StatusOK, p, l, "")
}

// lookupLinkCookie finds the link this browser holds, or answers for it.
func (g *Gateway) lookupLinkCookie(w http.ResponseWriter, r *http.Request, p auth.LinkPurpose) (auth.Link, bool) {
	ip := g.clientIP(r)
	// Its own key, not sign-in's "ip:": a dead link opened twice shouldn't
	// slow that address's sign-ins, nor a mistyped password a link.
	keys := []string{"link-ip:" + ip}
	if d := g.throttle.begin(g.now(), keys...); d > 0 {
		g.activity.failed(EventLinkFail, "from "+ip, true)
		g.message(w, r, http.StatusTooManyRequests, "Too many attempts",
			"Try again in "+waitWords(d)+".", g.portalLink(), "Back to Outpost")
		return auth.Link{}, false
	}
	var tok string
	if c, err := r.Cookie(g.linkCookieName(p)); err == nil {
		tok = c.Value
	}
	l, err := g.auth.LookupLink(tok, p)
	if err != nil {
		if !errors.Is(err, auth.ErrBadLink) {
			g.throttle.pass(keys...)
			g.lg("err", err).Errorf("gateway: %s link: %v", p, err)
			g.message(w, r, http.StatusInternalServerError, "Something went wrong",
				"Outpost couldn't read that link. Try opening it again.", g.portalLink(), "Back to Outpost")
			return auth.Link{}, false
		}
		// A browser with no cookie at all hasn't tried anything; one
		// carrying a token that doesn't work has.
		// Either way the attempt begin took has to end, or the address
		// stays "in flight" and every later link from it is refused.
		if tok != "" {
			g.throttle.fail(g.now(), keys...)
			g.activity.failed(EventLinkFail, "from "+ip, false)
		} else {
			g.throttle.pass(keys...)
		}
		g.clearLinkCookie(w, p)
		g.badLink(w, r)
		return auth.Link{}, false
	}
	g.throttle.pass(keys...)
	return l, true
}

// badLink is every reason a link can't be used, in one answer: telling them
// apart would only tell a guesser which tokens once existed. Anyone can reach
// it, so it names nobody, not even the admins to ask.
func (g *Gateway) badLink(w http.ResponseWriter, r *http.Request) {
	g.message(w, r, http.StatusGone, "This link has stopped working",
		"It has expired, or has already been used. Ask whoever sent it to send you a new one.",
		"/login", "Go to sign in")
}

func (g *Gateway) renderLink(w http.ResponseWriter, r *http.Request, status int, p auth.LinkPurpose, l auth.Link, msg string) {
	title := "Welcome"
	if p == auth.LinkReset {
		title = "Choose a new password"
	}
	g.render(w, r, status, "link", pageData{
		Title:       title,
		Error:       msg,
		MinPassword: auth.MinPasswordLen,
		Username:    l.User.Username,
		PeopleJS:    peopleURL,
		PersonLink: &linkView{
			Reset:   p == auth.LinkReset,
			Name:    displayName(l.User),
			Expires: expiresWords(g.now(), l.ExpiresAt),
		},
	})
}

func (g *Gateway) linkSubmit(w http.ResponseWriter, r *http.Request, p auth.LinkPurpose) {
	if !g.sameOrigin(r) {
		g.crossOrigin(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	l, ok := g.lookupLinkCookie(w, r, p)
	if !ok {
		return
	}
	password := r.PostForm.Get("password")
	if password != r.PostForm.Get("confirm") {
		g.renderLink(w, r, http.StatusBadRequest, p, l, "The passwords don't match.")
		return
	}
	var tok string
	if c, err := r.Cookie(g.linkCookieName(p)); err == nil {
		tok = c.Value
	}
	g.checks <- struct{}{}
	u, err := g.auth.UseLink(tok, p, password)
	<-g.checks
	switch {
	case errors.Is(err, auth.ErrBadLink):
		// Used in another tab, or expired, since the lookup above.
		g.clearLinkCookie(w, p)
		g.badLink(w, r)
		return
	case err != nil && auth.ValidPassword(password) != nil:
		// The validators' messages say what to fix and echo nothing secret.
		g.renderLink(w, r, http.StatusBadRequest, p, l, err.Error())
		return
	case err != nil:
		// Anything else is the store's own failure, whose text is for the log.
		g.lg("err", err).Errorf("gateway: %s link: %v", p, err)
		g.renderLink(w, r, http.StatusInternalServerError, p, l, "Something went wrong. Try again.")
		return
	}
	g.clearLinkCookie(w, p)
	ip := g.clientIP(r)
	if p == auth.LinkReset {
		g.activity.record(EventLink, "%s chose a new password with a reset link from %s", u.Username, ip)
	} else {
		g.activity.record(EventLink, "%s accepted their invite from %s", u.Username, ip)
	}
	g.lg("user", u.Username).Infof("gateway: %s set their password with their %s link", u.Username, p)

	// A reset never stands in for a security key: someone with one signs
	// in with the new password and the key, as at any other sign-in.
	if u.SecurityKeys > 0 {
		http.Redirect(w, r, "/login?"+url.Values{"changed": {"1"}}.Encode(), http.StatusSeeOther)
		return
	}
	if err := g.auth.NoteSignIn(u.Username); err != nil {
		// The sign-in still happens; only the "last signed in" shown for
		// them is out of date.
		g.lg("err", err).Warnf("gateway: %v", err)
	}
	how := "with their invite link "
	if p == auth.LinkReset {
		how = "with a reset link "
	}
	g.startSession(w, r, u, ip, how, "", "/", pageData{Title: "Sign in", Username: u.Username})
}
