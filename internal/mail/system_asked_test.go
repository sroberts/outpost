package mail

import (
	"context"
	"testing"
	"time"
)

// What someone asked for without signing in has a smaller limit of its
// own, so a stranger using up the form's share can't stop an admin's
// invites and resets; and it doesn't count against the admins' share.
func TestSendSystem_AskedForHasItsOwnLimit(t *testing.T) {
	h := newHarness(t)
	h.setUp(t)
	asked := System{To: "a@example.com", Subject: "s", Text: "t", Asked: true}
	for i := range AskedLimit {
		if err := h.svc.SendSystem(context.Background(), asked); err != nil {
			t.Fatalf("asked-for send %d: %v", i, err)
		}
	}
	if err := h.svc.SendSystem(context.Background(), asked); err == nil {
		t.Fatal("an asked-for send past its limit went through")
	}
	since := h.svc.now().Add(-24 * time.Hour)
	if n, _ := h.svc.store.sentSince(SystemRoute, since); n != 0 {
		t.Errorf("asked-for sends counted against the admins' limit: %d", n)
	}

	// An admin's send still goes, all the way to the admins' own limit.
	for i := range dailyLimit {
		if err := h.svc.SendSystem(context.Background(), System{To: "b@example.com", Subject: "s", Text: "t"}); err != nil {
			t.Fatalf("admin send %d after the form's limit was reached: %v", i, err)
		}
	}
	if err := h.svc.SendSystem(context.Background(), System{To: "b@example.com", Subject: "s", Text: "t"}); err == nil {
		t.Error("an admin send past the daily limit went through")
	}
	if want := AskedLimit + dailyLimit; len(h.sent) != want {
		t.Errorf("sent %d; want %d", len(h.sent), want)
	}
}
