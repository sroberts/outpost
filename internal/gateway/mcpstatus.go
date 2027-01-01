package gateway

import (
	"strings"
)

// What the merged MCP endpoint, /mcp, does with each app, for everything
// that reports on the gateway: `outpost gateway status`, the TUI, the
// Connect page and the own MCP server's list_services. The gateway is the
// one place that knows, since only it reads [gateway.mcp] and the apps'
// lists of tools.

// MCPGatewayStatus is the merged endpoint, when it's on.
type MCPGatewayStatus struct {
	// URL is where clients reach it.
	URL string `json:"url"`
	// Search is whether it offers the tools by search, through four tools
	// of its own, and doesn't list them.
	Search bool `json:"search,omitempty"`
}

// RouteMCP is an app's MCP endpoints and its place in /mcp. Nil in a
// RouteStatus for an app whose manifest says nothing about MCP.
type RouteMCP struct {
	// Path is the manifest's mcp_path; "" when it says mcp = true but not
	// where.
	Path string `json:"path,omitempty"`
	// URL is the app's own endpoint on the portal, /mcp/<name>.
	URL string `json:"url,omitempty"`
	// Merged is whether /mcp offers its tools. Always false with /mcp off.
	Merged bool `json:"merged"`
	// Note says why it isn't merged, or how [mcp_gateway] narrows it.
	Note string `json:"note,omitempty"`
	// Dropped are its tools left out of /mcp so far because their merged
	// names would break the spec's rules; they still work at URL.
	Dropped []string `json:"dropped,omitempty"`
}

// InMCP is m's place in /mcp in a few words, for a table: "yes", "yes:
// <how it's narrowed>" or "no: <why>". "-" for an app with no MCP.
func (m *RouteMCP) InMCP() string {
	switch {
	case m == nil:
		return "-"
	case !m.Merged:
		return "no: " + m.Note
	case m.Note != "":
		return "yes: " + m.Note
	}
	return "yes"
}

// mcpStatus is the endpoint's status, or nil with it off.
func (g *Gateway) mcpStatus() *MCPGatewayStatus {
	if g.mcp == nil {
		return nil
	}
	return &MCPGatewayStatus{URL: g.portalOrigin + mcpGatewayPath, Search: g.cfg.MCP.Search()}
}

// routeMCP is rt's MCP endpoints and its place in /mcp.
func (g *Gateway) routeMCP(rt route) *RouteMCP {
	if rt.MCPPath == "" && !rt.MCP {
		return nil
	}
	m := &RouteMCP{Path: rt.MCPPath}
	if rt.MCPPath != "" {
		m.URL = g.portalOrigin + mcpPrefix + rt.Name
	}
	m.Merged, m.Note = g.mcpMerged(rt)
	if g.mcpLists != nil {
		m.Dropped = g.mcpLists.droppedTools(rt.Name)
	}
	return m
}

// mcpMerged is whether /mcp offers rt's tools to whoever can reach it, and
// a note saying why not or how they're narrowed. Who can reach it is the
// token's and allow's to say, per request.
func (g *Gateway) mcpMerged(rt route) (bool, string) {
	switch {
	case g.mcp == nil:
		return false, "/mcp is off"
	case rt.MCPPath == "":
		return false, "no mcp_path in its manifest"
	case rt.Name == mcpOwnPrefix:
		return false, "its name is kept for Outpost's own tools"
	case !rt.MCPGateway.Included():
		return false, "include = false in its [mcp_gateway]"
	}
	f := rt.MCPGateway
	var parts []string
	if len(f.Tools) > 0 {
		parts = append(parts, "only "+strings.Join(f.Tools, ", "))
	}
	if len(f.HideTools) > 0 {
		parts = append(parts, "hiding "+strings.Join(f.HideTools, ", "))
	}
	if f.ReadOnly {
		parts = append(parts, "read-only tools only")
	}
	return true, strings.Join(parts, "; ")
}
