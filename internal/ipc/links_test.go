package ipc

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/gateway"
)

func linkDaemon(t *testing.T, withGateway bool) (*Client, *auth.Store) {
	t.Helper()
	as, err := auth.Open(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { as.Close() })
	as.Params = auth.Params{Memory: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	c := serveWith(t, func(s *Server) {
		s.UseAuth(as)
		if withGateway {
			s.UseGateway(fakeGateway{gateway.Status{PublicURL: "https://outpost.example"}})
		}
	})
	return c, as
}

func TestUserLinks_InviteResetEdit(t *testing.T) {
	c, as := linkDaemon(t, true)

	msg, link, err := c.UserInvite(UserRequest{Username: "jo", DisplayName: "Jo", Email: "jo@example.com", AddGroups: []string{"family"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "invite link for jo") || !strings.HasPrefix(link.URL, "https://outpost.example/welcome?t=") || link.ExpiresAt.IsZero() {
		t.Errorf("invite = %q, %+v", msg, link)
	}
	tok := strings.TrimPrefix(link.URL, "https://outpost.example/welcome?t=")
	if _, err := as.LookupLink(tok, auth.LinkInvite); err != nil {
		t.Errorf("the link printed doesn't work: %v", err)
	}
	users, err := c.UserList()
	if err != nil || len(users) != 1 || users[0].InviteExpiresAt.IsZero() {
		t.Errorf("list = %+v, %v; want jo with an invite", users, err)
	}

	// Named alone: a new link. Named with details: refused.
	if _, again, err := c.UserInvite(UserRequest{Username: "jo"}); err != nil || again.URL == link.URL {
		t.Errorf("resend = %+v, %v", again, err)
	}
	if _, _, err := c.UserInvite(UserRequest{Username: "jo", Admin: true}); err == nil {
		t.Error("an invite with details for someone who exists was taken")
	}

	if _, _, err := c.UserResetLink("jo"); err == nil || !strings.Contains(err.Error(), "invite") {
		t.Errorf("reset before a password: err = %v", err)
	}
	if err := as.SetPassword("jo", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	_, reset, err := c.UserResetLink("jo")
	if err != nil || !strings.HasPrefix(reset.URL, "https://outpost.example/reset?t=") {
		t.Errorf("reset = %+v, %v", reset, err)
	}

	name := "Joanna"
	if _, err := c.UserEdit("jo", &name, nil); err != nil {
		t.Fatal(err)
	}
	if u, _ := as.GetUser("jo"); u.DisplayName != "Joanna" || u.Email != "jo@example.com" {
		t.Errorf("after editing the name alone: %+v", u)
	}
	empty := ""
	if _, err := c.UserEdit("jo", nil, &empty); err != nil {
		t.Fatal(err)
	}
	if u, _ := as.GetUser("jo"); u.DisplayName != "Joanna" || u.Email != "" {
		t.Errorf("after clearing the email: %+v", u)
	}
	if _, err := c.UserEdit("jo", nil, nil); err == nil {
		t.Error("an edit that changes nothing was accepted")
	}
}

func TestUserLinks_NeedTheGateway(t *testing.T) {
	c, as := linkDaemon(t, false)
	if _, _, err := c.UserInvite(UserRequest{Username: "jo"}); err == nil || !strings.Contains(err.Error(), "gateway") {
		t.Errorf("invite with the gateway off: err = %v", err)
	}
	if _, err := as.GetUser("jo"); err == nil {
		t.Error("an invite refused for want of the gateway still added the user")
	}
}
