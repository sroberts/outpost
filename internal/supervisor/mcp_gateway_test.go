package supervisor

import (
	"context"
	"testing"

	"github.com/sroberts/outpost/internal/manifest"
)

// The gateway reads [mcp_gateway] through the supervisor's API, and only
// when the manifest has one.
func TestStatus_CarriesMCPGateway(t *testing.T) {
	h := newHarness(t)
	h.writeManifest("alpha", "mcp_path = \"/mcp\"\n[mcp_gateway]\nhide_tools = [\"delete_*\"]\nread_only = true")
	h.writeManifest("beta", `mcp_path = "/mcp"`)
	h.apply()

	st, err := h.sup.Status(context.Background(), "alpha")
	if err != nil || st.MCPGateway == nil || !st.MCPGateway.ReadOnly || len(st.MCPGateway.HideTools) != 1 {
		t.Errorf("alpha: MCPGateway = %+v, %v", st.MCPGateway, err)
	}
	if st, err := h.sup.Status(context.Background(), "beta"); err != nil || st.MCPGateway != nil {
		t.Errorf("beta: MCPGateway = %+v, %v; want none", st.MCPGateway, err)
	}
}

// What /mcp offers is the gateway's business; the app runs the same either
// way, so editing it mustn't restart it.
func TestExecFingerprint_IgnoresMCPGateway(t *testing.T) {
	a := &manifest.Service{Name: "sous", Runtime: "process", Binary: "/bin/sous", Port: 9100}
	b := *a
	b.MCPGateway = manifest.MCPGateway{ReadOnly: true, HideTools: []string{"delete_*"}}
	if execFingerprint(a) != execFingerprint(&b) {
		t.Error("[mcp_gateway] changes the exec fingerprint, so editing it would restart the app")
	}
}
