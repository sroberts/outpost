package gateway

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/config"
)

// A user a key is required of can't take away their only one: with none, the
// next sign-in is the password alone, and whoever types it first enrols the
// key the account then trusts. Once they have two, either can go.
func TestSecurityKeys_RequiredUserKeepsTheirLastKey(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	now := time.Now()
	h.g.now = func() time.Time { return now }
	if err := h.store.SetRequire2FA("alice", true); err != nil {
		t.Fatal(err)
	}
	c := h.signedIn("alice")
	h.enrol(c, h.newKey(), "only")
	keys, _ := h.store.SecurityKeys("alice")
	remove := func(id int64) *http.Response {
		return h.post(c, portal+"/account", portal, url.Values{"action": {"key-remove"}, "id": {itoa(id)}, "current": {pw}})
	}
	resp := remove(keys[0].ID)
	if b := body(t, resp); resp.StatusCode != http.StatusConflict || !strings.Contains(b, "Add another first") {
		t.Errorf("removing the only required key = %d\n%s", resp.StatusCode, b)
	}
	if keys, _ := h.store.SecurityKeys("alice"); len(keys) != 1 {
		t.Fatalf("%d keys after a refused removal", len(keys))
	}
	if n, _ := h.store.RecoveryCodesLeft("alice"); n != auth.RecoveryCodeCount {
		t.Errorf("recovery codes went with a refused removal: %d left", n)
	}

	now = now.Add(time.Minute)
	h.enrol(c, h.newKey(), "spare")
	if resp := remove(keys[0].ID); resp.StatusCode != http.StatusOK {
		t.Errorf("removing one of two = %d", resp.StatusCode)
	}
}

// The store holds the line itself, in one transaction, so two removals at
// once can't each leave the other's key as the last.
func TestRemoveSecurityKeyKeepingOne_Concurrent(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	c := h.signedIn("alice")
	h.enrol(c, h.newKey(), "one")
	h.enrol(c, h.newKey(), "two")
	keys, _ := h.store.SecurityKeys("alice")
	errs := make(chan error, len(keys))
	for _, k := range keys {
		go func(id int64) {
			_, err := h.store.RemoveSecurityKeyKeepingOne("alice", id)
			errs <- err
		}(k.ID)
	}
	var refused int
	for range keys {
		if err := <-errs; errors.Is(err, auth.ErrLastKey) {
			refused++
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if left, _ := h.store.SecurityKeys("alice"); len(left) != 1 || refused != 1 {
		t.Errorf("%d keys left, %d removals refused; want 1 and 1", len(left), refused)
	}
}

// One account can't fill the table of sign-ins waiting for a key: a right
// password resets the throttle, so its own key and password would otherwise
// hold everyone else's sign-in at the password step.
func TestSecurityKeys_PendingSignInsAreCappedPerUser(t *testing.T) {
	var s secondFactors
	now := time.Now()
	var first string
	for i := 0; i < maxSecondFactorsPerUser*4; i++ {
		tok, err := s.start(secondFactor{user: "mallory"}, now.Add(time.Duration(i)*time.Millisecond))
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = tok
		}
	}
	if len(s.m) != maxSecondFactorsPerUser {
		t.Errorf("one user holds %d pending sign-ins; want at most %d", len(s.m), maxSecondFactorsPerUser)
	}
	if _, ok := s.get(first, now); ok {
		t.Error("the oldest pending sign-in survived the cap")
	}
	// Someone else is unaffected.
	if _, err := s.start(secondFactor{user: "alice"}, now); err != nil {
		t.Fatal(err)
	}
	if len(s.m) != maxSecondFactorsPerUser+1 {
		t.Errorf("table holds %d", len(s.m))
	}
}

// A user disabled while their key was being asked for gets no further, and a
// recovery code isn't spent on the way to finding that out.
func TestSecurityKeys_DisabledMidSignInSpendsNoCode(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	codes := codeItem.FindAllStringSubmatch(body(t, h.enrol(h.signedIn("alice"), h.newKey(), "key")), -1)
	if len(codes) == 0 {
		t.Fatal("no recovery codes")
	}
	c := h.client(false)
	h.passwordStep(c, "alice", "")
	if err := h.store.SetDisabled("alice", true); err != nil {
		t.Fatal(err)
	}
	resp := h.post(c, portal+keyLoginPath, portal, url.Values{"action": {"recovery"}, "code": {codes[0][1]}})
	if resp.StatusCode == http.StatusSeeOther || hasSession(h, c) {
		t.Errorf("recovery code for a disabled user = %d", resp.StatusCode)
	}
	if n, _ := h.store.RecoveryCodesLeft("alice"); n != auth.RecoveryCodeCount {
		t.Errorf("a code was spent for a disabled user: %d left", n)
	}
}

// The relying party's origin is what a browser writes in clientDataJSON, so a
// public_url that spells out the default port still accepts a key.
func TestSecurityKeys_OriginLeavesOutTheDefaultPort(t *testing.T) {
	h := newHarness(t, func(c *config.Gateway) { c.PublicURL = "http://outpost.test:80" })
	if got := h.g.relyingParty.Config.RPOrigins; len(got) != 1 || got[0] != "http://outpost.test" {
		t.Errorf("RP origins = %q; want http://outpost.test", got)
	}
}
