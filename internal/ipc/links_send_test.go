package ipc

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/gateway"
	"github.com/sroberts/outpost/internal/mail"
)

// sendingMail is fakeMail that can send Outpost's own messages.
type sendingMail struct {
	*fakeMail
	got []mail.System
}

func (m *sendingMail) SendSystem(_ context.Context, s mail.System) error {
	m.got = append(m.got, s)
	return nil
}

func sendDaemon(t *testing.T, m gateway.Mail) (*Client, *auth.Store) {
	t.Helper()
	as, err := auth.Open(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { as.Close() })
	as.Params = auth.Params{Memory: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	c := serveWith(t, func(s *Server) {
		s.UseAuth(as)
		s.UseGateway(fakeGateway{gateway.Status{PublicURL: "https://outpost.example", Portal: "Home"}})
		s.UseMail(m)
	})
	return c, as
}

// --send emails the link it prints, from the portal by name.
func TestUserLinks_SendEmailsTheLink(t *testing.T) {
	m := &sendingMail{fakeMail: &fakeMail{status: mail.Status{Address: "me@gmail.com", HasPassword: true}}}
	c, as := sendDaemon(t, m)

	msg, link, err := c.UserInvite(UserRequest{Username: "jo", Email: "jo@example.com", Send: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "emailed to jo@example.com") || len(m.got) != 1 {
		t.Fatalf("invite = %q; sent %d", msg, len(m.got))
	}
	if g := m.got[0]; g.To != "jo@example.com" || g.FromName != "Home" || !strings.Contains(g.Text, link.URL) {
		t.Errorf("invite mail %+v", g)
	}

	if err := as.AddUser(auth.User{Username: "kim", Email: "kim@example.com"}, "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	msg, link, err = c.UserReset(UserRequest{Username: "kim", Send: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "emailed to kim@example.com") || len(m.got) != 2 || !strings.Contains(m.got[1].Text, link.URL) {
		t.Fatalf("reset = %q; sent %+v", msg, m.got)
	}

	// Without --send, nothing goes.
	if _, _, err := c.UserReset(UserRequest{Username: "kim"}); err != nil {
		t.Fatal(err)
	}
	if len(m.got) != 2 {
		t.Errorf("a reset without --send was emailed")
	}
}

// A link that can't be emailed is still printed, with why.
func TestUserLinks_SendWithoutMailStillPrintsTheLink(t *testing.T) {
	c, _ := sendDaemon(t, &fakeMail{})
	msg, link, err := c.UserInvite(UserRequest{Username: "jo", Email: "jo@example.com", Send: true})
	if err != nil {
		t.Fatal(err)
	}
	if link.URL == "" || !strings.Contains(msg, "couldn't email it: mail isn't set up") {
		t.Errorf("invite = %q, %+v", msg, link)
	}
}
