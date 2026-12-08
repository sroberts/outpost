package auth

import (
	"errors"
	"testing"
)

// SQLite's lower() folds only ASCII, so a duplicate check done there let
// someone take an address differing from another person's only in the case
// of an accented letter.
func TestSetOwnProfile_RefusesAnEmailTakenInAnotherCase(t *testing.T) {
	s, _ := newTestStore(t)
	mustAdd(t, s, User{Username: "elise"}, pw)
	mustAdd(t, s, User{Username: "bob"}, pw)
	if err := s.SetProfile("elise", "", "Élise@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetOwnProfile("bob", "", "élise@EXAMPLE.com"); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("SetOwnProfile = %v; want ErrEmailTaken", err)
	}
}
