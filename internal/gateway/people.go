package gateway

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/sroberts/outpost/internal/auth"
)

// The pages a one-time link opens. An invite and a reset are told apart by
// path as well as by the link's own purpose, so a reset link pasted into the
// invite page is refused rather than greeting someone as new.
const (
	welcomePath = "/welcome"
	resetPath   = "/reset"
)

// LinkURL is the address that hands a one-time link token to the portal at
// origin. The CLI's daemon builds the same address from the gateway's
// PublicURL, so a link is the same whichever interface made it.
func LinkURL(origin string, purpose auth.LinkPurpose, token string) string {
	p := welcomePath
	if purpose == auth.LinkReset {
		p = resetPath
	}
	return strings.TrimSuffix(origin, "/") + p + "?" + url.Values{"t": {token}}.Encode()
}

// Activity-feed kinds for people.
const (
	// EventPeople is an admin inviting someone, making them a reset link,
	// or changing their name or email.
	EventPeople = "people"
	// EventLink is an invite accepted or a password reset by link;
	// EventLinkFail a link that didn't work.
	EventLink     = "link"
	EventLinkFail = "link-fail"
)

// Invite is who to invite. The same fields arrive from the People page, the
// HTTP API and MCP.
type Invite struct {
	Username    string   `json:"username"`
	DisplayName string   `json:"display_name,omitempty"`
	Email       string   `json:"email,omitempty"`
	Admin       bool     `json:"admin,omitempty"`
	Groups      []string `json:"groups,omitempty"`
}

// hasProfile says the invite describes someone, rather than only naming
// them, so it can't be taken as "send them a new invite".
func (in Invite) hasProfile() bool {
	return in.DisplayName != "" || in.Email != "" || in.Admin || len(in.Groups) > 0
}

// IssuedLink is a one-time link as it's handed to whoever made it.
type IssuedLink struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// InvitePerson adds someone with no password and makes their invite link,
// or, for someone already added who hasn't chosen a password, makes them a
// new one in place of the old. Naming someone who exists along with details
// about them is refused, so a typo'd username can't quietly resend someone
// else's invite with the details meant for a new person ignored.
//
// It's exported so the daemon's socket gives the CLI the same behaviour; by
// is who to record it against and via how ("from 192.0.2.1", "via MCP").
func InvitePerson(store *auth.Store, in Invite, by string) (auth.User, string, time.Time, error) {
	in.Username = strings.ToLower(strings.TrimSpace(in.Username))
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	in.Email = strings.TrimSpace(in.Email)
	_, err := store.GetUser(in.Username)
	switch {
	case errors.Is(err, auth.ErrNoSuchUser):
		// The same refusal SetProfile makes: apps are handed the email as
		// part of who's asking, so two people mustn't share one.
		if err := emailFree(store, in.Email); err != nil {
			return auth.User{}, "", time.Time{}, err
		}
		if err := store.AddUser(auth.User{
			Username: in.Username, DisplayName: in.DisplayName, Email: in.Email,
			Admin: in.Admin, Groups: in.Groups,
		}, ""); err != nil {
			return auth.User{}, "", time.Time{}, err
		}
	case err != nil:
		return auth.User{}, "", time.Time{}, err
	case in.hasProfile():
		return auth.User{}, "", time.Time{}, fmt.Errorf("%s already exists; change their details with edit, or invite them by username alone to send a new link", in.Username)
	}
	tok, exp, err := store.CreateLink(in.Username, auth.LinkInvite, by)
	if err != nil {
		return auth.User{}, "", time.Time{}, err
	}
	u, err := store.GetUser(in.Username)
	if err != nil {
		return auth.User{}, "", time.Time{}, err
	}
	return u, tok, exp, nil
}

