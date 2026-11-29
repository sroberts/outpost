package gateway

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/auth"
)

// A key page left open past its challenge's timeout gets a fresh challenge,
// not a failure counted against the throttle.
func TestSecurityKeys_ExpiredChallengeIsNotAFailure(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	now := time.Now()
	h.g.now = func() time.Time { return now }
	k := h.newKey()
	h.enrol(h.signedIn("alice"), k, "key")

	c := h.client(false)
	h.passwordStep(c, "alice", "")
	opts := h.keyPage(c)
	h.g.secondFactors.mu.Lock()
	for _, p := range h.g.secondFactors.m {
		if p.ceremony != nil {
			p.ceremony.Expires = time.Now().Add(-time.Second)
		}
	}
	h.g.secondFactors.mu.Unlock()
	resp := h.answer(c, k.get(opts))
	if b := body(t, resp); resp.StatusCode != http.StatusBadRequest || !strings.Contains(b, "Touch your key again") {
		t.Fatalf("answer to an expired challenge = %d\n%s", resp.StatusCode, b)
	}
	// Straight after, with no time passed: not throttled.
	if resp := h.answer(c, k.get(h.keyPage(c))); resp.StatusCode != http.StatusSeeOther || !hasSession(h, c) {
		t.Errorf("answer to the fresh challenge = %d; want 303", resp.StatusCode)
	}
}

// The key button pressed with no script sends no answer, which is no attempt.
func TestSecurityKeys_EmptyAnswerIsNotAFailure(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	now := time.Now()
	h.g.now = func() time.Time { return now }
	k := h.newKey()
	h.enrol(h.signedIn("alice"), k, "key")

	c := h.client(false)
	h.passwordStep(c, "alice", "")
	h.keyPage(c)
	if resp := h.answer(c, ""); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty answer = %d; want 400", resp.StatusCode)
	}
	if resp := h.answer(c, k.get(h.keyPage(c))); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("right key after an empty answer = %d; want 303", resp.StatusCode)
	}
}

// A user disabled between the two steps can't finish, and a recovery code
// tried meanwhile isn't spent.
func TestSecurityKeys_DisabledMidSignIn(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	h.addUser(auth.User{Username: "root", Admin: true}) // so alice isn't the last admin
	codes := codeItem.FindAllStringSubmatch(body(t, h.enrol(h.signedIn("alice"), h.newKey(), "key")), -1)
	if len(codes) != auth.RecoveryCodeCount {
		t.Fatalf("got %d codes", len(codes))
	}
	c := h.client(false)
	h.passwordStep(c, "alice", "")
	h.keyPage(c)
	if err := h.store.SetDisabled("alice", true); err != nil {
		t.Fatal(err)
	}
	resp := h.post(c, portal+keyLoginPath, portal, url.Values{"action": {"recovery"}, "code": {codes[0][1]}})
	if b := body(t, resp); resp.StatusCode != http.StatusBadRequest || !strings.Contains(b, "Sign in again") {
		t.Errorf("recovery code for a disabled user = %d\n%s", resp.StatusCode, b)
	}
	if left, _ := h.store.RecoveryCodesLeft("alice"); left != auth.RecoveryCodeCount {
		t.Errorf("%d codes left; want all %d", left, auth.RecoveryCodeCount)
	}
}
