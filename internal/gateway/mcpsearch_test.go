package gateway

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/config"
	"github.com/sroberts/outpost/internal/manifest"
	"github.com/sroberts/outpost/internal/mcpagg"
)

func newMCPSearchHarness(t *testing.T) *mcpGatewayHarness {
	t.Helper()
	h := newMCPGatewayHarness(t)
	h.g.cfg.MCP.Tools = config.MCPToolsSearch
	return h
}

func searchCallMsg(tool string, args map[string]any) string {
	b, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args},
	})
	return string(b)
}

// toolOutcome is a tool result's text and whether it was a tool error; a
// protocol error fails the test.
func toolOutcome(t *testing.T, resp mcpagg.Response) (string, bool) {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("a protocol error: %+v", resp.Error)
	}
	var r struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(resp.Result, &r); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, c := range r.Content {
		b.WriteString(c.Text)
	}
	return b.String(), r.IsError
}

func (h *mcpGatewayHarness) find(tok, query string) []string {
	h.t.Helper()
	_, resp, _ := h.rpc(bearer(tok), searchCallMsg(mcpFindTools, map[string]any{"query": query}))
	text, isErr := toolOutcome(h.t, resp)
	if isErr {
		h.t.Fatalf("find_tools %q: %s", query, text)
	}
	var out struct {
		Tools []mcpFound `json:"tools"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		h.t.Fatalf("find_tools %q gave %s: %v", query, text, err)
	}
	var names []string
	for _, f := range out.Tools {
		names = append(names, f.Name)
	}
	return names
}

func TestMCPSearch_ListsFourToolsAndAsksNoApp(t *testing.T) {
	h := newMCPSearchHarness(t)
	_, resp, _ := h.rpc(bearer(h.pat("alice")), listMsg)
	if got := strings.Join(listNames(t, resp), ","); got != "find_tools,describe_tool,call_read_tool,call_tool" {
		t.Errorf("listed %s", got)
	}
	if n := h.sous.reached() + h.span.reached(); n != 0 {
		t.Errorf("listing the four asked the apps %d times", n)
	}
	// call_read_tool says it only reads, and call_tool doesn't.
	if !strings.Contains(string(resp.Result), `"name":"call_read_tool"`) {
		t.Fatalf("list %s", resp.Result)
	}
	var r struct {
		Tools []mcpToolInfo `json:"tools"`
	}
	_ = json.Unmarshal(resp.Result, &r)
	for _, tl := range r.Tools {
		want := tl.Name != mcpCallTool
		if tl.Annotations.ReadOnlyHint != want {
			t.Errorf("%s: readOnlyHint = %v", tl.Name, tl.Annotations.ReadOnlyHint)
		}
	}

	_, resp, _ = h.rpc(bearer(h.pat("alice")), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	if !strings.Contains(string(resp.Result), "find_tools") {
		t.Errorf("the instructions don't say how to find tools: %s", resp.Result)
	}
}

func TestMCPSearch_FindTools(t *testing.T) {
	h := newMCPSearchHarness(t)
	tok := h.pat("alice")
	if got := strings.Join(h.find(tok, "recipes"), ","); got != "sous__search_recipes,sous__delete_recipe" {
		t.Errorf("recipes: %s", got)
	}
	// A word matches the start of a longer one, and the best match is first.
	if got := h.find(tok, "delete recipe"); len(got) == 0 || got[0] != "sous__delete_recipe" {
		t.Errorf("delete recipe: %v", got)
	}
	if got := strings.Join(h.find(tok, "span"), ","); got != "span__get_day" {
		t.Errorf("an app's name: %s", got)
	}
	if got := h.find(tok, "nothing like this"); len(got) != 0 {
		t.Errorf("matched %v", got)
	}
	_, resp, _ := h.rpc(bearer(tok), searchCallMsg(mcpFindTools, map[string]any{"query": "  "}))
	if text, isErr := toolOutcome(t, resp); !isErr || !strings.Contains(text, "sous, span") {
		t.Errorf("no words: %q, error %v", text, isErr)
	}
}

func TestMCPSearch_FindsOnlyWhatTheTokenReaches(t *testing.T) {
	h := newMCPSearchHarness(t)
	h.setMCPGateway("span", manifest.MCPGateway{HideTools: []string{"get_*"}})
	tok := h.pat("alice", "sous")
	if got := h.find(tok, "day"); len(got) != 0 {
		t.Errorf("a token for sous found %v", got)
	}
	if got := h.find(h.pat("alice"), "day"); len(got) != 0 {
		t.Errorf("a hidden tool was found: %v", got)
	}
	for _, name := range []string{"span__get_day", "sous__nope", "wiki__x", "nope"} {
		for _, wrapper := range []string{mcpDescribeTool, mcpCallReadTool, mcpCallTool} {
			if wrapper == mcpCallTool && name == "sous__nope" {
				// As in direct mode, an app the token reaches is the judge
				// of its own tools.
				continue
			}
			_, resp, _ := h.rpc(bearer(tok), searchCallMsg(wrapper, map[string]any{"name": name}))
			if text, isErr := toolOutcome(t, resp); !isErr || text != mcpNoSuchTool(name) {
				t.Errorf("%s %s: %q, error %v", wrapper, name, text, isErr)
			}
		}
	}
	if n := h.span.callCount(); n != 0 {
		t.Errorf("span was called %d times", n)
	}
}

func TestMCPSearch_DescribeTool(t *testing.T) {
	h := newMCPSearchHarness(t)
	_, resp, _ := h.rpc(bearer(h.pat("alice")), searchCallMsg(mcpDescribeTool, map[string]any{"name": "sous__search_recipes"}))
	text, isErr := toolOutcome(t, resp)
	if isErr {
		t.Fatal(text)
	}
	var def map[string]any
	if err := json.Unmarshal([]byte(text), &def); err != nil {
		t.Fatal(err)
	}
	if def["name"] != "sous__search_recipes" || def["inputSchema"] == nil || def["description"] != "does search_recipes" {
		t.Errorf("definition %v", def)
	}
}

func TestMCPSearch_CallReadToolOnlyCallsReadOnlyTools(t *testing.T) {
	h := newMCPSearchHarness(t)
	tok := h.pat("alice")
	_, resp, _ := h.rpc(bearer(tok), searchCallMsg(mcpCallReadTool, map[string]any{"name": "sous__search_recipes", "arguments": map[string]any{"q": "soup"}}))
	if text, isErr := toolOutcome(t, resp); isErr || text != "search_recipes as alice" {
		t.Errorf("read tool: %q, error %v", text, isErr)
	}
	h.sous.mu.Lock()
	last := string(h.sous.calls[len(h.sous.calls)-1])
	h.sous.mu.Unlock()
	if !strings.Contains(last, `"name":"search_recipes"`) || !strings.Contains(last, `"q":"soup"`) {
		t.Errorf("sous was sent %s", last)
	}

	before := h.sous.callCount()
	_, resp, _ = h.rpc(bearer(tok), searchCallMsg(mcpCallReadTool, map[string]any{"name": "sous__delete_recipe"}))
	if text, isErr := toolOutcome(t, resp); !isErr || !strings.Contains(text, "call_tool") {
		t.Errorf("a tool that isn't read-only: %q, error %v", text, isErr)
	}
	if h.sous.callCount() != before {
		t.Error("call_read_tool called a tool that isn't read-only")
	}
}

func TestMCPSearch_CallTool(t *testing.T) {
	h := newMCPSearchHarness(t)
	tok := h.pat("alice")
	for _, name := range []string{"sous__delete_recipe", "span__get_day"} {
		_, resp, _ := h.rpc(bearer(tok), searchCallMsg(mcpCallTool, map[string]any{"name": name}))
		_, bare, _ := mcpagg.Split(name)
		if text, isErr := toolOutcome(t, resp); isErr || text != bare+" as alice" {
			t.Errorf("%s: %q, error %v", name, text, isErr)
		}
	}
	// The tools aren't called by their own names here, only through the
	// four, as only the four are listed.
	refusedAsUnknown(t, h, tok, "sous__search_recipes")
	// And the four are only here.
	h.g.cfg.MCP.Tools = config.MCPToolsDirect
	refusedAsUnknown(t, h, tok, mcpCallTool)
}

func TestMCPScore(t *testing.T) {
	q := mcpWords("Recipe search")
	name := mcpScore(q, "sous__search_recipes", "", "")
	desc := mcpScore(q, "sous__find", "", "search for a recipe")
	if name <= desc || desc == 0 {
		t.Errorf("a match in the name scores %d, in the description %d", name, desc)
	}
	if s := mcpScore(mcpWords("re"), "sous__recipes", "", ""); s != 0 {
		t.Errorf("two letters matched a longer word: %d", s)
	}
	if got := firstLine("  First line.\nSecond.  "); got != "First line." {
		t.Errorf("firstLine = %q", got)
	}
	if got := firstLine(strings.Repeat("é", mcpFindLine+5)); !strings.HasSuffix(got, "…") || len([]rune(got)) != mcpFindLine+1 {
		t.Errorf("a long line was cut to %d runes", len([]rune(got)))
	}
}

func TestMCPSearch_StatusSaysSo(t *testing.T) {
	h := newMCPGatewayHarness(t)
	if h.g.mcpStatus().Search {
		t.Error("direct mode reported as search")
	}
	h.g.cfg.MCP.Tools = config.MCPToolsSearch
	if !h.g.mcpStatus().Search {
		t.Error("search mode not reported")
	}
}
