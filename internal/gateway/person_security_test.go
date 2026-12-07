package gateway

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// A path that isn't a username isn't said back in Outpost's voice: an admin
// following a crafted link would otherwise read its text as the page's.
func TestPerson_UnknownPathIsntEchoed(t *testing.T) {
	h, admin, _ := personSetup(t)
	resp := h.get(admin, portal+"/people/Call%20support%20on%20555-0100")
	page := body(t, resp)
	if resp.StatusCode != http.StatusNotFound || strings.Contains(page, "555-0100") {
		t.Errorf("crafted name = %d, echoed: %v", resp.StatusCode, strings.Contains(page, "555-0100"))
	}
	resp = h.get(admin, portal+"/people/Nobody")
	if page := body(t, resp); resp.StatusCode != http.StatusNotFound || !strings.Contains(page, "nobody called nobody") {
		t.Errorf("a username-shaped name = %d; want it named", resp.StatusCode)
	}
}

// Only the last-admin refusal reaches the page in words; anything else the
// store says is logged and the admin told something went wrong.
func TestPerson_StoreErrorsArentShown(t *testing.T) {
	h, _, _ := personSetup(t)
	var failed, broken string
	fail := func(_ int, _, msg string) { failed = msg }
	broke := func(_ string, err error) { broken = err.Error() }
	h.g.storeRefused(errors.New("get user jo: sqlite: disk I/O error at /home/x/auth.db"), fail, broke, "access")
	if failed != "" || broken == "" {
		t.Errorf("a database error was shown: fail %q, broke %q", failed, broken)
	}
	failed, broken = "", ""
	h.g.storeRefused(errors.New("refusing to disable jo: they are the last enabled admin; make another"), fail, broke, "access")
	if !strings.Contains(failed, "only admin who can sign in") || broken != "" {
		t.Errorf("the last-admin refusal: fail %q, broke %q", failed, broken)
	}
}

// An admin with no key can't require one of themselves: they'd be held to
// their account page, People and all, until they added one.
func TestPerson_CantRequireAKeyOfYourselfWithoutOne(t *testing.T) {
	h, admin, _ := personSetup(t)
	if page := body(t, h.get(admin, portal+"/people/root")); strings.Contains(page, `name="require" value="on"`) {
		t.Error("your own page offers to require a key you don't have")
	}
	resp := h.post(admin, portal+"/people/root", portal, url.Values{"action": {"require"}, "require": {"on"}})
	_ = body(t, resp)
	if u, _ := h.store.GetUser("root"); resp.StatusCode != http.StatusBadRequest || u.Require2FA {
		t.Errorf("requiring a key of yourself with none = %d, required %v", resp.StatusCode, u.Require2FA)
	}
	if signedOut(h, admin) {
		t.Fatal("root was signed out")
	}
	if resp := h.get(admin, portal+"/people"); resp.StatusCode != http.StatusOK {
		t.Errorf("root can't reach People afterwards: %d", resp.StatusCode)
	}
	// Someone else's is still the admin's to require.
	resp = h.post(admin, portal+"/people/jo", portal, url.Values{"action": {"require"}, "require": {"on"}})
	_ = body(t, resp)
	if u, _ := h.store.GetUser("jo"); resp.StatusCode != http.StatusSeeOther || !u.Require2FA {
		t.Errorf("requiring a key of jo = %d, required %v", resp.StatusCode, u.Require2FA)
	}
}
