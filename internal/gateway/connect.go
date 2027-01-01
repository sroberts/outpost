package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/sroberts/outpost/internal/auth"
)

// connectPath is the page that connects an MCP client, such as Claude Code
// or Claude Desktop, to the apps someone can open: it makes a token scoped
// to them and shows the setup to paste, already checked (#106).
const connectPath = "/connect"

// connectExpiryDefault is the lifetime the page starts on. An assistant is
// set up once and then forgotten, so longer than a token made by hand.
const connectExpiryDefault = "90d"

// connectClient is one kind of MCP client the page writes setup for.
type connectClient struct {
	Value, Label string
}

var connectClients = []connectClient{
	{"code", "Claude Code"},
	{"desktop", "Claude Desktop"},
	{"other", "Another MCP client"},
}

func clientLabel(v string) (string, bool) {
	for _, c := range connectClients {
		if c.Value == v {
			return c.Label, true
		}
	}
	return "", false
}

// connectApp is one app with an MCP endpoint, as the page lists it.
type connectApp struct {
	Name, Title string
	URL         string // where a client reaches it
	Down        string // the app's state in words, when it isn't running
	Checked     bool
	Check       *mcpProbe // a check just run, if any
	// NotMerged says why /mcp leaves the app out, with /mcp on; "" when
	// it's in, or /mcp is off.
	NotMerged string
}

// connectView is the connect page.
type connectView struct {
	Apps []connectApp
	// Unset names apps whose manifest says mcp = true with no mcp_path, so
	// they can't be reached; only an admin, who can fix it, is told.
	Unset []string
	// Internet lists the apps Claude's own connectors can reach, from the
	// internet, by OAuth with no token.
	Internet []connectApp
	Clients  []connectClient
	Client   string

	// MergedURL is /mcp, every app's tools at one address, when it's on.
	// Shape is the setup picked: "one" for that address, "each" for one per
	// app.
	MergedURL string
	Shape     string

	Expiries []tokenExpiry
	Expiry   string
	Notice   string
	Error    string
	// BadPassword marks the password field as the one at fault.
	BadPassword bool
}

// connectedView is the page that answers making a token here: the setup,
// with the secret in it, shown once.
type connectedView struct {
	Client     string // the client's value
	Label      string // and its name
	Name       string // the token's name
	Apps       string
	Expires    string
	Checks     []connectApp
	Code       string // `claude mcp add` commands
	Desktop    string // claude_desktop_config.json
	Other      string // the common mcpServers JSON
	AllowHTTP  bool   // the portal isn't on https, which mcp-remote needs told
	PortalHost string
	// Merged is /mcp when the setup reaches the apps through it, and
	// Separate the apps picked that it leaves out, set up on their own.
	Merged   string
	Separate []string
}

// Connect setups: one address for every app, or one per app.
const (
	shapeOne  = "one"
	shapeEach = "each"
)

func (g *Gateway) connectUser(w http.ResponseWriter, r *http.Request) (auth.User, bool) {
	tok, s, u, ok := g.session(r)
	if !ok || s.App != "" {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			http.Redirect(w, r, "/login?next=%2Fconnect", http.StatusSeeOther)
		} else {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
		}
		return auth.User{}, false
	}
	g.touch(tok, s)
	return u, true
}

func (g *Gateway) connectPage(w http.ResponseWriter, r *http.Request) {
	u, ok := g.connectUser(w, r)
	if !ok {
		return
	}
	v := g.connectData(u)
	if r.URL.Query().Get("done") == "1" {
		v.Notice = "The token is listed under Access tokens on your account page, where you can revoke it."
	}
	g.renderConnect(w, r, u, http.StatusOK, v)
}

func (g *Gateway) renderConnect(w http.ResponseWriter, r *http.Request, u auth.User, status int, v *connectView) {
	g.render(w, r, status, "connect", pageData{
		Title: "Connect an assistant", Who: displayName(u), Username: u.Username, Admin: u.Admin, Connect: v,
	})
}

// connectData lists the apps u can open that serve MCP, every one ticked.
func (g *Gateway) connectData(u auth.User) *connectView {
	v := &connectView{Clients: connectClients, Client: "code", Expiries: tokenExpiries, Expiry: connectExpiryDefault, Shape: shapeEach}
	if st := g.mcpStatus(); st != nil {
		v.MergedURL, v.Shape = st.URL, shapeOne
	}
	for _, rt := range g.routes.all() {
		if !allowed(u, rt) {
			continue
		}
		title := g.titleOf(rt.Name)
		if rt.MCPPath == "" {
			if rt.MCP && u.Admin {
				v.Unset = append(v.Unset, title)
			}
			continue
		}
		a := connectApp{Name: rt.Name, Title: title, URL: g.portalOrigin + mcpPrefix + rt.Name, Checked: true}
		if merged, why := g.mcpMerged(rt); !merged && v.MergedURL != "" {
			a.NotMerged = why
		}
		if rt.Status != "running" {
			a.Down = "Not running"
			if rt.Status != "" {
				a.Down = "Not running: " + rt.Status
			}
		}
		v.Apps = append(v.Apps, a)
		if rt.MCPFunnel && rt.FunnelState == "on" && rt.Host != "" {
			v.Internet = append(v.Internet, connectApp{Name: rt.Name, Title: title, URL: "https://" + rt.Host + rt.MCPPath})
		}
	}
	byTitle := func(s []connectApp) {
		sort.Slice(s, func(i, j int) bool { return s[i].Title < s[j].Title })
	}
	byTitle(v.Apps)
	byTitle(v.Internet)
	sort.Strings(v.Unset)
	return v
}

