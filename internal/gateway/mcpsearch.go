package gateway

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/sroberts/outpost/internal/mcpagg"
)

// Search mode, [gateway.mcp] tools = "search": /mcp lists four tools in
// place of every app's, so a model with hundreds to choose from spends its
// context on the ones it needs. They find, describe and call the same tools
// the direct list would hold, through the same checks: a tool the token
// can't reach, or the manifest hides, is one find_tools never finds and the
// others say isn't there. call_tool, like a direct call, leaves an app the
// token reaches to judge its own tools.
// None of the four names has a "__", so none can be an app's.
const (
	mcpFindTools    = "find_tools"
	mcpDescribeTool = "describe_tool"
	mcpCallReadTool = "call_read_tool"
	mcpCallTool     = "call_tool"
	// mcpFindLimit is the most tools find_tools gives back.
	mcpFindLimit = 20
	// mcpFindLine bounds the first line of a description find_tools gives.
	mcpFindLine = 200
)

// mcpSearchTools are the four tools search mode lists.
func mcpSearchTools() []map[string]any {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	toolName := str("The tool's name as find_tools gave it, <app>__<tool>.")
	args := map[string]any{"type": "object", "description": "The tool's arguments, as its input schema asks for."}
	return []map[string]any{
		{
			"name":  mcpFindTools,
			"title": "Find tools",
			"description": "Finds tools from the apps on this Outpost by the words in their names, titles and descriptions. " +
				"Gives up to 20, best match first, each with its name, title and the first line of its description. " +
				"Read a tool's full definition with describe_tool, then call it with call_read_tool or call_tool.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"query": str("Words for what you want to do, or an app's name.")},
				"required":   []string{"query"},
			},
			"annotations": map[string]any{"readOnlyHint": true, "openWorldHint": false},
		},
		{
			"name":        mcpDescribeTool,
			"title":       "Describe a tool",
			"description": "Gives a tool's full definition, with the input schema its arguments must follow.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"name": toolName},
				"required":   []string{"name"},
			},
			"annotations": map[string]any{"readOnlyHint": true, "openWorldHint": false},
		},
		{
			"name":  mcpCallReadTool,
			"title": "Call a read-only tool",
			"description": "Calls a tool that its app marks read-only, and refuses any other. " +
				"Use call_tool for a tool that changes something.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"name": toolName, "arguments": args},
				"required":   []string{"name"},
			},
			"annotations": map[string]any{"readOnlyHint": true},
		},
		{
			"name":        mcpCallTool,
			"title":       "Call a tool",
			"description": "Calls any tool find_tools can find, including ones that change things.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"name": toolName, "arguments": args},
				"required":   []string{"name"},
			},
			"annotations": map[string]any{"readOnlyHint": false},
		},
	}
}

// mcpSearchCall answers a call to one of the four.
func (g *Gateway) mcpSearchCall(ctx context.Context, r *http.Request, who mcpCaller, era mcpagg.Era, name string, fields map[string]json.RawMessage) (any, *mcpagg.Error) {
	var args map[string]json.RawMessage
	if raw, ok := fields["arguments"]; ok && string(raw) != "null" {
		if json.Unmarshal(raw, &args) != nil {
			return nil, mcpagg.NewError(mcpagg.CodeInvalidParams, "%s: arguments must be an object", name)
		}
	}
	str := func(key string) string {
		var s string
		_ = json.Unmarshal(args[key], &s) // anything but a string reads as none
		return strings.TrimSpace(s)
	}
	switch name {
	case mcpFindTools:
		return g.mcpFind(ctx, who, str("query")), nil
	case mcpDescribeTool:
		target := str("name")
		def, miss := g.mcpFindDef(ctx, who, target)
		if miss != "" {
			return mcpToolError("%s", miss), nil
		}
		return mcpToolResult(def), nil
	case mcpCallReadTool, mcpCallTool:
		target := str("name")
		if name == mcpCallReadTool {
			def, miss := g.mcpFindDef(ctx, who, target)
			if miss != "" {
				return mcpToolError("%s", miss), nil
			}
			var d mcpToolInfo
			if json.Unmarshal(def, &d) != nil || !d.Annotations.ReadOnlyHint {
				return mcpToolError("%s isn't marked read-only by its app, so call_read_tool won't call it. Use call_tool.", target), nil
			}
		}
		if target == "" {
			return mcpToolError("%s needs the name of a tool, as find_tools gives it.", name), nil
		}
		inner := map[string]json.RawMessage{}
		inner["name"], _ = json.Marshal(target) // a string always encodes
		if raw, ok := args["arguments"]; ok {
			inner["arguments"] = raw
		} else {
			inner["arguments"] = json.RawMessage(`{}`)
		}
		if raw, ok := fields["_meta"]; ok {
			// Such as a progress token, which is the call's, not the wrapper's.
			inner["_meta"] = raw
		}
		// The access log names the tool that was really called.
		noteMCP(r, "tools/call", target)
		res, rerr := g.mcpDirectCall(ctx, r, who, era, target, inner)
		if rerr != nil {
			// The model asked by an argument, so it hears as a tool would
			// tell it, not as a failed call to call_tool.
			if rerr.Message == unknownTool(target).Message {
				return mcpToolError("%s", mcpNoSuchTool(target)), nil
			}
			return mcpToolError("%s: %s", target, rerr.Message), nil
		}
		return res, nil
	}
	return nil, unknownTool(name)
}

