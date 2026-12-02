package bus

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

func openTestBus(t *testing.T, opts ...func(*Options)) *Service {
	t.Helper()
	o := Options{
		DataDir:    t.TempDir(),
		Listen:     "127.0.0.1:0",
		Retention:  7 * 24 * time.Hour,
		MaxDeliver: 5,
		AckWait:    2 * time.Second,
		Logf:       t.Logf,
	}
	for _, fn := range opts {
		fn(&o)
	}
	svc, err := Open(o)
	if err != nil {
		t.Fatalf("Open bus: %v", err)
	}
	t.Cleanup(func() {
		if err := svc.Close(); err != nil {
			t.Errorf("Close bus: %v", err)
		}
	})
	return svc
}

func TestCloudEvent_RoundTrip(t *testing.T) {
	ev, err := NewEvent("domestique", "workout", "moved", "v1", "alice", "workout-42", map[string]any{"day": "tue"})
	if err != nil {
		t.Fatal(err)
	}
	ev.Extensions = map[string]any{"traceid": "abc-123"}

	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	var got Event
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.SpecVersion != "1.0" || got.ID != ev.ID || got.Source != "outpost/domestique" {
		t.Fatalf("unexpected header fields: %+v", got)
	}
	if got.Type != "outpost.domestique.workout.moved.v1" || got.OutpostUser != "alice" || got.Subject != "workout-42" {
		t.Fatalf("unexpected attributes: %+v", got)
	}
	if got.Extensions["traceid"] != "abc-123" {
		t.Fatalf("extension lost: %+v", got.Extensions)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestBus_PublishSubscribeDurableAndPermissions(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)

	if err := b.SyncApps(ctx, []AppDecl{
		{Name: "domestique", Publishes: []string{"workout.moved"}},
		{Name: "span", Subscribes: []string{"outpost.domestique.workout.moved"}},
		{Name: "tasking", Subscribes: []string{"outpost.span.proposal.created"}},
	}); err != nil {
		t.Fatalf("SyncApps: %v", err)
	}

	domEnv, domRev := b.Resolve("domestique")
	if domEnv[EnvURL] != b.URL() || domEnv[EnvApp] != "domestique" || domEnv[EnvCreds] == "" || domRev == "" {
		t.Fatalf("unexpected domestique env: %v rev=%q", domEnv, domRev)
	}
	spanEnv, _ := b.Resolve("span")
	taskEnv, _ := b.Resolve("tasking")

	// Connect domestique using its minted .creds file.
	domNC, err := nats.Connect(domEnv[EnvURL], nats.UserCredentials(domEnv[EnvCreds]))
	if err != nil {
		t.Fatalf("connect domestique: %v", err)
	}
	defer domNC.Close()
	domJS, err := jetstream.New(domNC)
	if err != nil {
		t.Fatal(err)
	}

	// Publish while span is offline to verify durable delivery on restart.
	ev, err := NewEvent("domestique", "workout", "moved", "v1", "alice", "w-1", map[string]string{"from": "mon", "to": "tue"})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := domJS.Publish(ctx, "outpost.domestique.workout.moved", body, jetstream.WithMsgID(ev.ID)); err != nil {
		t.Fatalf("domestique publish own subject: %v", err)
	}

	// Domestique MUST NOT be allowed to publish under another app's prefix.
	permErrCh := make(chan error, 1)
	domNC.SetErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
		select {
		case permErrCh <- err:
		default:
		}
	})
	_ = domNC.Publish("outpost.tasking.task.deleted", body)
	_ = domNC.Flush()
	select {
	case err := <-permErrCh:
		if !strings.Contains(strings.ToLower(err.Error()), "permissions violation") {
			t.Fatalf("expected permissions violation, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected permissions violation when domestique published to outpost.tasking.*")
	}

	// Verify lag shows 1 pending message for span before it connects.
	consumers, err := b.Consumers(ctx, StreamEvents)
	if err != nil {
		t.Fatal(err)
	}
	spanConsumer := ConsumerName("span", "outpost.domestique.workout.moved")
	foundLag := false
	for _, c := range consumers {
		if c.Name == spanConsumer && c.NumPending == 1 && c.App == "span" {
			foundLag = true
		}
	}
	if !foundLag {
		t.Fatalf("expected consumer %s with NumPending=1, got %+v", spanConsumer, consumers)
	}

	// Now connect span and consume from its durable consumer.
	spanNC, err := nats.Connect(spanEnv[EnvURL], nats.UserCredentials(spanEnv[EnvCreds]))
	if err != nil {
		t.Fatalf("connect span: %v", err)
	}
	defer spanNC.Close()
	spanJS, err := jetstream.New(spanNC)
	if err != nil {
		t.Fatal(err)
	}
	cons, err := spanJS.Consumer(ctx, StreamEvents, spanConsumer)
	if err != nil {
		t.Fatalf("span bind consumer %s: %v", spanConsumer, err)
	}
	batch, err := cons.Fetch(1, jetstream.FetchMaxWait(2*time.Second))
	if err != nil {
		t.Fatalf("span fetch: %v", err)
	}
	var got Event
	for msg := range batch.Messages() {
		if err := json.Unmarshal(msg.Data(), &got); err != nil {
			t.Fatalf("unmarshal event: %v", err)
		}
		if err := msg.Ack(); err != nil {
			t.Fatalf("ack: %v", err)
		}
	}
	if got.ID != ev.ID || got.OutpostUser != "alice" {
		t.Fatalf("span received %+v, want ID %s", got, ev.ID)
	}

	// Undeclared subscription MUST be rejected by NATS server.
	taskNC, err := nats.Connect(taskEnv[EnvURL], nats.UserCredentials(taskEnv[EnvCreds]))
	if err != nil {
		t.Fatalf("connect tasking: %v", err)
	}
	defer taskNC.Close()
	taskPermErr := make(chan error, 1)
	taskNC.SetErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
		select {
		case taskPermErr <- err:
		default:
		}
	})
	_, _ = taskNC.SubscribeSync("outpost.domestique.workout.moved")
	_ = taskNC.Flush()
	select {
	case err := <-taskPermErr:
		if !strings.Contains(strings.ToLower(err.Error()), "permissions violation") {
			t.Fatalf("expected permissions violation for undeclared sub, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected permissions violation when tasking subscribed to undeclared subject")
	}

	// Dynamic consumer creation MUST also fail.
	taskJS, err := jetstream.New(taskNC)
	if err != nil {
		t.Fatal(err)
	}
	shortCtx, cancel := context.WithTimeout(ctx, 1*time.Second)
	defer cancel()
	if _, err := taskJS.CreateConsumer(shortCtx, StreamEvents, jetstream.ConsumerConfig{
		Durable:       "tasking-sneaky",
		FilterSubject: "outpost.domestique.>",
	}); err == nil {
		t.Fatal("expected dynamic consumer creation to be rejected")
	}
}

