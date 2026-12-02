package tui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/bus"
)

type busFakeClient struct {
	*fullClient
	overview  bus.Overview
	consumers []bus.ConsumerInfo
	events    []bus.EventRecord
	dlq       []bus.DLQEntry
	replayed  []string
	published []bus.PublishRequest
	tailCh    chan bus.EventRecord
}

func newBusFakeClient() *busFakeClient {
	return &busFakeClient{
		fullClient: newSecretsClient(),
		overview: bus.Overview{
			URL:     "nats://127.0.0.1:47904",
			Running: true,
			Streams: []bus.StreamInfo{
				{Name: bus.StreamEvents, Messages: 5, Consumers: 1, Subjects: []string{"outpost.*.*.*"}},
			},
		},
		consumers: []bus.ConsumerInfo{
			{Name: "span-domestique-workout-moved", App: "span", FilterSubject: "outpost.domestique.workout.moved", Delivered: 5, NumPending: 2},
		},
		events: []bus.EventRecord{
			{
				Stream:      bus.StreamEvents,
				Sequence:    1,
				Subject:     "outpost.domestique.workout.moved",
				PublishedAt: time.Now().UTC(),
				Event:       bus.Event{ID: "ev-1", OutpostUser: "alice", Data: json.RawMessage(`{"day":"tue"}`)},
			},
		},
		dlq: []bus.DLQEntry{
			{ID: "dlq-1", App: "span", OriginalSubject: "outpost.domestique.workout.moved", Deliveries: 5},
		},
		tailCh: make(chan bus.EventRecord, 2),
	}
}

func (c *busFakeClient) BusStreams() (bus.Overview, error) { return c.overview, nil }
func (c *busFakeClient) BusEvents(bus.EventQuery) ([]bus.EventRecord, error) {
	return c.events, nil
}
func (c *busFakeClient) BusTail(context.Context, string) (<-chan bus.EventRecord, error) {
	return c.tailCh, nil
}
func (c *busFakeClient) BusConsumers(string) ([]bus.ConsumerInfo, error) { return c.consumers, nil }
func (c *busFakeClient) BusDLQList(string, int) ([]bus.DLQEntry, error)  { return c.dlq, nil }
func (c *busFakeClient) BusDLQReplay(id string) (bus.ReplayResult, error) {
	c.replayed = append(c.replayed, id)
	return bus.ReplayResult{DLQID: id, Subject: "outpost.domestique.workout.moved", Sequence: 10}, nil
}
func (c *busFakeClient) BusPublish(req bus.PublishRequest) (bus.PublishResult, error) {
	c.published = append(c.published, req)
	return bus.PublishResult{ID: "pub-1", Subject: req.Subject, Stream: bus.StreamEvents, Sequence: 11}, nil
}

func TestTUI_BusViewRendersAndTails(t *testing.T) {
	c := newBusFakeClient()
	m := New(c, nil)
	m.width, m.height = 120, 36
	m = drain(t, m, m.fetchServices())

	var cmd = m.fetchBus()
	m, _ = m.enterView(viewBus)
	m = drain(t, m, cmd)

	view := m.View()
	for _, want := range []string{"OUTPOST", "span-domestique-workout-moved", "outpost.domestique.workout.moved", "dlq-1"} {
		if !strings.Contains(view, want) {
			t.Errorf("Bus view missing %q:\n%s", want, view)
		}
	}

	// Start live tail with 't', send an event, and verify it appears.
	m, cmd = run(t, m, keyMsg("t"))
	c.tailCh <- bus.EventRecord{
		Subject: "outpost.tasking.task.deleted",
		Event:   bus.Event{ID: "live-99", OutpostUser: "bob", Data: json.RawMessage(`{"task":"x"}`)},
	}
	// Step startBusTail message then nextBusTail message.
	msg := cmd()
	m, cmd = run(t, m, msg)
	evMsg := cmd()
	m, _ = run(t, m, evMsg)
	if !strings.Contains(m.View(), "outpost.tasking.task.deleted") {
		t.Fatalf("live tail event not shown:\n%s", m.View())
	}
	// Stop tail cleanly.
	m, _ = run(t, m, keyMsg("t"))
	if m.bs.tailing {
		t.Fatal("expected tailing to stop after pressing t again")
	}
}

// busRetailClient gives every tail its own channel, as the daemon does.
type busRetailClient struct {
	*busFakeClient
	tails []chan bus.EventRecord
}

func (c *busRetailClient) BusTail(context.Context, string) (<-chan bus.EventRecord, error) {
	ch := make(chan bus.EventRecord, 2)
	c.tails = append(c.tails, ch)
	return ch, nil
}

// Replacing a tail closes the old one, and its close arriving afterwards must
// not stop the new one.
func TestTUI_BusOldTailCloseKeepsNewTail(t *testing.T) {
	c := &busRetailClient{busFakeClient: newBusFakeClient()}
	m := New(c, nil)
	m.width, m.height = 120, 36
	m, _ = m.enterView(viewBus)

	m, first := m.updateBusTailStart(m.startBusTail("outpost.a.>")().(busTailStartMsg))
	m, _ = m.updateBusTailStart(m.startBusTail("outpost.b.>")().(busTailStartMsg))
	if !m.bs.tailing || m.bs.tailSubject != "outpost.b.>" {
		t.Fatalf("second tail not running: %+v", m.bs)
	}
	close(c.tails[0]) // what cancelling the first tail's connection does
	m, _ = m.updateBusTailEvent(first().(busTailEventMsg))
	if !m.bs.tailing || m.bs.tailSubject != "outpost.b.>" {
		t.Fatal("the first tail's close stopped the second tail")
	}
}

// Leaving the Bus view ends its live tail.
func TestTUI_BusTailStopsOnLeavingView(t *testing.T) {
	c := &busRetailClient{busFakeClient: newBusFakeClient()}
	m := New(c, nil)
	m.width, m.height = 120, 36
	m, _ = m.enterView(viewBus)
	m, _ = m.updateBusTailStart(m.startBusTail("")().(busTailStartMsg))
	if !m.bs.tailing {
		t.Fatal("tail didn't start")
	}
	m, _ = m.enterView(viewServices)
	if m.bs.tailing || m.bs.tailCancel != nil {
		t.Fatal("tail still running after leaving the Bus view")
	}
}

// On a short terminal the Bus view keeps to the rows it is given.
func TestTUI_BusBodyFitsShortTerminal(t *testing.T) {
	m := New(newBusFakeClient(), nil)
	for h := 3; h <= 20; h++ {
		if got := len(m.busBody(100, h)); got > h {
			t.Errorf("busBody(100, %d) drew %d rows", h, got)
		}
	}
}
