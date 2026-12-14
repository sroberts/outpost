package gateway

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// The invite form's username takes capitals and lowercases them, so its
// error doesn't say a username must be lowercase (#210).
func TestPeople_UsernameErrorDoesntSayLowercase(t *testing.T) {
	h, admin, _ := personSetup(t)
	resp := h.post(admin, portal+"/people", portal, url.Values{"action": {"invite"}, "display_name": {"Sam"}, "username": {"Sam"}})
	if page := body(t, resp); resp.StatusCode != http.StatusOK || !strings.Contains(page, "Invite link for Sam") {
		t.Fatalf("a capitalised username = %d", resp.StatusCode)
	}
	if _, err := h.store.GetUser("sam"); err != nil {
		t.Errorf("sam wasn't added: %v", err)
	}
	resp = h.post(admin, portal+"/people", portal, url.Values{"action": {"invite"}, "display_name": {"Bad"}, "username": {"-bad name"}})
	page := body(t, resp)
	if resp.StatusCode != http.StatusBadRequest || strings.Contains(page, "lowercase letters") || !strings.Contains(page, "Capitals become lowercase") {
		t.Errorf("a bad username = %d", resp.StatusCode)
	}
}

// Making a token leads the panel and revoking follows it, since making one
// is what most visits are for (#210).
func TestAccount_MakeATokenComesBeforeRevoke(t *testing.T) {
	h, _, jo := personSetup(t)
	if _, _, err := h.store.CreateAccessToken("jo", "laptop", nil, 0); err != nil {
		t.Fatal(err)
	}
	page := body(t, h.get(jo, portal+"/account"))
	mk, rv := strings.Index(page, `id="token-make"`), strings.Index(page, "Revoke the ones picked")
	if mk < 0 || rv < 0 || mk > rv {
		t.Errorf("make at %d, revoke at %d; want make first", mk, rv)
	}
}
