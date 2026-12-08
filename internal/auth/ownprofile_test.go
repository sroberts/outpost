package auth

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

// An email someone sets themselves can't claim a tailnet login: anyone could
// type another person's. Once an admin saves it, it counts again.
func TestSetOwnProfile_EmailDoesntMatchATailnetLoginUntilAnAdminSavesIt(t *testing.T) {
	s, _ := newTestStore(t)
	mustAdd(t, s, User{Username: "bob"}, pw)

	if err := s.SetOwnProfile("bob", "Bob", "alice@example.com"); err != nil {
		t.Fatal(err)
	}
	b, err := s.GetUser("bob")
	if err != nil {
		t.Fatal(err)
	}
	if !b.EmailSelfSet || b.Email != "alice@example.com" {
		t.Fatalf("after SetOwnProfile: email %q, self-set %v", b.Email, b.EmailSelfSet)
	}
	if _, err := s.UserForTailnetLogin("alice@example.com"); !errors.Is(err, ErrNoSuchUser) {
		t.Fatalf("a self-set email matched a tailnet login: %v", err)
	}

	// Changing only the name leaves the email as it stood: still theirs.
	if err := s.SetOwnProfile("bob", "Robert", "alice@example.com"); err != nil {
		t.Fatal(err)
	}
	if b, _ := s.GetUser("bob"); !b.EmailSelfSet {
		t.Error("a name change confirmed the self-set email")
	}

	if err := s.SetProfile("bob", "Robert", "alice@example.com"); err != nil {
		t.Fatal(err)
	}
	if b, _ := s.GetUser("bob"); b.EmailSelfSet {
		t.Error("an admin's save left the email marked self-set")
	}
	u, err := s.UserForTailnetLogin("alice@example.com")
	if err != nil || u.Username != "bob" {
		t.Fatalf("after an admin's save: %v, %q", err, u.Username)
	}

	// A name change of their own doesn't undo the admin's say-so.
	if err := s.SetOwnProfile("bob", "Bob", "alice@example.com"); err != nil {
		t.Fatal(err)
	}
	if b, _ := s.GetUser("bob"); b.EmailSelfSet {
		t.Error("a name change took back the admin's confirmation")
	}
	// Clearing it leaves nothing to mark.
	if err := s.SetOwnProfile("bob", "Bob", ""); err != nil {
		t.Fatal(err)
	}
	if b, _ := s.GetUser("bob"); b.EmailSelfSet || b.Email != "" {
		t.Errorf("after clearing: email %q, self-set %v", b.Email, b.EmailSelfSet)
	}
}

func TestSetOwnProfile_TakenEmailIsErrEmailTaken(t *testing.T) {
	s, _ := newTestStore(t)
	mustAdd(t, s, User{Username: "a", Email: "a@example.com"}, pw)
	mustAdd(t, s, User{Username: "b"}, pw)
	if err := s.SetOwnProfile("b", "", "A@example.com"); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("got %v; want ErrEmailTaken", err)
	}
}

// Every email in an older database was set by an admin or the CLI, so each
// keeps matching its tailnet login after the upgrade.
func TestOpen_MigratesABeforeOwnEmailDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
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
    tailnet_login TEXT NOT NULL DEFAULT '',
    require_2fa   INTEGER NOT NULL DEFAULT 0
);
INSERT INTO users (username, email, created_at) VALUES ('alice', 'alice@example.com', 1700000000);`); err != nil {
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
	u, err := s.UserForTailnetLogin("alice@example.com")
	if err != nil || u.Username != "alice" || u.EmailSelfSet {
		t.Fatalf("alice after the upgrade = %+v, %v", u, err)
	}
}
