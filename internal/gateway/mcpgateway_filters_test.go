package gateway

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/manifest"
	"github.com/sroberts/outpost/internal/mcpagg"
)

// setMCPGateway gives service the manifest's [mcp_gateway] m, as the
// supervisor would report it.
func (h *mcpGatewayHarness) setMCPGateway(service string, m manifest.MCPGateway) {
	h.t.Helper()
	svcs := h.g.services.(*fakeServices)
	svcs.mu.Lock()
	for i := range svcs.list {
		if svcs.list[i].Name == service {
			svcs.list[i].MCPGateway = &m
		}
	}
	svcs.mu.Unlock()
	h.g.refreshRoutes(context.Background())
}

func (a *mcpApp) callCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.calls)
}

// refusedAsUnknown checks a call got the one answer every refused or missing
// tool gets, and that the app never heard of it.
func refusedAsUnknown(t *testing.T, h *mcpGatewayHarness, tok, name string) {
	t.Helper()
	before := h.sous.callCount()
	_, resp, _ := h.rpc(bearer(tok), callMsg(name))
	if resp.Error == nil || resp.Error.Code != mcpagg.CodeInvalidParams || resp.Error.Message != "unknown tool: "+name {
		t.Errorf("%s: got %+v; want unknown tool", name, resp)
	}
	if n := h.sous.callCount() - before; n != 0 {
		t.Errorf("%s: sous was called %d times", name, n)
	}
}

func TestMCPGatewayFilters_IncludeFalseLeavesTheAppOut(t *testing.T) {
	h := newMCPGatewayHarness(t)
	off := false
	h.setMCPGateway("sous", manifest.MCPGateway{Include: &off})
	tok := h.pat("alice")

	_, resp, _ := h.rpc(bearer(tok), listMsg)
	if got := strings.Join(listNames(t, resp), ","); got != "span__get_day" {
		t.Errorf("listed %s; want span's tools only", got)
	}
	refusedAsUnknown(t, h, tok, "sous__search_recipes")
	if h.sous.reached() != 0 {
		t.Errorf("sous was asked %d times while left out", h.sous.reached())
	}

	// /mcp/<name> is untouched by it.
	req, err := http.NewRequest(http.MethodPost, portal+"/mcp/sous", strings.NewReader(listMsg))
	if err != nil {
		t.Fatal(err)
	}
	req.Header = bearer(tok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	direct, err := h.client(false).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer direct.Body.Close()
	b, _ := io.ReadAll(direct.Body)
	if direct.StatusCode != 200 || !strings.Contains(string(b), "delete_recipe") {
		t.Errorf("/mcp/sous with include = false: %d %s", direct.StatusCode, b)
	}
}

func TestMCPGatewayFilters_ToolsAndHideTools(t *testing.T) {
	h := newMCPGatewayHarness(t)
	h.setMCPGateway("sous", manifest.MCPGateway{Tools: []string{"*_recipe*"}, HideTools: []string{"delete_*"}})
	tok := h.pat("alice")

	_, resp, _ := h.rpc(bearer(tok), listMsg)
	if got := strings.Join(listNames(t, resp), ","); got != "sous__search_recipes,span__get_day" {
		t.Errorf("listed %s", got)
	}
	refusedAsUnknown(t, h, tok, "sous__delete_recipe")
	// Not in tools at all is the same.
	refusedAsUnknown(t, h, tok, "sous__plan_meal")

	_, ok, _ := h.rpc(bearer(tok), callMsg("sous__search_recipes"))
	if ok.Error != nil || !strings.Contains(string(ok.Result), "search_recipes as alice") {
		t.Errorf("an offered tool: %+v", ok)
	}
}

func TestMCPGatewayFilters_ReadOnly(t *testing.T) {
	h := newMCPGatewayHarness(t)
	h.setMCPGateway("sous", manifest.MCPGateway{ReadOnly: true})
	tok := h.pat("alice")

	_, resp, _ := h.rpc(bearer(tok), listMsg)
	if got := strings.Join(listNames(t, resp), ","); got != "sous__search_recipes,span__get_day" {
		t.Errorf("listed %s; want only sous's read-only tool", got)
	}
	refusedAsUnknown(t, h, tok, "sous__delete_recipe")
	// A tool the app doesn't list may be anything, so it isn't read-only.
	refusedAsUnknown(t, h, tok, "sous__unlisted")

	// A call with nothing cached asks for the list first.
	h.g.mcpLists.forget("sous")
	_, ok, _ := h.rpc(bearer(tok), callMsg("sous__search_recipes"))
	if ok.Error != nil || !strings.Contains(string(ok.Result), "search_recipes as alice") {
		t.Errorf("a read-only tool with nothing cached: %+v", ok)
	}
}

// The filters are read on every request, so an edited manifest takes effect
// at the next one, without waiting out a cached list.
func TestMCPGatewayFilters_TakeEffectAtOnce(t *testing.T) {
	h := newMCPGatewayHarness(t)
	tok := h.pat("alice")
	_, resp, _ := h.rpc(bearer(tok), listMsg)
	if got := strings.Join(listNames(t, resp), ","); !strings.Contains(got, "sous__delete_recipe") {
		t.Fatalf("listed %s before the filter", got)
	}
	h.setMCPGateway("sous", manifest.MCPGateway{HideTools: []string{"delete_*"}})
	_, resp, _ = h.rpc(bearer(tok), listMsg)
	if got := strings.Join(listNames(t, resp), ","); strings.Contains(got, "sous__delete_recipe") {
		t.Errorf("listed %s after hiding delete_*", got)
	}
}
