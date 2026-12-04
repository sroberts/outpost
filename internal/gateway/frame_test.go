package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/supervisor"
)

// frameOf decodes a frame.json response, checking what every answer carries.
func frameOf(t *testing.T, resp *http.Response) frame {
	t.Helper()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d: %s", resp.StatusCode, b)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type %q", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control %q; it's per user", cc)
	}
	if a := resp.Header.Get("Access-Control-Allow-Origin"); a != "" {
		t.Errorf("Access-Control-Allow-Origin %q; it names the user", a)
	}
	var f frame
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	return f
}

// With no session it's still served, as theme.json is, naming nobody: a
// public page can link home, and no one is told who anyone is.
func TestFrame_AnonymousNamesNobody(t *testing.T) {
	h := newHarness(t)
	resp := h.get(h.client(false), yarr+frameJSONPath, "X-Outpost-User", "mallory", "X-Outpost-Name", "Mallory")
	raw := frameOf(t, resp)
	if raw.User != nil || raw.SignOut != nil {
		t.Errorf("anonymous frame names a user: %+v %+v", raw.User, raw.SignOut)
	}
	if raw.Portal.URL != portal+"/" || raw.Portal.Name != "Outpost" {
		t.Errorf("portal = %+v", raw.Portal)
	}
	if raw.App.Name != "yarr" || raw.App.Title != "yarr" {
		t.Errorf("app = %+v", raw.App)
	}
	// null, not absent, so an app can tell the field from a version without it.
	b, _ := json.Marshal(raw)
	if !strings.Contains(string(b), `"user":null`) || !strings.Contains(string(b), `"sign_out":null`) {
		t.Errorf("body %s", b)
	}
}

// Signed in, it names the session's user, whatever X-Outpost-* the client
// sent, and how to sign out.
func TestFrame_SignedInNamesTheSessionsUser(t *testing.T) {
	h := newHarness(t)
	h.withServices(supervisor.ServiceStatus{Name: "yarr", Status: "running", Title: "Yarr Reader"})
	h.addUser(auth.User{Username: "alice", DisplayName: "Alice Liddell", Email: "alice@example.com", Groups: []string{"family"}})
	c := h.client(true)
	backendSaw(t, h.login(c, "alice", "yarr", "/"))

	resp := h.get(c, yarr+frameJSONPath,
		"X-Outpost-User", "mallory",
		"X-Outpost-Name", "Mallory",
		"X_Outpost_User", "mallory")
	f := frameOf(t, resp)
	if f.User == nil || f.User.Username != "alice" || f.User.Name != "Alice Liddell" {
		t.Fatalf("user = %+v", f.User)
	}
	if f.SignOut == nil || f.SignOut.URL != "/.outpost/logout" || f.SignOut.Method != http.MethodPost {
		t.Errorf("sign_out = %+v", f.SignOut)
	}
	if f.App.Title != "Yarr Reader" {
		t.Errorf("app = %+v", f.App)
	}
}

// Only what the header needs: no email, no groups.
func TestFrame_CarriesNoMoreThanAName(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice", DisplayName: "Alice", Email: "alice@example.com", Groups: []string{"family"}})
	c := h.client(true)
	backendSaw(t, h.login(c, "alice", "yarr", "/"))
	b := body(t, h.get(c, yarr+frameJSONPath))
	for _, leak := range []string{"alice@example.com", "family"} {
		if strings.Contains(b, leak) {
			t.Errorf("frame.json carries %q: %s", leak, b)
		}
	}
}

// A user the app would no longer be told about isn't named here either.
func TestFrame_UserTakenOffTheAllowListIsNotNamed(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	c := h.client(true)
	backendSaw(t, h.login(c, "alice", "yarr", "/"))
	h.withServices(supervisor.ServiceStatus{Name: "yarr", Status: "running", Allow: []string{"bob"}})
	if f := frameOf(t, h.get(c, yarr+frameJSONPath)); f.User != nil {
		t.Errorf("user = %+v; alice is off the allow list", f.User)
	}
}

// A request presenting an access token stands or falls by it, and frame.json
// is the gateway's own, about browser sessions: a token is refused there,
// good or bad, even beside a session cookie that would have been accepted.
func TestFrame_AccessTokenIsRefused(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	good := h.pat("alice")
	assertRefused(t, h.send(http.MethodGet, yarr+frameJSONPath, bearer(good)))
	assertRefused(t, h.send(http.MethodGet, yarr+frameJSONPath, bearer("opat_wrong-secret")))
	assertRefused(t, h.send(http.MethodGet, yarr+frameJSONPath, http.Header{"Outpost-Token": {good}}))

	c := h.client(true)
	backendSaw(t, h.login(c, "alice", "yarr", "/"))
	resp := h.get(c, yarr+frameJSONPath, "Authorization", "Bearer opat_wrong-secret")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("a bad token beside a good session: status %d; want 401", resp.StatusCode)
	}
	if b := body(t, resp); strings.Contains(b, "alice") {
		t.Errorf("a bad token was answered as the session: %s", b)
	}
}

func TestFrame_GetAndHeadOnly(t *testing.T) {
	h := newHarness(t)
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		resp := h.send(m, yarr+frameJSONPath, nil)
		if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != "GET, HEAD" {
			t.Errorf("%s: status %d, Allow %q", m, resp.StatusCode, resp.Header.Get("Allow"))
		}
	}
	resp := h.send(http.MethodHead, yarr+frameJSONPath, nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("HEAD: status %d, Cache-Control %q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
}

// It's the gateway's answer, never the app's: the request doesn't reach it.
func TestFrame_NeverReachesTheApp(t *testing.T) {
	h := newHarness(t)
	h.withServices(supervisor.ServiceStatus{Name: "yarr", Status: "running", PublicPaths: []string{"/.outpost/*"}})
	f := frameOf(t, h.get(h.client(false), yarr+frameJSONPath))
	if f.App.Name != "yarr" {
		t.Errorf("app = %+v", f.App)
	}
}
