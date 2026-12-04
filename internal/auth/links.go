package auth

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// LinkPurpose says what a one-time link is for.
type LinkPurpose string

const (
	// LinkInvite lets someone with no password yet choose one.
	LinkInvite LinkPurpose = "invite"
	// LinkReset lets someone who has forgotten their password choose another.
	LinkReset LinkPurpose = "reset"
)

const (
	// InviteTTL is long enough for an invite sent by text message to be
	// opened when it's convenient.
	InviteTTL = 7 * 24 * time.Hour
	// ResetTTL is short because a reset link may sit in an inbox someone else
	// can read.
	ResetTTL = time.Hour
)

// ErrBadLink is every reason a link can't be used: unknown, expired, already
// used, made for the other purpose, or its user turned off. The page showing
// it says the same thing in each case, so the answer reveals nothing.
var ErrBadLink = errors.New("this link has expired or has already been used")

// Link is a live one-time link, as the page it opens sees it.
type Link struct {
	User      User
	Purpose   LinkPurpose
	CreatedBy string // the admin's username, or "" if the user asked for it
	ExpiresAt time.Time
}

func (p LinkPurpose) ttl() (time.Duration, error) {
	switch p {
	case LinkInvite:
		return InviteTTL, nil
	case LinkReset:
		return ResetTTL, nil
	}
	return 0, fmt.Errorf("unknown link purpose %q", p)
}

// CreateLink makes a one-time link token for username and returns it with
// its expiry. The token is never stored. Any earlier link of the same
// purpose for that user stops working.
//
// An invite is for someone with no password yet, and a reset for someone
// who has one; asking for the other is refused with a message saying which
// to use, so an admin can't send a "choose a password" email to someone who
// already chose one. Neither can be made for a user who is turned off.
func (s *Store) CreateLink(username string, purpose LinkPurpose, by string) (string, time.Time, error) {
	ttl, err := purpose.ttl()
	if err != nil {
		return "", time.Time{}, err
	}
	tok, err := NewToken()
	if err != nil {
		return "", time.Time{}, err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return "", time.Time{}, err
	}
	defer rollback(tx)

	r, err := s.getUser(tx, username)
	if err != nil {
		return "", time.Time{}, err
	}
	switch {
	case r.Disabled:
		return "", time.Time{}, fmt.Errorf("%s is turned off; turn them back on first with `outpost user enable %s`", username, username)
	case purpose == LinkInvite && r.HasPassword:
		return "", time.Time{}, fmt.Errorf("%s already has a password; send a reset link instead", username)
	case purpose == LinkReset && !r.HasPassword:
		return "", time.Time{}, fmt.Errorf("%s hasn't chosen a password yet; send an invite instead", username)
	}

	now := s.now()
	expires := now.Add(ttl)
	if _, err := tx.Exec(`DELETE FROM user_links WHERE user_id = ? AND purpose = ?`, r.id, string(purpose)); err != nil {
		return "", time.Time{}, fmt.Errorf("replace %s link for %s: %w", purpose, username, err)
	}
	if _, err := tx.Exec(`
INSERT INTO user_links (token_hash, user_id, purpose, created_by, created_at, expires_at)
VALUES (?, ?, ?, ?, ?, ?)`,
		HashToken(tok), r.id, string(purpose), by, now.Unix(), expires.Unix()); err != nil {
		return "", time.Time{}, fmt.Errorf("create %s link for %s: %w", purpose, username, err)
	}
	if err := tx.Commit(); err != nil {
		return "", time.Time{}, err
	}
	return tok, fromUnix(expires.Unix()), nil
}

// LookupLink reports what a link token is for without using it, so the page
// it opens can greet the person by name. Every failure is ErrBadLink.
func (s *Store) LookupLink(token string, purpose LinkPurpose) (Link, error) {
	l, _, err := s.lookupLink(s.db, token, purpose)
	return l, err
}

func (s *Store) lookupLink(q querier, token string, purpose LinkPurpose) (Link, int64, error) {
	if token == "" {
		return Link{}, 0, ErrBadLink
	}
	var (
		linkID, userID int64
		by             string
		expires        int64
		username       string
	)
	err := q.QueryRow(`
SELECT l.id, l.user_id, l.created_by, l.expires_at, u.username
FROM user_links l JOIN users u ON u.id = l.user_id
WHERE l.token_hash = ? AND l.purpose = ?`,
		HashToken(token), string(purpose)).Scan(&linkID, &userID, &by, &expires, &username)
	if errors.Is(err, sql.ErrNoRows) {
		return Link{}, 0, ErrBadLink
	}
	if err != nil {
		return Link{}, 0, fmt.Errorf("look up link: %w", err)
	}
	if expires <= s.now().Unix() {
		return Link{}, 0, ErrBadLink
	}
	r, err := s.getUser(q, username)
	if err != nil {
		return Link{}, 0, err
	}
	if r.Disabled {
		return Link{}, 0, ErrBadLink
	}
	return Link{User: r.User, Purpose: purpose, CreatedBy: by, ExpiresAt: fromUnix(expires)}, r.id, nil
}

// UseLink sets the password a link token was made for and spends the link.
// Like SetPassword, it ends every session, token and other link the user
// had, so a reset locks out whoever knew the old password.
//
// It sets only the password. A user with a security key still needs it at
// their next sign-in: a reset link that reached the wrong inbox mustn't be
// enough to take over an account a key protects.
//
// The password is checked before the link is touched, so a password that's
// too short doesn't cost the person their link.
func (s *Store) UseLink(token string, purpose LinkPurpose, password string) (User, error) {
	if err := ValidPassword(password); err != nil {
		return User{}, err
	}
	hash, err := HashPassword(password, s.Params)
	if err != nil {
		return User{}, err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return User{}, err
	}
	defer rollback(tx)

	l, id, err := s.lookupLink(tx, token, purpose)
	if err != nil {
		return User{}, err
	}
	if _, err := tx.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, hash, id); err != nil {
		return User{}, fmt.Errorf("set password for %s: %w", l.User.Username, err)
	}
	// This deletes the link being used along with every other.
	if err := endUserAccess(tx, id, l.User.Username); err != nil {
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	u := l.User
	u.HasPassword = true
	u.Sessions = 0
	u.InviteExpiresAt = time.Time{}
	return u, nil
}

// NoteSignIn records a sign-in that didn't go through Authenticate, such as
// choosing a password from a link and being signed in by it, so the last
// sign-in a list shows is right.
func (s *Store) NoteSignIn(username string) error {
	res, err := s.db.Exec(`UPDATE users SET last_login_at = ? WHERE username = ?`, s.now().Unix(), username)
	if err != nil {
		return fmt.Errorf("record sign-in for %s: %w", username, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: %s", ErrNoSuchUser, username)
	}
	return nil
}
