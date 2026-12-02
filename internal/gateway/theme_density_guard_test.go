package gateway

import (
	"net/http"
	"net/url"
	"testing"
)

// The density goes through the same admin and same-origin checks as the
// rest of the pick: a non-admin or a cross-origin form can't set it.
func TestThemePage_DensityAdminsAndSameOriginOnly(t *testing.T) {
	h, f, root := densityHarness(t, "")
	alice := h.client(false)
	h.login(alice, "alice", "", "/")
	choose := url.Values{"action": {"choose"}, "name": {"night"}, "density": {"compact"}}

	if resp := h.post(alice, portal+"/theme", portal, choose); resp.StatusCode == http.StatusSeeOther {
		t.Errorf("a non-admin's pick was accepted: status %d", resp.StatusCode)
	}
	if f.picked || f.density != "" {
		t.Errorf("a non-admin's density was kept: %q", f.density)
	}

	h.post(root, portal+"/theme", "https://evil.example", choose)
	if f.picked || f.density != "" {
		t.Errorf("a cross-origin density was kept: %q", f.density)
	}
}
