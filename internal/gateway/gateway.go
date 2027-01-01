// Package gateway is Outpost's login front door: one HTTP server in the
// daemon that serves a portal, where people log in, and each service on its
// own subdomain behind that login, telling the service who is calling.
//
// It reads the service list only through the supervisor's public API, as the
// CLI does, and keeps people, sessions and keys in internal/auth.
package gateway

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/log"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/config"
	"github.com/sroberts/outpost/internal/mcpagg"
	"github.com/sroberts/outpost/internal/supervisor"
	"github.com/sroberts/outpost/internal/theme"
	outposttsnet "github.com/sroberts/outpost/internal/tsnet"
)

// Services is what the gateway needs from the supervisor.
type Services interface {
	List(ctx context.Context) ([]supervisor.ServiceStatus, error)
}

// Options configure a Gateway.
type Options struct {
	Config   config.Gateway
	Auth     *auth.Store
	Services Services
	Logf     func(format string, v ...any)
	// Logger is where the gateway logs, at levels and with fields, and at
	// debug a line for every request. It supersedes Logf.
	Logger *log.Logger
	// TailnetHosts, when set, maps services to their own Tailscale DNS
	// names. Each such service is served at https://<that name>, behind the
	// same login, and the portal links there.
	TailnetHosts func() map[string]string
	// Events, when set, receives sign-ins, failures, denials and account
	// changes for the activity feed.
	Events Events
	// Updates, when set, gives admins a page for updating apps.
	Updates Updates
	// SelfUpdates, when set alongside Updates, puts Outpost itself on that
	// page.
	SelfUpdates SelfUpdates
	// Adds, when set, gives admins a page for adding an app from a GitHub
	// release.
	Adds Adds
	// Secrets, when set, gives admins a page for adding, rotating and
	// binding the secrets services are given as environment variables.
	Secrets Secrets
	// Exposure, when set, gives admins a page for each app's public paths
	// and whether Funnel answers them from the internet, which win over
	// the manifest's.
	Exposure Exposure
	// AI, when set, gives admins a page for choosing the models apps are
	// given.
	AI AIModels
	// Mail, when set, gives admins a page for the Gmail account apps get
	// mail through, and a Mail panel under each app's menu.
	Mail Mail
	// Push, when set, makes the portal installable and lets each person
	// turn notifications on for their devices and choose which apps may
	// send them.
	Push Push
	// Control, when set, gives admins a menu on each app in the catalog to
	// start, stop, restart or back it up.
	Control Control
	// Stats, when set, is where each app's usage is read from.
	Stats Stats
	// Logs, when set, gives admins a page for reading services' output, the
	// same as JSON at /.outpost/api/logs, and Outpost's own MCP server at
	// /.outpost/mcp.
	Logs LogSource
	// Bus, when set, gives admins the /bus page, /.outpost/api/bus/* JSON/SSE
	// endpoints, and event bus tools on Outpost's MCP server.
	Bus Bus
	// AccessLog, when set, gets a line for every request the gateway
	// answers, in JSON: see applog.AccessEntry for what it holds, and
	// doesn't. Each line is one Write.
	AccessLog io.Writer
	// PortalNode, when set, reports the portal's own tailnet node, for the
	// gateway's status. It reports false while there is none.
	PortalNode func() (PortalNode, bool)
	// NodeSecret, when set, lets the daemon's tailnet nodes ask whether a
	// caller may use a service's tcp forwards; see serveTailnetAccess. The
	// router starts each node with the same value.
	NodeSecret string
	// Theme is the look the portal and its apps share, served on every
	// host. Unset is theme.Default().
	Theme theme.Theme
	// Themes, when set, gives admins a Theme page for picking it, which
	// takes effect at once.
	Themes ThemeChooser
}

