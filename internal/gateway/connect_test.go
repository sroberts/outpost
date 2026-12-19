package gateway

import (
	"encoding/json"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/supervisor"
)

// fakeMCP is an app that speaks just enough Streamable HTTP for a check:
// initialize as JSON with a session, the tools as a server-sent event.
type fakeMCP struct {
	tools string // the tools array, as JSON
	mu    sync.Mutex
	users []string // X-Outpost-User on each request
	auths []string // Authorization on each request, which should never come
	ended bool     // the session was closed
}

func (f *fakeMCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.users = append(f.users, r.Header.Get("X-Outpost-User"))
	if a := r.Header.Get("Authorization"); a != "" {
		f.auths = append(f.auths, a)
	}
	f.mu.Unlock()
	if r.Method == http.MethodDelete {
		f.mu.Lock()
		f.ended = r.Header.Get("Mcp-Session-Id") == "s1"
		f.mu.Unlock()
		return
	}
	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	b, _ := io.ReadAll(r.Body)
	if json.Unmarshal(b, &msg) != nil {
		http.Error(w, "bad", http.StatusBadRequest)
		return
	}
	switch msg.Method {
	case "initialize":
		w.Header().Set("Mcp-Session-Id", "s1")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":`+string(msg.ID)+`,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"fake","version":"1"}}}`)
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
	case "tools/list":
		if r.Header.Get("Mcp-Session-Id") != "s1" {
			http.Error(w, "no session", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":"+string(msg.ID)+",\"result\":{\"tools\":"+f.tools+"}}\n\n")
	default:
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":`+string(msg.ID)+`,"error":{"code":-32601,"message":"no such method"}}`)
	}
}

const twoTools = `[{"name":"search","inputSchema":{"type":"object","properties":{"q":{"type":"string"}}}},{"name":"list","inputSchema":{"type":"object"}}]`

// connectHarness has sous serving MCP from fake, wiki serving nothing,
// notes saying it has MCP without saying where, and root, an admin, and jo.
func connectHarness(t *testing.T, fake *fakeMCP) (*harness, *http.Client, *http.Client) {
	t.Helper()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	h, admin, jo := personSetup(t)
	h.withServices(
		supervisor.ServiceStatus{Name: "sous", Status: "running", MCPPath: "/mcp", MCP: true, Port: srv.Listener.Addr().(*net.TCPAddr).Port},
		supervisor.ServiceStatus{Name: "wiki", Status: "running"},
		supervisor.ServiceStatus{Name: "notes", Status: "running", MCP: true},
	)
	return h, admin, jo
}

func TestConnect_ListsTheAppsWithTools(t *testing.T) {
	h, admin, jo := connectHarness(t, &fakeMCP{tools: twoTools})
	page := body(t, h.get(jo, portal+"/connect"))
	if !strings.Contains(page, portal+"/mcp/sous") {
		t.Error("sous's address isn't listed")
	}
	if strings.Contains(page, "/mcp/wiki") || strings.Contains(page, `value="wiki"`) {
		t.Error("wiki, which serves no MCP, is offered")
	}
	if strings.Contains(page, "notes says it has") {
		t.Error("jo, who can't fix it, is told about a manifest")
	}
	if page := body(t, h.get(admin, portal+"/connect")); !strings.Contains(page, "notes says it has tools") || !strings.Contains(page, `<code>mcp_path = "/mcp"</code>`) {
		t.Error("the admin isn't told notes has no mcp_path")
	}
	// The account page's tokens panel points here.
	if page := body(t, h.get(jo, portal+"/account")); !strings.Contains(page, `href="/connect"`) {
		t.Error("the account page doesn't link to the connect page")
	}
}

func TestConnect_MakesAScopedTokenAndChecksIt(t *testing.T) {
	fake := &fakeMCP{tools: twoTools}
	h, _, jo := connectHarness(t, fake)
	resp := h.post(jo, portal+"/connect", portal, url.Values{
		"action": {"make"}, "client": {"desktop"}, "app": {"sous"}, "expires": {"90d"}, "current": {pw},
	})
	page := body(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, "Connected: 2 tools.") {
		t.Fatalf("make = %d\n%s", resp.StatusCode, page)
	}
	list, err := h.store.ListAccessTokens("jo")
	if err != nil || len(list) != 1 {
		t.Fatalf("jo's tokens = %v, %v", list, err)
	}
	tok := list[0]
	if tok.Name != "Claude Desktop" || len(tok.Apps) != 1 || tok.Apps[0] != "sous" || tok.ExpiresAt.IsZero() {
		t.Errorf("token = %q for %v, expires %v; want Claude Desktop, only sous, expiring", tok.Name, tok.Apps, tok.ExpiresAt)
	}
	// The setup has the secret in it, for mcp-remote, and is valid JSON.
	desktop := cutBetween(t, html.UnescapeString(page), `<code id="setup-desktop">`, `</code>`)
	var cfg struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(desktop), &cfg); err != nil {
		t.Fatalf("the Desktop setup isn't JSON: %v\n%s", err, desktop)
	}
	s := cfg.MCPServers["sous"]
	if s.Command != "npx" || !strings.Contains(strings.Join(s.Args, " "), "mcp-remote "+portal+"/mcp/sous") ||
		!strings.HasPrefix(s.Env["OUTPOST_TOKEN"], "Bearer "+auth.AccessTokenPrefix) {
		t.Errorf("Desktop setup = %+v", s)
	}
	// The token works: the check went through it, as jo, and the app never
	// saw it.
	if s.Env["OUTPOST_TOKEN"] != "Bearer "+cutBetween(t, html.UnescapeString(page), "Authorization: Bearer ", `"`) {
		t.Error("the Claude Code and Desktop setups carry different tokens")
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.users) < 3 || fake.users[0] != "jo" || len(fake.auths) != 0 || !fake.ended {
		t.Errorf("the app saw users %v, Authorization %v, session ended %v", fake.users, fake.auths, fake.ended)
	}
	// Shown once: no way off but the button.
	if strings.Contains(page, "Sign out") || !strings.Contains(page, `href="/connect?done=1"`) {
		t.Error("the setup page offers a way off besides I've set it up")
	}
}

