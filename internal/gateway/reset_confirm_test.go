package gateway

import (
	"strings"
	"testing"
)

// Going back to the manifest's internet access or MCP setting asks first,
// as who can open an app does: it can put more of an app on the internet.
func TestResets_WaitBehindAConfirm(t *testing.T) {
	catalog := func(h *harness) string {
		c := h.client(true)
		h.login(c, "root", "", "/")
		return body(t, h.get(c, portal+"/"))
	}
	pub, _ := exposureHarness(t)
	mcp, _ := mcpExposureHarness(t)
	for app, x := range map[string]struct{ page, action string }{
		"tasking": {catalog(pub), "public-reset"},
		"sous":    {catalog(mcp), "mcp-reset"},
	} {
		page, action := x.page, x.action
		i := strings.Index(page, `id="set-public-`+app+`"`)
		if i < 0 {
			t.Fatalf("no internet access panel for %s", app)
		}
		rest := page[i:]
		confirm := strings.Index(rest, `<details class="confirm">`)
		reset := strings.Index(rest, `value="`+action+`"`)
		if confirm < 0 || reset < 0 || reset < confirm {
			t.Errorf("%s's %s isn't behind a confirm", app, action)
		}
	}
}
