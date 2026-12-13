package tui

import (
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/ipc"
)

// The people view shows emails once anyone has one, marking one a person set
// themselves, as the People page does (#223).
func TestUsersPane_MarksSelfSetEmails(t *testing.T) {
	m := New(newSecretsClient(), nil)
	m.width = 200
	m.users = []ipc.UserInfo{{Username: "bob"}}
	if strings.Contains(m.usersPane(), "EMAIL") {
		t.Error("an email column with nobody's email in it")
	}
	m.users = []ipc.UserInfo{
		{Username: "alice", Email: "alice@example.com"},
		{Username: "bob", Email: "bob@example.com", EmailSelfSet: true},
	}
	pane := m.usersPane()
	if !strings.Contains(pane, "EMAIL") || !strings.Contains(pane, "bob@example.com (set by them)") ||
		strings.Contains(pane, "alice@example.com (set by them)") {
		t.Errorf("people view:\n%s", pane)
	}
}