// Gateway is the HTTP front door. It is an http.Handler, so tests can serve
// it with httptest; the daemon uses Listen and Serve.
type Gateway struct {
	cfg      config.Gateway
	auth     *auth.Store
	services Services
	logf     func(format string, v ...any)
	logger   *log.Logger
	now      func() time.Time

	tailnetHosts func() map[string]string
	updater      Updates
	selfUpdater  SelfUpdates
	updateState  updateState
	adder        Adds
	addState     addState
	secrets      Secrets
	exposure     Exposure
	ai           AIModels
	mail         Mail
	push         Push
	control      Control
	ops          appOps
	// claim serialises the busy checks of the catalog's actions and the
	// update page against each other; each side's own lock covers only itself.
	claim   sync.Mutex
	stats   Stats
	traffic trafficMeter
	logs    LogSource
	bus     Bus
	// access is Options.AccessLog; accessFailed is whether a write to it
	// has failed and been said.
	access       io.Writer
	accessFailed atomic.Bool

	scheme       string // public_url's scheme
	portalHost   string // public_url's host name, lower case
	portalOrigin string // scheme://host[:port], no trailing slash
	port         string // public_url's port, "" for the scheme's default
	domain       string // app hosts are <name>.<domain>
	proxies      []netip.Prefix
	secure       bool
	cookieName   string

	routes   routeTable
	codes    codeStore
	throttle throttle
	// codeThrottle limits callbacks per address. A code is 256 random bits,
	// so this is about load, not guessing, and it lets a few stale links
	// through before backing off.
	codeThrottle throttle
	tokens       tokenCache
	setup        setupState
	proxy        *httputil.ReverseProxy
	pages        pages
	checks       chan struct{} // slots for concurrent password hashing
	issuedHold   issuedHold    // People page links just made; see issuedhold.go
	activity     *activity

	// letOpenMu serialises letOpen's read-modify-write of allow lists, so
	// two invites at once don't each drop the other's name.
	letOpenMu sync.Mutex

	// relyingParty checks security keys, as the portal's host.
	relyingParty *webauthn.WebAuthn
	// secondFactors are sign-ins waiting for their key; enrolments are keys
	// being added.
	secondFactors secondFactors
	enrolments    enrolments

	// tokenThrottle limits rejected access tokens per address. It is its own
	// table so a broken cron job can't lock its machine out of the sign-in
	// page, and token traffic never touches the record of password guesses.
	tokenThrottle throttle
	// publicThrottle limits refused requests from the internet per address,
	// in a table of its own, so scanners can't crowd out sign-ins.
	publicThrottle throttle
	// clientMetaThrottle limits per address how many OAuth client metadata
	// documents the gateway fetches for /oauth/authorize, which happens
	// before anyone is asked to sign in (#175).
	clientMetaThrottle throttle
	// forgot is "Forgot your password?": its throttle, and who it last
	// emailed when.
	forgot *forgot
	// oauthCodes are OAuth authorization codes for apps' MCP endpoints,
	// between consent on the portal and their exchange on the app's host.
	oauthCodes oauthCodeStore
	// clientMetas are OAuth clients' metadata documents, fetched by
	// clientMetadata; clientMetaHTTP, when set, fetches them in place of
	// publicOnlyClient, for tests.
	clientMetas    clientMetaCache
	clientMetaHTTP *http.Client

	ln  net.Listener
	srv *http.Server

	// nodeStatus is Options.PortalNode.
	nodeStatus func() (PortalNode, bool)
	// nodeSecret is Options.NodeSecret.
	nodeSecret string
	// themeNow is the theme being served, rendered: Options.Theme to begin
	// with, then whatever an admin picks on the Theme page.
	// mcp reaches apps for the merged MCP endpoint, and mcpLists keeps
	// their tools; mcp is nil with the endpoint off.
	mcp *mcpagg.Client
	// toApps is the same client, there with the endpoint off too, for tasks.
	toApps   *mcpagg.Client
	mcpLists *mcpListCache

	themeNow atomic.Pointer[themeFiles]
	// themes keeps an admin's pick; nil means there's no Theme page.
	themes ThemeChooser
}

