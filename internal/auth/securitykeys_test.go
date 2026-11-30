package auth

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func init() {
	RecoveryParams = testParams
}

func testKey(id string) SecurityKey {
	return SecurityKey{Name: "YubiKey " + id, CredentialID: []byte("cred-" + id), PublicKey: []byte("cose-" + id),
		SignCount: 3, AAGUID: make([]byte, 16), Transports: []string{"usb", "nfc"}, BackupEligible: true}
}

func TestSecurityKeys_AddListUseRemove(t *testing.T) {
	s, clk := newTestStore(t)
	if err := s.AddUser(User{Username: "alice"}, ""); err != nil {
		t.Fatal(err)
	}
	first, err := s.AddSecurityKey("alice", testKey("a"))
	if err != nil || !first {
		t.Fatalf("first key: first=%v err=%v", first, err)
	}
	first, err = s.AddSecurityKey("alice", testKey("b"))
	if err != nil || first {
		t.Fatalf("second key: first=%v err=%v", first, err)
	}
	if _, err := s.AddSecurityKey("alice", testKey("a")); !errors.Is(err, ErrKeyExists) {
		t.Errorf("same credential again: %v", err)
	}
	if err := s.AddUser(User{Username: "bob"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddSecurityKey("bob", testKey("a")); !errors.Is(err, ErrKeyExists) {
		t.Errorf("someone else's credential: %v", err)
	}
	if _, err := s.AddSecurityKey("alice", SecurityKey{Name: "bad\nname", CredentialID: []byte("x"), PublicKey: []byte("y")}); err == nil {
		t.Error("a name with a newline was accepted")
	}

	keys, err := s.SecurityKeys("alice")
	if err != nil || len(keys) != 2 {
		t.Fatalf("keys = %v, %v", keys, err)
	}
	k := keys[0]
	if k.Name != "YubiKey a" || string(k.CredentialID) != "cred-a" || k.SignCount != 3 || !k.BackupEligible ||
		strings.Join(k.Transports, ",") != "usb,nfc" || !k.LastUsedAt.IsZero() || len(k.AAGUID) != 16 {
		t.Errorf("stored key = %+v", k)
	}
	if u, _ := s.GetUser("alice"); u.SecurityKeys != 2 {
		t.Errorf("SecurityKeys = %d", u.SecurityKeys)
	}

	clk.advance(time.Minute)
	if err := s.RecordKeyUse("alice", []byte("cred-a"), 9, true); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordKeyUse("bob", []byte("cred-a"), 10, true); !errors.Is(err, ErrNoSuchKey) {
		t.Errorf("bob recorded use of alice's key: %v", err)
	}
	keys, _ = s.SecurityKeys("alice")
	if keys[0].SignCount != 9 || !keys[0].BackupState || keys[0].LastUsedAt.IsZero() {
		t.Errorf("after use = %+v", keys[0])
	}

	if _, err := s.RemoveSecurityKey("bob", keys[0].ID); !errors.Is(err, ErrNoSuchKey) {
		t.Errorf("bob removed alice's key: %v", err)
	}
	if _, err := s.NewRecoveryCodes("alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RemoveSecurityKey("alice", keys[0].ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.RecoveryCodesLeft("alice"); n != RecoveryCodeCount {
		t.Errorf("codes went with a key that wasn't the last: %d", n)
	}
	if _, err := s.RemoveSecurityKey("alice", keys[1].ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.RecoveryCodesLeft("alice"); n != 0 {
		t.Errorf("%d codes left with no key", n)
	}
}

// Codes are kept only as argon2id hashes, and each works once.
func TestRecoveryCodes_HashedAndSingleUse(t *testing.T) {
	s, _ := newTestStore(t)
	if err := s.AddUser(User{Username: "alice"}, ""); err != nil {
		t.Fatal(err)
	}
	codes, err := s.NewRecoveryCodes("alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != RecoveryCodeCount {
		t.Fatalf("%d codes", len(codes))
	}
	seen := map[string]bool{}
	for _, c := range codes {
		if len(c) != recoveryLen || strings.Trim(c, recoveryAlphabet) != "" || seen[c] {
			t.Errorf("code %q", c)
		}
		seen[c] = true
	}
	if got := FormatRecoveryCode(codes[0]); len(got) != 11 || got[5] != '-' {
		t.Errorf("formatted %q", got)
	}

	rows, err := s.db.Query(`SELECT code_hash FROM recovery_codes`)
	if err != nil {
		t.Fatal(err)
	}
	var hashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			t.Fatal(err)
		}
		hashes = append(hashes, h)
	}
	rows.Close()
	for _, h := range hashes {
		if !strings.HasPrefix(h, "$argon2id$") {
			t.Errorf("stored %q, not an argon2id hash", h)
		}
		for _, c := range codes {
			if strings.Contains(h, c) {
				t.Errorf("a code is stored as typed")
			}
		}
	}

	left, err := s.UseRecoveryCode("alice", " "+strings.ToUpper(FormatRecoveryCode(codes[2]))+" ")
	if err != nil || left != RecoveryCodeCount-1 {
		t.Fatalf("use = %d, %v", left, err)
	}
	if _, err := s.UseRecoveryCode("alice", codes[2]); !errors.Is(err, ErrBadRecoveryCode) {
		t.Errorf("second use: %v", err)
	}
	if _, err := s.UseRecoveryCode("alice", "2345678abc"); !errors.Is(err, ErrBadRecoveryCode) {
		t.Errorf("made-up code: %v", err)
	}
	if err := s.AddUser(User{Username: "bob"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UseRecoveryCode("bob", codes[3]); !errors.Is(err, ErrBadRecoveryCode) {
		t.Errorf("bob used alice's code: %v", err)
	}
	fresh, err := s.NewRecoveryCodes("alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UseRecoveryCode("alice", codes[3]); !errors.Is(err, ErrBadRecoveryCode) {
		t.Errorf("a replaced code still works: %v", err)
	}
	if _, err := s.UseRecoveryCode("alice", fresh[0]); err != nil {
		t.Errorf("a new code: %v", err)
	}
}

// A reset takes the keys and codes and ends everything that lets the user in
// without their password, as a password change does.
func TestResetSecondFactor_EndsAccess(t *testing.T) {
	s, _ := newTestStore(t)
	if err := s.AddUser(User{Username: "alice"}, "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddSecurityKey("alice", testKey("a")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NewRecoveryCodes("alice"); err != nil {
		t.Fatal(err)
	}
	sess, err := s.CreateSession("alice", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := s.CreateAccessToken("alice", "script", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	keys, sessions, tokens, err := s.ResetSecondFactor("alice")
	if err != nil || keys != 1 || sessions != 1 || tokens != 1 {
		t.Fatalf("reset = %d keys, %d sessions, %d tokens, %v", keys, sessions, tokens, err)
	}
	if _, _, err := s.LookupSession(sess); !errors.Is(err, ErrNoSuchSession) {
		t.Errorf("session after reset: %v", err)
	}
	if _, _, err := s.LookupAccessToken(tok); !errors.Is(err, ErrNoSuchAccessToken) {
		t.Errorf("token after reset: %v", err)
	}
	if n, _ := s.RecoveryCodesLeft("alice"); n != 0 {
		t.Errorf("%d codes after reset", n)
	}
	if u, _ := s.GetUser("alice"); u.SecurityKeys != 0 {
		t.Errorf("%d keys after reset", u.SecurityKeys)
	}
	if _, err := s.Authenticate("alice", "correct horse battery"); err != nil {
		t.Errorf("the password stopped working: %v", err)
	}
}

func TestRequire2FA(t *testing.T) {
	s, _ := newTestStore(t)
	if err := s.AddUser(User{Username: "alice"}, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRequire2FA("alice", true); err != nil {
		t.Fatal(err)
	}
	if u, _ := s.GetUser("alice"); !u.Require2FA {
		t.Error("not required after SetRequire2FA on")
	}
	users, _ := s.ListUsers()
	if !users[0].Require2FA {
		t.Error("ListUsers doesn't say so")
	}
	if err := s.SetRequire2FA("alice", false); err != nil {
		t.Fatal(err)
	}
	if u, _ := s.GetUser("alice"); u.Require2FA {
		t.Error("still required after off")
	}
	if err := s.SetRequire2FA("nobody", true); !errors.Is(err, ErrNoSuchUser) {
		t.Errorf("unknown user: %v", err)
	}
}

// Removing a user takes their keys and codes with them.
func TestSecurityKeys_GoWithTheirUser(t *testing.T) {
	s, _ := newTestStore(t)
	for _, n := range []string{"alice", "admin"} {
		if err := s.AddUser(User{Username: n, Admin: n == "admin"}, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.AddSecurityKey("alice", testKey("a")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NewRecoveryCodes("alice"); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveUser("alice"); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"security_keys", "recovery_codes"} {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s has %d rows after the user went (%v)", table, n, err)
		}
	}
	// And the credential can be added again, by someone else.
	if _, err := s.AddSecurityKey("admin", testKey("a")); err != nil {
		t.Errorf("credential freed by the removal: %v", err)
	}
}

// An auth.db from before security keys upgrades in place: its users keep
// everything, read as not required, and the new tables appear.
func TestOpen_MigratesABeforeKeysDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	// The users table as it was, and a user in it.
	if _, err := db.Exec(`
CREATE TABLE users (
    id            INTEGER PRIMARY KEY,
    username      TEXT NOT NULL UNIQUE,
    display_name  TEXT NOT NULL DEFAULT '',
    email         TEXT NOT NULL DEFAULT '',
    password_hash TEXT NOT NULL DEFAULT '',
    is_admin      INTEGER NOT NULL DEFAULT 0,
    disabled      INTEGER NOT NULL DEFAULT 0,
    created_at    INTEGER NOT NULL,
    last_login_at INTEGER NOT NULL DEFAULT 0,
    tailnet_login TEXT NOT NULL DEFAULT ''
);
INSERT INTO users (username, display_name, is_admin, created_at) VALUES ('alice', 'Alice', 1, 1700000000);`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(path)
	if err != nil {
		t.Fatalf("open the old database: %v", err)
	}
	defer s.Close()
	s.Params = testParams
	u, err := s.GetUser("alice")
	if err != nil || u.DisplayName != "Alice" || !u.Admin || u.Require2FA || u.SecurityKeys != 0 {
		t.Fatalf("alice after the upgrade = %+v, %v", u, err)
	}
	if _, err := s.AddSecurityKey("alice", testKey("a")); err != nil {
		t.Errorf("add a key after the upgrade: %v", err)
	}
	if _, err := s.NewRecoveryCodes("alice"); err != nil {
		t.Errorf("make codes after the upgrade: %v", err)
	}
	if err := s.SetRequire2FA("alice", true); err != nil {
		t.Errorf("require a key after the upgrade: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// Opening it again changes nothing.
	s2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	if u, _ := s2.GetUser("alice"); !u.Require2FA || u.SecurityKeys != 1 {
		t.Errorf("after reopening = %+v", u)
	}
}

// The snapshot taken before a self-update holds keys and codes too: losing
// them in a rollback would lock their owners out.
func TestSnapshot_KeepsSecurityKeys(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "auth.db")
	s, err := Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Params = testParams
	if err := s.AddUser(User{Username: "alice"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddSecurityKey("alice", testKey("a")); err != nil {
		t.Fatal(err)
	}
	codes, err := s.NewRecoveryCodes("alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetRequire2FA("alice", true); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "snap.db")
	if err := Snapshot(src, dst); err != nil {
		t.Fatal(err)
	}
	c, err := Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if u, _ := c.GetUser("alice"); u.SecurityKeys != 1 || !u.Require2FA {
		t.Errorf("snapshot's alice = %+v", u)
	}
	if _, err := c.UseRecoveryCode("alice", codes[0]); err != nil {
		t.Errorf("a code in the snapshot: %v", err)
	}
}
