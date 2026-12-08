package gateway

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
)

// An email someone set themselves reaches no app, in the header or the
// identity token, until an admin confirms it: an app that links accounts by
// email mustn't be claimable by typing someone else's address.
func TestAppEmail_SelfSetIsWithheldUntilConfirmed(t *testing.T) {
	u := auth.User{Username: "jo", Email: "jo@example.com", EmailSelfSet: true}
	if got := appEmail(u); got != "" {
		t.Errorf("self-set appEmail = %q; want empty", got)
	}
	h := http.Header{}
	setIdentity(h, u, "tok")
	if got := h.Get("X-Outpost-Email"); got != "" {
		t.Errorf("X-Outpost-Email = %q for a self-set email", got)
	}
	hr := newHarness(t)
	tok, err := hr.g.identityToken(u, "yarr.outpost.test", "yarr")
	if err != nil {
		t.Fatal(err)
	}
	if got := identityClaimsOf(t, tok).Email; got != "" {
		t.Errorf("token email = %q for a self-set email", got)
	}

	u.EmailSelfSet = false
	tok, err = hr.g.identityToken(u, "yarr.outpost.test", "yarr")
	if err != nil {
		t.Fatal(err)
	}
	// A new token, not the cached one that left it out.
	if got := identityClaimsOf(t, tok).Email; got != "jo@example.com" {
		t.Errorf("confirmed token email = %q", got)
	}
}

// Their account page says so, rather than that apps can see it.
func TestAccount_SaysAnUnconfirmedEmailIsntSentToApps(t *testing.T) {
	h, _, jo := personSetup(t)
	resp := h.post(jo, portal+"/account", portal, url.Values{"action": {"details"}, "name": {"Jo"}, "email": {"jo@example.com"}, "current": {pw}})
	_ = body(t, resp)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save email = %d", resp.StatusCode)
	}
	page := body(t, h.get(jo, portal+"/account"))
	if !strings.Contains(page, "Your apps won't see it until an admin confirms it.") {
		t.Error("jo's page doesn't say apps wait for an admin")
	}
	if err := h.store.SetProfile("jo", "Jo", "jo@example.com"); err != nil {
		t.Fatal(err)
	}
	if page := body(t, h.get(jo, portal+"/account")); !strings.Contains(page, "Your apps can see it") {
		t.Error("a confirmed email's hint doesn't say apps see it")
	}
}
