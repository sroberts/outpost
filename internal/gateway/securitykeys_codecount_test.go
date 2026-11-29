package gateway

import (
	"net/url"
	"regexp"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
)

// The key page is reached on the password alone, so it doesn't say how many
// recovery codes the account has left: not on first sight, and not after a
// wrong code either.
func TestSecurityKeys_KeyPageDoesNotCountCodes(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	h.enrol(h.signedIn("alice"), h.newKey(), "key")

	c := h.client(false)
	h.passwordStep(c, "alice", "")
	count := regexp.MustCompile(`(?i)\b\d+\b[^<]*\bleft\b|you have \d+`)
	if b := body(t, h.get(c, portal+keyLoginPath)); count.MatchString(b) {
		t.Errorf("the key page counts recovery codes: %q\n%s", count.FindString(b), b)
	}
	resp := h.post(c, portal+keyLoginPath, portal, url.Values{"action": {"recovery"}, "code": {"aaaa-bbbb-cccc"}})
	if b := body(t, resp); count.MatchString(b) {
		t.Errorf("a wrong code's key page counts recovery codes: %q\n%s", count.FindString(b), b)
	}
}
