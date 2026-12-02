package bus

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// waitForReaders waits until the events stream has more than n consumers,
// that is until a tail started after counting n is reading. A test that
// publishes before then races the tail's start, which on a loaded machine
// it can lose.
func waitForReaders(t *testing.T, b *Service, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if ss, err := b.Streams(context.Background()); err == nil {
			for _, st := range ss {
				if st.Name == StreamEvents && st.Consumers > n {
					return
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the tail's reader never appeared on the stream")
}

// readers is how many consumers the events stream has now.
func readers(t *testing.T, b *Service) int {
	t.Helper()
	ss, err := b.Streams(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range ss {
		if st.Name == StreamEvents {
			return st.Consumers
		}
	}
	t.Fatal("no events stream")
	return 0
}

// A tailed record carries its stream sequence and publish time, like the
// ones Events returns, so the page can show "#n" on live rows too; and a
// tail ends cleanly when its context does.
func TestBus_TailCarriesStreamSequence(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)

	tailCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	got := make(chan EventRecord, 1)
	ended := make(chan error, 1)
	n := readers(t, b)
	go func() {
		ended <- b.Tail(tailCtx, "outpost.sous.>", func(rec EventRecord) error {
			got <- rec
			return errors.New("stop")
		})
	}()

	waitForReaders(t, b, n)
	res, err := b.Publish(ctx, PublishRequest{Subject: "outpost.sous.recipe.created", Data: json.RawMessage(`{"n":1}`)})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case rec := <-got:
		if rec.Sequence == 0 || rec.Sequence != res.Sequence {
			t.Fatalf("tailed sequence = %d, want %d", rec.Sequence, res.Sequence)
		}
		if rec.PublishedAt.IsZero() {
			t.Fatal("tailed record has no publish time")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the tailed event")
	}
	select {
	case err := <-ended:
		if err == nil || err.Error() != "stop" {
			t.Fatalf("Tail returned %v, want the callback's error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Tail didn't return after its callback failed")
	}

	// A tail with nothing to deliver ends when its context does.
	quiet, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- b.Tail(quiet, "outpost.nobody.>", func(EventRecord) error { return nil }) }()
	time.Sleep(100 * time.Millisecond)
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("cancelled Tail returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Tail didn't end on cancel")
	}
}

// A live tail's reader is not a subscription: while one is open, Consumers
// lists only the durable consumers apps and Outpost declared.
func TestBus_TailIsNotListedAsAConsumer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := openTestBus(t)

	before, err := b.Consumers(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	n := readers(t, b)
	go func() {
		_ = b.Tail(ctx, "outpost.>", func(EventRecord) error { return nil })
	}()
	waitForReaders(t, b, n)
	after, err := b.Consumers(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("consumers with a tail open = %d, want %d: %+v", len(after), len(before), after)
	}
}
