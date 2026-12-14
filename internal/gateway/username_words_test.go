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
