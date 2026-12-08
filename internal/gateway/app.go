package gateway

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/manifest"
)

// reservedPrefix is the gateway's own corner of every app host.
const reservedPrefix = "/.outpost/"

func (g *Gateway) serveApp(w http.ResponseWriter, r *http.Request, rt route) {
	noteApp(r, rt.Name)
	// Ahead of everything below, public paths included: a request presenting a
	// token stands or falls by it, and the token never goes any further.
	if presented := presentedAccessTokens(r.Header); len(presented) > 0 {
		removeAccessTokens(r.Header)
		g.serveWithAccessToken(w, r, rt, presented)
		return
	}
	switch r.URL.Path {
	case "/.outpost/callback":
		g.callback(w, r, rt)
	case "/.outpost/logout":
		g.appLogout(w, r)
	case cssPath:
		g.serveCSS(w, r)
	case themeCSSPath, themeJSONPath:
		g.serveTheme(w, r)
	case frameJSONPath:
		g.serveFrame(w, r, rt)
	default:
		if strings.HasPrefix(r.URL.Path, reservedPrefix) {
			http.NotFound(w, r)
			return
		}
		if g.isPublic(r, rt) {
			g.proxyPublic(w, r, rt)
			return
		}
		g.proxyApp(w, r, rt)
	}
}

// isPublic reports whether the request is for one of the app's public_paths.
// Only a path already in its simplest form counts: "/webhook/../admin" names
// /admin to the app, so it gets no exemption, and neither does an escaped
// slash or backslash that the app might decode into one.
//
// Clean only knows "." and "..", but apps don't all stop there: servlet
// containers drop ";params" from a segment, so "..;" climbs like "..", and an
// app that decodes twice turns "%252e%252e" into "..". A dot-dot segment with
// anything attached, a dot segment carrying ";", and any "%25" are all
// refused; a name merely starting with one dot, like .well-known, is fine.
func (g *Gateway) isPublic(r *http.Request, rt route) bool {
	if len(rt.PublicPaths) == 0 {
		return false
	}
	p := r.URL.Path
	clean := path.Clean(p)
	if strings.HasSuffix(p, "/") && clean != "/" {
		clean += "/"
	}
	raw := strings.ToLower(r.URL.EscapedPath())
	if clean != p || strings.Contains(raw, "%2f") || strings.Contains(raw, "%5c") || strings.Contains(raw, "%25") || strings.Contains(p, "\\") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		bare, _, _ := strings.Cut(seg, ";")
		if strings.HasPrefix(seg, "..") || bare == "." || bare == ".." {
			return false
		}
	}
	return manifest.MatchPublicPath(rt.PublicPaths, p)
}

// proxyPublic passes a request on with no identity at all: whatever the
// client sent as X-Outpost-* is already gone, and the Outpost cookie goes
// too, so the app can't mistake it for a signed-in one.
func (g *Gateway) proxyPublic(w http.ResponseWriter, r *http.Request, rt route) {
	removeCookie(r.Header, g.cookieName)
	removeCookie(r.Header, g.stateCookieName())
	ctx := context.WithValue(r.Context(), targetKey{}, target{
		name:   rt.Name,
		port:   rt.Port,
		host:   g.rawHost(r),
		client: g.clientIP(r),
	})
	g.proxy.ServeHTTP(w, r.WithContext(ctx))
}