// New builds a gateway from validated settings.
func New(opts Options) (*Gateway, error) {
	if err := (config.Config{Gateway: opts.Config}).Validate(); err != nil {
		return nil, err
	}
	if !opts.Config.Enabled {
		return nil, errors.New("gateway: not enabled")
	}
	if opts.Auth == nil || opts.Services == nil {
		return nil, errors.New("gateway: Auth and Services are required")
	}
	u, err := url.Parse(opts.Config.PublicURL)
	if err != nil {
		return nil, err
	}
	g := &Gateway{
		cfg:          opts.Config,
		auth:         opts.Auth,
		services:     opts.Services,
		logf:         opts.Logf,
		logger:       opts.Logger,
		now:          time.Now,
		tailnetHosts: opts.TailnetHosts,
		updater:      opts.Updates,
		selfUpdater:  opts.SelfUpdates,
		adder:        opts.Adds,
		secrets:      opts.Secrets,
		exposure:     opts.Exposure,
		ai:           opts.AI,
		mail:         opts.Mail,
		push:         opts.Push,
		control:      opts.Control,
		stats:        opts.Stats,
		logs:         opts.Logs,
		bus:          opts.Bus,
		access:       opts.AccessLog,
		scheme:       u.Scheme,
		portalHost:   strings.ToLower(u.Hostname()),
		portalOrigin: u.Scheme + "://" + strings.ToLower(u.Host),
		port:         u.Port(),
		domain:       opts.Config.AppDomain(),
		proxies:      opts.Config.Proxies(),
		secure:       u.Scheme == "https",
		checks:       make(chan struct{}, passwordChecks),
		codeThrottle: throttle{free: 5},

		// As for codes: 256 random bits can't be guessed, so this is about
		// load, and it leaves room for a script with a stale token to be told so.
		tokenThrottle: throttle{free: 5},

		publicThrottle: throttle{free: publicThrottleFree},

		clientMetaThrottle: throttle{free: clientMetaFetchesFree},

		forgot: &forgot{throttle: throttle{free: forgotFree}},
	}
	if g.logger != nil {
		g.logf = nil
	} else if g.logf == nil {
		g.logf = func(string, ...any) {}
	}
	g.nodeStatus = opts.PortalNode
	g.nodeSecret = opts.NodeSecret
	g.setTheme(themeOrDefault(opts.Theme))
	g.themes = opts.Themes
	// Everything the feed has to say about itself is trouble.
	feedLog := g.logf
	if feedLog == nil {
		feedLog = func(format string, v ...any) { g.lg().Warnf(format, v...) }
	}
	g.activity = newActivity(opts.Events, feedLog, func() time.Time { return g.now() })
	// A __Host- cookie must be Secure, and a browser drops a Secure cookie
	// set over plain http, so http setups use a plain name.
	g.cookieName = "outpost"
	if g.secure {
		g.cookieName = "__Host-outpost"
	}
	g.proxy = g.newProxy()
	g.newMCPGateway()
	// The origin as a browser writes it in clientDataJSON, which leaves out a
	// default port that public_url may spell.
	if g.relyingParty, err = newRelyingParty(g.portalHost, origin(u.Scheme, u.Host), g.cfg.PortalName()); err != nil {
		return nil, fmt.Errorf("gateway: security keys: %w", err)
	}
	if g.pages, err = loadPages(); err != nil {
		return nil, err
	}
	// Publish a key before any app asks for the JWKS.
	if _, err := g.auth.CurrentKey(); err != nil {
		return nil, err
	}
	if err := g.setup.open(g.auth); err != nil {
		return nil, err
	}
	return g, nil
}

// Listen binds the configured address. It's separate from Serve so that a
// port already in use fails the daemon's start, not a goroutine.
func (g *Gateway) Listen() error {
	ln, err := net.Listen("tcp", g.cfg.ListenAddr())
	if err != nil {
		return fmt.Errorf("gateway: %w", err)
	}
	g.ln = ln
	return nil
}

// Addr is the bound address, once Listen has run.
func (g *Gateway) Addr() string {
	if g.ln == nil {
		return g.cfg.ListenAddr()
	}
	return g.ln.Addr().String()
}

