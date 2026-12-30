package gateway

import (
	"encoding/json"
	"html"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/manifest"
	"github.com/sroberts/outpost/internal/supervisor"
)

func routeStatus(t *testing.T, st Status, name string) RouteStatus {
	t.Helper()
	for _, r := range st.Routes {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("%s isn't routed", name)
	return RouteStatus{}
}

// The gateway's status says where /mcp is and, per app, whether it's in it
// and why not, which `outpost gateway status`, the TUI and list_services
// all show.
func TestMCPStatus_SaysWhatIsInMCP(t *testing.T) {
	h := newMCPGatewayHarness(t, supervisor.ServiceStatus{Name: "notes", Status: "running", MCP: true})
	off := false
	h.setMCPGateway("sous", manifest.MCPGateway{Include: &off})
	h.setMCPGateway("span", manifest.MCPGateway{HideTools: []string{"delete_*"}, ReadOnly: true})

	st := h.g.Status()
	if st.MCP == nil || st.MCP.URL != portal+"/mcp" {
		t.Fatalf("MCP = %+v", st.MCP)
	}
	if m := routeStatus(t, st, "sous").MCP; m == nil || m.Merged || m.Note != "include = false in its [mcp_gateway]" || m.URL != portal+"/mcp/sous" {
		t.Errorf("sous: %+v", m)
	}
	if m := routeStatus(t, st, "span").MCP; m == nil || !m.Merged || m.Note != "hiding delete_*; read-only tools only" || m.InMCP() != "yes: hiding delete_*; read-only tools only" {
		t.Errorf("span: %+v", m)
	}
	if m := routeStatus(t, st, "notes").MCP; m == nil || m.Merged || m.URL != "" || m.Note != "no mcp_path in its manifest" {
		t.Errorf("notes: %+v", m)
	}
	if m := routeStatus(t, st, "wiki").MCP; m != nil || m.InMCP() != "-" {
		t.Errorf("wiki, with no MCP: %+v", m)
	}
}

// A tool left out for its name is named in the status once a list has seen
// it, and forgotten with the app's run.
func TestMCPStatus_NamesToolsItCouldntMerge(t *testing.T) {
	h := newMCPGatewayHarness(t)
	h.sous.tools = append(h.sous.tools, tool("has space"))
	h.rpc(bearer(h.pat("alice")), listMsg)
	if m := routeStatus(t, h.g.Status(), "sous").MCP; m == nil || strings.Join(m.Dropped, ",") != "has space" {
		t.Errorf("sous: %+v", m)
	}
	h.g.mcpLists.forget("sous")
	if m := routeStatus(t, h.g.Status(), "sous").MCP; len(m.Dropped) != 0 {
		t.Errorf("after the run changed: %+v", m)
	}
}

func TestMCPStatus_Off(t *testing.T) {
	h := newHarness(t)
	h.withServices(supervisor.ServiceStatus{Name: "sous", Status: "running", MCPPath: "/mcp"})
	st := h.g.Status()
	if st.MCP != nil {
		t.Errorf("MCP = %+v with /mcp off", st.MCP)
	}
	if m := routeStatus(t, st, "sous").MCP; m == nil || m.Merged || m.Note != "/mcp is off" {
		t.Errorf("sous: %+v", m)
	}
}

// ownToolsHarness is the MCP harness with logs, and root, an admin.
func ownToolsHarness(t *testing.T) *mcpGatewayHarness {
	t.Helper()
	h := newMCPGatewayHarness(t)
	h.g.logs = &fakeLogs{dir: t.TempDir()}
	h.addUser(auth.User{Username: "root", Admin: true})
	return h
}

func TestMCPOwnTools_ForAdminsAsAtOwnMCP(t *testing.T) {
	h := ownToolsHarness(t)
	_, resp, _ := h.rpc(bearer(h.pat("root")), listMsg)
	got := strings.Join(listNames(t, resp), ",")
	for _, want := range []string{"outpost__list_services", "outpost__read_logs", "outpost__recent_errors", "sous__search_recipes"} {
		if !strings.Contains(got, want) {
			t.Errorf("an admin's list %s lacks %s", got, want)
		}
	}
	_, call, _ := h.rpc(bearer(h.pat("root")), callMsg("outpost__list_services"))
	if call.Error != nil || !strings.Contains(string(call.Result), "sous") || !strings.Contains(string(call.Result), "in /mcp: yes") {
		t.Errorf("list_services: %+v %s", call.Error, call.Result)
	}

	// Someone the own server wouldn't take sees none of it, and a call
	// reads as a tool that isn't there.
	_, resp, _ = h.rpc(bearer(h.pat("alice")), listMsg)
	if got := strings.Join(listNames(t, resp), ","); strings.Contains(got, "outpost__") {
		t.Errorf("alice, no admin, is offered %s", got)
	}
	_, refused, _ := h.rpc(bearer(h.pat("alice")), callMsg("outpost__list_services"))
	if refused.Error == nil || refused.Error.Message != "unknown tool: outpost__list_services" {
		t.Errorf("alice calling list_services: %+v", refused)
	}
	_, missing, _ := h.rpc(bearer(h.pat("root")), callMsg("outpost__nosuch"))
	if missing.Error == nil || missing.Error.Message != "unknown tool: outpost__nosuch" {
		t.Errorf("an own tool that isn't there: %+v", missing)
	}
}

// A token scoped to some apps is taken, and list_services keeps to them.
func TestMCPOwnTools_ScopedTokenSeesItsApps(t *testing.T) {
	h := ownToolsHarness(t)
	_, call, _ := h.rpc(bearer(h.pat("root", "sous")), callMsg("outpost__list_services"))
	var res struct {
		StructuredContent struct {
			Services []struct {
				Name string `json:"name"`
			} `json:"services"`
		} `json:"structuredContent"`
	}
	if call.Error != nil || json.Unmarshal(call.Result, &res) != nil {
		t.Fatalf("list_services: %+v %s", call.Error, call.Result)
	}
	if s := res.StructuredContent.Services; len(s) != 1 || s[0].Name != "sous" {
		t.Errorf("a token for sous lists %+v", s)
	}
}

func TestMCPOwnTools_NotForInternetTokens(t *testing.T) {
	h := ownToolsHarness(t)
	secret, _, err := h.store.CreateInternetAccessToken("root", "claude", "sous", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, resp, _ := h.rpc(bearer(secret), listMsg)
	if got := strings.Join(listNames(t, resp), ","); strings.Contains(got, "outpost__") {
		t.Errorf("an internet token is offered %s", got)
	}
}

// With /mcp on, the Connect page offers one address for every app picked,
// and sets up on its own any it leaves out.
func TestConnect_OneAddress(t *testing.T) {
	h, _, jo := connectHarness(t, &fakeMCP{tools: twoTools})
	h.g.cfg.MCP.Enabled = true
	h.g.newMCPGateway()
	if page := body(t, h.get(jo, portal+"/connect")); !strings.Contains(page, `name="shape" value="one" checked`) || !strings.Contains(page, portal+"/mcp</code>") {
		t.Fatalf("the page doesn't offer one address:\n%s", page)
	}
	resp := h.post(jo, portal+"/connect", portal, url.Values{
		"action": {"make"}, "client": {"code"}, "app": {"sous"}, "shape": {"one"}, "expires": {"90d"}, "current": {pw},
	})
	page := html.UnescapeString(body(t, resp))
	code := cutBetween(t, page, `<code id="setup-code">`, `</code>`)
	if !strings.Contains(code, "claude mcp add --transport http --scope user outpost "+portal+"/mcp ") || strings.Contains(code, "/mcp/sous") {
		t.Errorf("setup = %q", code)
	}
	if list, err := h.store.ListAccessTokens("jo"); err != nil || len(list) != 1 || strings.Join(list[0].Apps, ",") != "sous" {
		t.Errorf("the token isn't scoped to sous: %+v, %v", list, err)
	}
}

func TestSetupEntries_LeavesOutWhatMCPDoesnt(t *testing.T) {
	v := &connectView{MergedURL: portal + "/mcp", Shape: shapeOne}
	c := &connectedView{Checks: []connectApp{
		{Name: "sous", Title: "Sous", URL: portal + "/mcp/sous"},
		{Name: "span", Title: "Span", URL: portal + "/mcp/span", NotMerged: "include = false in its [mcp_gateway]"},
	}}
	got := c.setupEntries(v)
	if len(got) != 2 || got[0].Name != "outpost" || got[0].URL != portal+"/mcp" || got[1].Name != "span" {
		t.Errorf("entries = %+v", got)
	}
	if c.Merged != portal+"/mcp" || strings.Join(c.Separate, ",") != "Span" {
		t.Errorf("merged %q, separate %v", c.Merged, c.Separate)
	}
	v.Shape = shapeEach
	if got := (&connectedView{Checks: c.Checks}).setupEntries(v); len(got) != 2 || got[0].Name != "sous" {
		t.Errorf("one per app: %+v", got)
	}
}
