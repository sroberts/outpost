package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGatewayMCP_Validate(t *testing.T) {
	on := Gateway{Enabled: true, PublicURL: "https://outpost.example"}
	for _, tc := range []struct {
		name string
		g    Gateway
		ok   bool
	}{
		{"off", on, true},
		{"on", func() Gateway { g := on; g.MCP.Enabled = true; return g }(), true},
		{"direct", func() Gateway { g := on; g.MCP = GatewayMCP{Enabled: true, Tools: "direct"}; return g }(), true},
		{"unknown tools", func() Gateway { g := on; g.MCP = GatewayMCP{Enabled: true, Tools: "everything"}; return g }(), false},
		{"without the gateway", Gateway{MCP: GatewayMCP{Enabled: true}}, false},
	} {
		err := (Config{Gateway: tc.g}).Validate()
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v", tc.name, err)
		}
	}
}

func TestGatewayMCP_RendersOnlyWhenSet(t *testing.T) {
	c := Config{Gateway: Gateway{Enabled: true, PublicURL: "https://outpost.example"}}
	if strings.Contains(c.Render(), "[gateway.mcp]") {
		t.Error("an unset [gateway.mcp] was written")
	}
	c.Gateway.MCP = GatewayMCP{Enabled: true, Tools: MCPToolsDirect}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(c.Render()), 0o600); err != nil {
		t.Fatal(err)
	}
	back, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if back.Gateway.MCP != c.Gateway.MCP {
		t.Errorf("read back %+v; want %+v", back.Gateway.MCP, c.Gateway.MCP)
	}
}
