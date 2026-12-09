package gateway

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/mail"
)

// SystemMailer is a Mail that can send Outpost's own messages. It's apart
// from Mail so a Mail that only serves apps needn't have it.
type SystemMailer interface {
	SendSystem(ctx context.Context, m mail.System) error
}

// sendTimeout bounds one message's trip to Gmail.
const sendTimeout = 20 * time.Second

// Errors SendLink returns before trying to send.
var (
	ErrNoMail  = errors.New("mail isn't set up; an admin sets up a Gmail account on the portal's Mail page")
	ErrNoEmail = errors.New("they have no email address; add one with Edit, or send the link yourself")
)

// mailer is m as a sender of Outpost's own mail, when it has an account to
// send from.
func mailer(m Mail) (SystemMailer, bool) {
	if m == nil {
		return nil, false
	}
	sm, ok := m.(SystemMailer)
	if !ok || !m.Status().Ready() {
		return nil, false
	}
	return sm, true
}

// MailReady says Outpost can email links.
func MailReady(m Mail) bool {
	_, ok := mailer(m)
	return ok
}

// LinkMail is the email that carries a one-time link to p. by is the admin
// who made it, or nobody: a link made at the command line, or asked for
// with "Forgot your password?" (asked). It names the admin, never a
// password, and says what to do if it wasn't expected.
func LinkMail(portal string, by, p auth.User, link IssuedLink, reset, asked bool, now time.Time) mail.System {
	first := displayName(p)
	if i := strings.IndexByte(first, ' '); i > 0 {
		first = first[:i]
	}
	exp := expiresWords(now, link.ExpiresAt)
	who := ""
	if by.Username != "" {
		who = displayName(by)
	}
	var subject, body string
	switch {
	case reset && asked:
		subject = "Choose a new password for " + portal
		body = "Someone asked to reset the password for " + p.Username + " on " + portal + ". If it was you, open this link to choose a new one:\n\n" +
			link.URL + "\n\nIt " + exp + ", and works once. Your current password keeps working until you use it.\n\n" +
			"If it wasn't you, ignore this email: nothing changes."
	case reset:
		lead := "Here's a link to choose a new password for " + portal + ":"
		if who != "" {
			lead = who + " made you a link to choose a new password for " + portal + ":"
		}
		body = lead + "\n\n" + link.URL + "\n\nIt " + exp + ", and works once. Your username is " + p.Username +
			". Your current password keeps working until you use it."
		subject = "Choose a new password for " + portal
	default:
		lead := "You've been set up on " + portal + "."
		if who != "" {
			lead = who + " has set you up on " + portal + "."
		}
		body = lead + " Open this link to choose a password:\n\n" + link.URL + "\n\nIt " + exp +
			", and works once. Your username is " + p.Username + ".\n\nIf you weren't expecting this, ignore it."
		subject = "You're invited to " + portal
	}
	m := mail.System{To: p.Email, Subject: subject, Text: "Hi " + first + ",\n\n" + body + "\n", FromName: portal, Asked: asked}
	// An answer goes to the admin, if Outpost has an email for them that
	// someone confirmed; otherwise to the account's +outpost address.
	if e := appEmail(by); e != "" && !asked {
		m.ReplyTo = e
	}
	return m
}

// SendLink emails a link to p. It's exported so the daemon's socket sends
// the same message the People page does.
func SendLink(ctx context.Context, m Mail, portal string, by, p auth.User, link IssuedLink, reset bool, now time.Time) error {
	sm, ok := mailer(m)
	if !ok {
		return ErrNoMail
	}
	if strings.TrimSpace(p.Email) == "" {
		return ErrNoEmail
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	return sm.SendSystem(ctx, LinkMail(portal, by, p, link, reset, false, now))
}