// Serve runs the gateway until ctx ends.
func (g *Gateway) Serve(ctx context.Context) error {
	if g.ln == nil {
		if err := g.Listen(); err != nil {
			return err
		}
	}
	g.refreshRoutes(ctx)
	go g.keepRoutesFresh(ctx)
	go g.keepMCPFresh(ctx)
	// The daemon closes the stores once Serve returns, so the feed's last
	// writes have to be done by then, however Serve ends.
	activityCtx, stopActivity := context.WithCancel(ctx)
	activityDone := make(chan struct{})
	go func() { defer close(activityDone); g.activity.run(activityCtx) }()
	defer func() { stopActivity(); <-activityDone }()

	g.srv = &http.Server{
		Handler:           g,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		// No WriteTimeout: it would cut off server-sent events and long
		// downloads that the proxy carries.
	}
	shutDown := make(chan struct{})
	go func() {
		defer close(shutDown)
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = g.srv.Shutdown(shutCtx) // the listener is closing either way
	}()

	var err error
	if g.cfg.TLSCert != "" {
		g.srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		err = g.srv.ServeTLS(g.ln, g.cfg.TLSCert, g.cfg.TLSKey)
	} else {
		err = g.srv.Serve(g.ln)
	}
	if errors.Is(err, http.ErrServerClosed) {
		// Serve returns as soon as Shutdown starts, with handlers still
		// running; they use the stores, which close once this returns.
		<-shutDown
		return nil
	}
	return err
}

// PortalURL is the portal's address as browsers see it.
func (g *Gateway) PortalURL() string { return g.portalOrigin }

// SetupURL is the one-time first-run link, or "" once there are users.
func (g *Gateway) SetupURL() string {
	tok := g.setup.current()
	if tok == "" {
		return ""
	}
	return g.portalOrigin + "/setup?token=" + url.QueryEscape(tok)
}

// ServeHTTP routes a request by its host.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// First, whatever happens next: nobody outside sets who they are.
	stripIdentity(r.Header)

	host := g.hostOf(r)
	g.observe(w, r, host, false, g.clientIP, func(w http.ResponseWriter, r *http.Request) { g.route(w, r, host) })
}

// route is ServeHTTP after the identity strip, which nothing may come ahead of.
func (g *Gateway) route(w http.ResponseWriter, r *http.Request, host string) {
	switch {
	case r.URL.Path == outposttsnet.AccessPath && isLocalHost(host):
		// Ahead of the portal, which may itself be served by address.
		g.serveTailnetAccess(w, r)
	case host == g.portalHost:
		// The merged MCP endpoint, only when it's on; off, /mcp is what
		// it always was, a portal path where a token is refused.
		if r.URL.Path == mcpGatewayPath && g.mcp != nil {
			g.serveMCPGateway(w, r)
			return
		}
		// The one place a token works on the portal: an app's MCP
		// endpoint, which takes nothing else.
		if strings.HasPrefix(r.URL.Path, mcpPrefix) {
			g.serveMCP(w, r)
			return
		}
		// Outpost's own log API, bus API, and MCP server, which take an admin's
		// token, so they come before tokens are refused too.
		if isOwnAPIPath(r.URL.Path) {
			switch {
			case r.URL.Path == ownMCPPath:
				g.serveOwnMCP(w, r)
			case isBusAPIPath(r.URL.Path):
				g.serveBusAPI(w, r)
			case isPeopleAPIPath(r.URL.Path):
				g.servePeopleAPI(w, r)
			default:
				g.serveLogsAPI(w, r)
			}
			return
		}
		// The contract and this server's description, for whoever is
		// building an app: the description takes a token, so it comes first.
		if isContractPath(r.URL.Path) {
			g.serveContract(w, r)
			return
		}
		// Tokens reach apps, not the place accounts are managed from.
		if len(presentedAccessTokens(r.Header)) > 0 {
			g.refuseAccessToken(w, r)
			return
		}
		// A plain answer, so an MCP client whose token has stopped working
		// reports that rather than following a page it can't use.
		if oauthDiscovery(r.URL.Path) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		g.servePortal(w, r)
	case r.URL.Path == jwksPath && isLocalHost(host):
		// Apps fetch keys from loopback, without leaving the machine.
		g.serveJWKS(w, r)
	default:
		if rt, ok := g.appFor(host); ok {
			g.serveApp(w, r, rt)
			return
		}
		// No detail: a probe shouldn't learn which apps exist. The page is
		// the same for every unknown host, and its stylesheets are served
		// here too, as on any app's host, since the page links them there.
		switch r.URL.Path {
		case cssPath:
			g.serveCSS(w, r)
		case themeCSSPath:
			g.serveTheme(w, r)
		default:
			if strings.HasPrefix(r.URL.Path, reservedPrefix) || oauthDiscovery(r.URL.Path) {
				http.NotFound(w, r)
				return
			}
			g.notFound(w, r)
		}
	}
}

