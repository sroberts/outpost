package auth

import (
	"errors"
	"testing"
)

// A tailnet login finds the user whose email it is however the case of an
// accented letter differs, as the duplicate-email check compares (#226).
func TestUserForTailnetLogin_FoldsNonASCIICase(t *testing.T) {
	s, _ := newTestStore(t)
	mustAdd(t, s, User{Username: "elise"}, pw)
	mustAdd(t, s, User{Username: "other"}, pw)
	if err := s.SetProfile("elise", "", "Élise@Example.com"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetProfile("other", "", "someone@example.com"); err != nil {
		t.Fatal(err)
	}
	u, err := s.UserForTailnetLogin("élise@example.com")
	if err != nil || u.Username != "elise" {
		t.Fatalf("login élise@example.com = %q, %v; want elise", u.Username, err)
	}
	if _, err := s.UserForTailnetLogin("elise@example.com"); !errors.Is(err, ErrNoSuchUser) {
		t.Errorf("an unaccented login matched: %v", err)
	}
}
