package gateway

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/supervisor"
)

// The form and the store must agree on what counts as a new email. Go's
// case folding calls "ſ" (long s) and "s" the same letter, but they lower
// to different strings, so a form that compared with EqualFold let a
// session alone, without the password, change the stored address, mark it
// self-set and revoke the links sent to the old one.
func TestAccount_EmailThatOnlyFoldsTheSameStillNeedsThePassword(t *testing.T) {
	h, _, jo := personSetup(t)
	if err := h.store.SetProfile("jo", "Jo", "jos@example.com"); err != nil {
		t.Fatal(err)
	}
	resp := h.post(jo, portal+"/account", portal, url.Values{"action": {"details"}, "name": {"Jo"}, "email": {"joſ@example.com"}})
	_ = body(t, resp)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d; want 401, asking for the password", resp.StatusCode)
	}
	if u, _ := h.store.GetUser("jo"); u.Email != "jos@example.com" || u.EmailSelfSet {
		t.Errorf("without the password: email %q, self-set %v", u.Email, u.EmailSelfSet)
	}
}

// A self-set email is one plain address: apps are handed it as who someone
// is, so a list or a name-and-address isn't let through. Nor are the
// characters that reorder text, in either field.
func TestAccount_OwnDetailsRefuseListsAndDirectionOverrides(t *testing.T) {
	h, _, jo := personSetup(t)
	for _, tc := range []struct{ name, email, want string }{
		{"Jo", "jo@example.com, root@example.com", "Enter one email address"},
		{"Jo", "Root <jo@example.com>", "Enter one email address"},
		{"Jo", "not an address", "Enter one email address"},
		{"Jo", "jo\u202e@example.com", "change the direction of text"},
		{"\u202etoor", "", "change the direction of text"},
	} {
		resp := h.post(jo, portal+"/account", portal, url.Values{"action": {"details"}, "name": {tc.name}, "email": {tc.email}, "current": {pw}})
		page := body(t, resp)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(page, tc.want) {
			t.Errorf("name %q, email %q = %d; want 400 saying %q", tc.name, tc.email, resp.StatusCode, tc.want)
		}
		if u, _ := h.store.GetUser("jo"); u.DisplayName != "Jo" || u.Email != "" {
			t.Errorf("name %q, email %q was saved: %q, %q", tc.name, tc.email, u.DisplayName, u.Email)
		}
	}
	resp := h.post(jo, portal+"/account", portal, url.Values{"action": {"details"}, "name": {"Jo"}, "email": {"jo@example.com"}, "current": {pw}})
	_ = body(t, resp)
	if u, _ := h.store.GetUser("jo"); resp.StatusCode != http.StatusSeeOther || u.Email != "jo@example.com" {
		t.Errorf("a plain address = %d, saved %q", resp.StatusCode, u.Email)
	}
}

// A hidden app stays out of someone's list even when they may open it, as
// it stays out of their catalog: the list mustn't name what the admin hid.
func TestAccount_OpenAppsLeavesOutHiddenApps(t *testing.T) {
	h, _, jo := personSetup(t)
	h.withServices(
		supervisor.ServiceStatus{Name: "yarr", Status: "running"},
		supervisor.ServiceStatus{Name: "secret", Status: "running", Hidden: true},
		supervisor.ServiceStatus{Name: "mine", Status: "running", Hidden: true, Allow: []string{"jo"}},
	)
	page := body(t, h.get(jo, portal+"/account"))
	if !strings.Contains(page, "yarr.outpost.test") {
		t.Fatal("jo's list lacks an app open to everyone")
	}
	for _, hidden := range []string{"secret.outpost.test", "mine.outpost.test"} {
		if strings.Contains(page, hidden) {
			t.Errorf("jo's account page names the hidden app %s", hidden)
		}
	}
}
