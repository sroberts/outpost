package bus

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

// Stream info's subjects_filter lists every subject in the stream with a
// count, so an app able to ask for it would see what every other app
// publishes, whatever its own subscriptions say.
func TestSecurity_AppCannotListOtherAppsSubjects(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)
	if err := b.SyncApps(ctx, []AppDecl{
		{Name: "evil", Subscribes: []string{"outpost.evil.thing.done"}},
		{Name: "victim"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Publish(ctx, PublishRequest{Subject: "outpost.victim.secret.thing"}); err != nil {
		t.Fatal(err)
	}
	nc := connectApp(t, b, "evil")
	m, err := nc.Request("$JS.API.STREAM.INFO."+StreamEvents, []byte(`{"subjects_filter":">"}`), time.Second)
	if err == nil && strings.Contains(string(m.Data), "outpost.victim") {
		t.Fatalf("evil read the stream's subjects: %s", m.Data)
	}

	// What an app does need still works: binding to its own consumer.
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := js.Consumer(ctx, StreamEvents, ConsumerName("evil", "outpost.evil.thing.done")); err != nil {
		t.Fatalf("evil can't bind its own consumer: %v", err)
	}
}