// callback is both ends of the handshake that turns a sign-in at the portal
// into a session on this app's host. The code the portal minted says who
// signed in, not whose browser this is: the link it's in would work wherever
// it was opened, and a link made by one person and opened by another would
// sign the second in as the first. So the first visit stamps the browser
// with a cookie and sends it back to the portal, which checks that the
// session that minted the code is the one this browser holds, and the second
// visit, with a code minted for that stamp, is the one that gets a session.
func (g *Gateway) callback(w http.ResponseWriter, r *http.Request, rt route) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	next := safeNext(q.Get("next"))
	again := g.loginURL(rt.Name, next)
	// The portal sends someone still signed in straight on, so the way out
	// of a stale link reads as continuing, not as signing in.
	onward := "Continue to " + g.titleOf(rt.Name)

	key := g.clientIP(r)
	if d := g.codeThrottle.wait(g.now(), key); d > 0 {
		g.message(w, r, http.StatusTooManyRequests, "Slow down",
			"Too many sign-in attempts from here. Try again in "+waitWords(d)+".",
			again, onward)
		return
	}
	p, ok := g.codes.redeem(q.Get("code"), rt.Name, g.now())
	if !ok {
		g.codeThrottle.fail(g.now(), key)
		g.message(w, r, http.StatusBadRequest, "Sign-in link expired",
			"This sign-in link has expired or was already used.", again, onward)
		return
	}
	if p.state == "" {
		g.stampAndReturn(w, r, p, next)
		return
	}
	// The last hop: the stamp in the link, the one the browser holds and the
	// one the code was minted for have to be one and the same.
	stamp, err := r.Cookie(g.stateCookieName())
	if err != nil || !sameToken(q.Get("state"), p.state) || !sameToken(stamp.Value, p.state) {
		g.codeThrottle.fail(g.now(), key)
		g.message(w, r, http.StatusBadRequest, "Sign-in link expired",
			"This sign-in link was for another browser, or has expired.", again, onward)
		return
	}
	// The allow list may have changed in the minute since the code was
	// minted, and so may whether a key is required.
	if u, err := g.auth.GetUser(p.user); err == nil && !allowed(u, rt) {
		g.denied(w, r, rt, u)
		return
	} else if err == nil && g.mustEnrol(u) {
		g.sendToEnrol(w, r)
		return
	}
	tok, err := g.auth.CreateSessionFrom(p.user, rt.Name, p.parent, r.UserAgent(), g.clientIP(r))
	if err != nil {
		// Most likely the portal session ended, or the user was disabled,
		// in the minute since the code was minted.
		g.lg("service", rt.Name, "user", p.user, "err", err).Errorf("gateway: %s: callback for %s: %v", rt.Name, p.user, err)
		g.message(w, r, http.StatusBadRequest, "Sign in again",
			"Your sign-in ended before it reached this app.", again, "Sign in")
		return
	}
	if old, err := r.Cookie(g.cookieName); err == nil {
		_ = g.auth.RevokeSession(old.Value) // replaced either way; a stale row is pruned later
	}
	g.setCookie(w, tok)
	g.clearStateCookie(w)
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// stampAndReturn is the first hop of a handshake: the browser gets a stamp
// of its own, and goes back to the portal with it and a fresh code to show
// that it holds the session the sign-in came from.
func (g *Gateway) stampAndReturn(w http.ResponseWriter, r *http.Request, p pendingCode, next string) {
	stamp, err := auth.NewToken()
	if err != nil {
		g.lg("service", p.app, "err", err).Errorf("gateway: %s: callback: %v", p.app, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	code, err := g.codes.mint(pendingCode{user: p.user, app: p.app, parent: p.parent, state: stamp}, g.now())
	if err != nil {
		g.lg("err", err).Errorf("gateway: %v", err)
		g.message(w, r, http.StatusServiceUnavailable, "Try again", err.Error(), g.loginURL(p.app, next), "Try again")
		return
	}
	g.setStateCookie(w, stamp)
	v := url.Values{"code": {code}, "state": {stamp}}
	if next != "/" {
		v.Set("next", next)
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, g.portalOrigin+"/continue?"+v.Encode(), http.StatusSeeOther)
}

// appLogout, from any app host, ends the whole login: the portal session and
// every app session under it.
func (g *Gateway) appLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		g.message(w, r, http.StatusMethodNotAllowed, "Sign out from the button",
			"Signing out takes a button, so a link elsewhere can't sign you out.", g.portalLink(), "Back to apps")
		return
	}
	if !g.sameOrigin(r) {
		g.crossOrigin(w, r)
		return
	}
	// Looked up before the revoke ends it; recorded only once it has, so
	// the feed never says someone signed out who is still signed in.
	_, _, u, signedIn := g.session(r)
	if c, err := r.Cookie(g.cookieName); err == nil {
		if err := g.auth.RevokeFamily(c.Value); err != nil {
			g.lg("err", err).Warnf("gateway: logout: %v", err)
		} else if signedIn {
			g.activity.record(EventSignOut, "%s signed out from %s", u.Username, g.clientIP(r))
		}
	}
	g.clearCookie(w)
	http.Redirect(w, r, g.signedOutURL(), http.StatusSeeOther)
}

