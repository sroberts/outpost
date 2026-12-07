package bus

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// A refusal's reason is the app's own text, and could be as long as a whole
// payload; a dead letter keeps the first maxDLQReason characters of it.
func TestBus_LongRefusalReasonIsCut(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)
	if err := b.SyncApps(ctx, []AppDecl{
		{Name: "domestique"},
		{Name: "span", Subscribes: []string{"outpost.domestique.workout.moved"}},
	}); err != nil {
		t.Fatal(err)
	}
	env, _ := b.Resolve("span")
	nc, err := nats.Connect(env[EnvURL], nats.UserCredentials(env[EnvCreds]))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	cons, err := js.Consumer(ctx, StreamEvents, ConsumerName("span", "outpost.domestique.workout.moved"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Publish(ctx, PublishRequest{Subject: "outpost.domestique.workout.moved", Data: json.RawMessage(`{"n":1}`)}); err != nil {
		t.Fatal(err)
	}
	m, err := cons.Next(jetstream.FetchMaxWait(3 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("é", 3*maxDLQReason) // runes, not bytes, are counted
	if err := m.TermWithReason(long); err != nil {
		t.Fatal(err)
	}

	var entries []DLQEntry
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if entries, err = b.DLQList(ctx, "span", 10); err == nil && len(entries) > 0 {
			break
		}
	}
	if len(entries) != 1 {
		t.Fatalf("dead letters = %d, want 1", len(entries))
	}
	want := strings.Repeat("é", maxDLQReason) + "…"
	if got := entries[0].Reason; got != want {
		t.Fatalf("reason is %d runes, want the first %d and an ellipsis", len([]rune(got)), maxDLQReason)
	}
}
