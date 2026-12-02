package push

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/bus"
)

// An app called "outpost" subscribing to outpost.push.notifications has the
// consumer name the push service uses. Reserved before the first apply, the
// name stays push's: the app is refused and push still binds.
func TestPush_ReserveBusKeepsTheConsumerFromApps(t *testing.T) {
	svc, err := Open(Options{
		Path:    filepath.Join(t.TempDir(), "push.db"),
		Listen:  "127.0.0.1:0",
		Subject: "mailto:ops@example.com",
		Logf:    t.Logf,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	b, err := bus.Open(bus.Options{DataDir: t.TempDir(), Listen: "127.0.0.1:0", Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	if got := bus.ConsumerName("outpost", "outpost.push.notifications"); got != BusConsumer {
		t.Fatalf("the clash this guards against is gone: consumer name %q", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := svc.ReserveBus(ctx, b); err != nil {
		t.Fatalf("ReserveBus: %v", err)
	}
	err = b.SyncApps(ctx, []bus.AppDecl{{Name: "outpost", Subscribes: []string{"outpost.push.notifications"}}})
	if err == nil {
		t.Error("an app was given the push service's consumer")
	}
	if _, err := b.EnsureInternalConsumer(ctx, "push", BusConsumer, BusSubject); err != nil {
		t.Errorf("push can't bind its consumer after the app's apply: %v", err)
	}
}