func TestConnect_RefusesWithoutThePasswordOrForOtherApps(t *testing.T) {
	h, _, jo := connectHarness(t, &fakeMCP{tools: twoTools})
	for _, tc := range []struct {
		name string
		form url.Values
		want string
	}{
		{"wrong password", url.Values{"client": {"code"}, "app": {"sous"}, "expires": {"90d"}, "current": {"not it"}}, "aria-invalid"},
		{"an app with no MCP", url.Values{"client": {"code"}, "app": {"sous", "wiki"}, "expires": {"90d"}, "current": {pw}}, "Pick apps from the list."},
		{"no apps", url.Values{"client": {"code"}, "expires": {"90d"}, "current": {pw}}, "Pick at least one app."},
		{"no client", url.Values{"client": {"cursor"}, "app": {"sous"}, "expires": {"90d"}, "current": {pw}}, "Pick what you"},
	} {
		later()
		tc.form.Set("action", "make")
		resp := h.post(jo, portal+"/connect", portal, tc.form)
		page := body(t, resp)
		if resp.StatusCode < 400 || !strings.Contains(page, tc.want) {
			t.Errorf("%s = %d; want a refusal saying %q", tc.name, resp.StatusCode, tc.want)
		}
	}
	resp := h.post(jo, portal+"/connect", "http://evil.test", url.Values{"action": {"make"}, "client": {"code"}, "app": {"sous"}, "expires": {"90d"}, "current": {pw}})
	_ = body(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-origin = %d", resp.StatusCode)
	}
	if list, _ := h.store.ListAccessTokens("jo"); len(list) != 0 {
		t.Errorf("a refused form made %d tokens", len(list))
	}
}

