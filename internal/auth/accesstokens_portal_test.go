package auth

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

// A token's last use keeps the address it came from, and a new address is
// recorded at once rather than waiting out the hour (#105).
func TestTouchAccessTokenFrom_KeepsTheAddress(t *testing.T) {
	s, c := newTestStore(t)
	mustAdd(t, s, User{Username: "alice"}, "")
	secret, _, err := s.CreateAccessToken("alice", "laptop", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	look := func() AccessToken {
		t.Helper()
		tok, _, err := s.LookupAccessToken(secret)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}

	if err := s.TouchAccessTokenFrom(look(), "100.64.0.1"); err != nil {
		t.Fatal(err)
	}
	first := look()
	if first.LastUsedIP != "100.64.0.1" || first.LastUsedAt.IsZero() {
		t.Fatalf("after first use: %q at %v", first.LastUsedIP, first.LastUsedAt)
	}
	c.advance(time.Minute)
	if err := s.TouchAccessTokenFrom(first, "100.64.0.1"); err != nil {
		t.Fatal(err)
	}
	if got := look(); !got.LastUsedAt.Equal(first.LastUsedAt) {
		t.Error("the same address within the hour was written again")
	}
	if err := s.TouchAccessTokenFrom(first, "100.64.0.2"); err != nil {
		t.Fatal(err)
	}
	got := look()
	if got.LastUsedIP != "100.64.0.2" || !got.LastUsedAt.After(first.LastUsedAt) {
		t.Errorf("a new address = %q at %v; want it and the time moved", got.LastUsedIP, got.LastUsedAt)
	}
	list, err := s.ListAccessTokens("alice")
	if err != nil || len(list) != 1 || list[0].LastUsedIP != "100.64.0.2" {
		t.Errorf("listed %+v, %v", list, err)
	}
}

// One user can revoke only their own tokens, and not an OAuth grant's.
func TestRevokeUserAccessToken_OnlyTheirOwn(t *testing.T) {
	s, _ := newTestStore(t)
	mustAdd(t, s, User{Username: "alice"}, "")
	mustAdd(t, s, User{Username: "bob"}, "")
	_, bobs, err := s.CreateAccessToken("bob", "script", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, alices, err := s.CreateAccessToken("alice", "laptop", nil, 0)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.RevokeUserAccessToken("alice", bobs.ID); !errors.Is(err, ErrNoSuchAccessToken) {
		t.Errorf("alice revoking bob's token = %v; want no such token", err)
	}
	if list, _ := s.ListAccessTokens("bob"); len(list) != 1 {
		t.Error("bob's token is gone")
	}
	got, err := s.RevokeUserAccessToken("alice", alices.ID)
	if err != nil || got.Name != "laptop" {
		t.Fatalf("alice revoking her own = %+v, %v", got, err)
	}
	if list, _ := s.ListAccessTokens("alice"); len(list) != 0 {
		t.Error("alice's token is still listed")
	}
}

// Rotating gives a new secret with the same name, apps, reach and lifetime,
// and leaves the old one working only for the grace period.
func TestRotateAccessToken(t *testing.T) {
	s, c := newTestStore(t)
	mustAdd(t, s, User{Username: "alice"}, "")
	mustAdd(t, s, User{Username: "bob"}, "")
	oldSecret, old, err := s.CreateInternetAccessToken("alice", "phone", "sous", 90*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	c.advance(10 * 24 * time.Hour)

	if _, _, _, err := s.RotateAccessToken("bob", old.ID, time.Hour); !errors.Is(err, ErrNoSuchAccessToken) {
		t.Errorf("bob rotating alice's token = %v; want no such token", err)
	}

	secret, nt, was, err := s.RotateAccessToken("alice", old.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if secret == oldSecret || nt.ID == old.ID {
		t.Fatal("rotation gave back the same token")
	}
	if nt.Name != "phone" || !reflect.DeepEqual(nt.Apps, []string{"sous"}) || !nt.Internet {
		t.Errorf("new token = %+v; want the old one's name, apps and reach", nt)
	}
	if want := c.now().Add(90 * 24 * time.Hour); !nt.ExpiresAt.Equal(want) {
		t.Errorf("new token expires %v; want %v, the old lifetime from now", nt.ExpiresAt, want)
	}
	if want := c.now().Add(time.Hour); !was.ExpiresAt.Equal(want) {
		t.Errorf("old token now expires %v; want %v", was.ExpiresAt, want)
	}
	if _, _, err := s.LookupAccessToken(oldSecret); err != nil {
		t.Errorf("old token during the grace: %v", err)
	}
	// Replaced, it can't be rotated again: that would make a second live
	// replacement, its lifetime worked out from the shortened one.
	if _, _, _, err := s.RotateAccessToken("alice", old.ID, time.Hour); !errors.Is(err, ErrTokenRotated) {
		t.Errorf("rotating a replaced token = %v; want ErrTokenRotated", err)
	}
	if was.RotatedTo != nt.ID {
		t.Errorf("old token's RotatedTo = %d; want %d", was.RotatedTo, nt.ID)
	}
	listed, err := s.ListAccessTokens("alice")
	if err != nil || len(listed) != 2 || listed[0].RotatedTo != nt.ID || listed[1].RotatedTo != 0 {
		t.Errorf("listed after rotating: %+v, %v", listed, err)
	}
	if _, _, again, err := s.RotateAccessToken("alice", nt.ID, time.Hour); err != nil || again.RotatedTo == 0 {
		t.Errorf("rotating the replacement = %+v, %v; want it rotated in turn", again, err)
	}
	if _, _, err := s.LookupAccessToken(secret); err != nil {
		t.Errorf("new token: %v", err)
	}
	c.advance(time.Hour)
	if _, _, err := s.LookupAccessToken(oldSecret); !errors.Is(err, ErrNoSuchAccessToken) {
		t.Errorf("old token after the grace = %v", err)
	}
	if _, _, _, err := s.RotateAccessToken("alice", old.ID, time.Hour); !errors.Is(err, ErrNoSuchAccessToken) {
		t.Errorf("rotating an expired token = %v; want no such token", err)
	}

	// One that never expires gets a replacement that doesn't either, and one
	// due to expire within the grace keeps its own date.
	_, forever, err := s.CreateAccessToken("alice", "server", []string{"yarr", "sous"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, nt, _, err := s.RotateAccessToken("alice", forever.ID, time.Hour); err != nil || !nt.ExpiresAt.IsZero() {
		t.Errorf("rotating a token that never expires = %+v, %v", nt, err)
	}
	_, soon, err := s.CreateAccessToken("alice", "soon", nil, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, was, err := s.RotateAccessToken("alice", soon.ID, time.Hour); err != nil || !was.ExpiresAt.Equal(soon.ExpiresAt) {
		t.Errorf("rotating a token due in 10m left it expiring %v (%v); want %v", was.ExpiresAt, err, soon.ExpiresAt)
	}
}
