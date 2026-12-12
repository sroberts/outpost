package gateway

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// A user's save that read their details before an admin changed them shows
// them what's there now instead of writing the old email back (#220).
func TestAccount_SaveDoesntRevertAnAdminsChange(t *testing.T) {
	h, _, _ := personSetup(t)
	stale, err := h.store.GetUser("jo")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.SetProfile("jo", stale.DisplayName, "jo@example.com"); err != nil {
		t.Fatal(err)
	}

	// jo's request read the user before the admin's save landed, and sends
	// back the email as it was then.
	r := httptest.NewRequest(http.MethodPost, portal+"/account", nil)
	r.PostForm = url.Values{"action": {"details"}, "name": {"Joanna"}, "email": {stale.Email}}
	w := httptest.NewRecorder()
	h.g.saveDetails(w, r, stale)

	if w.Code != http.StatusConflict {
		t.Errorf("stale save = %d, want %d", w.Code, http.StatusConflict)
	}
	if !strings.Contains(w.Body.String(), "jo@example.com") {
		t.Error("the page doesn't show the email as it is now")
	}
	if u, _ := h.store.GetUser("jo"); u.Email != "jo@example.com" || u.DisplayName != stale.DisplayName {
		t.Errorf("after a stale save: name %q, email %q", u.DisplayName, u.Email)
	}
}