func (g *Gateway) connectSubmit(w http.ResponseWriter, r *http.Request) {
	if !g.sameOrigin(r) {
		g.crossOrigin(w, r)
		return
	}
	u, ok := g.connectUser(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		g.message(w, r, http.StatusBadRequest, "That didn't go through", "The form couldn't be read. Try again.", connectPath, "Back")
		return
	}
	switch r.PostForm.Get("action") {
	case "check":
		g.connectCheck(w, r, u)
	case "make":
		g.connectMake(w, r, u)
	default:
		http.Redirect(w, r, connectPath, http.StatusSeeOther)
	}
}

// connectCheck runs one app's check as the person signed in, with no token:
// whatever they could reach with one, they can open anyway.
func (g *Gateway) connectCheck(w http.ResponseWriter, r *http.Request, u auth.User) {
	v := g.connectData(u)
	name := r.PostForm.Get("app")
	i := -1
	for j := range v.Apps {
		if v.Apps[j].Name == name {
			i = j
		}
	}
	if i < 0 {
		// Gone, never there, or not theirs: all the same from here.
		v.Error = "That app can't be checked. It may have been removed."
		g.renderConnect(w, r, u, http.StatusNotFound, v)
		return
	}
	rt, ok := g.routes.get(name)
	if !ok {
		v.Error = "That app can't be checked. It may have been removed."
		g.renderConnect(w, r, u, http.StatusNotFound, v)
		return
	}
	_, host, _ := strings.Cut(g.appOrigin(rt.Name), "://")
	res := g.probeMCP(r, rt, mcpPrefix+rt.Name, "", func(w http.ResponseWriter, req *http.Request) {
		g.proxyAsTo(w, req, rt, u, target{host: host, path: rt.MCPPath, mcp: true})
	})
	v.Apps[i].Check = &res
	g.renderConnect(w, r, u, http.StatusOK, v)
}

// connectMake makes a token for the apps and client picked, checks each
// app with it, and shows the setup. Like making a token on the account
// page, it asks for the password again.
func (g *Gateway) connectMake(w http.ResponseWriter, r *http.Request, u auth.User) {
	v := g.connectData(u)
	f := r.PostForm
	fail := func(status int, msg string) {
		v.Error = msg
		g.renderConnect(w, r, u, status, v)
	}
	v.Client, v.Expiry = f.Get("client"), f.Get("expires")
	// A form from before /mcp, or with it off, sets each app up alone.
	if v.Shape = f.Get("shape"); v.MergedURL == "" || v.Shape == "" {
		v.Shape = shapeEach
	}
	picked := map[string]bool{}
	for _, a := range f["app"] {
		picked[a] = true
	}
	var apps []string
	for i := range v.Apps {
		v.Apps[i].Checked = picked[v.Apps[i].Name]
		if v.Apps[i].Checked {
			apps = append(apps, v.Apps[i].Name)
			delete(picked, v.Apps[i].Name)
		}
	}
	label, okClient := clientLabel(v.Client)
	var exp *tokenExpiry
	for i := range tokenExpiries {
		if tokenExpiries[i].Value == v.Expiry {
			exp = &tokenExpiries[i]
		}
	}
	switch {
	case len(v.Apps) == 0:
		fail(http.StatusBadRequest, "None of the apps you can open has tools for an assistant yet.")
		return
	case len(picked) > 0:
		fail(http.StatusBadRequest, "Pick apps from the list.")
		return
	case len(apps) == 0:
		fail(http.StatusBadRequest, "Pick at least one app.")
		return
	case !okClient:
		v.Client = "code"
		fail(http.StatusBadRequest, "Pick what you're connecting.")
		return
	case exp == nil:
		v.Expiry = connectExpiryDefault
		fail(http.StatusBadRequest, "Pick when the token expires.")
		return
	case v.Shape != shapeOne && v.Shape != shapeEach:
		v.Shape = shapeOne
		fail(http.StatusBadRequest, "Pick how it reaches the apps.")
		return
	}
	if status, msg := g.recheck(r, u, f.Get("current")); msg != "" {
		v.BadPassword = true
		fail(status, msg)
		return
	}
	// Always scoped to the apps picked, never every app: an assistant
	// shouldn't quietly gain the next app added.
	secret, tok, err := g.auth.CreateAccessToken(u.Username, label, apps, exp.TTL)
	if err != nil {
		g.lg("err", err).Errorf("gateway: create access token: %v", err)
		fail(http.StatusInternalServerError, "The token couldn't be made. Try again.")
		return
	}
	g.activity.record(EventTokenCreate, "access token %d created for %s from %s to connect %s", tok.ID, u.Username, g.clientIP(r), label)

	tv := g.tokenView(tok, g.now())
	c := &connectedView{
		Client: v.Client, Label: label, Name: tv.Name, Expires: tv.Expires,
		Apps:       strings.TrimPrefix(tv.Apps, "Only "),
		AllowHTTP:  strings.HasPrefix(g.portalOrigin, "http://"),
		PortalHost: strings.TrimPrefix(strings.TrimPrefix(g.portalOrigin, "https://"), "http://"),
	}
	for _, a := range v.Apps {
		if a.Checked {
			c.Checks = append(c.Checks, a)
		}
	}
	// Each app is checked with the new token, through the portal's own MCP
	// handler, so a pass means a client's request would get through too.
	var wg sync.WaitGroup
	for i := range c.Checks {
		rt, ok := g.routes.get(c.Checks[i].Name)
		if !ok {
			c.Checks[i].Check = &mcpProbe{Problem: "It's no longer there."}
			continue
		}
		wg.Add(1)
		go func(i int, rt route) {
			defer wg.Done()
			res := g.probeMCP(r, rt, mcpPrefix+rt.Name, "Bearer "+secret, g.serveMCP)
			c.Checks[i].Check = &res
		}(i, rt)
	}
	wg.Wait()
	c.Code, c.Desktop, c.Other = clientSetup(c.setupEntries(v), secret, c.AllowHTTP)
	g.render(w, r, http.StatusOK, "connected", pageData{
		Title: "Set up " + label, Who: displayName(u), Username: u.Username, Admin: u.Admin,
		Connected: c, KeysJS: keysURL,
	})
}

