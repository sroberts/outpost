package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sroberts/outpost/internal/version"
)

const (
	// probeTimeout bounds one app's check, start to finish.
	probeTimeout = 10 * time.Second
	// probeMaxBody bounds what a check keeps of one answer. A tools list
	// is the largest, and a few hundred tools fit.
	probeMaxBody = 1 << 20
	// probeMaxPages bounds how many pages of tools a check follows.
	probeMaxPages = 5
)

// mcpProbe is how a check of an app's MCP endpoint went, in words.
type mcpProbe struct {
	OK      bool
	Tools   int
	Problem string // why it failed, or what a client will refuse
}

// Words is the result as the page says it.
func (p mcpProbe) Words() string {
	switch {
	case p.Problem != "":
		return p.Problem
	case p.Tools == 0:
		return "Connected, but it offers no tools."
	case p.Tools == 1:
		return "Connected: 1 tool."
	default:
		return fmt.Sprintf("Connected: %d tools.", p.Tools)
	}
}

// probeCapture keeps an answer served in-process, up to probeMaxBody.
type probeCapture struct {
	h      http.Header
	status int
	body   bytes.Buffer
}

func (c *probeCapture) Header() http.Header { return c.h }

func (c *probeCapture) WriteHeader(status int) {
	if c.status == 0 {
		c.status = status
	}
}

func (c *probeCapture) Write(p []byte) (int, error) {
	c.WriteHeader(http.StatusOK)
	if room := probeMaxBody - c.body.Len(); room > 0 {
		if len(p) > room {
			c.body.Write(p[:room])
		} else {
			c.body.Write(p)
		}
	}
	return len(p), nil
}

// Flush is there so the proxy, which flushes as it goes, has one to call.
func (c *probeCapture) Flush() {}

// rpcAnswer is a JSON-RPC response, as much of it as a check reads.
type rpcAnswer struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// probeMCP runs what a client does on connecting, initialize then
// tools/list, through serve, the portal's own handler for the request, so
// it takes the path a client's request would: the token, its scope, the
// allow list, the proxy. path is the portal path asked for and auth the
// Authorization header, if any. from is the browser's request, whose
// address the check is made from.
func (g *Gateway) probeMCP(from *http.Request, rt route, path, auth string, serve http.HandlerFunc) mcpProbe {
	ctx, cancel := context.WithTimeout(from.Context(), probeTimeout)
	defer cancel()
	p := &prober{g: g, ctx: ctx, from: from, rt: rt, path: path, auth: auth, serve: serve}
	return p.run()
}

type prober struct {
	g       *Gateway
	ctx     context.Context
	from    *http.Request
	rt      route
	path    string
	auth    string
	serve   http.HandlerFunc
	session string
	proto   string
}

func (p *prober) run() mcpProbe {
	init := map[string]any{
		"protocolVersion": ownMCPProtocol,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "outpost-connect", "version": version.Get().Version},
	}
	c, ans, problem := p.call(http.MethodPost, "initialize", 1, init)
	if problem != "" {
		return mcpProbe{Problem: problem}
	}
	p.session = c.h.Get("Mcp-Session-Id")
	var ir struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if json.Unmarshal(ans.Result, &ir) != nil {
		return mcpProbe{Problem: "Its answer to initialize wasn't what MCP sends."}
	}
	p.proto = ir.ProtocolVersion
	defer p.end()

	// A notification has no answer to read, only whether it was taken.
	c, _, problem = p.call(http.MethodPost, "notifications/initialized", 0, nil)
	if problem != "" {
		return mcpProbe{Problem: problem}
	}
	if c.status >= 300 {
		return mcpProbe{Problem: p.refused(c, "notifications/initialized")}
	}

	var tools []json.RawMessage
	cursor := ""
	for page := 1; page <= probeMaxPages; page++ {
		var params map[string]any
		if cursor != "" {
			params = map[string]any{"cursor": cursor}
		}
		_, ans, problem := p.call(http.MethodPost, "tools/list", 1+page, params)
		if problem != "" {
			return mcpProbe{Problem: problem}
		}
		var tr struct {
			Tools      []json.RawMessage `json:"tools"`
			NextCursor string            `json:"nextCursor"`
		}
		if json.Unmarshal(ans.Result, &tr) != nil {
			return mcpProbe{Problem: "Its list of tools wasn't what MCP sends."}
		}
		tools = append(tools, tr.Tools...)
		if cursor = tr.NextCursor; cursor == "" {
			break
		}
	}
	for _, t := range tools {
		if problem := toolProblem(t); problem != "" {
			return mcpProbe{Tools: len(tools), Problem: problem}
		}
	}
	return mcpProbe{OK: true, Tools: len(tools)}
}

// end closes the session, if the app opened one. Whatever it says, the
// check is over.
func (p *prober) end() {
	if p.session == "" {
		return
	}
	if req, err := p.request(http.MethodDelete, nil); err == nil {
		p.serve(&probeCapture{h: http.Header{}}, req)
	}
}

