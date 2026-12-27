package tui

import (
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/gateway"
)

// With /mcp on, the gateway view says where it is and which apps are in it.
func TestRoutesPane_SaysWhatIsInMCP(t *testing.T) {
	st := &gateway.Status{
		PublicURL: "https://outpost.example", Listen: "127.0.0.1:8443", Domain: "outpost.example",
		MCP: &gateway.MCPGatewayStatus{URL: "https://outpost.example/mcp"},
		Routes: []gateway.RouteStatus{
			{Name: "sous", URL: "https://sous.outpost.example", Status: "running", MCP: &gateway.RouteMCP{Path: "/mcp", Merged: true}},
			{Name: "span", URL: "https://span.outpost.example", Status: "running", MCP: &gateway.RouteMCP{Path: "/mcp", Note: "include = false in its [mcp_gateway]"}},
			{Name: "wiki", URL: "https://wiki.outpost.example", Status: "running"},
		},
	}
	m := Model{gateway: st, width: 160}
	routes := m.routesPane()
	for _, want := range []string{"IN /MCP", "yes", "no: include = false", "-"} {
		if !strings.Contains(routes, want) {
			t.Errorf("routes pane lacks %q:\n%s", want, routes)
		}
	}
	if pane := m.gatewayPane(); !strings.Contains(pane, "https://outpost.example/mcp") {
		t.Errorf("gateway pane doesn't say where /mcp is:\n%s", pane)
	}

	// Off, the column isn't there at all.
	st.MCP = nil
	if routes := m.routesPane(); strings.Contains(routes, "IN /MCP") {
		t.Errorf("with /mcp off:\n%s", routes)
	}
}
