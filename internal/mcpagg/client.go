package mcpagg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Reply is a service's answer to one HTTP request. Body is read as it
// arrives, so a stream can be answered while it is still open, and must be
// closed.
type Reply struct {
	Status int
	Header http.Header
	Body   io.ReadCloser
}

// Caller carries one HTTP request to a service's MCP endpoint. The gateway's
// sends it through its proxy, as whoever ctx says is calling, so the service
// gets that person's identity and nothing else; tests send it over loopback.
// method is the HTTP method and h the request's headers, which the Caller
// sends as they are.
type Caller interface {
	Call(ctx context.Context, service, method string, h http.Header, body []byte) (*Reply, error)
}

// Service names one run of a service: a restart, an update or a new mcp_path
// is a new Run, and nothing learned about the old one is kept.
type Service struct {
	Name string
	Run  string
}

// StatusError is a reply that was neither MCP nor something this package
// could read as an answer.
type StatusError struct {
	Service string
	Status  int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s answered %d %s", e.Service, e.Status, http.StatusText(e.Status))
}

// Options configures a Client.
type Options struct {
	// Name and Version are what the client calls itself to services.
	Name, Version string
	// MaxReply bounds one reply; 8 MiB if zero.
	MaxReply int64
	// SessionIdle is how long an unused legacy session is kept; five
	// minutes if zero.
	SessionIdle time.Duration
	// Now is the clock; time.Now if nil.
	Now func() time.Time
}

// Client reaches services' MCP endpoints in whichever era each speaks. It
// is safe for concurrent use.
type Client struct {
	caller   Caller
	info     map[string]string
	maxReply int64
	idle     time.Duration
	now      func() time.Time
	nextID   atomic.Int64

	mu       sync.Mutex
	eras     map[string]eraEntry // by service name
	sessions map[sessionKey]*session
	// detecting is the asking under way for each run, so requests that
	// arrive together ask a service once.
	detecting map[Service]*detection
}

type detection struct {
	done chan struct{}
	era  Era
	err  error
}

type eraEntry struct {
	run string
	era Era
}

// sessionKey is one caller's session with one run of a service. A legacy
// service may tie a session to the identity it saw at initialize, so a
// session is never shared between callers.
type sessionKey struct {
	service, run, caller string
}

type session struct {
	// mu is held while the session is opened, so concurrent first requests
	// open it once.
	mu      sync.Mutex
	open    bool
	id      string
	version string
	last    time.Time
	// opened is the context the session was opened with, its values kept
	// and its cancellation dropped, so closing it later goes as whoever
	// opened it: a Caller learns who a request is for from the context.
	opened context.Context
}

// NewClient is a Client that reaches services through caller.
func NewClient(caller Caller, o Options) *Client {
	c := &Client{
		caller:    caller,
		info:      map[string]string{"name": o.Name, "version": o.Version},
		maxReply:  o.MaxReply,
		idle:      o.SessionIdle,
		now:       o.Now,
		eras:      map[string]eraEntry{},
		sessions:  map[sessionKey]*session{},
		detecting: map[Service]*detection{},
	}
	if c.maxReply <= 0 {
		c.maxReply = 8 << 20
	}
	if c.idle <= 0 {
		c.idle = 5 * time.Minute
	}
	if c.now == nil {
		c.now = time.Now
	}
	return c
}

// Request sends one request to svc on caller's behalf and returns its
// response, which may be a JSON-RPC error. params must be an object or
// empty; extra headers, such as Mcp-Param-* from ParamHeaders, go with it to
// a modern service and are dropped for a legacy one. caller is who the
// request is for, an access token's id, which legacy sessions are kept by.
func (c *Client) Request(ctx context.Context, svc Service, caller, method string, params json.RawMessage, extra http.Header) (Response, error) {
	era, err := c.Era(ctx, svc)
	if err != nil {
		return Response{}, err
	}
	if era == Modern {
		return c.modern(ctx, svc, method, params, extra)
	}
	return c.legacy(ctx, svc, caller, method, params)
}