// appFor maps a host to its service: its tailnet address, its hostname, or
// <subdomain>.<domain>.
func (g *Gateway) appFor(host string) (route, bool) {
	return g.routes.forHost(host)
}

// appHost is the host name an app is served at.
func (g *Gateway) appHost(name string) string {
	if rt, ok := g.routes.get(name); ok {
		if rt.Host != "" {
			return rt.Host
		}
		return rt.Addr
	}
	return name + "." + g.domain
}

// appOrigin is an app's origin as browsers see it.
func (g *Gateway) appOrigin(name string) string {
	if rt, ok := g.routes.get(name); ok && rt.Host != "" {
		// The node serves HTTPS on the default port, whatever the portal's.
		return "https://" + rt.Host
	}
	h := g.appHost(name)
	if g.port != "" {
		h = net.JoinHostPort(h, g.port)
	}
	return g.scheme + "://" + h
}

// stripIdentity removes every header an app could read as X-Outpost-*. The
// name is matched with its punctuation taken out: a CGI-style server folds
// "X_Outpost_User" into the same HTTP_X_OUTPOST_USER as the real header,
// and Go passes such names on as sent.
func stripIdentity(h http.Header) {
	for k := range h {
		if isIdentityName(k) {
			delete(h, k)
		}
	}
}

func isIdentityName(name string) bool {
	var b strings.Builder
	for _, c := range name {
		switch {
		case c >= 'A' && c <= 'Z':
			b.WriteRune(c + 'a' - 'A')
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			b.WriteRune(c)
		}
	}
	return strings.HasPrefix(b.String(), "xoutpost")
}

// ServiceEnv is what every service is told about the gateway: that identity
// headers come from it, who issues the token, and where its keys are.
func ServiceEnv(cfg config.Gateway) []string {
	if !cfg.Enabled {
		return nil
	}
	issuer := strings.TrimSuffix(cfg.PublicURL, "/")
	return []string{
		"OUTPOST_AUTH=gateway",
		"OUTPOST_ISSUER=" + issuer,
		"OUTPOST_JWKS_URL=" + jwksURL(cfg, issuer),
	}
}

// jwksURL is where a service on this machine fetches the keys: over
// loopback when the gateway speaks plain http, since TLS ends in front of
// it; through the public address when it serves TLS itself, because a
// loopback address wouldn't match its certificate.
func jwksURL(cfg config.Gateway, issuer string) string {
	if cfg.TLSCert != "" {
		return issuer + jwksPath
	}
	host, port, err := net.SplitHostPort(cfg.ListenAddr())
	if err != nil {
		return issuer + jwksPath
	}
	if a, err := netip.ParseAddr(host); host == "" || (err == nil && a.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + jwksPath
}

// LocalUpstream is how a tailnet node on this machine reaches the gateway:
// its listen address, on loopback when it listens everywhere, and, when it
// serves TLS itself, the name its certificate is for.
func LocalUpstream(cfg config.Gateway) (upstream, serverName string) {
	host, port, err := net.SplitHostPort(cfg.ListenAddr())
	if err != nil {
		return "", ""
	}
	if a, err := netip.ParseAddr(host); host == "" || (err == nil && a.IsUnspecified()) {
		host = "127.0.0.1"
	}
	addr := net.JoinHostPort(host, port)
	if cfg.TLSCert == "" {
		return "http://" + addr, ""
	}
	u, err := url.Parse(cfg.PublicURL)
	if err != nil {
		return "", ""
	}
	return "https://" + addr, u.Hostname()
}

// setupState is the first-run link: a token that lets one admin be created
// while there are no users. It lives in memory, so a restart replaces it.
type setupState struct {
	mu    sync.Mutex
	token string
}

func (s *setupState) open(store *auth.Store) error {
	users, err := store.ListUsers()
	if err != nil {
		return err
	}
	if len(users) > 0 {
		return nil
	}
	tok, err := auth.NewToken()
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.token = tok
	s.mu.Unlock()
	return nil
}

func (s *setupState) current() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token
}
