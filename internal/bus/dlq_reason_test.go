package bus

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// An app that refuses an event outright with a reason has it set aside at
// once, reason kept, so an operator can see why before replaying; a bare
// Term still just drops it. A replayed copy says which dead letter it was.
func TestBus_RefusedWithReasonIsDeadLettered(t *testing.T) {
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

	refuse := func(data string, term func(jetstream.Msg) error) {
		t.Helper()
		if _, err := b.Publish(ctx, PublishRequest{Subject: "outpost.domestique.workout.moved", Data: json.RawMessage(data)}); err != nil {
			t.Fatal(err)
		}
		m, err := cons.Next(jetstream.FetchMaxWait(3 * time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if err := term(m); err != nil {
			t.Fatal(err)
		}
	}
	refuse(`{"n":1}`, func(m jetstream.Msg) error { return m.Term() })
	refuse(`{"n":2}`, func(m jetstream.Msg) error { return m.TermWithReason("workout w-2 no longer exists") })

	var entries []DLQEntry
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if entries, err = b.DLQList(ctx, "span", 10); err == nil && len(entries) > 0 {
			break
		}
	}
	if len(entries) != 1 {
		t.Fatalf("dead letters = %d, want 1 (only the refusal with a reason): %+v", len(entries), entries)
	}
	if e := entries[0]; e.Reason != "workout w-2 no longer exists" || string(e.Event.Data) != `{"n":2}` {
		t.Fatalf("dead letter = reason %q data %s", e.Reason, e.Event.Data)
	}

	res, err := b.DLQReplay(ctx, entries[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := b.Events(ctx, EventQuery{Subject: "outpost.domestique.>", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	var replayed, plain int
	for _, ev := range evs {
		if ev.Sequence == res.Sequence {
			if ev.ReplayedFrom != entries[0].ID {
				t.Errorf("replayed copy ReplayedFrom = %q, want %q", ev.ReplayedFrom, entries[0].ID)
			}
			replayed++
		} else if ev.ReplayedFrom == "" {
			plain++
		}
	}
	if replayed != 1 || plain != 2 {
		t.Errorf("replayed %d, plain %d; want 1 and 2", replayed, plain)
	}
}
