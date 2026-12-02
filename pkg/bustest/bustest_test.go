package bustest_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/sroberts/outpost/pkg/bustest"
)

func TestStart_PublishAndConsume(t *testing.T) {
	ctx := context.Background()
	b := bustest.Start(t,
		bustest.App{Name: "domestique", Publishes: []string{"workout.moved"}},
		bustest.App{Name: "span", Subscribes: []string{"outpost.domestique.workout.moved"}},
	)

	_, domJS := b.Connect(t, "domestique")
	_, spanJS := b.Connect(t, "span")

	payload := `{"specversion":"1.0","id":"evt-1","source":"outpost/domestique","type":"outpost.domestique.workout.moved.v1","time":"2026-11-30T12:00:00Z","outpostuser":"alice","datacontenttype":"application/json","data":{"id":"w1"}}`
	if _, err := domJS.Publish(ctx, "outpost.domestique.workout.moved", []byte(payload)); err != nil {
		t.Fatalf("publish: %v", err)
	}

	cons, err := spanJS.Consumer(ctx, "OUTPOST", b.ConsumerName("span", "outpost.domestique.workout.moved"))
	if err != nil {
		t.Fatalf("consumer: %v", err)
	}
	msg, err := cons.Next(jetstream.FetchMaxWait(2 * time.Second))
	if err != nil {
		t.Fatalf("next: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(msg.Data(), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["id"] != "evt-1" || decoded["outpostuser"] != "alice" {
		t.Fatalf("got %+v", decoded)
	}
	if err := msg.Ack(); err != nil {
		t.Fatal(err)
	}
}
