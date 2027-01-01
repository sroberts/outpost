package main

import (
	"testing"

	"github.com/sroberts/outpost/internal/gateway"
)

func TestMCPLine(t *testing.T) {
	on := &gateway.MCPGatewayStatus{URL: "https://p/mcp"}
	route := func(m *gateway.RouteMCP) *gateway.Status {
		return &gateway.Status{MCP: on, Routes: []gateway.RouteStatus{{Name: "sous", MCP: m}}}
	}
	for _, tc := range []struct {
		st   *gateway.Status
		want string
	}{
		{nil, ""},
		{route(nil), ""},
		{route(&gateway.RouteMCP{}), "no mcp_path, so MCP clients can't reach it through the portal"},
		{route(&gateway.RouteMCP{URL: "https://p/mcp/sous", Merged: true}), "https://p/mcp/sous; in https://p/mcp"},
		{route(&gateway.RouteMCP{URL: "https://p/mcp/sous", Merged: true, Note: "read-only tools only"}), "https://p/mcp/sous; in https://p/mcp (read-only tools only)"},
		{route(&gateway.RouteMCP{URL: "https://p/mcp/sous", Note: "include = false in its [mcp_gateway]"}), "https://p/mcp/sous; not in https://p/mcp: include = false in its [mcp_gateway]"},
		{&gateway.Status{Routes: []gateway.RouteStatus{{Name: "sous", MCP: &gateway.RouteMCP{URL: "https://p/mcp/sous", Note: "/mcp is off"}}}}, "https://p/mcp/sous"},
	} {
		if got := mcpLine("sous", tc.st); got != tc.want {
			t.Errorf("mcpLine = %q; want %q", got, tc.want)
		}
	}
}