// mcpNoSuchTool is the one thing said of a tool that isn't there, whichever
// check found that, as unknownTool is in direct mode.
func mcpNoSuchTool(name string) string {
	if name == "" {
		return "Give the name of a tool, as find_tools gives it."
	}
	return "There's no tool named " + name + ". find_tools finds the ones there are."
}

// mcpToolResult is a successful tool result carrying v as JSON, as text for
// any client and as structured content for one that reads it.
func mcpToolResult(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return mcpToolError("internal error")
	}
	return map[string]any{
		"content":           []any{map[string]any{"type": "text", "text": string(b)}},
		"structuredContent": json.RawMessage(b),
	}
}

// mcpFindDef is the merged definition of the tool named merged, as the
// direct list would hold it, or what to tell the model in place of one.
func (g *Gateway) mcpFindDef(ctx context.Context, who mcpCaller, merged string) (json.RawMessage, string) {
	service, tool, ok := mcpagg.Split(merged)
	if !ok {
		return nil, mcpNoSuchTool(merged)
	}
	if service == mcpOwnPrefix {
		for _, def := range g.mcpOwnTools(who) {
			var d mcpToolInfo
			if json.Unmarshal(def, &d) == nil && d.Name == merged {
				return def, ""
			}
		}
		return nil, mcpNoSuchTool(merged)
	}
	rt, found := g.routes.get(service)
	if !found || !g.mcpReaches(who, rt) || !rt.MCPGateway.OffersName(tool) {
		return nil, mcpNoSuchTool(merged)
	}
	if rt.Status != "running" {
		return nil, rt.Name + " isn't running just now, so its tools can't be used."
	}
	tools, err := g.mcpAppTools(ctx, who, rt)
	if err != nil {
		if ctx.Err() == nil {
			g.lg("service", rt.Name, "err", err).Warnf("gateway: mcp: %s: listing tools: %v", rt.Name, err)
		}
		return nil, rt.Name + " isn't answering just now, so its tools can't be used."
	}
	def := findTool(tools, tool)
	if def == nil || !mcpOffered(rt, def) {
		return nil, mcpNoSuchTool(merged)
	}
	out, ok := g.mergedTool(rt.Name, def)
	if !ok {
		return nil, mcpNoSuchTool(merged)
	}
	return out, ""
}

// mcpFound is one of find_tools' answers.
type mcpFound struct {
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

// mcpFind is find_tools: every tool the direct list would hold, scored
// against query, best first.
func (g *Gateway) mcpFind(ctx context.Context, who mcpCaller, query string) any {
	words := mcpWords(query)
	tools, apps, missing := g.mcpGather(ctx, who)
	if len(words) == 0 {
		msg := "Give find_tools some words for what you want to do."
		if len(apps) > 0 {
			msg += " The apps here are " + strings.Join(apps, ", ") + "."
		}
		return mcpToolError("%s", msg)
	}
	type scored struct {
		found mcpFound
		score int
		i     int
	}
	var hits []scored
	for i, def := range tools {
		var d struct {
			Name        string `json:"name"`
			Title       string `json:"title"`
			Description string `json:"description"`
			Annotations struct {
				Title string `json:"title"`
			} `json:"annotations"`
		}
		if json.Unmarshal(def, &d) != nil {
			continue
		}
		title := cmp.Or(d.Title, d.Annotations.Title)
		s := mcpScore(words, d.Name, title, d.Description)
		if s == 0 {
			continue
		}
		hits = append(hits, scored{mcpFound{Name: d.Name, Title: title, Description: firstLine(d.Description)}, s, i})
	}
	slices.SortStableFunc(hits, func(a, b scored) int { return cmp.Compare(b.score, a.score) })
	out := struct {
		Tools []mcpFound `json:"tools"`
		// More is how many more matched than are given.
		More int `json:"more,omitempty"`
		// NotAnswering are apps whose tools couldn't be searched just now.
		NotAnswering []string `json:"notAnswering,omitempty"`
	}{Tools: []mcpFound{}, NotAnswering: missing}
	for i, h := range hits {
		if i == mcpFindLimit {
			out.More = len(hits) - mcpFindLimit
			break
		}
		out.Tools = append(out.Tools, h.found)
	}
	return mcpToolResult(out)
}

// mcpWords are s's words, lower-cased: runs of letters and digits, so
// sous__search_recipes is sous, search and recipes.
func mcpWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// mcpScore is how well a tool matches the query's words: a word in its name
// counts most, then its title, then its description. A tool matching none
// scores 0. Scored simply, with no model, since the gateway can't assume
// there's one.
func mcpScore(query []string, name, title, desc string) int {
	fields := []struct {
		words  []string
		weight int
	}{{mcpWords(name), 3}, {mcpWords(title), 2}, {mcpWords(desc), 1}}
	total := 0
	for _, q := range query {
		best := 0
		for _, f := range fields {
			for _, w := range f.words {
				s := 0
				switch {
				case w == q:
					s = 2 * f.weight
				case wordsAlike(w, q):
					s = f.weight
				}
				best = max(best, s)
			}
		}
		total += best
	}
	return total
}

// wordsAlike is whether one word starts with the other, long enough that it
// isn't chance: recipe and recipes, list and listing.
func wordsAlike(a, b string) bool {
	short, long := a, b
	if len(short) > len(long) {
		short, long = long, short
	}
	return utf8.RuneCountInString(short) >= 3 && strings.HasPrefix(long, short)
}

// firstLine is s's first line, bounded.
func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	line = strings.TrimSpace(line)
	if utf8.RuneCountInString(line) <= mcpFindLine {
		return line
	}
	r := []rune(line)
	return strings.TrimSpace(string(r[:mcpFindLine])) + "…"
}
