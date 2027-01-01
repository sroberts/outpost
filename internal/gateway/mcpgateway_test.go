package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/config"
	"github.com/sroberts/outpost/internal/mcpagg"
	"github.com/sroberts/outpost/internal/supervisor"
)

// mcpApp is an app's MCP endpoint, in one era, with the tools given. It
// answers each call with the tool's name and who it came as, and keeps the
// headers of every request.
type mcpApp struct {
	t      *testing.T
	modern bool
	tools  []map[string]any

	mu   sync.Mutex
	seen []http.Header
	// calls are the params of each tools/call.
	calls []json.RawMessage
}

func (a *mcpApp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	_ = json.Unmarshal(body, &m)
	a.mu.Lock()
	a.seen = append(a.seen, r.Header.Clone())
	if m.Method == "tools/call" {
		a.calls = append(a.calls, m.Params)
	}
	a.mu.Unlock()
	reply := func(status int, result any, e *mcpagg.Error) {
		var resp mcpagg.Response
		if e != nil {
			resp = mcpagg.Failure(m.ID, e)
		} else {
			b, _ := json.Marshal(result)
			resp = mcpagg.Result(m.ID, b)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(resp)
	}
	if len(m.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	switch {
	case m.Method == "server/discover" && a.modern:
		reply(200, map[string]any{"resultType": "complete", "supportedVersions": []string{mcpagg.ModernVersion}, "capabilities": map[string]any{}, "ttlMs": 0, "cacheScope": "private"}, nil)
	case m.Method == "server/discover":
		// What a stateless legacy server says to a method it doesn't know.
		reply(200, nil, mcpagg.NewError(mcpagg.CodeMethodNotFound, "Method not found"))
	case m.Method == "initialize" && !a.modern:
		reply(200, map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "app"}}, nil)
	case m.Method == "tools/list":
		res := map[string]any{"tools": a.tools}
		if a.modern {
			res["resultType"] = "complete"
		}
		reply(200, res, nil)
	case m.Method == "tools/call":
		var p struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(m.Params, &p)
		res := map[string]any{
			"content": []any{map[string]any{"type": "text", "text": p.Name + " as " + r.Header.Get("X-Outpost-User")}},
			"_meta":   map[string]any{mcpagg.MetaServerInfo: map[string]any{"name": "app"}},
		}
		if a.modern {
			res["resultType"] = "complete"
		}
		reply(200, res, nil)
	default:
		reply(200, nil, mcpagg.NewError(mcpagg.CodeMethodNotFound, "Method not found"))
	}
}

func (a *mcpApp) lastHeader() http.Header {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.seen) == 0 {
		a.t.Fatal("the app was never reached")
	}
	return a.seen[len(a.seen)-1]
}

func (a *mcpApp) reached() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.seen)
}

func tool(name string, extra ...any) map[string]any {
	t := map[string]any{"name": name, "description": "does " + name, "inputSchema": map[string]any{"type": "object"}}
	for i := 0; i+1 < len(extra); i += 2 {
		t[extra[i].(string)] = extra[i+1]
	}
	return t
}

// mcpGatewayHarness is a gateway with the merged endpoint on, sous (legacy)
// and span (modern) serving MCP, wiki serving none, and alice signed up.
type mcpGatewayHarness struct {
	*harness
	sous, span *mcpApp
}

func newMCPGatewayHarness(t *testing.T, extra ...supervisor.ServiceStatus) *mcpGatewayHarness {
	t.Helper()
	h := newHarness(t, func(c *config.Gateway) { c.MCP.Enabled = true })
	m := &mcpGatewayHarness{
		harness: h,
		sous:    &mcpApp{t: t, tools: []map[string]any{tool("search_recipes", "annotations", map[string]any{"readOnlyHint": true}), tool("delete_recipe")}},
		span:    &mcpApp{t: t, modern: true, tools: []map[string]any{tool("get_day")}},
	}
	list := append([]supervisor.ServiceStatus{
		{Name: "sous", Status: "running", MCPPath: "/mcp", Port: serveOn(t, m.sous)},
		{Name: "span", Status: "running", MCPPath: "/api/mcp", Port: serveOn(t, m.span)},
		{Name: "wiki", Status: "running"},
	}, extra...)
	h.withServices(list...)
	h.addUser(auth.User{Username: "alice", DisplayName: "Alice A"})
	return m
}

