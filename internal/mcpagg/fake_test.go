package mcpagg

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeServer is an MCP server of one era, enough of one to drive the client:
// discover or initialize, tools/list and tools/call. It records what it saw.
type fakeServer struct {
	t   *testing.T
	era Era
	// stateful hands out Mcp-Session-Id (legacy only).
	stateful bool
	// stream answers in server-sent events.
	stream bool
	// elicit makes tools/call ask the client something first, on the
	// stream, and wait for the answer.
	elicit bool

	mu       sync.Mutex
	sessions map[string]string // id → the X-Test-Caller it was opened by
	next     int
	seen     []seenRequest
	declined []json.RawMessage
	deleted  []string
	// deletedBy is who each DELETE came as.
	deletedBy []string
	answered  chan struct{}
}

type seenRequest struct {
	method  string
	header  http.Header
	params  json.RawMessage
	session string
}

func newFake(t *testing.T, era Era) *fakeServer {
	return &fakeServer{t: t, era: era, sessions: map[string]string{}, answered: make(chan struct{}, 8)}
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		f.mu.Lock()
		id := r.Header.Get(HeaderSessionID)
		f.deleted = append(f.deleted, id)
		f.deletedBy = append(f.deletedBy, r.Header.Get("X-Test-Caller"))
		delete(f.sessions, id)
		f.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		return
	}
	body, _ := io.ReadAll(r.Body)
	var m message
	if err := json.Unmarshal(body, &m); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	// The client's answer to a request of ours.
	if m.isResponse() {
		f.mu.Lock()
		f.declined = append(f.declined, body)
		f.mu.Unlock()
		f.answered <- struct{}{}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	f.mu.Lock()
	f.seen = append(f.seen, seenRequest{m.Method, r.Header.Clone(), m.Params, r.Header.Get(HeaderSessionID)})
	f.mu.Unlock()

	if f.era == Modern {
		f.serveModern(w, r, m)
		return
	}
	f.serveLegacy(w, r, m)
}

func (f *fakeServer) serveModern(w http.ResponseWriter, r *http.Request, m message) {
	meta := requestMeta(m.Params)
	if _, ok := meta[MetaProtocolVersion]; !ok {
		f.reply(w, http.StatusBadRequest, m.ID, nil, NewError(CodeInvalidParams, "missing _meta"))
		return
	}
	if r.Header.Get(HeaderMethod) != m.Method {
		f.reply(w, http.StatusBadRequest, m.ID, nil, NewError(CodeHeaderMismatch, "method header"))
		return
	}
	switch m.Method {
	case "server/discover":
		f.reply(w, http.StatusOK, m.ID, map[string]any{"resultType": "complete", "supportedVersions": []string{ModernVersion}, "capabilities": map[string]any{"tools": map[string]any{}}, "ttlMs": 1000, "cacheScope": "private"}, nil)
	case "tools/list":
		f.reply(w, http.StatusOK, m.ID, map[string]any{"resultType": "complete", "tools": []any{map[string]any{"name": "echo", "inputSchema": map[string]any{"type": "object"}}}}, nil)
	case "tools/call":
		f.reply(w, http.StatusOK, m.ID, map[string]any{"resultType": "complete", "content": []any{map[string]any{"type": "text", "text": "modern"}}}, nil)
	default:
		f.reply(w, http.StatusNotFound, m.ID, nil, NewError(CodeMethodNotFound, "no such method"))
	}
}