// Check runs the same exchange as the person signed in, and says what a
// client will refuse, such as yarr's null properties (sroberts/yarr#206).
func TestConnect_CheckSaysWhatAClientWouldRefuse(t *testing.T) {
	h, _, jo := connectHarness(t, &fakeMCP{tools: `[{"name":"feeds","inputSchema":{"type":"object","properties":null}}]`})
	resp := h.post(jo, portal+"/connect", portal, url.Values{"action": {"check"}, "app": {"sous"}})
	if page := body(t, resp); resp.StatusCode != http.StatusOK || !strings.Contains(page, "Its tool feeds has input schema properties that aren") {
		t.Errorf("check = %d\n%s", resp.StatusCode, page)
	}
	if list, _ := h.store.ListAccessTokens("jo"); len(list) != 0 {
		t.Error("a check made a token")
	}
	resp = h.post(jo, portal+"/connect", portal, url.Values{"action": {"check"}, "app": {"wiki"}})
	if page := body(t, resp); resp.StatusCode != http.StatusNotFound || !strings.Contains(page, "can&#39;t be checked") {
		t.Errorf("a check of wiki, with no MCP = %d", resp.StatusCode)
	}
}

func TestConnect_CheckOfAnAppThatIsntMCP(t *testing.T) {
	h, _, jo := personSetup(t)
	// The harness's own backend answers everything with JSON that isn't MCP.
	h.withServices(supervisor.ServiceStatus{Name: "sous", Status: "running", MCPPath: "/mcp"})
	resp := h.post(jo, portal+"/connect", portal, url.Values{"action": {"check"}, "app": {"sous"}})
	if page := html.UnescapeString(body(t, resp)); !strings.Contains(page, "wasn't MCP. Check that /mcp is where it serves MCP.") {
		t.Errorf("check of an app that isn't MCP = %d\n%s", resp.StatusCode, page)
	}
}

func TestClientSetup_Formats(t *testing.T) {
	apps := []connectApp{{Name: "sous", URL: "https://outpost.example.ts.net/mcp/sous"}}
	code, desktop, other := clientSetup(apps, "opat_abc", false)
	if code != "claude mcp add --transport http --scope user sous https://outpost.example.ts.net/mcp/sous \\\n  --header \"Authorization: Bearer opat_abc\"" {
		t.Errorf("code = %q", code)
	}
	if strings.Contains(desktop, "--allow-http") {
		t.Error("mcp-remote told to allow http for an https portal")
	}
	var o map[string]map[string]map[string]any
	if err := json.Unmarshal([]byte(other), &o); err != nil || o["mcpServers"]["sous"]["url"] != apps[0].URL {
		t.Errorf("other = %v, %v", o, err)
	}
	if _, desktop, _ := clientSetup(apps, "opat_abc", true); !strings.Contains(desktop, `"--allow-http"`) {
		t.Error("mcp-remote isn't told to allow an http portal")
	}
}

func TestClientSetup_QuotesNamesForTheShell(t *testing.T) {
	// A name is only held to a DNS label when the app has no subdomain or
	// hostname, so the command can't take it as it is.
	apps := []connectApp{{Name: "my notes;touch x", URL: "https://outpost.example.ts.net/mcp/my notes;touch x"}}
	code, _, _ := clientSetup(apps, "opat_abc", false)
	want := "claude mcp add --transport http --scope user 'my notes;touch x' 'https://outpost.example.ts.net/mcp/my notes;touch x' \\\n  --header \"Authorization: Bearer opat_abc\""
	if code != want {
		t.Errorf("code = %q\nwant %q", code, want)
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"sous":                         "sous",
		"https://h.ts.net/mcp/a-b_c.d": "https://h.ts.net/mcp/a-b_c.d",
		"":                             "''",
		"a b":                          "'a b'",
		"it's":                         `'it'\''s'`,
		"$(id)":                        "'$(id)'",
		"a\nb":                         "'a\nb'",
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

func cutBetween(t *testing.T, s, from, to string) string {
	t.Helper()
	_, rest, ok := strings.Cut(s, from)
	if !ok {
		t.Fatalf("%q not found", from)
	}
	out, _, ok := strings.Cut(rest, to)
	if !ok {
		t.Fatalf("%q not found after %q", to, from)
	}
	return out
}
