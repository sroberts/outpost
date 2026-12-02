package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/bus"
)

type fakeBus struct {
	overview  bus.Overview
	events    []bus.EventRecord
	consumers []bus.ConsumerInfo
	dlq       []bus.DLQEntry
	published []bus.PublishRequest
	replayed  []string
	tailEvs   []bus.EventRecord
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
	f.replayed = append(f.replayed, id)
	return bus.ReplayResult{DLQID: id, EventID: "ev-1", App: "span", Subject: "outpost.domestique.workout.moved", Sequence: 12}, nil
}
func (f *fakeBus) Publish(_ context.Context, req bus.PublishRequest) (bus.PublishResult, error) {
	f.published = append(f.published, req)
	return bus.PublishResult{ID: "pub-1", Subject: req.Subject, Stream: bus.StreamEvents, Sequence: 7}, nil
}
func (f *fakeBus) Tail(_ context.Context, _ string, fn func(bus.EventRecord) error) error {
	for _, ev := range f.tailEvs {
		if err := fn(ev); err != nil {
			return err
		}
	}
	return nil
}

func busHarness(t *testing.T) (*harness, *fakeBus) {
	t.Helper()
	h := newHarness(t)
	h.addUser(auth.User{Username: "root", Admin: true})
	h.addUser(auth.User{Username: "alice"})
	fb := &fakeBus{
		overview: bus.Overview{
			URL:     "nats://127.0.0.1:47904",
			Running: true,
			Streams: []bus.StreamInfo{
				{Name: bus.StreamEvents, Subjects: []string{"outpost.*.*.*"}, Messages: 3, Bytes: 1024, Consumers: 1, MaxAge: 7 * 24 * time.Hour},
				{Name: bus.StreamDLQ, Subjects: []string{"outpost.dlq.*"}, Messages: 1, Bytes: 256, MaxAge: 7 * 24 * time.Hour},
			},
		},
		events: []bus.EventRecord{{
			Stream:      bus.StreamEvents,
			Sequence:    1,
			Subject:     "outpost.domestique.workout.moved",
			PublishedAt: time.Now().UTC(),
			Event:       bus.Event{SpecVersion: "1.0", ID: "ev-1", Source: "outpost/domestique", Type: "outpost.domestique.workout.moved.v1", OutpostUser: "alice", Data: json.RawMessage(`{"day":"tue"}`)},
		}},
		consumers: []bus.ConsumerInfo{{
			Stream:        bus.StreamEvents,
			Name:          "span-domestique-workout-moved",
			App:           "span",
			FilterSubject: "outpost.domestique.workout.moved",
			Delivered:     5,
			NumPending:    2,
			MaxDeliver:    5,
		}},
		dlq: []bus.DLQEntry{{
			ID:              "dlq-1",
			Sequence:        1,
			App:             "span",
			Consumer:        "span-domestique-workout-moved",
			OriginalSubject: "outpost.domestique.workout.moved",
			Deliveries:      5,
			FailedAt:        time.Now().UTC(),
			Event:           bus.Event{ID: "ev-1"},
		}},
		tailEvs: []bus.EventRecord{{
			Stream:   bus.StreamEvents,
			Sequence: 2,
			Subject:  "outpost.domestique.workout.created",
			Event:    bus.Event{SpecVersion: "1.0", ID: "live-1", Source: "outpost/domestique", Type: "outpost.domestique.workout.created.v1", OutpostUser: "alice"},
		}},
	}
	h.g.bus = fb
	return h, fb
}

