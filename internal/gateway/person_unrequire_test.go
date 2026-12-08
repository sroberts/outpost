package gateway

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Stopping requiring a key leaves a password enough to sign someone in, so it
// takes the admin's own password, however the form is sent: a session left
// open can't weaken an account with one click.
func TestPerson_StopRequiringAKeyAsksForYourPassword(t *testing.T) {
	h, admin, _ := personSetup(t)
	if err := h.store.SetRequire2FA("jo", true); err != nil {
		t.Fatal(err)
	}
	required := func() bool {
		u, err := h.store.GetUser("jo")
		if err != nil {
			t.Fatal(err)
		}
		return u.Require2FA
	}

	page := body(t, h.get(admin, portal+"/people/jo"))
	if !strings.Contains(page, `name="action" value="unrequire"`) || !strings.Contains(page, `id="unrequire-current"`) {
		t.Error("the page doesn't ask for a password to stop requiring a key")
	}

	for name, form := range map[string]url.Values{
		"the old form":   {"action": {"require"}, "require": {"off"}},
		"no password":    {"action": {"unrequire"}},
		"wrong password": {"action": {"unrequire"}, "current": {"not it"}},
	} {
		resp := h.post(admin, portal+"/people/jo", portal, form)
		_ = body(t, resp)
		if resp.StatusCode == http.StatusSeeOther || !required() {
			t.Fatalf("%s: %d, and jo no longer needs a key", name, resp.StatusCode)
		}
		later() // past the sign-in throttle each failure feeds
	}

	resp := h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"unrequire"}, "current": {pw}})
	_ = body(t, resp)
	if resp.StatusCode != http.StatusSeeOther || required() {
		t.Errorf("with the password = %d, still required %v", resp.StatusCode, required())
	}
	// Requiring one again needs no password: it only makes signing in harder.
	resp = h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"require"}, "require": {"on"}})
	_ = body(t, resp)
	if resp.StatusCode != http.StatusSeeOther || !required() {
		t.Errorf("requiring again = %d, required %v", resp.StatusCode, required())
	}
}