// Era is the era svc speaks, asked once per run and then remembered. A
// failure to reach it isn't remembered, so the next request asks again.
func (c *Client) Era(ctx context.Context, svc Service) (Era, error) {
	c.mu.Lock()
	e, ok := c.eras[svc.Name]
	c.mu.Unlock()
	if ok && e.run == svc.Run {
		return e.era, nil
	}
	if ok {
		// A new run: what was known about the old one, sessions included,
		// no longer holds.
		c.Forget(svc.Name)
	}
	c.mu.Lock()
	d, waiting := c.detecting[svc]
	if !waiting {
		d = &detection{done: make(chan struct{})}
		c.detecting[svc] = d
	}
	c.mu.Unlock()
	if waiting {
		select {
		case <-d.done:
			// The request that asked was given up on by its own caller;
			// that says nothing about this one, which asks for itself.
			if ctxErr(d.err) && ctx.Err() == nil {
				return c.Era(ctx, svc)
			}
			return d.era, d.err
		case <-ctx.Done():
			return EraUnknown, ctx.Err()
		}
	}

	d.era, d.err = c.detect(ctx, svc)
	c.mu.Lock()
	delete(c.detecting, svc)
	if d.err == nil {
		c.eras[svc.Name] = eraEntry{run: svc.Run, era: d.era}
	}
	c.mu.Unlock()
	close(d.done)
	return d.era, d.err
}

// detect asks a service the modern way first, as the spec has an HTTP
// client do. Only an answer that shows the service speaks 2026-07-28 makes
// it modern. Any other answer an MCP server could give, such as a legacy
// server's complaint that it has no session, makes it legacy; anything that
// says nothing about MCP at all, such as a 502 from a service that's down,
// is an error and not remembered.
func (c *Client) detect(ctx context.Context, svc Service) (Era, error) {
	id := c.id()
	params, err := c.modernParams(nil)
	if err != nil {
		return EraUnknown, err
	}
	body := mustMarshal(Request{JSONRPC: "2.0", ID: id, Method: "server/discover", Params: params})
	rep, err := c.caller.Call(ctx, svc.Name, http.MethodPost, c.modernHeaders("server/discover", ""), body)
	if err != nil {
		return EraUnknown, err
	}
	defer closeBody(rep)
	switch rep.Status {
	case http.StatusOK, http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed:
	default:
		return EraUnknown, &StatusError{Service: svc.Name, Status: rep.Status}
	}
	resp, err := readReply(rep.Header.Get("Content-Type"), rep.Body, c.maxReply, id, nil)
	if err != nil || resp.Error != nil {
		// Unreadable, or an error: a modern server that supported our
		// version would have answered, so either way it's legacy, or not
		// MCP at all, which initialize will show.
		return Legacy, nil
	}
	var dr struct {
		SupportedVersions []string `json:"supportedVersions"`
	}
	if json.Unmarshal(resp.Result, &dr) == nil && slices.Contains(dr.SupportedVersions, ModernVersion) {
		return Modern, nil
	}
	return Legacy, nil
}

func (c *Client) modernParams(params json.RawMessage) (json.RawMessage, error) {
	return withMeta(params, map[string]any{
		MetaProtocolVersion:    ModernVersion,
		MetaClientCapabilities: map[string]any{},
		MetaClientInfo:         c.info,
	})
}

func (c *Client) modernHeaders(method, name string) http.Header {
	h := baseHeaders()
	h.Set(HeaderProtocolVersion, ModernVersion)
	h.Set(HeaderMethod, method)
	if name != "" {
		h.Set(HeaderName, EncodeHeaderValue(name))
	}
	return h
}

func baseHeaders() http.Header {
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("Accept", "application/json, text/event-stream")
	return h
}

func (c *Client) modern(ctx context.Context, svc Service, method string, params json.RawMessage, extra http.Header) (Response, error) {
	if len(params) > 0 && !isObject(params) {
		return Response{}, errors.New("mcpagg: params must be an object")
	}
	var name string
	if p, ok := namedMethods[method]; ok {
		n, err := stringParam(params, p)
		if err != nil {
			return Response{}, fmt.Errorf("mcpagg: %s needs params.%s", method, p)
		}
		name = n
	}
	full, err := c.modernParams(params)
	if err != nil {
		return Response{}, err
	}
	h := c.modernHeaders(method, name)
	for k, vs := range extra {
		if len(k) > len(HeaderParamPrefix) && http.CanonicalHeaderKey(k[:len(HeaderParamPrefix)]) == http.CanonicalHeaderKey(HeaderParamPrefix) {
			h[http.CanonicalHeaderKey(k)] = vs
		}
	}
	id := c.id()
	rep, err := c.caller.Call(ctx, svc.Name, http.MethodPost, h, mustMarshal(Request{JSONRPC: "2.0", ID: id, Method: method, Params: full}))
	if err != nil {
		return Response{}, err
	}
	defer closeBody(rep)
	// A modern server answers a request it refuses with a 4xx and a
	// JSON-RPC error in the body; that error is the answer.
	resp, rerr := readReply(rep.Header.Get("Content-Type"), rep.Body, c.maxReply, id, nil)
	if rerr == nil {
		return resp, nil
	}
	if rep.Status != http.StatusOK {
		return Response{}, &StatusError{Service: svc.Name, Status: rep.Status}
	}
	return Response{}, fmt.Errorf("%s: %w", svc.Name, rerr)
}

