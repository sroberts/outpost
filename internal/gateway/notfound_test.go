package gateway

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// A bad or used setup link, and a host that names no app, get the portal's
// styled "Nothing here", not Go's bare text (#174).
func TestNotFound_StyledForSetupAndUnknownHosts(t *testing.T) {
	h := newHarness(t)
	c := h.client(false)
	styled := func(what string, resp *http.Response) {
		t.Helper()
		b := body(t, resp)
		if resp.StatusCode != http.StatusNotFound || !strings.Contains(b, "Nothing here") || !strings.Contains(b, cssURL) {
			t.Errorf("%s = %d:\n%s", what, resp.StatusCode, b)
		}
	}

	styled("setup with a wrong token", h.get(c, portal+"/setup?token=wrong"))
	styled("setup posted with a wrong token", h.post(c, portal+"/setup", portal,
		url.Values{"token": {"wrong"}, "username": {"root"}, "password": {pw}, "confirm": {pw}}))

	unknown := "http://nosuchapp.outpost.test"
	styled("an unknown host", h.get(c, unknown+"/"))
	other := body(t, h.get(c, "http://another.outpost.test/some/path"))
	if first := body(t, h.get(c, unknown+"/")); first != other {
		t.Error("two unknown hosts get different pages, so a probe could tell them apart")
	}

	// The page's stylesheets load from the host it's on.
	for _, p := range []string{cssURL, h.g.currentTheme().cssURL} {
		resp := h.get(c, unknown+p)
		_ = body(t, resp)
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/css") {
			t.Errorf("%s on an unknown host = %d %s", p, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
	// Machine paths keep the plain answer.
	for _, p := range []string{reservedPrefix + "nothing", "/.well-known/oauth-protected-resource"} {
		resp := h.get(c, unknown+p)
		if b := body(t, resp); resp.StatusCode != http.StatusNotFound || strings.Contains(b, "Nothing here") {
			t.Errorf("%s on an unknown host = %d:\n%s", p, resp.StatusCode, b)
		}
	}
}