// EditPerson changes the parts of someone's profile that are given; nil
// leaves a field as it is.
func EditPerson(store *auth.Store, username string, displayName, email *string) (auth.User, error) {
	// Normalised as InvitePerson and a reset link are, so every interface
	// finds "Alex " as alex.
	username = strings.ToLower(strings.TrimSpace(username))
	u, err := store.GetUser(username)
	if err != nil {
		return auth.User{}, err
	}
	d := u.DisplayName
	if displayName != nil {
		d = strings.TrimSpace(*displayName)
	}
	if email == nil {
		// Untouched, the email isn't vouched for: one its owner set stays
		// theirs alone, and still matches no tailnet login.
		if err := store.SetDisplayName(username, d); err != nil {
			return auth.User{}, err
		}
		return store.GetUser(username)
	}
	if err := store.SetProfile(username, d, strings.TrimSpace(*email)); err != nil {
		return auth.User{}, err
	}
	return store.GetUser(username)
}

// emailFree refuses an email someone already has, ignoring case and
// surrounding space as the store does.
func emailFree(store *auth.Store, email string) error {
	norm := strings.ToLower(strings.TrimSpace(email))
	if norm == "" {
		return nil
	}
	users, err := store.ListUsers()
	if err != nil {
		return err
	}
	for _, u := range users {
		if strings.ToLower(strings.TrimSpace(u.Email)) == norm {
			return fmt.Errorf("%s already has the email %s", u.Username, email)
		}
	}
	return nil
}

// PersonStatus is where someone stands, in the words the People page, the
// API and MCP all use.
func PersonStatus(u auth.User, now time.Time) string {
	switch {
	case u.Disabled:
		return "turned off"
	case u.HasPassword:
		return "active"
	case !u.InviteExpiresAt.IsZero() && u.InviteExpiresAt.After(now):
		return "invited"
	case !u.InviteExpiresAt.IsZero():
		return "invite expired"
	}
	return "not set up"
}

// invitePerson is InvitePerson for the gateway's own interfaces, which also
// record it and hand back the link's address.
func (g *Gateway) invitePerson(in Invite, by, via string) (auth.User, IssuedLink, error) {
	u, tok, exp, err := InvitePerson(g.auth, in, by)
	if err != nil {
		return auth.User{}, IssuedLink{}, err
	}
	g.activity.record(EventPeople, "%s made an invite link for %s %s", by, u.Username, via)
	g.lg("user", by, "for", u.Username).Infof("gateway: %s made an invite link for %s", by, u.Username)
	return u, IssuedLink{URL: LinkURL(g.portalOrigin, auth.LinkInvite, tok), ExpiresAt: exp}, nil
}

func (g *Gateway) resetLink(username, by, via string) (IssuedLink, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	tok, exp, err := g.auth.CreateLink(username, auth.LinkReset, by)
	if err != nil {
		return IssuedLink{}, err
	}
	g.activity.record(EventPeople, "%s made a password reset link for %s %s", by, username, via)
	g.lg("user", by, "for", username).Infof("gateway: %s made a password reset link for %s", by, username)
	return IssuedLink{URL: LinkURL(g.portalOrigin, auth.LinkReset, tok), ExpiresAt: exp}, nil
}

func (g *Gateway) editPerson(username string, displayName, email *string, by, via string) (auth.User, error) {
	u, err := EditPerson(g.auth, username, displayName, email)
	if err != nil {
		return auth.User{}, err
	}
	var what []string
	if displayName != nil {
		what = append(what, "name")
	}
	if email != nil {
		what = append(what, "email")
	}
	g.activity.record(EventPeople, "%s changed %s's %s %s", by, u.Username, strings.Join(what, " and "), via)
	return u, nil
}

// expiresWords says when a link stops working, for a person reading it.
func expiresWords(now, at time.Time) string {
	d := at.Sub(now)
	switch {
	case d <= 0:
		return "has expired"
	case d < 90*time.Minute:
		return fmt.Sprintf("works for %d minutes", int(d.Round(time.Minute).Minutes()))
	case d < 36*time.Hour:
		return fmt.Sprintf("works for %d hours", int(d.Round(time.Hour).Hours()))
	}
	return "works until " + at.Local().Format("Monday 2 January")
}