func TestBus_DLQAfterFiveFailuresAndReplay(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t, func(o *Options) {
		o.MaxDeliver = 5
		o.AckWait = 2 * time.Second
	})

	if err := b.SyncApps(ctx, []AppDecl{
		{Name: "domestique"},
		{Name: "span", Subscribes: []string{"outpost.domestique.workout.moved"}},
	}); err != nil {
		t.Fatal(err)
	}

	pubRes, err := b.Publish(ctx, PublishRequest{
		Subject:   "outpost.domestique.workout.moved",
		User:      "bob",
		SubjectID: "w-99",
		Data:      json.RawMessage(`{"delta":15}`),
	})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}

	spanEnv, _ := b.Resolve("span")
	spanNC, err := nats.Connect(spanEnv[EnvURL], nats.UserCredentials(spanEnv[EnvCreds]))
	if err != nil {
		t.Fatal(err)
	}
	defer spanNC.Close()
	spanJS, err := jetstream.New(spanNC)
	if err != nil {
		t.Fatal(err)
	}
	cname := ConsumerName("span", "outpost.domestique.workout.moved")
	cons, err := spanJS.Consumer(ctx, StreamEvents, cname)
	if err != nil {
		t.Fatal(err)
	}

	// Fail delivery 5 times using Nak() via a pull consumer, then trigger one
	// more pull as cons.Consume() does so JetStream evaluates MaxDeliver.
	for attempt := 1; attempt <= 5; attempt++ {
		msg, err := cons.Next(jetstream.FetchMaxWait(2 * time.Second))
		if err != nil {
			t.Fatalf("attempt %d: Next: %v", attempt, err)
		}
		if err := msg.Nak(); err != nil {
			t.Fatalf("attempt %d: Nak: %v", attempt, err)
		}
	}
	_, _ = cons.Next(jetstream.FetchMaxWait(200 * time.Millisecond))

	// Wait for DLQ entry to appear in OUTPOST_DLQ under outpost.dlq.span.
	var entries []DLQEntry
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		entries, err = b.DLQList(ctx, "span", 10)
		if err == nil && len(entries) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 DLQ entry for span, got %d (%+v)", len(entries), entries)
	}
	dlq := entries[0]
	if dlq.App != "span" || dlq.OriginalSubject != "outpost.domestique.workout.moved" || dlq.Event.ID != pubRes.ID || dlq.Deliveries != 5 {
		t.Fatalf("unexpected DLQ entry: %+v", dlq)
	}

	// Replay the dead letter and confirm span receives it again and can Ack.
	replayed, err := b.DLQReplay(ctx, dlq.ID)
	if err != nil {
		t.Fatalf("DLQReplay: %v", err)
	}
	if replayed.EventID != pubRes.ID || replayed.Subject != "outpost.domestique.workout.moved" {
		t.Fatalf("unexpected replay result: %+v", replayed)
	}

	msg, err := cons.Next(jetstream.FetchMaxWait(2 * time.Second))
	if err != nil {
		t.Fatalf("expected replayed message: %v", err)
	}
	var got Event
	if err := json.Unmarshal(msg.Data(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != pubRes.ID {
		t.Fatalf("replayed event ID = %q, want %q", got.ID, pubRes.ID)
	}
	if err := msg.Ack(); err != nil {
		t.Fatal(err)
	}

	// DLQ should now be empty.
	after, err := b.DLQList(ctx, "span", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 0 {
		t.Fatalf("expected empty DLQ after replay, got %+v", after)
	}
}

func TestBus_OverviewEventsAndTail(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)

	// Start tailing before publishing.
	tailCtx, cancelTail := context.WithCancel(ctx)
	defer cancelTail()
	tailed := make(chan EventRecord, 4)
	tailReady := make(chan struct{})
	go func() {
		close(tailReady)
		_ = b.Tail(tailCtx, "outpost.domestique.>", func(rec EventRecord) error {
			tailed <- rec
			return errors.New("stop")
		})
	}()
	<-tailReady
	time.Sleep(50 * time.Millisecond)

	if _, err := b.Publish(ctx, PublishRequest{
		Subject: "outpost.tasking.task.deleted",
		User:    "carol",
		Data:    json.RawMessage(`{"task_id":"t-1"}`),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Publish(ctx, PublishRequest{
		Subject: "outpost.domestique.workout.created",
		User:    "alice",
		Data:    json.RawMessage(`{"name":"tempo run"}`),
	}); err != nil {
		t.Fatal(err)
	}

	select {
	case rec := <-tailed:
		if rec.Subject != "outpost.domestique.workout.created" || rec.Event.OutpostUser != "alice" {
			t.Fatalf("unexpected tailed event: %+v", rec)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for live tail event")
	}

	ov, err := b.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !ov.Running || len(ov.Streams) < 2 {
		t.Fatalf("unexpected overview: %+v", ov)
	}

	// Browse with filters.
	evs, err := b.Events(ctx, EventQuery{
		Subject:  "outpost.domestique.>",
		User:     "alice",
		Contains: "tempo",
		Limit:    10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Subject != "outpost.domestique.workout.created" {
		t.Fatalf("unexpected filtered events: %+v", evs)
	}
}

// A removed app's durable consumers go with it, an internal consumer stays
// even when an app shares its owner's name, and one app's failure doesn't
// stop the others being provisioned.
func TestBus_SyncAppsPrunesRemovedAppConsumers(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)

	if _, err := b.EnsureInternalConsumer(ctx, "push", "outpost-push-notifications", "outpost.*.notification.>"); err != nil {
		t.Fatal(err)
	}
	if err := b.SyncApps(ctx, []AppDecl{
		{Name: "span", Subscribes: []string{"outpost.domestique.workout.moved"}},
		{Name: "push", Subscribes: []string{"outpost.span.proposal.created"}},
	}); err != nil {
		t.Fatalf("SyncApps: %v", err)
	}
	names := func() map[string]bool {
		t.Helper()
		cons, err := b.Consumers(ctx, StreamEvents)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, c := range cons {
			out[c.Name] = true
		}
		return out
	}
	got := names()
	for _, want := range []string{"span-domestique-workout-moved", "push-span-proposal-created", "outpost-push-notifications"} {
		if !got[want] {
			t.Fatalf("consumer %s missing after first sync: %v", want, got)
		}
	}

	// span is removed; push (the app) keeps its subscription.
	if err := b.SyncApps(ctx, []AppDecl{
		{Name: "push", Subscribes: []string{"outpost.span.proposal.created"}},
	}); err != nil {
		t.Fatalf("SyncApps: %v", err)
	}
	got = names()
	if got["span-domestique-workout-moved"] {
		t.Fatalf("removed app's consumer survived: %v", got)
	}
	if !got["outpost-push-notifications"] || !got["push-span-proposal-created"] {
		t.Fatalf("a still-wanted consumer was pruned: %v", got)
	}
	if _, ok := b.CredsPath("span"); ok {
		t.Fatal("removed app still has credentials")
	}
}

func TestValidateSubject_FitsTheStream(t *testing.T) {
	if err := ValidateSubject("outpost.a.b.c.d.e"); err != nil {
		t.Fatalf("6-token subject refused: %v", err)
	}
	if err := ValidateSubject("outpost.a.b.c.d.e.f"); err == nil {
		t.Fatal("7-token subject accepted, but the OUTPOST stream would not store it")
	}
}
