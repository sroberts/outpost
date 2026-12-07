package gateway

import (
	"testing"

	"github.com/sroberts/outpost/internal/auth"
)

// A right password whose key never answers is no sign-in, so nobody's "last
// signed in" says it was; a sign-in that finishes is recorded.
func TestSignIn_PasswordBeforeKeyIsNotRecorded(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	h.addUser(auth.User{Username: "bob"})
	if _, err := h.store.AddSecurityKey("alice", auth.SecurityKey{Name: "key", CredentialID: []byte{1, 2, 3}, PublicKey: []byte{4, 5, 6}}); err != nil {
		t.Fatal(err)
	}

	h.passwordStep(h.client(false), "alice", "")
	if u, _ := h.store.GetUser("alice"); !u.LastLoginAt.IsZero() {
		t.Errorf("the password alone recorded a sign-in at %v", u.LastLoginAt)
	}

	h.signedIn("bob")
	if u, _ := h.store.GetUser("bob"); u.LastLoginAt.IsZero() {
		t.Error("a finished sign-in wasn't recorded")
	}
}