// setupEntries are the MCP servers the setup adds: with the one address
// picked, /mcp for every app in it and each app it leaves out on its own;
// otherwise one per app. The token is scoped to the apps picked either way.
func (c *connectedView) setupEntries(v *connectView) []connectApp {
	if v.Shape != shapeOne {
		return c.Checks
	}
	var out []connectApp
	merged := false
	for _, a := range c.Checks {
		if a.NotMerged != "" {
			out = append(out, a)
			c.Separate = append(c.Separate, a.Title)
			continue
		}
		merged = true
	}
	if !merged {
		return out
	}
	c.Merged = v.MergedURL
	// "outpost" is no app's name: the manifest refuses it.
	return append([]connectApp{{Name: mcpOwnPrefix, URL: v.MergedURL}}, out...)
}

// clientSetup writes each client's setup for apps, with the token in it.
// A token is "opat_" and base64url, so in double quotes a shell takes it
// as it is. An app's name is the admin's to choose and need not be a DNS
// label, so it and its address are quoted for the shell when they need to
// be. The JSON is written by the encoder.
func clientSetup(apps []connectApp, secret string, allowHTTP bool) (code, desktop, other string) {
	var b strings.Builder
	for _, a := range apps {
		fmt.Fprintf(&b, "claude mcp add --transport http --scope user %s %s \\\n  --header \"Authorization: Bearer %s\"\n", shellQuote(a.Name), shellQuote(a.URL), secret)
	}
	code = strings.TrimSuffix(b.String(), "\n")

	type remote struct {
		Command string            `json:"command"`
		Args    []string          `json:"args"`
		Env     map[string]string `json:"env"`
	}
	type direct struct {
		Type    string            `json:"type"`
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
	}
	ds, others := map[string]remote{}, map[string]direct{}
	for _, a := range apps {
		// mcp-remote takes the header from the environment: written in its
		// arguments, the space after "Bearer" splits it on some systems.
		args := []string{"-y", "mcp-remote", a.URL, "--header", "Authorization:${OUTPOST_TOKEN}"}
		if allowHTTP {
			args = append(args, "--allow-http")
		}
		ds[a.Name] = remote{Command: "npx", Args: args, Env: map[string]string{"OUTPOST_TOKEN": "Bearer " + secret}}
		others[a.Name] = direct{Type: "http", URL: a.URL, Headers: map[string]string{"Authorization": "Bearer " + secret}}
	}
	indent := func(v any) string {
		out, _ := json.MarshalIndent(map[string]any{"mcpServers": v}, "", "  ") // maps of strings always encode
		return string(out)
	}
	return code, indent(ds), indent(others)
}

// shellQuote returns s as one word for a POSIX shell: as it is when every
// byte is one a shell leaves alone, otherwise in single quotes, with any
// single quote in it closed, escaped and reopened.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-.,:/@%+=") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
