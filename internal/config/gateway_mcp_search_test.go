package config

import "testing"

func TestGatewayMCP_Search(t *testing.T) {
	g := Gateway{Enabled: true, PublicURL: "https://outpost.example", MCP: GatewayMCP{Enabled: true, Tools: MCPToolsSearch}}
	if err := (Config{Gateway: g}).Validate(); err != nil {
		t.Errorf("tools = search: %v", err)
	}
	if !g.MCP.Search() {
		t.Error("Search() is false")
	}
	for _, tools := range []string{"", MCPToolsDirect} {
		if (GatewayMCP{Tools: tools}).Search() {
			t.Errorf("tools = %q is search", tools)
		}
	}
}
