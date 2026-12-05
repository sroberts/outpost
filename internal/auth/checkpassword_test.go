package auth

import (
	"errors"
	"testing"
)

// CheckPassword answers as Authenticate does but records no sign-in: a
// password before a security key isn't one yet.
func TestCheckPassword_RecordsNoSignIn(t *testing.T) {
	s, _ := newTestStore(t)
	if err := s.AddUser(User{Username: "alice"}, pw); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CheckPassword("alice", "not it at all"); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("wrong password = %v; want ErrBadCredentials", err)
	}
	u, err := s.CheckPassword("alice", pw)
	if err != nil || u.Username != "alice" {
		t.Fatalf("right password = %+v, %v", u, err)
	}
	if got, _ := s.GetUser("alice"); !got.LastLoginAt.IsZero() {
		t.Errorf("CheckPassword recorded a sign-in at %v", got.LastLoginAt)
	}
	if _, err := s.Authenticate("alice", pw); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetUser("alice"); got.LastLoginAt.IsZero() {
		t.Error("Authenticate recorded no sign-in")
	}
}