func serveOn(t *testing.T, h http.Handler) int {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().(*net.TCPAddr).Port
}

// rpc posts one JSON-RPC message to /mcp with the headers given and returns
// the status and the decoded response.
func (h *mcpGatewayHarness) rpc(hdr http.Header, msg string) (int, mcpagg.Response, http.Header) {
	h.t.Helper()
	req, err := http.NewRequest(http.MethodPost, portal+"/mcp", strings.NewReader(msg))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, vs := range hdr {
		req.Header[k] = vs
	}
	resp, err := h.client(false).Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var out mcpagg.Response
	if len(bytes.TrimSpace(b)) > 0 && strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		if err := json.Unmarshal(b, &out); err != nil {
			h.t.Fatalf("reply %q: %v", b, err)
		}
	}
	return resp.StatusCode, out, resp.Header
}

func listNames(t *testing.T, resp mcpagg.Response) []string {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("tools/list: %v", resp.Error)
	}
	var r struct {
		Tools []map[string]any `json:"tools"`
	}
	if err := json.Unmarshal(resp.Result, &r); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range r.Tools {
		names = append(names, tl["name"].(string))
	}
	return names
}

const listMsg = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

func callMsg(name string) string {
	return `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"` + name + `","arguments":{}}}`
}

func TestMCPGateway_OffIsAsBefore(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	if h.g.mcp != nil {
		t.Fatal("the endpoint is on by default")
	}
	// A token on the portal outside /mcp/<name> is refused, as everywhere.
	resp := h.send(http.MethodPost, portal+"/mcp", bearer(h.pat("alice")))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("with a token: %d; want 401", resp.StatusCode)
	}
	resp = h.send(http.MethodPost, portal+"/mcp", nil)
	if resp.StatusCode == http.StatusOK && strings.Contains(resp.Header.Get("Content-Type"), "json") {
		t.Errorf("without a token, /mcp answered as an MCP endpoint")
	}
}

func TestMCPGateway_ListsEveryAppsTools(t *testing.T) {
	h := newMCPGatewayHarness(t)
	status, resp, hdr := h.rpc(bearer(h.pat("alice")), listMsg)
	if status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	got := strings.Join(listNames(t, resp), ",")
	if got != "sous__search_recipes,sous__delete_recipe,span__get_day" {
		t.Errorf("tools = %s", got)
	}
	// Every other field as the app sent it.
	if !strings.Contains(string(resp.Result), `"readOnlyHint":true`) || !strings.Contains(string(resp.Result), `"does get_day"`) {
		t.Errorf("a definition was changed: %s", resp.Result)
	}
	// A legacy client's result has no resultType.
	if strings.Contains(string(resp.Result), "resultType") {
		t.Errorf("resultType sent to a legacy client: %s", resp.Result)
	}
	if hdr.Get("Cache-Control") != "no-store" || hdr.Get("Set-Cookie") != "" {
		t.Errorf("reply headers %v", hdr)
	}
}

func TestMCPGateway_TokenScopeAndAllowDecideWhatIsThere(t *testing.T) {
	h := newMCPGatewayHarness(t)
	sousOnly := bearer(h.pat("alice", "sous"))
	_, resp, _ := h.rpc(sousOnly, listMsg)
	if got := strings.Join(listNames(t, resp), ","); got != "sous__search_recipes,sous__delete_recipe" {
		t.Errorf("a token for sous lists %s", got)
	}

	// The same answer for a tool out of scope as for one that doesn't exist.
	_, outOfScope, _ := h.rpc(sousOnly, callMsg("span__get_day"))
	_, missing, _ := h.rpc(sousOnly, callMsg("nosuch__get_day"))
	if outOfScope.Error == nil || missing.Error == nil {
		t.Fatalf("calls weren't refused: %v / %v", outOfScope, missing)
	}
	if outOfScope.Error.Code != missing.Error.Code ||
		strings.Replace(outOfScope.Error.Message, "span", "nosuch", 1) != missing.Error.Message {
		t.Errorf("out of scope %q differs from missing %q", outOfScope.Error.Message, missing.Error.Message)
	}
	if h.span.reached() != 0 {
		t.Errorf("span was reached %d times with a token for sous", h.span.reached())
	}

	// allow does the same for a user the app doesn't let in.
	h.setAllow("span", "bob")
	_, resp, _ = h.rpc(bearer(h.pat("alice")), listMsg)
	if got := strings.Join(listNames(t, resp), ","); strings.Contains(got, "span__") {
		t.Errorf("an app alice can't open is listed: %s", got)
	}
	_, refused, _ := h.rpc(bearer(h.pat("alice")), callMsg("span__get_day"))
	if refused.Error == nil || refused.Error.Code != mcpagg.CodeInvalidParams {
		t.Errorf("a call to an app alice can't open: %+v", refused)
	}
}

