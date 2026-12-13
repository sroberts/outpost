package main

import (
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
)

// `outpost user list` shows emails once anyone has one, marking one a person
// set themselves as the People page does, so an admin at the terminal can
// see which still need confirming (#223).
func TestUserCLI_ListMarksSelfSetEmails(t *testing.T) {
	home, as := userDaemon(t)
	for _, n := range []string{"alice", "bob", "carol"} {
		if err := as.AddUser(auth.User{Username: n}, cliPassword); err != nil {
			t.Fatal(err)
		}
	}
	if err := as.SetProfile("alice", "", "alice@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := as.SetOwnProfile("bob", "", "bob@example.com"); err != nil {
		t.Fatal(err)
	}

	out, _, err := runCLI(t, home, "user", "list")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 4 || !strings.HasSuffix(strings.TrimSpace(lines[0]), "EMAIL") {
		t.Fatalf("want an EMAIL column and three rows:\n%s", out)
	}
	for i, want := range map[int]string{1: "alice@example.com", 2: "bob@example.com (set by them)", 3: "-"} {
		if !strings.HasSuffix(strings.TrimSpace(lines[i]), want) {
			t.Errorf("row %d = %q; want it to end %q", i, lines[i], want)
		}
	}
	if strings.Contains(lines[1], "set by them") {
		t.Error("an admin-saved email is marked as set by them")
	}
}
