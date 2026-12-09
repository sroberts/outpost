package mail

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSendSystem_FromTheOutpostAddress(t *testing.T) {
	h := newHarness(t, "yarr")
	if err := h.svc.SendSystem(context.Background(), System{To: "alex@example.com", Subject: "x", Text: "y"}); !errors.Is(err, ErrNotReady) {
		t.Fatalf("with no account: %v; want ErrNotReady", err)
	}
	h.setUp(t)
	err := h.svc.SendSystem(context.Background(), System{
		To: "alex@example.com", Subject: "You're invited to Home", Text: "Open this link: https://home.example/welcome?t=abc",
		FromName: "Home", ReplyTo: "scott@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.sent) != 1 {
		t.Fatalf("sent %d messages; want 1", len(h.sent))
	}
	m := h.sent[0]
	if len(m.to) != 1 || m.to[0] != "alex@example.com" {
		t.Errorf("envelope to %v", m.to)
	}
	for _, want := range []string{
		"From: \"Home\" <Scott.Roberts+outpost@gmail.com>",
		"Reply-To: <scott@example.com>",
		"To: <alex@example.com>",
	} {
		if !strings.Contains(m.msg, want) {
			t.Errorf("message lacks %q:\n%s", want, m.msg)
		}
	}
}

// Its sends count against a daily limit of their own, apart from any app's.
func TestSendSystem_DailyLimit(t *testing.T) {
	h := newHarness(t, "yarr")
	h.setUp(t)
	for i := range dailyLimit {
		if err := h.svc.SendSystem(context.Background(), System{To: "a@example.com", Subject: "s", Text: "t"}); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	if err := h.svc.SendSystem(context.Background(), System{To: "a@example.com", Subject: "s", Text: "t"}); err == nil {
		t.Fatal("a send past the daily limit went through")
	}
	if n, _ := h.svc.store.sentSince("yarr", h.svc.now().Add(-24*time.Hour)); n != 0 {
		t.Errorf("Outpost's sends counted against yarr: %d", n)
	}
}

func TestSendSystem_RefusesAListOrAHeader(t *testing.T) {
	h := newHarness(t)
	h.setUp(t)
	for _, to := range []string{"a@example.com, b@example.com", "a@example.com\r\nBcc: b@example.com", ""} {
		if err := h.svc.SendSystem(context.Background(), System{To: to, Subject: "s", Text: "t"}); err == nil {
			t.Errorf("To %q was sent", to)
		}
	}
	if len(h.sent) != 0 {
		t.Errorf("sent %d", len(h.sent))
	}
}
