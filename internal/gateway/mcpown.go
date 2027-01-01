package gateway

import (
	"context"
	"encoding/json"

	"github.com/sroberts/outpost/internal/mcpagg"
)

// Outpost's own tools at /mcp: the log and bus tools of /.outpost/mcp,
// named outpost__<tool>, for the callers that server would take. The
// outpost__ prefix can't be an app's, since the manifest refuses a service
// named outpost.

// mcpOwnAccess is who as the own MCP server would take them, and whether it
// would: an admin, with a token not made for the internet, on an Outpost
// with logs or a bus to offer. A token scoped to some apps is taken and
// limits the tools to them, as at /.outpost/mcp. A task isn't given them.
func (g *Gateway) mcpOwnAccess(who mcpCaller) (logsAccess, bool) {
	if (g.logs == nil && g.bus == nil) || !who.user.Admin || who.token.Internet || who.task != "" {
		return logsAccess{}, false
	}
	a := logsAccess{
		user: who.user,
		// The token has been looked up and its use recorded already, and
		// no own tool turns a caller away as a bad token would.
		reject: func(string) {},
	}
	if len(who.token.Apps) > 0 {
		a.scope = who.token.Apps
	}
	return a, true
}

// mcpOwnTools are the own tools who may list, under their merged names.
func (g *Gateway) mcpOwnTools(who mcpCaller) []json.RawMessage {
	if _, ok := g.mcpOwnAccess(who); !ok {
		return nil
	}
	var tools []map[string]any
	for _, t := range ownMCPTools() {
		// Without logs the server is up for the bus alone.
		if name, _ := t["name"].(string); g.logs == nil && name != "list_services" {
			continue
		}
		tools = append(tools, t)
	}
	if g.bus != nil {
		tools = append(tools, ownMCPBusTools()...)
	}
	out := make([]json.RawMessage, 0, len(tools))
	for _, t := range tools {
		name, _ := t["name"].(string)
		merged := make(map[string]any, len(t))
		for k, v := range t {
			merged[k] = v
		}
		merged["name"] = mcpagg.Join(mcpOwnPrefix, name)
		b, err := json.Marshal(merged)
		if err != nil {
			continue
		}
		out = append(out, b)
	}
	return out
}

// mcpOwnCall calls one own tool by its bare name, with the client's params
// otherwise as they came. A caller the own server wouldn't take gets the
// same unknown tool as anyone asking for a tool that isn't there.
func (g *Gateway) mcpOwnCall(ctx context.Context, who mcpCaller, merged, tool string, fields map[string]json.RawMessage) (any, *mcpagg.Error) {
	a, ok := g.mcpOwnAccess(who)
	if !ok {
		return nil, unknownTool(merged)
	}
	fields["name"], _ = json.Marshal(tool) // a string always encodes
	params, err := json.Marshal(fields)
	if err != nil {
		return nil, mcpagg.NewError(mcpagg.CodeInvalidParams, "invalid params")
	}
	res, rerr := g.ownMCPCall(ctx, a, rpcRequest{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: "tools/call", Params: params})
	if rerr != nil {
		if rerr.Code == rpcInvalidParams && rerr.Message == "unknown tool: "+tool {
			return nil, unknownTool(merged)
		}
		return nil, mcpagg.NewError(rerr.Code, "%s", rerr.Message)
	}
	return res, nil
}
