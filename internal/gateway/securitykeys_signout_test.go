package gateway

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/auth"
)

// Removing a security key signs out every other device, as a password change
// does, since whoever has the key may be signed in with it. The browser that
// removed it stays signed in, and nobody else's sign-ins are touched.
func TestSecurityKeys_RemovalEndsOtherSignIns(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	h.addUser(auth.User{Username: "bob"})
	now := time.Now()
	h.g.now = func() time.Time { return now }

	// Both signed in before alice had a key, so neither needs one here.
	here := h.signedIn("alice")
	elsewhere := h.signedIn("alice")
	h.enrol(here, h.newKey(), "lost")
	now = now.Add(time.Minute)
	h.enrol(here, h.newKey(), "kept")
	keys, err := h.store.SecurityKeys("alice")
	if err != nil || len(keys) != 2 {
		t.Fatalf("keys = %v, %v", keys, err)
	}
	var lost int64
	for _, k := range keys {
		if k.Name == "lost" {
			lost = k.ID
		}
	}
	if resp := h.get(elsewhere, portal+"/account"); resp.StatusCode != http.StatusOK {
		t.Fatalf("the second browser isn't signed in to begin with: %d", resp.StatusCode)
	}
	bob := h.signedIn("bob")
	token := h.pat("alice")

	now = now.Add(time.Minute)
	resp := h.post(here, portal+"/account", portal, url.Values{"action": {"key-remove"}, "id": {itoa(lost)}, "current": {pw}})
	b := body(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(b, "lost is removed") || !strings.Contains(b, "Every other device has been signed out") {
		t.Fatalf("remove = %d\n%s", resp.StatusCode, b)
	}
	// The page that comes back knows the fresh session is this browser's.
	if !strings.Contains(b, "You're using this one") {
		t.Errorf("the page doesn't mark this device as the one in use:\n%s", b)
	}

	if resp := h.get(elsewhere, portal+"/account"); resp.StatusCode != http.StatusFound || !strings.HasPrefix(resp.Header.Get("Location"), "/login") {
		t.Errorf("alice's other browser is still signed in: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if _, _, err := h.store.LookupAccessToken(token); err == nil {
		t.Error("alice's access token outlived the removal, which a password change wouldn't allow")
	}
	if resp := h.get(here, portal+"/account"); resp.StatusCode != http.StatusOK {
		t.Errorf("the browser that removed the key was signed out: %d", resp.StatusCode)
	}
	if resp := h.get(bob, portal+"/account"); resp.StatusCode != http.StatusOK {
		t.Errorf("bob was signed out by alice's removal: %d", resp.StatusCode)
	}
	if list, _ := h.store.SignIns("alice"); len(list) != 1 {
		t.Errorf("alice has %d sign-ins, want just this one", len(list))
	}
}
