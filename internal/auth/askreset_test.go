package auth

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// A link an admin made, at the portal or the CLI, isn't replaced by one
// asked for with "Forgot your password?", which anyone can do for anyone.
func TestAskReset_LeavesAnAdminsLinkAlone(t *testing.T) {
	for _, by := range []string{"scott", ""} {
		s, c := newTestStore(t)
		mustAdd(t, s, User{Username: "alex"}, pw)
		admin, _, err := s.CreateLink("alex", LinkReset, by)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.AskReset("alex"); !errors.Is(err, ErrLinkHeld) {
			t.Fatalf("by %q: AskReset = %v; want ErrLinkHeld", by, err)
		}
		if _, err := s.LookupLink(admin, LinkReset); err != nil {
			t.Errorf("by %q: the admin's link stopped working: %v", by, err)
		}

		// Once it has expired, there's nothing to keep.
		c.advance(ResetTTL)
		tok, _, err := s.AskReset("alex")
		if err != nil {
			t.Fatalf("by %q: after the admin's link expired: %v", by, err)
		}
		if _, err := s.LookupLink(tok, LinkReset); err != nil {
			t.Errorf("by %q: the asked-for link doesn't work: %v", by, err)
		}
	}
}

// One asked-for link replaces another, and an admin's replaces it.
func TestAskReset_ReplacesOnlyWhatWasAskedFor(t *testing.T) {
	s, _ := newTestStore(t)
	mustAdd(t, s, User{Username: "alex"}, pw)
	first, _, err := s.AskReset("alex")
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := s.AskReset("alex")
	if err != nil {
		t.Fatalf("a second asked-for link: %v", err)
	}
	if _, err := s.LookupLink(first, LinkReset); !errors.Is(err, ErrBadLink) {
		t.Errorf("the first asked-for link still works: %v", err)
	}
	admin := mustLink(t, s, "alex", LinkReset)
	if _, err := s.LookupLink(second, LinkReset); !errors.Is(err, ErrBadLink) {
		t.Errorf("an admin's link didn't replace the asked-for one: %v", err)
	}
	if _, _, err := s.AskReset("alex"); !errors.Is(err, ErrLinkHeld) {
		t.Errorf("AskReset over the admin's link = %v; want ErrLinkHeld", err)
	}
	if _, err := s.LookupLink(admin, LinkReset); err != nil {
		t.Errorf("the admin's link: %v", err)
	}
}

// AskReset is CreateLink's checks too: no reset for someone with no
// password or who is turned off.
func TestAskReset_KeepsCreateLinksChecks(t *testing.T) {
	s, _ := newTestStore(t)
	mustAdd(t, s, User{Username: "newbie"}, "")
	mustAdd(t, s, User{Username: "off"}, pw)
	if err := s.SetDisabled("off", true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"newbie", "off", "nobody"} {
		if _, _, err := s.AskReset(name); err == nil {
			t.Errorf("AskReset(%s) made a link", name)
		}
	}
}

// A link from before the asked column was added was made by an admin, so
// after the upgrade the form leaves it alone.
func TestOpen_MigratesABeforeAskedLinksDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	exp := time.Now().Add(time.Hour).Unix()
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
    last_login_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE user_links (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    token_hash TEXT NOT NULL UNIQUE,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    purpose    TEXT NOT NULL,
    created_by TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    UNIQUE (user_id, purpose)
);
INSERT INTO users (id, username, password_hash, created_at) VALUES (1, 'alice', 'x', 1700000000);
INSERT INTO user_links (token_hash, user_id, purpose, created_by, created_at, expires_at)
VALUES ('h', 1, 'reset', '', 1700000000, ?);`, exp); err != nil {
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
	if _, _, err := s.AskReset("alice"); !errors.Is(err, ErrLinkHeld) {
		t.Errorf("AskReset over a link from before the upgrade = %v; want ErrLinkHeld", err)
	}
}
