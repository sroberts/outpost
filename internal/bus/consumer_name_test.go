package bus

import (
	"context"
	"strings"
	"testing"
)

// Two of one app's own subscriptions can map to the same consumer name; they
// would share one consumer, its filter whichever was written last, so one of
// them would quietly receive the other's events. That is refused instead.
func TestEnsureApp_OwnSubscriptionsMustNotShareAConsumer(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)
	for _, pair := range [][2]string{
		{"outpost.x.c-d.e", "outpost.x-c.d.e"},
		{"outpost.x.*", "outpost.x.any"},
	} {
		if ConsumerName("app", pair[0]) != ConsumerName("app", pair[1]) {
			t.Fatalf("test premise: %v should share a consumer name", pair)
		}
		err := b.SyncApps(ctx, []AppDecl{{Name: "app", Subscribes: pair[:]}})
		if err == nil || !strings.Contains(err.Error(), "share the consumer name") {
			t.Fatalf("SyncApps(%v) = %v, want a shared-name error", pair, err)
		}
		cons, err := b.Consumers(ctx, StreamEvents)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cons {
			if c.App == "app" {
				t.Fatalf("consumer made for a colliding pair %v: %+v", pair, c)
			}
		}
	}
}
