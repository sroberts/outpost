package auth

import (
	"testing"
)

// Removing a key ends the user's sessions and access tokens, as a password
// change does, and nobody else's; a refused removal ends nothing.
func TestRemoveSecurityKey_EndsTheUsersAccess(t *testing.T) {
	s, _ := newTestStore(t)
	for _, u := range []string{"alice", "bob"} {
		if err := s.AddUser(User{Username: u}, ""); err != nil {
			t.Fatal(err)
		}
		for _, c := range []string{"a", "b"} {
			if _, err := s.AddSecurityKey(u, SecurityKey{Name: c, CredentialID: []byte(u + "-" + c), PublicKey: []byte("pk")}); err != nil {
				t.Fatal(err)
			}
		}
	}
	aliceSession, err := s.CreateSession("alice", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	bobSession, err := s.CreateSession("bob", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	aliceToken, _, err := s.CreateAccessToken("alice", "t", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	keys, _ := s.SecurityKeys("alice")

	if _, err := s.RemoveSecurityKey("alice", -1); err == nil {
		t.Fatal("removed a key that doesn't exist")
	}
	if _, _, err := s.LookupSession(aliceSession); err != nil {
		t.Errorf("a refused removal ended alice's session: %v", err)
	}

	if _, err := s.RemoveSecurityKeyKeepingOne("alice", keys[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.LookupSession(aliceSession); err == nil {
		t.Error("alice's session outlived the removal")
	}
	if _, _, err := s.LookupAccessToken(aliceToken); err == nil {
		t.Error("alice's access token outlived the removal")
	}
	if _, _, err := s.LookupSession(bobSession); err != nil {
		t.Errorf("bob's session went with alice's key: %v", err)
	}
}
