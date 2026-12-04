package tui

import (
	"testing"

	"github.com/sroberts/outpost/internal/ipc"
)

// editClient records what the edit action sends.
type editClient struct {
	*fullClient
	user        string
	name, email *string
	calls       int
}

func (c *editClient) UserInvite(ipc.UserRequest) (string, ipc.LinkInfo, error) {
	return "", ipc.LinkInfo{}, nil
}
func (c *editClient) UserResetLink(string) (string, ipc.LinkInfo, error) {
	return "", ipc.LinkInfo{}, nil
}
func (c *editClient) UserEdit(u string, name, email *string) (string, error) {
	c.user, c.name, c.email, c.calls = u, name, email, c.calls+1
	return "saved", nil
}

func runUserEdit(t *testing.T, m Model, v vals) {
	t.Helper()
	for _, a := range actions() {
		if a.id == "user-edit" {
			_, cmd := a.run(m, v)
			cmd()
			return
		}
	}
	t.Fatal("no user-edit action")
}

// The edit form starts with the selected person's details. Retyping the
// username must not copy those onto someone else: only changed fields go.
func TestUserEdit_SendsOnlyChangedFields(t *testing.T) {
	c := &editClient{fullClient: newSecretsClient()}
	m := New(c, nil)
	m.users = []ipc.UserInfo{{Username: "bob", DisplayName: "Bob", Email: "bob@example.com"}}
	m.userCursor = 0

	runUserEdit(t, m, vals{"user": "jo", "display": "Bob", "email": "bob@example.com"})
	if c.calls != 0 {
		t.Errorf("nothing changed, yet UserEdit sent %v/%v to %s", c.name, c.email, c.user)
	}

	runUserEdit(t, m, vals{"user": "jo", "display": "Jo Bloggs", "email": "bob@example.com"})
	if c.calls != 1 || c.user != "jo" || c.name == nil || *c.name != "Jo Bloggs" || c.email != nil {
		t.Errorf("UserEdit(%q, %v, %v); want only jo's name", c.user, c.name, c.email)
	}

	runUserEdit(t, m, vals{"user": "bob", "display": "Bob", "email": ""})
	if c.name != nil || c.email == nil || *c.email != "" {
		t.Errorf("clearing bob's email sent name=%v email=%v", c.name, c.email)
	}
}
