package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/bus"
)

// partialBus is a bus whose browses ran out of time partway (#193).
type partialBus struct{ *fakeBus }

func (p partialBus) Events(context.Context, bus.EventQuery) ([]bus.EventRecord, error) {
	return p.events, &bus.PartialError{Stream: bus.StreamEvents, Through: 4242}
}

func (p partialBus) DLQList(context.Context, string, int) ([]bus.DLQEntry, error) {
	return p.dlq, &bus.PartialError{Stream: bus.StreamDLQ, Through: 77}
}

// What a browse found before running out of time is shown, with how far
// back it got, on the page and in the API, not dropped or shown as an error.
func TestGateway_BusShowsPartialBrowses(t *testing.T) {
	h, fb := busHarness(t)
	h.g.bus = partialBus{fb}
	admin := h.client(false)
	h.login(admin, "root", "", "/")

	status, html := busPageGet(t, admin, h.g.portalOrigin, "")
	if status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	for _, want := range []string{"Searched back to #4242", "back to #77", "dlq-1", "outpost.domestique.workout.moved"} {
		if !strings.Contains(html, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(html, "No event has failed delivery") || strings.Contains(html, "nothing failed") {
		t.Error("a partial dead-letter read claims nothing failed")
	}

	tok, _, err := h.g.auth.CreateAccessToken("root", "cli", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for path, key := range map[string]string{busAPIEventsPath: "events", busAPIDLQPath: "entries"} {
		req, err := http.NewRequest(http.MethodGet, h.g.portalOrigin+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := h.client(false).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close() // read in full above
		var body map[string]json.RawMessage
		if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &body) != nil {
			t.Fatalf("%s: %d %s", path, resp.StatusCode, raw)
		}
		if len(body[key]) < 3 || len(body["partial"]) == 0 {
			t.Errorf("%s = %s; want the list and how far back it got", path, raw)
		}
	}
}
