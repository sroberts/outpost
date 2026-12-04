package auth

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func mustLink(t *testing.T, s *Store, username string, p LinkPurpose) string {
	t.Helper()
	tok, _, err := s.CreateLink(username, p, "admin")
	if err != nil {
		t.Fatalf("CreateLink(%s, %s): %v", username, p, err)
	}
	return tok
}

func TestLinks_InviteSetsPasswordOnce(t *testing.T) {
	s, c := newTestStore(t)
	mustAdd(t, s, User{Username: "alex", DisplayName: "Alex"}, "")

	tok, exp, err := s.CreateLink("alex", LinkInvite, "scott")
	if err != nil {
		t.Fatal(err)
	}
	if want := c.t.Add(InviteTTL); !exp.Equal(want) {
		t.Errorf("expires = %v; want %v", exp, want)
	}
	u, err := s.GetUser("alex")
	if err != nil {
		t.Fatal(err)
	}
	if !u.InviteExpiresAt.Equal(exp) {
		t.Errorf("InviteExpiresAt = %v; want %v", u.InviteExpiresAt, exp)
	}

	l, err := s.LookupLink(tok, LinkInvite)
	if err != nil {
		t.Fatal(err)
	}
	if l.User.Username != "alex" || l.User.DisplayName != "Alex" || l.CreatedBy != "scott" || l.Purpose != LinkInvite {
		t.Errorf("LookupLink = %+v", l)
	}
	// Looking doesn't spend it.
	if _, err := s.LookupLink(tok, LinkInvite); err != nil {
		t.Errorf("second LookupLink: %v", err)
	}

	got, err := s.UseLink(tok, LinkInvite, pw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Username != "alex" || !got.HasPassword {
		t.Errorf("UseLink = %+v", got)
	}
	if _, err := s.Authenticate("alex", pw); err != nil {
		t.Errorf("Authenticate after invite: %v", err)
	}
	if _, err := s.UseLink(tok, LinkInvite, "another long password"); !errors.Is(err, ErrBadLink) {
		t.Errorf("reusing the link: err = %v; want ErrBadLink", err)
	}
	if u, _ := s.GetUser("alex"); !u.InviteExpiresAt.IsZero() {
		t.Errorf("InviteExpiresAt = %v after the invite was used", u.InviteExpiresAt)
	}
}

func TestLinks_WrongPurposeRefused(t *testing.T) {
	s, _ := newTestStore(t)
	mustAdd(t, s, User{Username: "new"}, "")
	mustAdd(t, s, User{Username: "old"}, pw)

	if _, _, err := s.CreateLink("new", LinkReset, "a"); err == nil || !strings.Contains(err.Error(), "invite") {
		t.Errorf("reset for a user with no password: err = %v; want one pointing at an invite", err)
	}
	if _, _, err := s.CreateLink("old", LinkInvite, "a"); err == nil || !strings.Contains(err.Error(), "reset") {
		t.Errorf("invite for a user with a password: err = %v; want one pointing at a reset", err)
	}
	if _, _, err := s.CreateLink("old", "bogus", "a"); err == nil {
		t.Error("an unknown purpose was accepted")
	}
	if _, _, err := s.CreateLink("nobody", LinkReset, "a"); !errors.Is(err, ErrNoSuchUser) {
		t.Errorf("unknown user: err = %v; want ErrNoSuchUser", err)
	}

	// A reset token doesn't open the invite page, or the other way round.
	tok := mustLink(t, s, "old", LinkReset)
	if _, err := s.LookupLink(tok, LinkInvite); !errors.Is(err, ErrBadLink) {
		t.Errorf("reset token as an invite: err = %v; want ErrBadLink", err)
	}
	if _, err := s.UseLink(tok, LinkInvite, pw); !errors.Is(err, ErrBadLink) {
		t.Errorf("reset token used as an invite: err = %v; want ErrBadLink", err)
	}
}

func TestLinks_Expire(t *testing.T) {
	s, c := newTestStore(t)
	mustAdd(t, s, User{Username: "old"}, pw)
	mustAdd(t, s, User{Username: "new"}, "")

	reset := mustLink(t, s, "old", LinkReset)
	invite := mustLink(t, s, "new", LinkInvite)
	c.advance(ResetTTL)
	if _, err := s.UseLink(reset, LinkReset, "a brand new password"); !errors.Is(err, ErrBadLink) {
		t.Errorf("reset at its expiry: err = %v; want ErrBadLink", err)
	}
	if _, err := s.LookupLink(invite, LinkInvite); err != nil {
		t.Errorf("invite an hour in: %v", err)
	}
	c.advance(InviteTTL)
	if _, err := s.LookupLink(invite, LinkInvite); !errors.Is(err, ErrBadLink) {
		t.Errorf("invite after a week: err = %v; want ErrBadLink", err)
	}
	// An expired invite is still reported, so a list can say it expired.
	u, err := s.GetUser("new")
	if err != nil {
		t.Fatal(err)
	}
	if u.InviteExpiresAt.IsZero() || u.InviteExpiresAt.After(c.t) {
		t.Errorf("InviteExpiresAt = %v at %v; want an expiry in the past", u.InviteExpiresAt, c.t)
	}
}

func TestLinks_NewLinkReplacesOld(t *testing.T) {
	s, _ := newTestStore(t)
	mustAdd(t, s, User{Username: "new"}, "")
	first := mustLink(t, s, "new", LinkInvite)
	second := mustLink(t, s, "new", LinkInvite)
	if _, err := s.LookupLink(first, LinkInvite); !errors.Is(err, ErrBadLink) {
		t.Errorf("replaced invite: err = %v; want ErrBadLink", err)
	}
	if _, err := s.LookupLink(second, LinkInvite); err != nil {
		t.Errorf("newest invite: %v", err)
	}
}

func TestLinks_BadPasswordKeepsLink(t *testing.T) {
	s, _ := newTestStore(t)
	mustAdd(t, s, User{Username: "new"}, "")
	tok := mustLink(t, s, "new", LinkInvite)
	if _, err := s.UseLink(tok, LinkInvite, "short"); err == nil || errors.Is(err, ErrBadLink) {
		t.Fatalf("short password: err = %v; want a password error", err)
	}
	if _, err := s.UseLink(tok, LinkInvite, pw); err != nil {
		t.Errorf("the link should survive a rejected password: %v", err)
	}
}

func TestLinks_UnknownAndEmptyToken(t *testing.T) {
	s, _ := newTestStore(t)
	for _, tok := range []string{"", "not-a-token"} {
		if _, err := s.LookupLink(tok, LinkInvite); !errors.Is(err, ErrBadLink) {
			t.Errorf("LookupLink(%q): err = %v; want ErrBadLink", tok, err)
		}
		if _, err := s.UseLink(tok, LinkReset, pw); !errors.Is(err, ErrBadLink) {
			t.Errorf("UseLink(%q): err = %v; want ErrBadLink", tok, err)
		}
	}
}

func TestLinks_DisabledUser(t *testing.T) {
	s, _ := newTestStore(t)
	mustAdd(t, s, User{Username: "admin", Admin: true}, pw)
	mustAdd(t, s, User{Username: "old"}, pw)
	mustAdd(t, s, User{Username: "new"}, "")
	invite := mustLink(t, s, "new", LinkInvite)

	if err := s.SetDisabled("old", true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateLink("old", LinkReset, "admin"); err == nil {
		t.Error("a reset link was made for a user who is turned off")
	}

	// Turning someone off takes their links, and turning them back on
	// doesn't bring a link back.
	if err := s.SetDisabled("new", true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDisabled("new", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UseLink(invite, LinkInvite, pw); !errors.Is(err, ErrBadLink) {
		t.Errorf("invite after turning off and on: err = %v; want ErrBadLink", err)
	}
}

func TestLinks_DisabledAfterLinkMadeRefused(t *testing.T) {
	s, _ := newTestStore(t)
	mustAdd(t, s, User{Username: "new"}, "")
	tok := mustLink(t, s, "new", LinkInvite)
	// Bypass SetDisabled, which would delete the link, to check the lookup's
	// own refusal.
	if _, err := s.db.Exec(`UPDATE users SET disabled = 1 WHERE username = 'new'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LookupLink(tok, LinkInvite); !errors.Is(err, ErrBadLink) {
		t.Errorf("link of a disabled user: err = %v; want ErrBadLink", err)
	}
}

func TestLinks_ResetEndsAccessAndKeepsKeys(t *testing.T) {
	s, _ := newTestStore(t)
	mustAdd(t, s, User{Username: "old"}, pw)
	if _, err := s.CreateSession("old", "", "", "ua"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddSecurityKey("old", SecurityKey{CredentialID: []byte("cred"), PublicKey: []byte("pub")}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRequire2FA("old", true); err != nil {
		t.Fatal(err)
	}
	tok := mustLink(t, s, "old", LinkReset)

	if _, err := s.UseLink(tok, LinkReset, "a brand new password"); err != nil {
		t.Fatal(err)
	}
	u, err := s.GetUser("old")
	if err != nil {
		t.Fatal(err)
	}
	if u.Sessions != 0 {
		t.Errorf("sessions = %d after a reset; want 0", u.Sessions)
	}
	if u.SecurityKeys != 1 || !u.Require2FA {
		t.Errorf("keys = %d, require = %v after a reset; a reset must not touch the second factor", u.SecurityKeys, u.Require2FA)
	}
	if _, err := s.Authenticate("old", pw); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("old password after reset: err = %v; want ErrBadCredentials", err)
	}
}

func TestLinks_PasswordChangeEndsResetLink(t *testing.T) {
	s, _ := newTestStore(t)
	mustAdd(t, s, User{Username: "old"}, pw)
	tok := mustLink(t, s, "old", LinkReset)
	if err := s.SetPassword("old", "changed it myself"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UseLink(tok, LinkReset, "attacker password"); !errors.Is(err, ErrBadLink) {
		t.Errorf("reset link after a password change: err = %v; want ErrBadLink", err)
	}
}

func TestLinks_RemovedUserTakesLinks(t *testing.T) {
	s, _ := newTestStore(t)
	mustAdd(t, s, User{Username: "new"}, "")
	tok := mustLink(t, s, "new", LinkInvite)
	if err := s.RemoveUser("new"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM user_links`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d links left after removing their user", n)
	}
	// Re-adding the name mustn't revive the old invite.
	mustAdd(t, s, User{Username: "new"}, "")
	if _, err := s.LookupLink(tok, LinkInvite); !errors.Is(err, ErrBadLink) {
		t.Errorf("old invite after re-adding the name: err = %v; want ErrBadLink", err)
	}
}

func TestLinks_TokenNotStored(t *testing.T) {
	s, _ := newTestStore(t)
	mustAdd(t, s, User{Username: "new"}, "")
	tok := mustLink(t, s, "new", LinkInvite)
	var stored string
	if err := s.db.QueryRow(`SELECT token_hash FROM user_links`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == tok || stored != HashToken(tok) {
		t.Errorf("stored %q; want the token's hash", stored)
	}
}

func TestSetProfile(t *testing.T) {
	s, _ := newTestStore(t)
	mustAdd(t, s, User{Username: "a", Email: "a@example.com"}, pw)
	mustAdd(t, s, User{Username: "b", DisplayName: "Bee"}, pw)

	if err := s.SetProfile("b", "Bea", "b@example.com"); err != nil {
		t.Fatal(err)
	}
	b, err := s.GetUser("b")
	if err != nil {
		t.Fatal(err)
	}
	if b.DisplayName != "Bea" || b.Email != "b@example.com" {
		t.Errorf("after SetProfile: %+v", b)
	}

	if err := s.SetProfile("b", "Bea", " A@Example.com "); err == nil {
		t.Error("b was given a's email, differing only in case and spaces")
	}
	if err := s.SetProfile("b", "Bea\r\nX-Evil: 1", ""); err == nil {
		t.Error("a display name with a newline was accepted")
	}
	if err := s.SetProfile("nobody", "", ""); !errors.Is(err, ErrNoSuchUser) {
		t.Errorf("unknown user: err = %v; want ErrNoSuchUser", err)
	}
	// Clearing the email, and keeping your own, are both fine.
	if err := s.SetProfile("a", "Ay", "a@example.com"); err != nil {
		t.Errorf("keeping your own email: %v", err)
	}
	if err := s.SetProfile("b", "Bea", ""); err != nil {
		t.Errorf("clearing the email: %v", err)
	}
}

func TestSetProfile_KeepsAnExistingSharedEmail(t *testing.T) {
	s, _ := newTestStore(t)
	// AddUser doesn't check, so an older database can hold a shared email.
	mustAdd(t, s, User{Username: "a", Email: "same@example.com"}, pw)
	mustAdd(t, s, User{Username: "b", Email: "same@example.com"}, pw)
	if err := s.SetProfile("b", "New name", "same@example.com"); err != nil {
		t.Errorf("renaming someone whose email is already shared: %v", err)
	}
}

// A link may have been sent to the old address, so changing the email ends
// it; a rename alone, or the same address respelled, doesn't.
func TestSetProfile_EmailChangeEndsLinks(t *testing.T) {
	s, _ := newTestStore(t)
	mustAdd(t, s, User{Username: "new", Email: "typo@example.com"}, "")
	mustAdd(t, s, User{Username: "old", Email: "old@example.com"}, pw)
	invite := mustLink(t, s, "new", LinkInvite)
	reset := mustLink(t, s, "old", LinkReset)

	if err := s.SetProfile("new", "New", " TYPO@example.com "); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LookupLink(invite, LinkInvite); err != nil {
		t.Errorf("invite ended by a rename and respelling: %v", err)
	}

	if err := s.SetProfile("new", "New", "right@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UseLink(invite, LinkInvite, pw); !errors.Is(err, ErrBadLink) {
		t.Errorf("invite after an email change: err = %v; want ErrBadLink", err)
	}
	if u, _ := s.GetUser("new"); !u.InviteExpiresAt.IsZero() {
		t.Errorf("invite still listed after an email change: %v", u.InviteExpiresAt)
	}

	if err := s.SetProfile("old", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UseLink(reset, LinkReset, pw+"!"); !errors.Is(err, ErrBadLink) {
		t.Errorf("reset after the email was cleared: err = %v; want ErrBadLink", err)
	}
}

func TestLinks_ExpiryIsWholeSeconds(t *testing.T) {
	s, c := newTestStore(t)
	c.t = c.t.Add(500 * time.Millisecond)
	mustAdd(t, s, User{Username: "new"}, "")
	_, exp, err := s.CreateLink("new", LinkInvite, "")
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.GetUser("new")
	if err != nil {
		t.Fatal(err)
	}
	if !exp.Equal(u.InviteExpiresAt) {
		t.Errorf("CreateLink said %v but the user says %v", exp, u.InviteExpiresAt)
	}
}

func TestNoteSignIn(t *testing.T) {
	s, c := newTestStore(t)
	mustAdd(t, s, User{Username: "jo"}, pw)
	c.advance(time.Hour)
	if err := s.NoteSignIn("jo"); err != nil {
		t.Fatal(err)
	}
	if u, _ := s.GetUser("jo"); !u.LastLoginAt.Equal(c.t) {
		t.Errorf("LastLoginAt = %v; want %v", u.LastLoginAt, c.t)
	}
	if err := s.NoteSignIn("nobody"); !errors.Is(err, ErrNoSuchUser) {
		t.Errorf("unknown user: err = %v; want ErrNoSuchUser", err)
	}
}
