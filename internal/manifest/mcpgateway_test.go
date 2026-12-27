package manifest

import (
	"strings"
	"testing"
)

func TestMCPGateway_Parse(t *testing.T) {
	svc := loadGrants(t, grantsBase+`
mcp_path = "/mcp"

[mcp_gateway]
include    = false
tools      = ["search_*", "get_*"]
hide_tools = ["get_secret"]
read_only  = true
`)
	if k := svc.UnknownKeys(); len(k) != 0 {
		t.Errorf("unknown keys %v", k)
	}
	m := svc.MCPGateway
	if m.Include == nil || *m.Include || m.Included() {
		t.Errorf("include = false read as %v", m.Include)
	}
	if strings.Join(m.Tools, ",") != "search_*,get_*" || strings.Join(m.HideTools, ",") != "get_secret" || !m.ReadOnly {
		t.Errorf("parsed %+v", m)
	}
	if errs := svc.validateWith(Options{}); len(errs) != 0 {
		t.Errorf("valid [mcp_gateway] refused: %v", errs)
	}
}

// With no table at all, everything is offered.
func TestMCPGateway_DefaultOffersEverything(t *testing.T) {
	svc := loadGrants(t, grantsBase)
	m := svc.MCPGateway
	if m.IsSet() || !m.Included() || !m.Offers("delete_everything", false) {
		t.Errorf("default %+v doesn't offer every tool", m)
	}
}

func TestMCPGateway_Offers(t *testing.T) {
	m := MCPGateway{Tools: []string{"*_recipe*", "plan_meal"}, HideTools: []string{"delete_*"}}
	for tool, want := range map[string]bool{
		"search_recipes": true,
		"plan_meal":      true,
		"delete_recipe":  false, // hidden after tools
		"get_kitchen":    false, // not in tools
	} {
		if got := m.Offers(tool, false); got != want {
			t.Errorf("Offers(%q) = %v; want %v", tool, got, want)
		}
	}

	ro := MCPGateway{ReadOnly: true}
	if !ro.Offers("search", true) || ro.Offers("delete", false) {
		t.Error("read_only doesn't go by readOnlyHint")
	}
	if !ro.OffersName("delete") {
		t.Error("OffersName judges read_only, which needs the definition")
	}

	off := false
	if (MCPGateway{Include: &off}).Offers("search", true) {
		t.Error("include = false offers a tool")
	}
}

func TestMCPGateway_BadPatternsAreErrors(t *testing.T) {
	svc := loadGrants(t, grantsBase+`
mcp_path = "/mcp"

[mcp_gateway]
tools      = ["[search"]
hide_tools = [""]
`)
	errs := svc.validateWith(Options{})
	var all []string
	for _, e := range errs {
		all = append(all, e.Error())
	}
	joined := strings.Join(all, "\n")
	for _, want := range []string{`mcp_gateway.tools pattern "[search"`, "mcp_gateway.hide_tools has an empty pattern"} {
		if !strings.Contains(joined, want) {
			t.Errorf("errors %q don't say %q", joined, want)
		}
	}
}

// [mcp_gateway] without mcp_path does nothing, which is worth a word but
// doesn't stop the service.
func TestWarnings_MCPGatewayWithoutPath(t *testing.T) {
	off := false
	services := []*Service{
		{Name: "notes", MCPGateway: MCPGateway{Include: &off}},
		{Name: "sous", MCPPath: "/mcp", MCPGateway: MCPGateway{ReadOnly: true}},
		{Name: "wiki"},
	}
	warns := Warnings(services, Options{Gateway: true})
	if len(warns) != 1 || !strings.Contains(warns[0].Error(), "notes: [mcp_gateway]") || !strings.Contains(warns[0].Error(), "mcp_path") {
		t.Errorf("warnings %v; want one for notes", warns)
	}
	if warns := Warnings(services, Options{}); len(warns) != 0 {
		t.Errorf("gateway off: %v", warns)
	}
}
