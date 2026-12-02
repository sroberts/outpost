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

// An event id is the publisher's own claim. One app that has seen another's
// id must not be able to spend it first and have the other's notification
// dropped as a duplicate.
func TestPush_BusDedupeIdCantBeSpentByAnotherApp(t *testing.T) {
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

	b, err := bus.Open(bus.Options{DataDir: t.TempDir(), Listen: "127.0.0.1:0", AckWait: 2 * time.Second, Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go svc.Run(ctx)
	go func() { _ = svc.RunBus(ctx, b) }()
	time.Sleep(100 * time.Millisecond)

	publish := func(app string) {
		t.Helper()
		raw, err := json.Marshal(bus.Event{
			SpecVersion: "1.0", ID: "same-id", Source: "outpost/" + app,
			Type: "outpost." + app + ".notification.created.v1", OutpostUser: "alice",
			Data: json.RawMessage(`{"title":"t","body":"b"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.JetStream().Publish(ctx, "outpost."+app+".notification.created", raw); err != nil {
			t.Fatal(err)
		}
	}
	publish("evil")
	publish("victim")

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) && hits.Load() < 2 {
		time.Sleep(50 * time.Millisecond)
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("push sent %d notifications, want 2: one app's id must not suppress another's", got)
	}
}
