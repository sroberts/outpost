package gateway

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/bus"
)

// A long event's folded preview is cut from the same readable text as the
// whole, so it shows <, > and & rather than Go's < escapes.
func TestGateway_BusPageEventPreviewIsReadable(t *testing.T) {
	h, fb := busHarness(t)
	// As Go's encoder writes it, which is how an event published from Go
	// is stored.
	encoded := json.RawMessage(`{"html":"\u003cb\u003e` + strings.Repeat("x", 300) + `\u003c/b\u003e"}`)
	fb.events = []bus.EventRecord{{
		Stream:      bus.StreamEvents,
		Sequence:    9,
		Subject:     "outpost.domestique.workout.moved",
		PublishedAt: time.Now().UTC(),
		Event:       bus.Event{SpecVersion: "1.0", ID: "ev-9", Source: "outpost/domestique", Type: "outpost.domestique.workout.moved.v1", Data: encoded},
	}}
	admin := h.client(false)
	h.login(admin, "root", "", "/")

	_, html := busPageGet(t, admin, h.g.portalOrigin, "")
	_, preview, ok := strings.Cut(html, `<span class="bus-preview">`)
	if !ok {
		t.Fatal("a long event has no folded preview")
	}
	preview, _, _ = strings.Cut(preview, "</span>")
	if strings.Contains(preview, `\u003c`) || !strings.HasPrefix(preview, `{&#34;html&#34;:&#34;&lt;b&gt;`) {
		t.Fatalf("the folded preview isn't the readable data: %s", preview)
	}
}