func TestMCPGateway_CallsGoAsTheUserWithoutTheToken(t *testing.T) {
	h := newMCPGatewayHarness(t)
	status, resp, _ := h.rpc(bearer(h.pat("alice")), callMsg("sous__search_recipes"))
	if status != http.StatusOK || resp.Error != nil {
		t.Fatalf("call: %d %v", status, resp.Error)
	}
	if !strings.Contains(string(resp.Result), "search_recipes as alice") {
		t.Errorf("result %s; want the app's own name for the tool, as alice", resp.Result)
	}
	if strings.Contains(string(resp.Result), `"name":"app"`) {
		t.Errorf("the app's serverInfo reached the client: %s", resp.Result)
	}
	sh := h.sous.lastHeader()
	if sh.Get("X-Outpost-User") != "alice" {
		t.Errorf("X-Outpost-User = %q", sh.Get("X-Outpost-User"))
	}
	if c := identityClaimsOf(t, sh.Get("X-Outpost-Identity")); c.Sub != "alice" || c.Aud != "sous.outpost.test" {
		t.Errorf("identity aud %q sub %q; want sous's own host and alice", c.Aud, c.Sub)
	}
	for k, vs := range sh {
		for _, v := range vs {
			if strings.Contains(v, auth.AccessTokenPrefix) || isAccessTokenName(k) {
				t.Errorf("the app saw the access token in %s", k)
			}
		}
	}
	if sh.Get(RequestIDHeader) == "" {
		t.Error("the app got no request id")
	}
}

func TestMCPGateway_ModernAppGetsItsOwnHeaders(t *testing.T) {
	h := newMCPGatewayHarness(t)
	h.span.tools = []map[string]any{tool("get_day", "inputSchema", map[string]any{
		"type":       "object",
		"properties": map[string]any{"day": map[string]any{"type": "string", "x-mcp-header": "Day"}},
	})}
	msg := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"span__get_day","arguments":{"day":"2026-12-26"}}}`
	if _, resp, _ := h.rpc(bearer(h.pat("alice")), msg); resp.Error != nil {
		t.Fatal(resp.Error)
	}
	sh := h.span.lastHeader()
	if sh.Get(mcpagg.HeaderName) != "get_day" || sh.Get(mcpagg.HeaderMethod) != "tools/call" {
		t.Errorf("Mcp-Name %q, Mcp-Method %q", sh.Get(mcpagg.HeaderName), sh.Get(mcpagg.HeaderMethod))
	}
	if sh.Get("Mcp-Param-Day") != "2026-12-26" {
		t.Errorf("Mcp-Param-Day = %q", sh.Get("Mcp-Param-Day"))
	}
}

func modernHeaders(tok, method, name string) http.Header {
	h := bearer(tok)
	h.Set(mcpagg.HeaderProtocolVersion, mcpagg.ModernVersion)
	h.Set(mcpagg.HeaderMethod, method)
	if name != "" {
		h.Set(mcpagg.HeaderName, name)
	}
	return h
}

const modernMeta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`

