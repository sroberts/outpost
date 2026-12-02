package ipc

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/bus"
)

type fakeBus struct {
	overview  bus.Overview
	events    []bus.EventRecord
	consumers []bus.ConsumerInfo
	dlq       []bus.DLQEntry
	tailCh    chan bus.EventRecord
}

func (f *fakeBus) Overview(context.Context) (bus.Overview, error) { return f.overview, nil }
func (f *fakeBus) Events(context.Context, bus.EventQuery) ([]bus.EventRecord, error) {
	return f.events, nil
}
func (f *fakeBus) Consumers(context.Context, string) ([]bus.ConsumerInfo, error) {
	return f.consumers, nil
}
func (f *fakeBus) DLQList(context.Context, string, int) ([]bus.DLQEntry, error) { return f.dlq, nil }
func (f *fakeBus) DLQReplay(_ context.Context, id string) (bus.ReplayResult, error) {
	return bus.ReplayResult{DLQID: id, EventID: "ev-1", App: "span", Subject: "outpost.domestique.workout.moved", Sequence: 9}, nil
}
func (f *fakeBus) Publish(_ context.Context, req bus.PublishRequest) (bus.PublishResult, error) {
	return bus.PublishResult{ID: "pub-1", Subject: req.Subject, Stream: bus.StreamEvents, Sequence: 3}, nil
}
func (f *fakeBus) Tail(ctx context.Context, _ string, fn func(bus.EventRecord) error) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case ev := <-f.tailCh:
			if err := fn(ev); err != nil {
				return err
			}
		}
	}
}

func TestIPC_BusCommandsAndTail(t *testing.T) {
	fb := &fakeBus{
		overview: bus.Overview{
			URL:     "nats://127.0.0.1:47904",
			Running: true,
			Streams: []bus.StreamInfo{{Name: bus.StreamEvents, Messages: 4}},
		},
		events: []bus.EventRecord{{
			Stream:   bus.StreamEvents,
			Sequence: 1,
			Subject:  "outpost.domestique.workout.moved",
			Event:    bus.Event{SpecVersion: "1.0", ID: "ev-1", Source: "outpost/domestique", Type: "outpost.domestique.workout.moved.v1", OutpostUser: "alice"},
		}},
		consumers: []bus.ConsumerInfo{{Stream: bus.StreamEvents, Name: "span-domestique-workout-moved", App: "span", NumPending: 2}},
		dlq:       []bus.DLQEntry{{ID: "dlq-1", App: "span", OriginalSubject: "outpost.domestique.workout.moved", Deliveries: 5}},
		tailCh:    make(chan bus.EventRecord, 2),
	}

	sock := filepath.Join(shortDir(t), "bus.sock")
	srv, err := Listen(sock, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv.UseBus(fb)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ctx) }()
	defer func() {
		cancel()
		_ = srv.Close()
		<-done
	}()

	c := NewClient(sock)

	ov, err := c.BusStreams()
	if err != nil || !ov.Running || len(ov.Streams) != 1 {
		t.Fatalf("BusStreams = %+v, %v", ov, err)
	}
	evs, err := c.BusEvents(bus.EventQuery{Subject: "outpost.domestique.>"})
	if err != nil || len(evs) != 1 || evs[0].Event.ID != "ev-1" {
		t.Fatalf("BusEvents = %+v, %v", evs, err)
	}
	cons, err := c.BusConsumers("")
	if err != nil || len(cons) != 1 || cons[0].NumPending != 2 {
		t.Fatalf("BusConsumers = %+v, %v", cons, err)
	}
	dlq, err := c.BusDLQList("span", 10)
	if err != nil || len(dlq) != 1 || dlq[0].ID != "dlq-1" {
		t.Fatalf("BusDLQList = %+v, %v", dlq, err)
	}
	rep, err := c.BusDLQReplay("dlq-1")
	if err != nil || rep.Sequence != 9 {
		t.Fatalf("BusDLQReplay = %+v, %v", rep, err)
	}
	pub, err := c.BusPublish(bus.PublishRequest{Subject: "outpost.domestique.workout.moved", Data: json.RawMessage(`{"ok":true}`)})
	if err != nil || pub.ID != "pub-1" {
		t.Fatalf("BusPublish = %+v, %v", pub, err)
	}

	tailCtx, cancelTail := context.WithCancel(ctx)
	defer cancelTail()
	ch, err := c.BusTail(tailCtx, "outpost.domestique.>")
	if err != nil {
		t.Fatalf("BusTail: %v", err)
	}
	fb.tailCh <- bus.EventRecord{Subject: "outpost.domestique.workout.moved", Event: bus.Event{ID: "live-1"}}
	select {
	case got := <-ch:
		if got.Event.ID != "live-1" {
			t.Fatalf("tailed = %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for tail frame")
	}
}
