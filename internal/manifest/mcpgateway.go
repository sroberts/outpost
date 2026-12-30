package manifest

import (
	"fmt"
	"path"
)

// MCPGateway is the [mcp_gateway] table: what of the app the gateway's
// merged MCP endpoint, https://<portal>/mcp, offers. It is curation, not a
// boundary: /mcp/<name> still offers every tool the app has, and who can
// reach the app at all is decided by allow and the token's scope. Nothing in
// it changes what runs, so editing it restarts nothing. See
// docs/design/mcp-gateway.md.
type MCPGateway struct {
	// Include puts the app in /mcp. Unset is true: the token that reaches
	// /mcp already reaches the app at /mcp/<name>.
	Include *bool `toml:"include" json:"include,omitempty"`
	// Tools are globs (path.Match) for the tools offered, by the app's own
	// names for them. Empty is every tool.
	Tools []string `toml:"tools" json:"tools,omitempty"`
	// HideTools are globs for tools left out, applied after Tools.
	HideTools []string `toml:"hide_tools" json:"hide_tools,omitempty"`
	// ReadOnly offers only the tools the app marks readOnlyHint. That is the
	// app's own claim; here the apps are the operator's, which is why it is
	// worth anything at all.
	ReadOnly bool `toml:"read_only" json:"read_only,omitempty"`
}

// Included is whether the app is in /mcp at all.
func (m MCPGateway) Included() bool { return m.Include == nil || *m.Include }

// IsSet is whether the manifest says anything in [mcp_gateway].
func (m MCPGateway) IsSet() bool {
	return m.Include != nil || len(m.Tools) > 0 || len(m.HideTools) > 0 || m.ReadOnly
}

// OffersName is whether the name filters let tool through. It says nothing
// about ReadOnly, which needs the tool's definition.
func (m MCPGateway) OffersName(tool string) bool {
	if len(m.Tools) > 0 && !matchAny(m.Tools, tool) {
		return false
	}
	return !matchAny(m.HideTools, tool)
}

// Offers is whether /mcp lists and calls tool, which the app does or doesn't
// mark readOnlyHint.
func (m MCPGateway) Offers(tool string, readOnly bool) bool {
	return m.Included() && m.OffersName(tool) && (readOnly || !m.ReadOnly)
}

// matchAny reports whether name matches one of globs. A glob that doesn't
// parse matches nothing; validation refuses one before it gets here.
func matchAny(globs []string, name string) bool {
	for _, g := range globs {
		if ok, err := path.Match(g, name); err == nil && ok {
			return true
		}
	}
	return false
}

func (s *Service) validateMCPGateway() []error {
	var errs []error
	for _, list := range []struct {
		key   string
		globs []string
	}{{"mcp_gateway.tools", s.MCPGateway.Tools}, {"mcp_gateway.hide_tools", s.MCPGateway.HideTools}} {
		for _, g := range list.globs {
			if g == "" {
				errs = append(errs, fmt.Errorf("%s has an empty pattern, which matches no tool", list.key))
				continue
			}
			if _, err := path.Match(g, ""); err != nil {
				errs = append(errs, fmt.Errorf("%s pattern %q isn't a valid glob: %v", list.key, g, err))
			}
		}
	}
	return errs
}

// mcpGatewayWarning is the warning for [mcp_gateway] on a service with no
// mcp_path: the gateway has nowhere to ask for its tools, so the table does
// nothing.
func mcpGatewayWarning(s *Service) error {
	if !s.MCPGateway.IsSet() || s.MCPPath != "" {
		return nil
	}
	return fmt.Errorf("%s: [mcp_gateway] is set but there is no mcp_path, so the gateway has no tools of it to offer at /mcp; add mcp_path = \"/mcp\", or wherever it serves MCP", s.Name)
}
