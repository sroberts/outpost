package mcpagg

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func toolsResult(t *testing.T, resp Response) []string {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("got error %v", resp.Error)
	}
	var r struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(resp.Result, &r); err != nil {
		t.Fatalf("result %s: %v", resp.Result, err)
	}
	var names []string
	for _, tl := range r.Tools {
		names = append(names, tl.Name)
	}
	return names
}

func TestClient_EachEra(t *testing.T) {
	cases := []struct {
		name     string
		fake     func(*testing.T) *fakeServer
		want     Era
		wantText string
	}{
		{"modern", func(t *testing.T) *fakeServer { return newFake(t, Modern) }, Modern, "modern"},
		{"modern streamed", func(t *testing.T) *fakeServer { f := newFake(t, Modern); f.stream = true; return f }, Modern, "modern"},
		{"legacy stateful", func(t *testing.T) *fakeServer { f := newFake(t, Legacy); f.stateful = true; return f }, Legacy, "legacy"},
		{"legacy stateless", func(t *testing.T) *fakeServer { return newFake(t, Legacy) }, Legacy, "legacy"},
		{"legacy streamed", func(t *testing.T) *fakeServer {
			f := newFake(t, Legacy)
			f.stateful, f.stream = true, true
			return f
		}, Legacy, "legacy"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.serve("svc", tc.fake(t))
			svc := Service{Name: "svc", Run: "1"}
			ctx := context.Background()

			era, err := h.client.Era(ctx, svc)
			if err != nil || era != tc.want {
				t.Fatalf("Era = %v, %v; want %v", era, err, tc.want)
			}
			resp, err := h.client.Request(ctx, svc, "tok1", "tools/list", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := toolsResult(t, resp); !slices.Equal(got, []string{"echo"}) {
				t.Fatalf("tools = %v", got)
			}
			resp, err = h.client.Request(ctx, svc, "tok1", "tools/call", json.RawMessage(`{"name":"echo","arguments":{}}`), nil)
			if err != nil || resp.Error != nil {
				t.Fatalf("call: %v %v", err, resp.Error)
			}
			if !strings.Contains(string(resp.Result), tc.wantText) {
				t.Fatalf("call result %s", resp.Result)
			}
		})
	}
}

func TestClient_ModernRequestShape(t *testing.T) {
	h := newHarness(t)
	f := newFake(t, Modern)
	h.serve("svc", f)
	svc := Service{Name: "svc", Run: "1"}
	extra := http.Header{}
	extra.Set("Mcp-Param-Region", "eu")
	extra.Set("X-Not-Ours", "dropped")
	params := json.RawMessage(`{"name":"é tool","arguments":{"a":1},"_meta":{"progressToken":"p1"}}`)
	if _, err := h.client.Request(context.Background(), svc, "tok", "tools/call", params, extra); err != nil {
		t.Fatal(err)
	}
	got := f.last("tools/call")
	if got.header.Get(HeaderProtocolVersion) != ModernVersion || got.header.Get(HeaderMethod) != "tools/call" {
		t.Errorf("headers %v", got.header)
	}
	if n, _ := DecodeHeaderValue(got.header.Get(HeaderName)); n != "é tool" {
		t.Errorf("Mcp-Name = %q decodes to %q", got.header.Get(HeaderName), n)
	}
	if got.header.Get("Mcp-Param-Region") != "eu" || got.header.Get("X-Not-Ours") != "" {
		t.Errorf("extra headers: %v", got.header)
	}
	if got.session != "" {
		t.Errorf("a modern request carried a session")
	}
	meta := requestMeta(got.params)
	if string(meta["progressToken"]) != `"p1"` {
		t.Errorf("the caller's own _meta was lost: %s", got.params)
	}
	if string(meta[MetaProtocolVersion]) != `"`+ModernVersion+`"` || string(meta[MetaClientCapabilities]) != `{}` {
		t.Errorf("_meta = %s", got.params)
	}
	var p map[string]json.RawMessage
	_ = json.Unmarshal(got.params, &p)
	if string(p["arguments"]) != `{"a":1}` {
		t.Errorf("arguments changed: %s", p["arguments"])
	}
}