func TestGateway_BusAPIAndAuth(t *testing.T) {
	h, fb := busHarness(t)
	adminTok, _, err := h.g.auth.CreateAccessToken("root", "cli", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	scopedTok, _, err := h.g.auth.CreateAccessToken("root", "scoped", []string{"span"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	userTok, _, err := h.g.auth.CreateAccessToken("alice", "user", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	bearer := func(tok string) http.Header { return http.Header{"Authorization": {"Bearer " + tok}} }

	portal := h.g.portalOrigin

	// Non-admin and scoped tokens are refused.
	if resp := h.send(http.MethodGet, portal+busAPIStreamsPath, bearer(userTok)); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin status = %d, want 403", resp.StatusCode)
	}
	if resp := h.send(http.MethodGet, portal+busAPIStreamsPath, bearer(scopedTok)); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("scoped admin status = %d, want 403", resp.StatusCode)
	}

	// Streams
	resp := h.send(http.MethodGet, portal+busAPIStreamsPath, bearer(adminTok))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("streams status = %d", resp.StatusCode)
	}
	var ov bus.Overview
	if err := json.NewDecoder(resp.Body).Decode(&ov); err != nil || len(ov.Streams) != 2 {
		t.Fatalf("streams decode = %+v, %v", ov, err)
	}

	// Events
	resp = h.send(http.MethodGet, portal+busAPIEventsPath+"?subject=outpost.domestique.>", bearer(adminTok))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("events status = %d", resp.StatusCode)
	}
	var evResp struct {
		Events []bus.EventRecord `json:"events"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&evResp); err != nil || len(evResp.Events) != 1 {
		t.Fatalf("events decode = %+v, %v", evResp, err)
	}

	// Consumers
	resp = h.send(http.MethodGet, portal+busAPIConsumers, bearer(adminTok))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("consumers status = %d", resp.StatusCode)
	}

	// DLQ list
	resp = h.send(http.MethodGet, portal+busAPIDLQPath, bearer(adminTok))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dlq status = %d", resp.StatusCode)
	}

	// Tail SSE
	resp = h.send(http.MethodGet, portal+busAPITailPath+"?subject=outpost.>&limit=1&timeout=2s", bearer(adminTok))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tail status = %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "event: cloudevent") || !strings.Contains(string(body), `"live-1"`) {
		t.Fatalf("unexpected SSE body: %s", body)
	}

	// Publish POST (token-only)
	req, _ := http.NewRequest(http.MethodPost, portal+busAPIPublishPath, strings.NewReader(`{"subject":"outpost.domestique.workout.moved","user":"alice","data":{"ok":true}}`))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	resp, err = h.client(false).Do(req)
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("publish status = %v, %v", resp, err)
	}
	if len(fb.published) != 1 || fb.published[0].Subject != "outpost.domestique.workout.moved" {
		t.Fatalf("published = %+v", fb.published)
	}

	// Replay POST (token-only)
	req, _ = http.NewRequest(http.MethodPost, portal+busAPIDLQReplay, strings.NewReader(`{"id":"dlq-1"}`))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	resp, err = h.client(false).Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("replay status = %v, %v", resp, err)
	}
	if len(fb.replayed) != 1 || fb.replayed[0] != "dlq-1" {
		t.Fatalf("replayed = %+v", fb.replayed)
	}
}

func TestGateway_BusMCPTools(t *testing.T) {
	h, fb := busHarness(t)
	adminTok, _, err := h.g.auth.CreateAccessToken("root", "mcp", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	portal := h.g.portalOrigin

	call := func(msg string) map[string]any {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, portal+ownMCPPath, strings.NewReader(msg))
		req.Header.Set("Authorization", "Bearer "+adminTok)
		resp, err := h.client(false).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("MCP status = %d", resp.StatusCode)
		}
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	listRes := call(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	resObj := listRes["result"].(map[string]any)
	tools := resObj["tools"].([]any)
	found := map[string]bool{}
	for _, item := range tools {
		found[item.(map[string]any)["name"].(string)] = true
	}
	for _, want := range []string{"bus_streams", "bus_events", "bus_tail", "bus_consumers", "bus_dlq_list", "bus_dlq_replay", "bus_publish"} {
		if !found[want] {
			t.Errorf("tools/list missing %q", want)
		}
	}

	for _, tc := range []struct {
		id   int
		name string
		args string
	}{
		{2, "bus_streams", `{}`},
		{3, "bus_events", `{"subject":"outpost.domestique.>"}`},
		{4, "bus_tail", `{"subject":"outpost.>","limit":1,"timeout_seconds":1}`},
		{5, "bus_consumers", `{}`},
		{6, "bus_dlq_list", `{}`},
		{7, "bus_dlq_replay", `{"id":"dlq-1"}`},
		{8, "bus_publish", `{"subject":"outpost.domestique.workout.moved","user":"alice","data":{"x":1}}`},
	} {
		out := call(`{"jsonrpc":"2.0","id":` + string(rune('0'+tc.id)) + `,"method":"tools/call","params":{"name":"` + tc.name + `","arguments":` + tc.args + `}}`)
		if out["error"] != nil {
			t.Fatalf("tool %s returned RPC error: %+v", tc.name, out["error"])
		}
		r := out["result"].(map[string]any)
		if r["isError"] == true {
			t.Fatalf("tool %s returned tool error: %+v", tc.name, r)
		}
	}
	if len(fb.published) != 1 || len(fb.replayed) != 1 {
		t.Fatalf("expected publish & replay calls, got pub=%d rep=%d", len(fb.published), len(fb.replayed))
	}
}

func TestGateway_BusWebPage(t *testing.T) {
	h, fb := busHarness(t)
	adminClient := h.client(false)
	h.login(adminClient, "root", "", "/")
	userClient := h.client(false)
	h.login(userClient, "alice", "", "/")
	portal := h.g.portalOrigin

	// Non-admin denied.
	resp, err := userClient.Get(portal + busPagePath)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin /bus status = %d, want 403", resp.StatusCode)
	}
	_ = resp.Body.Close()

	// Admin renders page with streams, consumers, events, and DLQ.
	resp, err = adminClient.Get(portal + busPagePath)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin /bus status = %d", resp.StatusCode)
	}
	html := string(body)
	for _, want := range []string{"Event bus", "OUTPOST", "span-domestique-workout-moved", "outpost.domestique.workout.moved", "dlq-1"} {
		if !strings.Contains(html, want) {
			t.Errorf("/bus HTML missing %q", want)
		}
	}

	// Admin POST replay & publish.
	postForm := func(form url.Values) *http.Response {
		req, _ := http.NewRequest(http.MethodPost, portal+busPagePath, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", portal)
		r, err := adminClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := postForm(url.Values{"action": {"replay"}, "id": {"dlq-1"}})
	_ = r.Body.Close()
	if r.StatusCode != http.StatusSeeOther {
		t.Fatalf("replay POST status = %d, want 303", r.StatusCode)
	}
	r = postForm(url.Values{"action": {"publish"}, "pub_subject": {"outpost.domestique.workout.moved"}, "pub_data": {`{"a":1}`}})
	_ = r.Body.Close()
	if r.StatusCode != http.StatusSeeOther {
		t.Fatalf("publish POST status = %d, want 303", r.StatusCode)
	}
	if len(fb.replayed) != 1 || len(fb.published) != 1 {
		t.Fatalf("web POSTs did not reach bus: replayed=%v published=%v", fb.replayed, fb.published)
	}
}
