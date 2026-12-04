package gateway

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/sroberts/outpost/internal/bus"
)

// countingDLQ records each dead-letter read the page makes.
type countingDLQ struct {
	appDLQ
	mu    *sync.Mutex
	reads *[]string
}

func (c countingDLQ) DLQList(ctx context.Context, app string, limit int) ([]bus.DLQEntry, error) {
	c.mu.Lock()
	*c.reads = append(*c.reads, fmt.Sprintf("app=%q limit=%d", app, limit))
	c.mu.Unlock()
	return c.appDLQ.DLQList(ctx, app, limit)
}

// Past the 50 listed, the page counts each subscription's dead letters from
// one wider read, not one per app: a per-app read walks the stream back
// from the newest until it finds enough of that app's, which for an app
// with few is the whole stream, on every load.
func TestGateway_BusPageCountsDeadLettersInOneRead(t *testing.T) {
	h, fb := busHarness(t)
	admin := h.client(false)
	h.login(admin, "root", "", "/")

	var all []bus.DLQEntry
	for i := 0; i < 60; i++ {
		all = append(all, bus.DLQEntry{ID: fmt.Sprintf("dlq-%d", i), App: "span", Consumer: "span-domestique-workout-moved", OriginalSubject: "outpost.domestique.workout.moved", Deliveries: 5})
	}
	for i := 0; i < 3; i++ {
		all = append(all, bus.DLQEntry{ID: fmt.Sprintf("echo-%d", i), App: "echo", Consumer: "echo-domestique-all", OriginalSubject: "outpost.domestique.workout.created", Deliveries: 5})
	}
	fb.consumers = append(fb.consumers, bus.ConsumerInfo{Stream: bus.StreamEvents, Name: "echo-domestique-all", App: "echo", FilterSubject: "outpost.domestique.>"})
	fb.overview.Streams[1].Messages = uint64(len(all))
	var reads []string
	h.g.bus = countingDLQ{appDLQ{fb, all}, &sync.Mutex{}, &reads}

	_, html := busPageGet(t, admin, h.g.portalOrigin, "")
	if len(reads) != 2 {
		t.Fatalf("dead-letter reads = %v, want the listed 50 and one wider read", reads)
	}
	for _, r := range reads {
		if !strings.HasPrefix(r, `app=""`) {
			t.Errorf("read %s is for one app; the page should read across all of them", r)
		}
	}
	for _, want := range []string{`<a href="#dead">60 dead letters</a>`, `<a href="#dead">3 dead letters</a>`} {
		if !strings.Contains(html, want) {
			t.Errorf("subscription counts missing %q", want)
		}
	}
}