func (f *fakeServer) serveLegacy(w http.ResponseWriter, r *http.Request, m message) {
	if m.Method == "initialize" {
		if f.stateful {
			f.mu.Lock()
			f.next++
			id := fmt.Sprintf("s%d", f.next)
			f.sessions[id] = r.Header.Get("X-Test-Caller")
			f.mu.Unlock()
			w.Header().Set(HeaderSessionID, id)
		}
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(m.Params, &p)
		f.reply(w, http.StatusOK, m.ID, map[string]any{"protocolVersion": NegotiateLegacy(p.ProtocolVersion), "capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "fake"}}, nil)
		return
	}
	if f.stateful {
		f.mu.Lock()
		_, ok := f.sessions[r.Header.Get(HeaderSessionID)]
		f.mu.Unlock()
		if r.Header.Get(HeaderSessionID) == "" {
			// What a typical stateful SDK says to a request with no session.
			f.reply(w, http.StatusBadRequest, json.RawMessage("null"), nil, NewError(-32000, "Bad Request: No valid session ID provided"))
			return
		}
		if !ok {
			http.Error(w, "session not found", http.StatusNotFound)
			return
		}
	}
	if len(m.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	switch m.Method {
	case "tools/list":
		f.reply(w, http.StatusOK, m.ID, map[string]any{"tools": []any{map[string]any{"name": "echo", "inputSchema": map[string]any{"type": "object"}}}}, nil)
	case "tools/call":
		if f.elicit {
			f.elicitThenAnswer(w, m.ID)
			return
		}
		f.reply(w, http.StatusOK, m.ID, map[string]any{"content": []any{map[string]any{"type": "text", "text": "legacy"}}}, nil)
	default:
		f.reply(w, http.StatusOK, m.ID, nil, NewError(CodeMethodNotFound, "Method not found"))
	}
}

// elicitThenAnswer asks the client something on the stream and only answers
// the call once the client has replied, as a real server would.
func (f *fakeServer) elicitThenAnswer(w http.ResponseWriter, id json.RawMessage) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, "event: message\ndata: %s\n\n", `{"jsonrpc":"2.0","method":"notifications/progress","params":{"progress":1}}`)
	fmt.Fprintf(w, "event: message\ndata: %s\n\n", `{"jsonrpc":"2.0","id":"ask-1","method":"elicitation/create","params":{}}`)
	w.(http.Flusher).Flush()
	select {
	case <-f.answered:
	case <-time.After(5 * time.Second):
		f.t.Error("the client never answered the server's request")
		return
	}
	b, _ := json.Marshal(Result(id, json.RawMessage(`{"content":[],"isError":true}`)))
	fmt.Fprintf(w, "data: %s\n\n", b)
}

func (f *fakeServer) reply(w http.ResponseWriter, status int, id json.RawMessage, result any, e *Error) {
	var resp Response
	if e != nil {
		resp = Failure(id, e)
	} else {
		resp = Result(id, mustMarshal(result))
	}
	b, _ := json.Marshal(resp)
	if f.stream && status == http.StatusOK {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(status)
		fmt.Fprintf(w, ": priming\n\nevent: message\ndata: %s\n\n", b)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func (f *fakeServer) methods() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, s := range f.seen {
		out = append(out, s.method)
	}
	return out
}

func (f *fakeServer) last(method string) seenRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.seen) - 1; i >= 0; i-- {
		if f.seen[i].method == method {
			return f.seen[i]
		}
	}
	f.t.Fatalf("server never saw %s", method)
	return seenRequest{}
}

// httpCaller reaches fake services over loopback, by name, and tells each
// which caller a request is for, the way the gateway's identity would.
type httpCaller struct {
	mu   sync.Mutex
	urls map[string]string
}

type callerKey struct{}

func withCaller(ctx context.Context, who string) context.Context {
	return context.WithValue(ctx, callerKey{}, who)
}

func (c *httpCaller) Call(ctx context.Context, service, method string, h http.Header, body []byte) (*Reply, error) {
	c.mu.Lock()
	u, ok := c.urls[service]
	c.mu.Unlock()
	if !ok {
		return &Reply{Status: http.StatusBadGateway, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("down"))}, nil
	}
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header = h.Clone()
	if who, ok := ctx.Value(callerKey{}).(string); ok {
		req.Header.Set("X-Test-Caller", who)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	return &Reply{Status: resp.StatusCode, Header: resp.Header, Body: resp.Body}, nil
}

// harness is a client and the fake services it reaches.
type harness struct {
	t      *testing.T
	caller *httpCaller
	client *Client
}

func newHarness(t *testing.T) *harness {
	c := &httpCaller{urls: map[string]string{}}
	return &harness{t: t, caller: c, client: NewClient(c, Options{Name: "outpost", Version: "test"})}
}

func (h *harness) serve(name string, f *fakeServer) {
	srv := httptest.NewServer(f)
	h.t.Cleanup(srv.Close)
	h.caller.mu.Lock()
	h.caller.urls[name] = srv.URL + "/mcp"
	h.caller.mu.Unlock()
}
