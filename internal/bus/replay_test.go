package bus

import (
	"context"
	"testing"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// An app sets whatever headers it likes on its own events, so one claiming to
// be a replay isn't shown as one unless the daemon signed it (#204), nor is a
// genuine replay's signature good on a subject it wasn't made for.
func TestSecurity_AppCannotForgeAReplay(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)
	if err := b.SyncApps(ctx, []AppDecl{{Name: "domestique", Publishes: []string{"workout.moved"}}}); err != nil {
		t.Fatal(err)
	}
	js, err := jetstream.New(connectApp(t, b, "domestique"))
	if err != nil {
		t.Fatal(err)
	}
	publish := func(subject, msgID, sig string) {
		t.Helper()
		msg := nats.NewMsg(subject)
		msg.Data = []byte(`{"specversion":"1.0","id":"e-` + msgID + `","source":"outpost/domestique","type":"workout.moved"}`)
		msg.Header.Set(hdrReplayedFromDLQ, "dlq-forged")
		msg.Header.Set(jetstream.MsgIDHeader, msgID)
		if sig != "" {
			msg.Header.Set(hdrReplaySig, sig)
		}
		if _, err := js.PublishMsg(ctx, msg); err != nil {
			t.Fatalf("publish %s: %v", subject, err)
		}
	}

	publish("outpost.domestique.workout.moved", "replay-a", "")
	publish("outpost.domestique.workout.moved", "replay-b", "bm90IGEgc2lnbmF0dXJl")
	// A signature the daemon made, but for another subject.
	publish("outpost.domestique.workout.moved", "replay-c",
		b.auth.replaySig("dlq-forged", "outpost.domestique.workout.created", "replay-c"))

	evs := eventsOn(t, b, "outpost.domestique.>")
	if len(evs) != 3 {
		t.Fatalf("events = %d, want 3", len(evs))
	}
	for _, ev := range evs {
		if ev.ReplayedFrom != "" {
			t.Errorf("event %s reads as replayed from %q; an app set that header itself", ev.Event.ID, ev.ReplayedFrom)
		}
	}

	// The same claim signed for its own subject and message is believed.
	h := nats.Header{}
	h.Set(hdrReplayedFromDLQ, "dlq-1")
	h.Set(jetstream.MsgIDHeader, "replay-d")
	h.Set(hdrReplaySig, b.auth.replaySig("dlq-1", "outpost.domestique.workout.moved", "replay-d"))
	if got := b.auth.replayedFrom("outpost.domestique.workout.moved", h); got != "dlq-1" {
		t.Errorf("a signed replay reads as %q, want dlq-1", got)
	}
}