func TestClient_LegacySessionsArePerCaller(t *testing.T) {
	h := newHarness(t)
	f := newFake(t, Legacy)
	f.stateful = true
	h.serve("svc", f)
	svc := Service{Name: "svc", Run: "1"}
	for _, who := range []string{"a", "b", "a"} {
		if _, err := h.client.Request(withCaller(context.Background(), who), svc, who, "tools/list", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sessions) != 2 {
		t.Fatalf("sessions = %v; want one for each caller", f.sessions)
	}
	byCaller := map[string]string{}
	for id, who := range f.sessions {
		byCaller[who] = id
	}
	for _, s := range f.seen {
		if s.method != "tools/list" {
			continue
		}
		if who := s.header.Get("X-Test-Caller"); byCaller[who] != s.session {
			t.Errorf("caller %s used session %s, not its own %s", who, s.session, byCaller[who])
		}
	}
}

func TestClient_ConcurrentFirstRequestsOpenOneSession(t *testing.T) {
	h := newHarness(t)
	f := newFake(t, Legacy)
	f.stateful = true
	h.serve("svc", f)
	svc := Service{Name: "svc", Run: "1"}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := h.client.Request(context.Background(), svc, "a", "tools/list", nil, nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := countMethod(f.methods(), "initialize"); n != 1 {
		t.Fatalf("methods = %v; want exactly one initialize", f.methods())
	}
	if n := countMethod(f.methods(), "server/discover"); n != 1 {
		t.Fatalf("methods = %v; want the service asked its era once", f.methods())
	}
}

func TestClient_ExpiredSessionIsReopenedOnce(t *testing.T) {
	h := newHarness(t)
	f := newFake(t, Legacy)
	f.stateful = true
	h.serve("svc", f)
	svc := Service{Name: "svc", Run: "1"}
	ctx := context.Background()
	if _, err := h.client.Request(ctx, svc, "a", "tools/list", nil, nil); err != nil {
		t.Fatal(err)
	}
	// The server forgets every session, as one does on its own expiry.
	f.mu.Lock()
	f.sessions = map[string]string{}
	f.mu.Unlock()
	resp, err := h.client.Request(ctx, svc, "a", "tools/list", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	toolsResult(t, resp)
	if n := countMethod(f.methods(), "initialize"); n != 2 {
		t.Fatalf("initialize sent %d times; want 2", n)
	}
}

func TestClient_DeclinesAServersOwnRequest(t *testing.T) {
	h := newHarness(t)
	f := newFake(t, Legacy)
	f.stateful, f.elicit = true, true
	h.serve("svc", f)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := h.client.Request(ctx, Service{Name: "svc", Run: "1"}, "a", "tools/call", json.RawMessage(`{"name":"echo"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(resp.Result), `"isError":true`) {
		t.Fatalf("result %s", resp.Result)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.declined) != 1 {
		t.Fatalf("declined = %d; want 1", len(f.declined))
	}
	var d Response
	_ = json.Unmarshal(f.declined[0], &d)
	if string(d.ID) != `"ask-1"` || d.Error == nil || d.Error.Code != CodeMethodNotFound {
		t.Fatalf("decline = %s", f.declined[0])
	}
}

func TestClient_DownServiceIsNotRemembered(t *testing.T) {
	h := newHarness(t)
	svc := Service{Name: "svc", Run: "1"}
	_, err := h.client.Era(context.Background(), svc)
	var se *StatusError
	if !errors.As(err, &se) || se.Status != http.StatusBadGateway {
		t.Fatalf("err = %v; want a 502", err)
	}
	h.serve("svc", newFake(t, Modern))
	if era, err := h.client.Era(context.Background(), svc); err != nil || era != Modern {
		t.Fatalf("after it came up: %v %v", era, err)
	}
}

func TestClient_NewRunIsAskedAgain(t *testing.T) {
	h := newHarness(t)
	legacy := newFake(t, Legacy)
	legacy.stateful = true
	h.serve("svc", legacy)
	ctx := context.Background()
	if _, err := h.client.Request(ctx, Service{"svc", "1"}, "a", "tools/list", nil, nil); err != nil {
		t.Fatal(err)
	}
	// A new run of the same process, such as a changed mcp_path: the old
	// run's session is closed and a new one opened.
	if _, err := h.client.Request(ctx, Service{"svc", "2"}, "a", "tools/list", nil, nil); err != nil {
		t.Fatal(err)
	}
	legacy.mu.Lock()
	deleted, opened := len(legacy.deleted), countMethod(methodsOf(legacy.seen), "initialize")
	legacy.mu.Unlock()
	if deleted != 1 || opened != 2 {
		t.Fatalf("deleted %d, initialize %d; want 1 and 2", deleted, opened)
	}
	if got := countMethod(legacy.methods(), "server/discover"); got != 2 {
		t.Fatalf("discover sent %d times; want once per run", got)
	}

	// Updated to a modern release.
	h.serve("svc", newFake(t, Modern))
	era, err := h.client.Era(ctx, Service{"svc", "3"})
	if err != nil || era != Modern {
		t.Fatalf("era = %v %v", era, err)
	}
}

func countMethod(methods []string, m string) int {
	n := 0
	for _, x := range methods {
		if x == m {
			n++
		}
	}
	return n
}

func methodsOf(seen []seenRequest) []string {
	var out []string
	for _, s := range seen {
		out = append(out, s.method)
	}
	return out
}

func TestClient_SweepAndForgetCaller(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	var mu sync.Mutex
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	f := newFake(t, Legacy)
	f.stateful = true
	h := newHarness(t)
	h.client = NewClient(h.caller, Options{Name: "outpost", SessionIdle: time.Minute, Now: clock})
	h.serve("svc", f)
	svc := Service{"svc", "1"}
	ctx := context.Background()
	for _, who := range []string{"a", "b"} {
		if _, err := h.client.Request(ctx, svc, who, "tools/list", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	now = now.Add(2 * time.Minute)
	mu.Unlock()
	if _, err := h.client.Request(ctx, svc, "b", "tools/list", nil, nil); err != nil {
		t.Fatal(err)
	}
	h.client.Sweep()
	f.mu.Lock()
	if len(f.deleted) != 1 || len(f.sessions) != 1 {
		t.Fatalf("after sweep: deleted %v, open %v; want only a's closed", f.deleted, f.sessions)
	}
	f.mu.Unlock()
	h.client.ForgetCaller("b")
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.deleted) != 2 || len(f.sessions) != 0 {
		t.Fatalf("after ForgetCaller: deleted %v, open %v", f.deleted, f.sessions)
	}
}

func TestClient_ReplyOverTheLimit(t *testing.T) {
	h := newHarness(t)
	h.client = NewClient(h.caller, Options{Name: "outpost", MaxReply: 64})
	h.serve("svc", newFake(t, Modern))
	// discover itself is over 64 bytes, so the service reads as legacy and
	// initialize fails: an oversized reply is never taken as an answer.
	_, err := h.client.Request(context.Background(), Service{"svc", "1"}, "a", "tools/list", nil, nil)
	if err == nil {
		t.Fatal("a reply over the limit was accepted")
	}
}

func TestClient_ClosesASessionAsWhoOpenedIt(t *testing.T) {
	h := newHarness(t)
	f := newFake(t, Legacy)
	f.stateful = true
	h.serve("svc", f)
	ctx, cancel := context.WithCancel(withCaller(context.Background(), "alice"))
	if _, err := h.client.Request(ctx, Service{"svc", "1"}, "tok-a", "tools/list", nil, nil); err != nil {
		t.Fatal(err)
	}
	// The request that opened it is long over by the time it's closed.
	cancel()
	h.client.ForgetCaller("tok-a")
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.deletedBy) != 1 || f.deletedBy[0] != "alice" {
		t.Fatalf("closed as %q; want alice", f.deletedBy)
	}
}