// proxyApp sends a logged-in request on to the service, saying who it's
// from.
func (g *Gateway) proxyApp(w http.ResponseWriter, r *http.Request, rt route) {
	tok, s, u, ok := g.session(r)
	if !ok || s.App != rt.Name {
		noteRefused(r, "not signed in")
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			http.Redirect(w, r, g.loginURL(rt.Name, safeNext(r.URL.RequestURI())), http.StatusFound)
			return
		}
		// A redirect would turn a POST into a GET and lose its body.
		g.message(w, r, http.StatusUnauthorized, "Sign in first",
			"This needs you to be signed in. Sign in, then try it again.", g.loginURL(rt.Name, "/"), "Sign in")
		return
	}
	g.touch(tok, s)
	// An app session from before a key was required is held to the same
	// rule as a new sign-in.
	if g.mustEnrol(u) {
		g.sendToEnrol(w, r)
		return
	}
	if !allowed(u, rt) {
		g.denied(w, r, rt, u)
		return
	}
	g.proxyAs(w, r, rt, u)
}

// proxyAs sends a request on to the service as u, who has already been
// through the allow check. Every way of being signed in comes through here, so
// an app can't tell them apart.
func (g *Gateway) proxyAs(w http.ResponseWriter, r *http.Request, rt route, u auth.User) {
	g.proxyAsTo(w, r, rt, u, target{host: g.rawHost(r)})
}

