package push

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/bus"
)

type testBusGate struct{}

func (testBusGate) MayReceive(string, string) bool          { return true }
func (testBusGate) SignIns(string) (map[string]bool, error) { return map[string]bool{"s1": true}, nil }
func (testBusGate) Navigate(service, path string) string {
	return "https://portal.example/.outpost/push/open?app=" + service + "&path=" + path
}

func TestPush_BusSubscriberDeliversAndDedupes(t *testing.T) {
	var hits atomic.Int32
	ps := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	defer ps.Close()

	svc, err := Open(Options{
		Path:    filepath.Join(t.TempDir(), "push.db"),
		Listen:  "127.0.0.1:47903",
		Subject: "mailto:ops@example.com",
		Logf:    t.Logf,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	svc.allow = func(*url.URL) (string, bool) { return "test", true }
	svc.SetGate(testBusGate{})

	// Generate a valid P-256 subscription keypair for testing.
	k, err := newVAPIDKey()
	if err != nil {
		t.Fatal(err)
	}
	p256 := k.public()
	auth := base64.RawURLEncoding.EncodeToString(make([]byte, 16))
	if err := svc.Subscribe("alice", "s1", ps.URL+"/sub/1", p256, auth, "test-agent"); err != nil {
		t.Fatal(err)
	}

	b, err := bus.Open(bus.Options{
		DataDir: t.TempDir(),
		Listen:  "127.0.0.1:0",
		AckWait: 2 * time.Second,
		Logf:    t.Logf,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go svc.Run(ctx)
	go func() { _ = svc.RunBus(ctx, b) }()

	// Wait briefly for the subscriber to bind.
	time.Sleep(100 * time.Millisecond)

	// Publish a notification event on the bus.
	ev := bus.Event{
		SpecVersion:     "1.0",
		ID:              "notif-evt-1",
		Source:          "outpost/domestique",
		Type:            "outpost.domestique.notification.created.v1",
		Time:            time.Now().UTC(),
		DataContentType: "application/json",
		OutpostUser:     "alice",
		Data:            json.RawMessage(`{"title":"Workout moved","body":"Moved to Tuesday","path":"/workouts/1"}`),
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	// Publish twice with different Nats-Msg-Ids to prove consumer-side CloudEvents id dedupe!
	if _, err := b.JetStream().Publish(ctx, "outpost.domestique.notification.created", raw); err != nil {
		t.Fatal(err)
	}
	if _, err := b.JetStream().Publish(ctx, "outpost.domestique.notification.created", raw); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if hits.Load() >= 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Allow a short window to verify the duplicate is NOT delivered a second time.
	time.Sleep(250 * time.Millisecond)
	if got := hits.Load(); got != 1 {
		t.Fatalf("push service received %d deliveries, want exactly 1 (deduped)", got)
	}
}

// A notification consumed before the gateway has set the gate must wait and
// be redelivered, not burn through every delivery attempt at once and land
// in the dead-letter queue.
func TestPush_BusSubscriberDefersUntilGateIsSet(t *testing.T) {
	old := busRetryDelay
	busRetryDelay = 200 * time.Millisecond
	t.Cleanup(func() { busRetryDelay = old })

	var hits atomic.Int32
	ps := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	defer ps.Close()

	svc, err := Open(Options{
		Path:    filepath.Join(t.TempDir(), "push.db"),
		Listen:  "127.0.0.1:47903",
		Subject: "mailto:ops@example.com",
		Logf:    t.Logf,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	svc.allow = func(*url.URL) (string, bool) { return "test", true }

	k, err := newVAPIDKey()
	if err != nil {
		t.Fatal(err)
	}
	auth := base64.RawURLEncoding.EncodeToString(make([]byte, 16))
	if err := svc.Subscribe("alice", "s1", ps.URL+"/sub/1", k.public(), auth, "test-agent"); err != nil {
		t.Fatal(err)
	}

	b, err := bus.Open(bus.Options{
		DataDir:    t.TempDir(),
		Listen:     "127.0.0.1:0",
		AckWait:    2 * time.Second,
		MaxDeliver: 5,
		Logf:       t.Logf,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go svc.Run(ctx)
	busDone := make(chan struct{})
	go func() {
		defer close(busDone)
		_ = svc.RunBus(ctx, b)
	}()

	ev := bus.Event{
		SpecVersion: "1.0",
		ID:          "notif-before-gate",
		Source:      "outpost/domestique",
		Type:        "outpost.domestique.notification.created.v1",
		OutpostUser: "alice",
		Data:        json.RawMessage(`{"title":"Early","body":"Before the gateway"}`),
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.JetStream().Publish(ctx, "outpost.domestique.notification.created", raw); err != nil {
		t.Fatal(err)
	}

	// Long enough for five immediate naks, short of five delayed ones.
	time.Sleep(500 * time.Millisecond)
	svc.SetGate(testBusGate{})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && hits.Load() == 0 {
		time.Sleep(50 * time.Millisecond)
	}
	if hits.Load() != 1 {
		t.Fatalf("push service received %d deliveries, want 1 once the gate was set", hits.Load())
	}
	dlq, err := b.DLQList(ctx, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(dlq) != 0 {
		t.Fatalf("notification was dead-lettered: %+v", dlq)
	}

	cancel()
	select {
	case <-busDone:
	case <-time.After(10 * time.Second):
		t.Fatal("RunBus did not return after its context ended")
	}
}

// Event ids are each app's own to choose, so two apps that both number their
// events from 1 must each get their notification delivered: the dedupe is
// per app, not across the bus.
func TestPush_BusDedupeIsPerApp(t *testing.T) {
	var hits atomic.Int32
	ps := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	defer ps.Close()

	svc, err := Open(Options{
		Path:    filepath.Join(t.TempDir(), "push.db"),
		Listen:  "127.0.0.1:47903",
		Subject: "mailto:ops@example.com",
		Logf:    t.Logf,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	svc.allow = func(*url.URL) (string, bool) { return "test", true }
	svc.SetGate(testBusGate{})

	k, err := newVAPIDKey()
	if err != nil {
		t.Fatal(err)
	}
	auth := base64.RawURLEncoding.EncodeToString(make([]byte, 16))
	if err := svc.Subscribe("alice", "s1", ps.URL+"/sub/1", k.public(), auth, "test-agent"); err != nil {
		t.Fatal(err)
	}

	b, err := bus.Open(bus.Options{
		DataDir: t.TempDir(),
		Listen:  "127.0.0.1:0",
		AckWait: 2 * time.Second,
		Logf:    t.Logf,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go svc.Run(ctx)
	go func() { _ = svc.RunBus(ctx, b) }()

	for _, app := range []string{"alpha", "beta"} {
		ev := bus.Event{
			SpecVersion: "1.0",
			ID:          "1",
			Source:      "outpost/" + app,
			Type:        "outpost." + app + ".notification.created.v1",
			OutpostUser: "alice",
			Data:        json.RawMessage(`{"title":"Hello","body":"From ` + app + `"}`),
		}
		raw, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.JetStream().Publish(ctx, "outpost."+app+".notification.created", raw); err != nil {
			t.Fatal(err)
		}
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && hits.Load() < 2 {
		time.Sleep(50 * time.Millisecond)
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("push service received %d deliveries, want 2 (one per app)", got)
	}
}