func (c *Client) legacy(ctx context.Context, svc Service, caller, method string, params json.RawMessage) (Response, error) {
	if len(params) > 0 && !isObject(params) {
		return Response{}, errors.New("mcpagg: params must be an object")
	}
	for attempt := 0; ; attempt++ {
		s, err := c.session(ctx, svc, caller)
		if err != nil {
			return Response{}, err
		}
		resp, status, err := c.legacySend(ctx, svc, s, method, params)
		// A 404 to a request with a session is the legacy sign that the
		// session has ended; a new one is opened and the request tried once
		// more.
		if status == http.StatusNotFound && s.id != "" && attempt == 0 {
			c.dropSession(sessionKey{svc.Name, svc.Run, caller}, s)
			continue
		}
		return resp, err
	}
}

// legacySend sends one request in a session, declining any request the
// service makes of its own while answering.
func (c *Client) legacySend(ctx context.Context, svc Service, s *session, method string, params json.RawMessage) (Response, int, error) {
	id := c.id()
	rep, err := c.caller.Call(ctx, svc.Name, http.MethodPost, legacyHeaders(s), mustMarshal(Request{JSONRPC: "2.0", ID: id, Method: method, Params: params}))
	if err != nil {
		return Response{}, 0, err
	}
	defer closeBody(rep)
	if rep.Status != http.StatusOK {
		// A legacy server can put a JSON-RPC error in a 4xx too; it's
		// worth more to the caller than a status.
		if resp, err := readReply(rep.Header.Get("Content-Type"), rep.Body, c.maxReply, id, nil); err == nil && resp.Error != nil {
			return resp, rep.Status, nil
		}
		return Response{}, rep.Status, &StatusError{Service: svc.Name, Status: rep.Status}
	}
	resp, err := readReply(rep.Header.Get("Content-Type"), rep.Body, c.maxReply, id, func(m message) {
		c.decline(ctx, svc, s, m)
	})
	if err != nil {
		return Response{}, rep.Status, fmt.Errorf("%s: %w", svc.Name, err)
	}
	return resp, rep.Status, nil
}

// decline answers a request a legacy service sent in the middle of a reply,
// such as elicitation/create, which this client can't put to anyone. The
// service gets an error and can carry on or fail the call; either is better
// than waiting for an answer that never comes.
func (c *Client) decline(ctx context.Context, svc Service, s *session, m message) {
	body := mustMarshal(Failure(m.ID, NewError(CodeMethodNotFound, "%s isn't supported through the Outpost MCP gateway", m.Method)))
	rep, err := c.caller.Call(ctx, svc.Name, http.MethodPost, legacyHeaders(s), body)
	if err == nil {
		closeBody(rep)
	}
	// An error here leaves the service to time out on its own request,
	// which it has to handle anyway; nothing better can be done from here.
}

func legacyHeaders(s *session) http.Header {
	h := baseHeaders()
	if s.version != "" {
		h.Set(HeaderProtocolVersion, s.version)
	}
	if s.id != "" {
		h.Set(HeaderSessionID, s.id)
	}
	return h
}

// session is caller's open session with svc, opened if there is none.
func (c *Client) session(ctx context.Context, svc Service, caller string) (*session, error) {
	key := sessionKey{svc.Name, svc.Run, caller}
	c.mu.Lock()
	s, ok := c.sessions[key]
	if !ok {
		s = &session{}
		c.sessions[key] = s
	}
	c.mu.Unlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.open {
		s.opened = context.WithoutCancel(ctx)
		if err := c.initialize(ctx, svc, s); err != nil {
			c.mu.Lock()
			if c.sessions[key] == s {
				delete(c.sessions, key)
			}
			c.mu.Unlock()
			return nil, err
		}
		s.open = true
	}
	s.last = c.now()
	return s, nil
}

