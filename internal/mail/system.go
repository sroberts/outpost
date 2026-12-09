package mail

import (
	"context"
	"fmt"
	netmail "net/mail"
	"strings"
	"time"
)

// SystemRoute is the plus address Outpost's own mail comes from:
// you+outpost@gmail.com. No app can have it, since "outpost" is a name the
// manifest reserves, and an alias always has a digit in it.
const SystemRoute = "outpost"

// System is a message Outpost sends itself: an invite or a reset link.
type System struct {
	To      string
	Subject string
	Text    string
	// FromName is the name beside the address, the portal's own.
	FromName string
	// ReplyTo is where an answer goes: the admin who sent the link, when
	// they have an email, or else nowhere anyone reads.
	ReplyTo string
}

// SendSystem sends one message from Outpost itself rather than from an app.
// It isn't an app's, so it doesn't ask whether an app may send, and apps
// can't reach it: it's a method, not a route on the endpoint they're given.
// It keeps to the same daily limit, counted under SystemRoute, so a
// "forgot password" form can't be used to spend the account's sending.
func (s *Service) SendSystem(ctx context.Context, m System) error {
	addr, _ := s.address()
	acct, err := parseAccount(addr)
	if err != nil {
		return ErrNotReady
	}
	pass, ok := s.password()
	if !ok {
		return ErrNotReady
	}
	to, err := addresses("to", []string{m.To})
	if err != nil {
		return err
	}
	switch {
	case strings.TrimSpace(m.Subject) == "" || m.Text == "":
		return bad("a system message needs a subject and text")
	case len(m.Subject) > maxSubject || len(m.Text) > maxSendBody:
		return bad("the message is too long")
	}
	s.mu.Lock()
	sent, err := s.store.sentSince(SystemRoute, s.now().Add(-24*time.Hour))
	if err == nil && sent+s.sending[SystemRoute] >= dailyLimit {
		err = fmt.Errorf("the %d messages a day Outpost may send of its own have been sent; try again tomorrow", dailyLimit)
	}
	if err != nil {
		s.mu.Unlock()
		return err
	}
	s.sending[SystemRoute]++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.sending[SystemRoute]--
		s.mu.Unlock()
	}()
	fromAddr := acct.address(SystemRoute)
	replyTo := fromAddr
	if m.ReplyTo != "" {
		r, err := netmail.ParseAddress(m.ReplyTo)
		if err != nil {
			return bad("reply-to: %v", err)
		}
		replyTo = r.String()
	}
	from := &netmail.Address{Name: headerSafe(firstNonEmpty(m.FromName, "Outpost")), Address: fromAddr}
	msg, id, err := compose(from, replyTo, to, nil, Outgoing{Subject: m.Subject, Text: m.Text}, "", s.now())
	if err != nil {
		return err
	}
	if err := s.send(ctx, s.smtpAddr, addr, pass, addr, []string{to[0].Address}, msg); err != nil {
		return fmt.Errorf("gmail didn't take it: %w", err)
	}
	if err := s.store.recordSent(SystemRoute, SystemRoute, []string{to[0].Address}, m.Subject, id); err != nil {
		s.lg("err", err).Errorf("mail: Outpost sent a message of its own, but it wasn't recorded: %v", err)
	}
	// Not the recipient or subject: which address asked for a reset is
	// for the activity feed, which says who.
	s.lg("route", SystemRoute).Infof("mail: Outpost sent a message of its own from +%s", SystemRoute)
	return nil
}