func (p *prober) request(method string, body []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(p.ctx, method, p.g.portalOrigin+p.path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	// From the browser's address, so the check counts where it came from.
	req.RemoteAddr = net.JoinHostPort(p.g.clientIP(p.from), "0")
	req.Host = p.g.portalHost
	h := req.Header
	if body != nil {
		h.Set("Content-Type", "application/json")
	}
	h.Set("Accept", "application/json, text/event-stream")
	if p.auth != "" {
		h.Set("Authorization", p.auth)
	}
	if p.session != "" {
		h.Set("Mcp-Session-Id", p.session)
	}
	if p.proto != "" {
		h.Set("MCP-Protocol-Version", p.proto)
	}
	return req, nil
}

// call sends one JSON-RPC message; id 0 is a notification. It returns the
// answer, or a problem in words.
func (p *prober) call(method, rpc string, id int, params any) (*probeCapture, *rpcAnswer, string) {
	msg := map[string]any{"jsonrpc": "2.0", "method": rpc}
	if id != 0 {
		msg["id"] = id
	}
	if params != nil {
		msg["params"] = params
	}
	body, _ := json.Marshal(msg) // maps of strings and numbers always encode
	req, err := p.request(method, body)
	if err != nil {
		return nil, nil, "The check couldn't be made."
	}
	c := &probeCapture{h: http.Header{}}
	p.serve(c, req)
	if c.status == 0 {
		c.status = http.StatusOK
	}
	if id == 0 {
		return c, nil, ""
	}
	if c.status != http.StatusOK {
		return c, nil, p.refused(c, rpc)
	}
	ans, ok := readAnswer(c, id)
	if !ok {
		if p.ctx.Err() != nil {
			return c, nil, fmt.Sprintf("It didn't answer %s within %d seconds.", rpc, int(probeTimeout/time.Second))
		}
		return c, nil, fmt.Sprintf("Its answer to %s wasn't MCP. Check that %s is where it serves MCP.", rpc, p.rt.MCPPath)
	}
	if ans.Error != nil {
		return c, nil, fmt.Sprintf("It refused %s: %s", rpc, strings.TrimSuffix(clipRunes(ans.Error.Message, 200), ".")) + "."
	}
	return c, ans, ""
}

// refused says why a request didn't get an answer.
func (p *prober) refused(c *probeCapture, rpc string) string {
	switch c.status {
	case http.StatusBadGateway:
		return "It isn't answering. Check it's running."
	case http.StatusUnauthorized:
		return "The portal didn't take the token."
	case http.StatusForbidden:
		return "Your account can't open it."
	case http.StatusTooManyRequests:
		return "Too many tries from this address. Try again in a minute."
	}
	return fmt.Sprintf("It answered %s with %d %s, so it may not serve MCP at %s.", rpc, c.status, http.StatusText(c.status), p.rt.MCPPath)
}

// readAnswer finds the response with this id in a JSON body or a stream of
// server-sent events, which Streamable HTTP allows either of.
func readAnswer(c *probeCapture, id int) (*rpcAnswer, bool) {
	want := []byte(fmt.Sprint(id))
	match := func(data []byte) (*rpcAnswer, bool) {
		var a rpcAnswer
		if json.Unmarshal(data, &a) != nil || !bytes.Equal(bytes.TrimSpace(a.ID), want) {
			return nil, false
		}
		return &a, a.Result != nil || a.Error != nil
	}
	if !strings.HasPrefix(c.h.Get("Content-Type"), "text/event-stream") {
		return match(c.body.Bytes())
	}
	var data []byte
	sc := bufio.NewScanner(bytes.NewReader(c.body.Bytes()))
	sc.Buffer(make([]byte, 64<<10), probeMaxBody)
	for sc.Scan() {
		line := sc.Bytes()
		if d, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			data = append(data, bytes.TrimPrefix(d, []byte(" "))...)
			data = append(data, '\n')
			continue
		}
		if len(line) == 0 && len(data) > 0 {
			if a, ok := match(data); ok {
				return a, true
			}
			data = data[:0]
		}
	}
	if len(data) > 0 {
		return match(data)
	}
	return nil, false
}

// toolProblem is what an MCP client will refuse about a tool, such as an
// input schema whose properties are null, which Claude rejects outright.
func toolProblem(raw json.RawMessage) string {
	var t struct {
		Name        string          `json:"name"`
		InputSchema json.RawMessage `json:"inputSchema"`
	}
	if json.Unmarshal(raw, &t) != nil || t.Name == "" {
		return "One of its tools has no name, which clients refuse."
	}
	var schema map[string]json.RawMessage
	if json.Unmarshal(t.InputSchema, &schema) != nil || schema == nil {
		return fmt.Sprintf("Its tool %s has no input schema, which clients refuse.", t.Name)
	}
	if string(bytes.TrimSpace(schema["type"])) != `"object"` {
		return fmt.Sprintf("Its tool %s has an input schema that isn't of type object, which clients refuse.", t.Name)
	}
	if p, ok := schema["properties"]; ok {
		var props map[string]json.RawMessage
		if json.Unmarshal(p, &props) != nil || props == nil {
			return fmt.Sprintf("Its tool %s has input schema properties that aren't an object (null, say), which Claude refuses. The app needs fixing.", t.Name)
		}
	}
	return ""
}

// clipRunes shortens s to n bytes at most, on a rune boundary, since it
// is shown on a page rather than logged.
func clipRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