// initialize opens a legacy session: initialize, then the notification that
// says it's done. A server that keeps no sessions sends no Mcp-Session-Id,
// and the session is then only the version agreed.
func (c *Client) initialize(ctx context.Context, svc Service, s *session) error {
	id := c.id()
	params := mustMarshal(map[string]any{
		"protocolVersion": LatestLegacy,
		"capabilities":    map[string]any{},
		"clientInfo":      c.info,
	})
	rep, err := c.caller.Call(ctx, svc.Name, http.MethodPost, baseHeaders(), mustMarshal(Request{JSONRPC: "2.0", ID: id, Method: "initialize", Params: params}))
	if err != nil {
		return err
	}
	resp, err := readReply(rep.Header.Get("Content-Type"), rep.Body, c.maxReply, id, nil)
	closeBody(rep)
	if rep.Status != http.StatusOK {
		return &StatusError{Service: svc.Name, Status: rep.Status}
	}
	if err != nil {
		return fmt.Errorf("%s: initialize: %w", svc.Name, err)
	}
	if resp.Error != nil {
		return fmt.Errorf("%s: initialize: %w", svc.Name, resp.Error)
	}
	var ir struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if json.Unmarshal(resp.Result, &ir) != nil || !slices.Contains(LegacyVersions, ir.ProtocolVersion) {
		return fmt.Errorf("%s: initialize: protocol version %q isn't one this gateway speaks", svc.Name, ir.ProtocolVersion)
	}
	s.id = rep.Header.Get(HeaderSessionID)
	s.version = ir.ProtocolVersion

	rep, err = c.caller.Call(ctx, svc.Name, http.MethodPost, legacyHeaders(s), mustMarshal(Request{JSONRPC: "2.0", Method: "notifications/initialized"}))
	if err != nil {
		return err
	}
	closeBody(rep)
	if rep.Status >= 300 {
		return fmt.Errorf("%s: notifications/initialized: %w", svc.Name, &StatusError{Service: svc.Name, Status: rep.Status})
	}
	return nil
}

// dropSession forgets s, if it is still the session kept for key, and ends
// it at the service.
func (c *Client) dropSession(key sessionKey, s *session) {
	c.mu.Lock()
	if c.sessions[key] == s {
		delete(c.sessions, key)
	}
	c.mu.Unlock()
	c.end(key.service, s)
}

// end closes a session at the service, with a short deadline of its own:
// the request that ended it may already be gone.
func (c *Client) end(service string, s *session) {
	// The lock waits out a session still being opened, whose id isn't
	// known until it is.
	s.mu.Lock()
	id, open, opened := s.id, s.open, s.opened
	s.mu.Unlock()
	if !open || id == "" {
		return
	}
	ctx, cancel := context.WithTimeout(opened, 5*time.Second)
	defer cancel()
	rep, err := c.caller.Call(ctx, service, http.MethodDelete, legacyHeaders(s), nil)
	if err == nil {
		closeBody(rep)
	}
	// A service that won't close a session will expire it itself.
}

// Forget drops everything known about a service: its era, and every
// session with it, which are closed. The gateway calls it when the service
// stops or its route changes.
func (c *Client) Forget(service string) {
	c.forget(func(k sessionKey) bool { return k.service == service }, func() { delete(c.eras, service) })
}

// ForgetCaller closes every session kept for caller, for a token that has
// been revoked or a user who can no longer sign in.
func (c *Client) ForgetCaller(caller string) {
	c.forget(func(k sessionKey) bool { return k.caller == caller }, nil)
}

// Sweep closes sessions unused for longer than SessionIdle.
func (c *Client) Sweep() {
	cutoff := c.now().Add(-c.idle)
	c.mu.Lock()
	var old []sessionKey
	for k, s := range c.sessions {
		// A session being opened holds its lock; it's in use, not idle.
		if s.mu.TryLock() {
			if s.open && s.last.Before(cutoff) {
				old = append(old, k)
			}
			s.mu.Unlock()
		}
	}
	c.mu.Unlock()
	keep := map[sessionKey]bool{}
	for _, k := range old {
		keep[k] = true
	}
	c.forget(func(k sessionKey) bool { return keep[k] }, nil)
}

func (c *Client) forget(match func(sessionKey) bool, also func()) {
	c.mu.Lock()
	var gone []struct {
		service string
		s       *session
	}
	for k, s := range c.sessions {
		if match(k) {
			gone = append(gone, struct {
				service string
				s       *session
			}{k.service, s})
			delete(c.sessions, k)
		}
	}
	if also != nil {
		also()
	}
	c.mu.Unlock()
	for _, g := range gone {
		c.end(g.service, g.s)
	}
}

func (c *Client) id() json.RawMessage {
	return json.RawMessage(strconv.FormatInt(c.nextID.Add(1), 10))
}

// closeBody drains a little of what's left, so the connection can be used
// again, and closes the body.
func closeBody(rep *Reply) {
	if rep == nil || rep.Body == nil {
		return
	}
	_, _ = io.CopyN(io.Discard, rep.Body, 4<<10) // only to reuse the connection; what's left doesn't matter
	_ = rep.Body.Close()                         // a close error on a read body says nothing to act on
}

func ctxErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