// proxyAsTo is proxyAs, with where the request goes given by to: its host,
// and for MCP its path and how errors are answered. The rest of to is filled
// in here.
func (g *Gateway) proxyAsTo(w http.ResponseWriter, r *http.Request, rt route, u auth.User, to target) {
	noteUser(r, u.Username)
	idTok, err := g.identityToken(u, hostname(to.host), rt.Name)
	if err != nil {
		g.lg("service", rt.Name, "err", err).Errorf("gateway: %s: identity token: %v", rt.Name, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	// The app never sees Outpost's own credential, nor a handshake's stamp.
	removeCookie(r.Header, g.cookieName)
	removeCookie(r.Header, g.stateCookieName())

	to.name, to.port = rt.Name, rt.Port
	// A caller from the internet has already said who the client is; the
	// public listener's peer is only ever the node.
	if to.client == "" {
		to.client = g.clientIP(r)
	}
	to.admin, to.user, to.token = u.Admin, &u, idTok
	to.requestID = requestIDOf(r)
	ctx := context.WithValue(r.Context(), targetKey{}, to)
	g.proxy.ServeHTTP(w, r.WithContext(ctx))
}

// appEmail is the email an app is told: none while it's one the user set
// themselves and no admin has confirmed. An app that links its own accounts
// by email would otherwise let anyone claim one by typing its address.
func appEmail(u auth.User) string {
	if u.EmailSelfSet {
		return ""
	}
	return u.Email
}

// setIdentity sets the headers an app reads to learn who is calling.
func setIdentity(h http.Header, u auth.User, token string) {
	h.Set("X-Outpost-User", u.Username)
	h.Set("X-Outpost-Name", u.DisplayName)
	h.Set("X-Outpost-Email", appEmail(u))
	h.Set("X-Outpost-Groups", strings.Join(u.Groups, ","))
	h.Set("X-Outpost-Identity", token)
}

type targetKey struct{}

// target is where one proxied request goes, and what to tell the app about
// where it came from.
type target struct {
	name   string
	port   int
	host   string // as the client asked for it, port included
	client string
	// admin is whether the caller may be told how to look closer if the
	// app doesn't answer. The cookie is gone by then, so it's decided here.
	admin bool
	// user and token are who the request is from, for the identity headers;
	// nil for a public path, which carries none.
	user  *auth.User
	token string
	// requestID is the gateway's id for the request, which goes with the
	// identity.
	requestID string
	// path, when set, replaces the request's path, keeping its query: the
	// app's mcp_path, for a request that came to /mcp/<name>.
	path string
	// mcp marks a request from an MCP client rather than a browser: an error
	// is a line of plain text, not a page, and the app may set no cookies,
	// since the response is on the portal's origin.
	mcp bool
	// public marks a request from the internet, through Funnel: an error
	// says nothing about what's behind it.
	public bool
	// funnelMCP marks an MCP request from the internet. It's on the app's own
	// origin, so none of mcp's rewriting for the portal applies, but the app
	// may still set no cookies: MCP keeps its session in Mcp-Session-Id, and
	// a cookie would be the app's credential held in someone else's cloud.
	funnelMCP bool
}

func (g *Gateway) newProxy() *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			t := pr.In.Context().Value(targetKey{}).(target)
			pr.SetURL(&url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(t.port))})
			if t.path != "" {
				pr.Out.URL.Path, pr.Out.URL.RawPath = t.path, ""
			}
			// The host the browser used, so an app that builds absolute URLs
			// builds reachable ones.
			pr.Out.Host = t.host
			// Identity goes on the outgoing copy, here and not before the
			// proxy is called: the proxy first drops every header the
			// client's own Connection header names, so anything set
			// earlier could be taken back by naming it there. Stripped
			// again first, since a look-alike name survives the clone.
			stripIdentity(pr.Out.Header)
			// A look-alike of Outpost-Token, such as Outpost_Token, isn't
			// read as a token, but many app servers fold '_' into '-' and
			// would hand it to the app as if it were one.
			for k := range pr.Out.Header {
				if isAccessTokenName(k) {
					delete(pr.Out.Header, k)
				}
			}
			if t.user != nil {
				setIdentity(pr.Out.Header, *t.user, t.token)
				// With the identity, and not on a public path, which
				// carries no X-Outpost-* header at all.
				if t.requestID != "" {
					pr.Out.Header.Set(RequestIDHeader, t.requestID)
				}
				pr.Out.Header.Set(ThemeHeader, g.currentTheme().header)
			}
			// Rewrite has already dropped any X-Forwarded-* the client sent;
			// these are the gateway's own account of the request, under
			// every name an app might take a client address from.
			pr.Out.Header.Set("X-Forwarded-For", t.client)
			pr.Out.Header.Set("X-Forwarded-Host", t.host)
			proto := g.scheme
			if t.public {
				proto = "https" // Funnel serves nothing else
			}
			pr.Out.Header.Set("X-Forwarded-Proto", proto)
			pr.Out.Header.Set("X-Real-IP", t.client)
			pr.Out.Header.Del("True-Client-IP")
			pr.Out.Header.Del("X-Client-IP")
			// RFC 7239's form carries for= and host= too, and the proxy
			// leaves it as the client sent it.
			pr.Out.Header.Del("Forwarded")
		},
		ModifyResponse: func(resp *http.Response) error {
			// The gateway's id is already on the response; an app's own
			// would read as a second one.
			resp.Header.Del(RequestIDHeader)
			t, _ := resp.Request.Context().Value(targetKey{}).(target)
			if t.mcp {
				// The portal's origin is shared by every app's MCP endpoint
				// and the portal itself, so no app gets to set a cookie on
				// it. MCP keeps its session in Mcp-Session-Id instead.
				resp.Header.Del("Set-Cookie")
				onPortalOrigin(resp.Header)
				return nil
			}
			if t.funnelMCP {
				resp.Header.Del("Set-Cookie")
				return nil
			}
			removeSetCookies(resp.Header, sessionCookieNames)
			return nil
		},
		// Flush as data arrives, so server-sent events stream.
		FlushInterval: -1,
		Transport: &http.Transport{
			DialContext:         g.traffic.dial((&net.Dialer{Timeout: 5 * time.Second}).DialContext),
			IdleConnTimeout:     90 * time.Second,
			MaxIdleConnsPerHost: 8,
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			t, _ := r.Context().Value(targetKey{}).(target)
			if errors.Is(err, context.Canceled) {
				return // the client went away; nobody to tell
			}
			g.lg("service", t.name, "err", err).Warnf("gateway: %s: %v", t.name, err)
			if t.public {
				http.Error(w, "unavailable", http.StatusBadGateway)
				return
			}
			if t.mcp {
				http.Error(w, "outpost: "+t.name+" is not answering", http.StatusBadGateway)
				return
			}
			g.unavailable(w, r, t.name, t.admin)
		},
	}
}

// unavailable is the page for an app the proxy couldn't reach. It says what
// the supervisor knows, so a service that has stopped isn't described as
// merely slow.
func (g *Gateway) unavailable(w http.ResponseWriter, r *http.Request, name string, admin bool) {
	title := g.titleOf(name)
	d := pageData{
		Title:    title + " is unavailable",
		Message:  title + " didn't answer. It may be busy or starting; try again in a moment.",
		Link:     g.portalLink(),
		LinkText: "Back to apps",
	}
	if rt, ok := g.routes.get(name); ok {
		if state, label, reason := g.describe(rt); state != stateUp {
			d.Message = ""
			st := station{Name: rt.Name, Title: title, State: state, Label: label, Reason: reason}
			switch {
			case admin && state == stateStopped:
				// Start is on its row in the catalog, and a command helps nobody on
				// a phone. The app's host can't start it itself: the portal only
				// takes a post from its own origin.
				d.Link, d.LinkText = g.portalLink()+"#app-"+rt.Name, "Back to apps"
			case admin:
				st.Command = "outpost status " + rt.Name
			}
			d.Station = &st
		}
	}
	g.render(w, r, http.StatusBadGateway, "message", d)
}
