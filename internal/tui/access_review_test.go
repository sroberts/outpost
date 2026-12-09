package tui

import "testing"

// Who may open an app can't be left blank: the socket wants everyone said,
// so a cleared field mustn't read as everyone.
func TestAccess_WhoIsRequiredAndOnlyEveryoneMeansEveryone(t *testing.T) {
	found := false
	for _, a := range actions() {
		if a.id != "access" {
			continue
		}
		found = true
		for _, f := range a.fields {
			if f.name == "allow" && f.optional {
				t.Error("the allow field is optional, so clearing it opens the app to all")
			}
		}
	}
	if !found {
		t.Fatal("no access action")
	}
	for who, want := range map[string]bool{"everyone": true, " Everyone ": true, "": false, "  ": false, "jo": false} {
		if got := isEveryone(who); got != want {
			t.Errorf("isEveryone(%q) = %v, want %v", who, got, want)
		}
	}
}
