package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
)

// `outpost user 2fa reset` takes a user's keys and codes away and ends their
// sessions and access tokens, as endUserAccess does for a password change.
func TestUserCLI_2FAResetEndsAccess(t *testing.T) {
	home, as := userDaemon(t)
	if err := as.AddUser(auth.User{Username: "alice"}, cliPassword); err != nil {
		t.Fatal(err)
	}
	if _, err := as.AddSecurityKey("alice", auth.SecurityKey{Name: "key", CredentialID: []byte("c"), PublicKey: []byte("p")}); err != nil {
		t.Fatal(err)
	}
	if _, err := as.NewRecoveryCodes("alice"); err != nil {
		t.Fatal(err)
	}
	sess, err := as.CreateSession("alice", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := as.CreateAccessToken("alice", "script", nil, 0)
	if err != nil {
		t.Fatal(err)
	}

	out, _, err := runCLI(t, home, "user", "2fa", "reset", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "removed 1 security key(s)") || !strings.Contains(out, "ended 1 sign-in(s)") || !strings.Contains(out, "revoked 1 access token(s)") {
		t.Errorf("output = %q", out)
	}
	if u, _ := as.GetUser("alice"); u.SecurityKeys != 0 {
		t.Errorf("%d keys after a reset", u.SecurityKeys)
	}
	if n, _ := as.RecoveryCodesLeft("alice"); n != 0 {
		t.Errorf("%d codes after a reset", n)
	}
	if _, _, err := as.LookupSession(sess); !errors.Is(err, auth.ErrNoSuchSession) {
		t.Errorf("session after a reset: %v", err)
	}
	if _, _, err := as.LookupAccessToken(tok); !errors.Is(err, auth.ErrNoSuchAccessToken) {
		t.Errorf("token after a reset: %v", err)
	}
	if _, _, err := runCLI(t, home, "user", "2fa", "reset", "nobody"); err == nil {
		t.Error("reset of an unknown user succeeded")
	}
}

func TestUserCLI_2FARequireAndList(t *testing.T) {
	home, as := userDaemon(t)
	for _, n := range []string{"alice", "bob", "carol"} {
		if err := as.AddUser(auth.User{Username: n}, cliPassword); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := as.AddSecurityKey("bob", auth.SecurityKey{Name: "key", CredentialID: []byte("c"), PublicKey: []byte("p")}); err != nil {
		t.Fatal(err)
	}
	out, _, err := runCLI(t, home, "user", "2fa", "require", "alice")
	if err != nil || !strings.Contains(out, "alice now needs a security key") {
		t.Fatalf("require = %q, %v", out, err)
	}
	if u, _ := as.GetUser("alice"); !u.Require2FA {
		t.Error("alice isn't required after require")
	}

	out, _, err = runCLI(t, home, "user", "list")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if !strings.HasSuffix(strings.TrimSpace(lines[0]), "SECURITY KEYS") {
		t.Errorf("header = %q", lines[0])
	}
	for i, want := range map[int]string{1: "required, none yet", 2: "1 key", 3: "-"} {
		if !strings.HasSuffix(strings.TrimSpace(lines[i]), want) {
			t.Errorf("row %d = %q; want it to end %q", i, lines[i], want)
		}
	}

	if out, _, err := runCLI(t, home, "user", "2fa", "unrequire", "alice"); err != nil || !strings.Contains(out, "no longer needs") {
		t.Errorf("unrequire = %q, %v", out, err)
	}
	if u, _ := as.GetUser("alice"); u.Require2FA {
		t.Error("alice is still required after unrequire")
	}
	if _, _, err := runCLI(t, home, "user", "2fa", "sometimes", "alice"); err == nil {
		t.Error("an unknown 2fa verb was accepted")
	}
	if _, _, err := runCLI(t, home, "user", "2fa", "reset"); err == nil {
		t.Error("reset with no user was accepted")
	}
}