func TestMCPGateway_ModernClient(t *testing.T) {
	h := newMCPGatewayHarness(t)
	tok := h.pat("alice")
	status, resp, _ := h.rpc(modernHeaders(tok, "tools/list", ""), `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{`+modernMeta+`}}`)
	if status != http.StatusOK || !strings.Contains(string(resp.Result), `"resultType":"complete"`) {
		t.Fatalf("list: %d %s", status, resp.Result)
	}
	if !strings.Contains(string(resp.Result), `"name":"outpost"`) {
		t.Errorf("no serverInfo of the gateway's: %s", resp.Result)
	}

	call := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"sous__search_recipes","arguments":{},` + modernMeta + `}}`
	status, resp, _ = h.rpc(modernHeaders(tok, "tools/call", "sous__search_recipes"), call)
	if status != http.StatusOK || resp.Error != nil || !strings.Contains(string(resp.Result), `"resultType":"complete"`) {
		t.Fatalf("call to a legacy app from a modern client: %d %v %s", status, resp.Error, resp.Result)
	}
	// The client's protocol _meta is for the gateway, not the app.
	h.sous.mu.Lock()
	last := string(h.sous.calls[len(h.sous.calls)-1])
	h.sous.mu.Unlock()
	if strings.Contains(last, "io.modelcontextprotocol") {
		t.Errorf("the legacy app was sent the client's protocol _meta: %s", last)
	}

	status, resp, _ = h.rpc(modernHeaders(tok, "tools/call", "sous__delete_recipe"), call)
	if status != http.StatusBadRequest || resp.Error == nil || resp.Error.Code != mcpagg.CodeHeaderMismatch {
		t.Errorf("a mismatched Mcp-Name: %d %+v", status, resp.Error)
	}
	status, resp, _ = h.rpc(modernHeaders(tok, "server/discover", ""), `{"jsonrpc":"2.0","id":3,"method":"server/discover","params":{`+modernMeta+`}}`)
	if status != http.StatusOK || !strings.Contains(string(resp.Result), `"supportedVersions":["2026-07-28"`) {
		t.Errorf("discover: %d %s", status, resp.Result)
	}
	status, _, _ = h.rpc(modernHeaders(tok, "resources/list", ""), `{"jsonrpc":"2.0","id":4,"method":"resources/list","params":{`+modernMeta+`}}`)
	if status != http.StatusNotFound {
		t.Errorf("an unsupported method to a modern client: %d; want 404", status)
	}
}

func TestMCPGateway_LegacyClient(t *testing.T) {
	h := newMCPGatewayHarness(t)
	tok := bearer(h.pat("alice"))
	status, resp, hdr := h.rpc(tok, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`)
	if status != http.StatusOK || !strings.Contains(string(resp.Result), `"protocolVersion":"2025-03-26"`) {
		t.Fatalf("initialize: %d %s", status, resp.Result)
	}
	if hdr.Get(mcpagg.HeaderSessionID) != "" {
		t.Error("the gateway handed out a session")
	}
	if !strings.Contains(string(resp.Result), "sous") || !strings.Contains(string(resp.Result), "span") {
		t.Errorf("instructions don't name the apps: %s", resp.Result)
	}
	if status, _, _ := h.rpc(tok, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); status != http.StatusAccepted {
		t.Errorf("notification: %d", status)
	}
	if status, resp, _ := h.rpc(tok, `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`); status != http.StatusBadRequest || resp.Error == nil {
		t.Errorf("batch: %d %+v", status, resp.Error)
	}
	req, _ := http.NewRequest(http.MethodGet, portal+"/mcp", nil)
	req.Header.Set("Authorization", tok.Get("Authorization"))
	r, err := h.client(false).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusMethodNotAllowed || r.Header.Get("Allow") != http.MethodPost {
		t.Errorf("GET: %d Allow %q", r.StatusCode, r.Header.Get("Allow"))
	}
}

