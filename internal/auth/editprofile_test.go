package auth

import (
	"errors"
	"testing"
)

// A save made from a stale read of someone's details is refused, not
// written back over a change made since (#220).
func TestEditProfile_RefusesAStaleRead(t *testing.T) {
	s, _ := newTestStore(t)
	mustAdd(t, s, User{Username: "bob", DisplayName: "Bob"}, pw)

	// An admin changes bob's email after bob's form read it as empty.
	if err := s.SetProfile("bob", "Bob", "bob@example.com"); err != nil {
		t.Fatal(err)
	}
	err := s.EditProfile("bob", ProfileEdit{WasName: "Bob", WasEmail: "", Name: "Robert", Email: "", Self: true})
	if !errors.Is(err, ErrProfileChanged) {
		t.Fatalf("stale save = %v, want ErrProfileChanged", err)
	}
	b, err := s.GetUser("bob")
	if err != nil {
		t.Fatal(err)
	}
	if b.Email != "bob@example.com" || b.DisplayName != "Bob" || b.EmailSelfSet {
		t.Fatalf("after a refused save: %q %q self-set %v", b.DisplayName, b.Email, b.EmailSelfSet)
	}

	// Made from what's there now, it goes through, as SetOwnProfile would.
	err = s.EditProfile("bob", ProfileEdit{WasName: "Bob", WasEmail: "bob@example.com", Name: "Robert", Email: "rob@example.com", Self: true})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ = s.GetUser("bob"); b.DisplayName != "Robert" || b.Email != "rob@example.com" || !b.EmailSelfSet {
		t.Fatalf("after a current save: %q %q self-set %v", b.DisplayName, b.Email, b.EmailSelfSet)
	}
}
