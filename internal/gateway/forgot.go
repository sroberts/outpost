package gateway

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/sroberts/outpost/internal/auth"
)

const forgotPath = "/forgot"

// forgotGap is the least time between two links "Forgot your password?"
// emails one person, so the form can't be used to fill someone's inbox, or
// to keep replacing the link it sent them. A link an admin made it never
// replaces (auth.AskReset).
const forgotGap = 15 * time.Minute

// forgotFree is how many requests an address makes before it's slowed.
const forgotFree = 5

// forgotView is the "Forgot your password?" page.
type forgotView struct {
	// MailReady says a link can be emailed; without it the page names the
	// admins, who can make one.
	MailReady bool
	Admins    string
	// Sent says a request went in, whatever came of it.
	Sent  bool
	Error string
	Name  string
}

// forgot is what the form needs between requests.
type forgot struct {
	throttle throttle
	mu       sync.Mutex
	// last is when each person was last emailed a link from the form.
	last map[string]time.Time
	// sending is links being emailed, which outlive the request that asked
	// for them so how long it takes says nothing about whether one was due.
	sending sync.WaitGroup
	// lookup stands in for Gateway.forgotten when set, so a test can hold
	// it and show the answer doesn't wait on it.
	lookup func(name string) (auth.User, bool)
}

// due says whether username may be emailed a link now, and if so counts
// this one.
func (f *forgot) due(username string, now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.last == nil {
		f.last = map[string]time.Time{}
	}
	for k, t := range f.last {
		if now.Sub(t) >= forgotGap {
			delete(f.last, k)
		}
	}
	if t, ok := f.last[username]; ok && now.Sub(t) < forgotGap {
		return false
	}
	f.last[username] = now
	return true
}

func (g *Gateway) serveForgot(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		g.renderForgot(w, r, http.StatusOK, forgotView{Sent: r.URL.Query().Get("sent") == "1"})
	case http.MethodPost:
		g.forgotSubmit(w, r)
	default:
		w.Header().Set("Allow", "GET, POST")
		g.message(w, r, http.StatusMethodNotAllowed, "Use the form",
			"This page takes the form on it.", forgotPath, "Back to the form")
	}
}

func (g *Gateway) renderForgot(w http.ResponseWriter, r *http.Request, status int, v forgotView) {
	v.MailReady = MailReady(g.mail)
	if !v.MailReady {
		v.Admins = g.adminNames()
	}
	g.render(w, r, status, "forgot", pageData{Title: "Forgot your password?", Forgot: &v})
}

// adminNames names the admins who could make someone a reset link, for a
// page anyone can open: by the names they go by, not their usernames.
func (g *Gateway) adminNames() string {
	users, err := g.auth.ListUsers()
	if err != nil {
		return ""
	}
	var names []string
	for _, u := range users {
		if u.Admin && !u.Disabled {
			names = append(names, displayName(u))
		}
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// forgotSubmit emails a reset link to whoever the form names, if they have
// an email to send it to. It answers the same whoever it names, and as
// quickly: the link is made and sent after the answer.
func (g *Gateway) forgotSubmit(w http.ResponseWriter, r *http.Request) {
	if !g.sameOrigin(r) {
		g.crossOrigin(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		g.renderForgot(w, r, http.StatusBadRequest, forgotView{Error: "The form couldn't be read. Try again."})
		return
	}
	if !MailReady(g.mail) {
		g.renderForgot(w, r, http.StatusOK, forgotView{})
		return
	}
	name := strings.TrimSpace(r.PostForm.Get("name"))
	if name == "" || len(name) > 254 {
		g.renderForgot(w, r, http.StatusBadRequest, forgotView{Error: "Enter your username or email."})
		return
	}
	now := g.now()
	ip := g.clientIP(r)
	// begin, not wait: it takes the attempt in the same step as checking,
	// so a burst sent together can't all find the address clear before the
	// first of them is counted.
	if d := g.forgot.throttle.begin(now, ip); d > 0 {
		g.renderForgot(w, r, http.StatusTooManyRequests, forgotView{Name: name,
			Error: "Too many tries from here. Wait a minute, then try again."})
		return
	}
	// Every request counts against the address, found or not: the form is
	// for the odd forgotten password, not for asking about many names.
	g.forgot.throttle.fail(now, ip)

	// Who name is, and whether they're due a link, is worked out after the
	// answer too: a name that matches takes different lookups from one that
	// doesn't, and the time they take mustn't be in the response.
	g.forgot.sending.Add(1)
	go func() {
		defer g.forgot.sending.Done()
		look := g.forgotten
		if g.forgot.lookup != nil {
			look = g.forgot.lookup
		}
		if u, ok := look(name); ok && g.forgot.due(u.Username, now) {
			g.emailReset(u, ip)
		}
	}()
	http.Redirect(w, r, forgotPath+"?sent=1", http.StatusSeeOther)
}

// forgotten is who name is, by username or email, if they can be sent a
// reset link: someone with a password and an email an admin set or
// confirmed, who isn't turned off. An email someone set themselves isn't
// known to be theirs, and a reset link sent there would hand the account to
// whoever it really belongs to; apps are refused it for the same reason.
func (g *Gateway) forgotten(name string) (auth.User, bool) {
	u, err := g.auth.GetUser(strings.ToLower(name))
	if err != nil {
		users, err := g.auth.ListUsers()
		if err != nil {
			return auth.User{}, false
		}
		want := auth.NormEmail(name)
		found := false
		for _, c := range users {
			if c.Email != "" && auth.NormEmail(c.Email) == want {
				u, found = c, true
				break
			}
		}
		if !found {
			return auth.User{}, false
		}
	}
	return u, u.HasPassword && !u.Disabled && strings.TrimSpace(u.Email) != "" && !u.EmailSelfSet
}

// emailReset makes u a reset link and emails it, for the forgot form.
func (g *Gateway) emailReset(u auth.User, ip string) {
	sm, ok := mailer(g.mail)
	if !ok {
		return
	}
	tok, exp, err := g.auth.AskReset(u.Username)
	if errors.Is(err, auth.ErrLinkHeld) {
		// An admin's link is live; it's theirs to replace, not a stranger's.
		g.lg("for", u.Username).Infof("gateway: %s asked for a reset link but has one an admin made; left it alone", u.Username)
		return
	}
	if err != nil {
		g.lg("for", u.Username, "err", err).Warnf("gateway: a reset link for %s couldn't be made: %v", u.Username, err)
		return
	}
	link := IssuedLink{URL: LinkURL(g.portalOrigin, auth.LinkReset, tok), ExpiresAt: exp}
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	if err := sm.SendSystem(ctx, LinkMail(g.cfg.PortalName(), auth.User{}, u, link, true, true, g.now())); err != nil {
		g.lg("for", u.Username, "err", err).Warnf("gateway: emailing %s a reset link they asked for failed: %v", u.Username, err)
		return
	}
	g.activity.record(EventPeople, "%s was emailed a password reset link they asked for from %s", u.Username, ip)
	g.lg("for", u.Username).Infof("gateway: emailed %s a password reset link they asked for", u.Username)
}