func TestMCPGateway_RefusesWhatTokensAreRefusedFor(t *testing.T) {
	h := newMCPGatewayHarness(t)
	if status, _, _ := h.rpc(nil, listMsg); status != http.StatusUnauthorized {
		t.Errorf("no token: %d", status)
	}
	if status, _, _ := h.rpc(bearer("opat_wrong"), listMsg); status != http.StatusUnauthorized {
		t.Errorf("a bad token: %d", status)
	}
	two := bearer(h.pat("alice"))
	two.Add("Outpost-Token", h.pat("alice"))
	if status, _, _ := h.rpc(two, listMsg); status != http.StatusUnauthorized {
		t.Errorf("two tokens: %d", status)
	}
	foreign := bearer(h.pat("alice"))
	foreign.Set("Origin", "https://evil.example")
	if status, _, _ := h.rpc(foreign, listMsg); status != http.StatusForbidden {
		t.Errorf("another origin: %d", status)
	}
	if h.sous.reached()+h.span.reached() != 0 {
		t.Error("an app was reached by a refused request")
	}
}

func TestMCPGateway_OneAppDownLeavesTheRest(t *testing.T) {
	// A port nothing listens on: the app says it's running but doesn't answer.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	h := newMCPGatewayHarness(t,
		supervisor.ServiceStatus{Name: "atlas", Status: "running", MCPPath: "/mcp", Port: dead},
		supervisor.ServiceStatus{Name: "notes", Status: "stopped", MCPPath: "/mcp"},
	)
	tok := bearer(h.pat("alice"))
	_, resp, _ := h.rpc(tok, listMsg)
	if got := strings.Join(listNames(t, resp), ","); got != "sous__search_recipes,sous__delete_recipe,span__get_day" {
		t.Errorf("tools = %s", got)
	}
	_, resp, _ = h.rpc(tok, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	if !strings.Contains(string(resp.Result), "atlas") || !strings.Contains(string(resp.Result), "notes") {
		t.Errorf("instructions don't say which apps are missing: %s", resp.Result)
	}
	for _, name := range []string{"atlas__x", "notes__x"} {
		_, resp, _ = h.rpc(tok, callMsg(name))
		if resp.Error != nil || !strings.Contains(string(resp.Result), `"isError":true`) {
			t.Errorf("%s: %+v %s; want a tool error", name, resp.Error, resp.Result)
		}
	}
}

func TestMCPGateway_LeavesOutNamesItCantMerge(t *testing.T) {
	h := newMCPGatewayHarness(t, supervisor.ServiceStatus{Name: "outpost", Status: "running", MCPPath: "/mcp", Port: 1})
	h.sous.tools = append(h.sous.tools, tool(strings.Repeat("x", 125)), tool("has space"))
	_, resp, _ := h.rpc(bearer(h.pat("alice")), listMsg)
	got := listNames(t, resp)
	for _, n := range got {
		if strings.HasPrefix(n, "outpost__") || strings.Contains(n, "xxx") || strings.Contains(n, " ") {
			t.Errorf("listed %q", n)
		}
	}
	if len(got) != 3 {
		t.Errorf("tools = %v", got)
	}
}

func TestMCPGateway_ListsAreCachedPerUser(t *testing.T) {
	h := newMCPGatewayHarness(t)
	h.addUser(auth.User{Username: "bob"})
	alice, bob := bearer(h.pat("alice")), bearer(h.pat("bob"))
	h.rpc(alice, listMsg)
	n := h.sous.reached()
	h.rpc(alice, listMsg)
	if h.sous.reached() != n {
		t.Errorf("a second list asked sous again (%d → %d)", n, h.sous.reached())
	}
	h.rpc(bob, listMsg)
	if h.sous.reached() == n {
		t.Error("bob was given alice's cached list")
	}
}

func TestMCPGateway_AccessLogSaysWhatWasCalled(t *testing.T) {
	h := newMCPGatewayHarness(t)
	var log lockedBuffer
	h.g.access = &log
	h.rpc(bearer(h.pat("alice")), callMsg("sous__search_recipes"))
	line := log.String()
	for _, want := range []string{`"app":"sous"`, `"mcp_method":"tools/call"`, `"mcp_tool":"sous__search_recipes"`, `"user":"alice"`, `"path":"/mcp"`} {
		if !strings.Contains(line, want) {
			t.Errorf("access log lacks %s: %s", want, line)
		}
	}
	if strings.Count(strings.TrimSpace(line), "\n") != 0 {
		t.Errorf("one request logged more than once: %s", line)
	}
}
