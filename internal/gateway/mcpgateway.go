package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/mcpagg"
	"github.com/sroberts/outpost/internal/version"
)

// The merged MCP endpoint: one URL on the portal that lists the tools of
// every app an access token reaches, as <service>__<tool>, and sends each
// call to its app. See docs/design/mcp-gateway.md. mcpagg knows MCP; this
// file decides who may reach what, and carries each call through proxyAsTo,
// so an app gets the same identity it would through /mcp/<name>.
const (
	mcpGatewayPath = "/mcp"
	// mcpGatewayMaxBody bounds a client's request: a call's arguments.
	mcpGatewayMaxBody = 4 << 20
	// mcpGatewayMaxReply bounds what is read of one app's answer.
	mcpGatewayMaxReply = 8 << 20
	// mcpListTimeout is how long one app has to list its tools before the
	// others are answered without it.
	mcpListTimeout = 2 * time.Second
	// mcpListPages bounds how many pages of one app's tools are followed.
	mcpListPages = 5
	// mcpListTTL is how long an app's list is kept when it doesn't say,
	// and mcpListMaxTTL the most it is kept when it does.
	mcpListTTL    = 30 * time.Second
	mcpListMaxTTL = 5 * time.Minute
	// mcpSweepEvery is how often idle legacy sessions are closed.
	mcpSweepEvery = time.Minute
	// mcpOwnPrefix is reserved for Outpost's own tools, so an app named
	// outpost is left out of the merged list.
	mcpOwnPrefix = "outpost"
)

// newMCPGateway is the client the merged endpoint and tasks reach apps with.
// mcp stays nil with the endpoint off, which is what says it is.
func (g *Gateway) newMCPGateway() {
	g.toApps = mcpagg.NewClient(gatewayCaller{g}, mcpagg.Options{
		Name: "outpost", Version: version.Get().Version, MaxReply: mcpGatewayMaxReply,
	})
	g.mcpLists = &mcpListCache{entries: map[mcpListKey]mcpListEntry{}}
	if g.cfg.MCP.Enabled {
		g.mcp = g.toApps
	}
}

// mcpRun names one run of an app for mcpagg: anything that would change how
// it speaks MCP makes a new one.
func mcpRun(rt route) string {
	return strconv.Itoa(rt.Port) + "|" + rt.MCPPath + "|" + rt.Release
}

func mcpAggService(rt route) mcpagg.Service { return mcpagg.Service{Name: rt.Name, Run: mcpRun(rt)} }

// keepMCPFresh closes idle legacy sessions, and forgets what is known about
// any app that has stopped or gone, so its next run is asked afresh.
func (g *Gateway) keepMCPFresh(ctx context.Context) {
	t := time.NewTicker(routeRefresh)
	defer t.Stop()
	lastSweep := g.now()
	running := map[string]string{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := map[string]string{}
		for _, rt := range g.routes.all() {
			if rt.Status == "running" && rt.MCPPath != "" {
				now[rt.Name] = mcpRun(rt)
			}
		}
		for name, run := range running {
			if now[name] != run {
				g.toApps.Forget(name)
				g.mcpLists.forget(name)
			}
		}
		running = now
		if g.now().Sub(lastSweep) >= mcpSweepEvery {
			g.toApps.Sweep()
			g.mcpLists.sweep(g.now())
			lastSweep = g.now()
		}
	}
}

// mcpCaller is who a request to the merged endpoint is from, which every
// call it makes to an app goes as.
type mcpCaller struct {
	user  auth.User
	token auth.AccessToken
	// task is a task's run, which has no token: only its scope is filled
	// in. See tasktools.go.
	task      string
	ip        string
	requestID string
}

// session is the key mcpagg keeps a legacy session by: one per token, never
// shared, since an app may tie a session to who opened it. A task's run has
// its own.
func (c mcpCaller) session() string {
	if c.task != "" {
		return c.task
	}
	return "token:" + strconv.FormatInt(c.token.ID, 10)
}

type mcpCallerKey struct{}

// serveMCPGateway answers POST /mcp. Like /mcp/<name> it takes access
// tokens and nothing else, and every way a token can't reach an app reads
// the same; unlike it, one request can concern many apps, so no single
// app's refusal changes the answer: a tool the token can't reach is a tool
// that doesn't exist.
func (g *Gateway) serveMCPGateway(w http.ResponseWriter, r *http.Request) {
	presented := presentedAccessTokens(r.Header)
	removeAccessTokens(r.Header)
	onPortalOrigin(w.Header())

	if r.Method != http.MethodPost {
		// No stream to GET in either era, and no session to DELETE.
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// A page another origin sent a browser to says so in Origin; an MCP
	// client that isn't a browser sends none.
	if o := r.Header.Get("Origin"); o != "" && !g.isPortalOrigin(r, o) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	if len(presented) == 0 {
		g.unauthorizedToken(w)
		return
	}
	pt, ok := g.lookupAccessToken(w, r, presented, "mcp")
	if !ok {
		return
	}
	noteUser(r, pt.user.Username)
	g.touchAccessToken(pt.ip, pt.token)
	who := mcpCaller{user: pt.user, token: pt.token, ip: pt.ip, requestID: requestIDOf(r)}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mcpGatewayMaxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "couldn't read the request", http.StatusBadRequest)
		return
	}
	req, perr := mcpagg.ParseRequest(body)
	if perr != nil {
		writeRPC(w, http.StatusBadRequest, mcpagg.Failure(nil, perr))
		return
	}
	noteMCP(r, req.Method, "")
	era := mcpagg.ClientEra(req)
	if era == mcpagg.Modern {
		if e := mcpagg.CheckModern(r.Header, req); e != nil {
			writeRPC(w, http.StatusBadRequest, mcpagg.Failure(req.ID, e))
			return
		}
	}
	// A notification needs no answer: notifications/initialized, or a
	// cancellation, which the client's closing the request already does.
	if req.IsNotification() {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	ctx := context.WithValue(r.Context(), mcpCallerKey{}, who)
	var result any
	var rerr *mcpagg.Error
	switch req.Method {
	case "initialize":
		result = g.mcpInitialize(ctx, who, req)
	case "server/discover":
		result = g.mcpDiscover(ctx, who)
	case "ping":
		result = map[string]any{}
	case "tools/list":
		result = g.mcpList(ctx, who)
	case "tools/call":
		result, rerr = g.mcpCall(ctx, r, who, req, era)
	default:
		rerr = mcpagg.NewError(mcpagg.CodeMethodNotFound, "method not found")
	}
	if rerr != nil {
		status := http.StatusOK
		if era == mcpagg.Modern && rerr.Code == mcpagg.CodeMethodNotFound {
			status = http.StatusNotFound
		}
		writeRPC(w, status, mcpagg.Failure(req.ID, rerr))
		return
	}
	raw, err := json.Marshal(result)
	if err != nil {
		g.lg("err", err).Errorf("gateway: mcp: encoding a result: %v", err)
		writeRPC(w, http.StatusOK, mcpagg.Failure(req.ID, mcpagg.NewError(mcpagg.CodeInternalError, "internal error")))
		return
	}
	writeRPC(w, http.StatusOK, mcpagg.Result(req.ID, g.forClient(raw, era)))
}

func writeRPC(w http.ResponseWriter, status int, resp mcpagg.Response) {
	b, err := json.Marshal(resp)
	if err != nil {
		// Only raw JSON read back from an app could fail to encode, and
		// that was decoded once already.
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b) // a client gone mid-reply has nothing to be told
}

// forClient shapes a result for the client's era: 2026-07-28 requires
// resultType on every result, and an earlier client has no use for it. The
// result's serverInfo is the gateway's own, whatever an app put there.
func (g *Gateway) forClient(result json.RawMessage, era mcpagg.Era) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(result, &fields) != nil || fields == nil {
		return result
	}
	var meta map[string]json.RawMessage
	if raw, ok := fields["_meta"]; ok && json.Unmarshal(raw, &meta) != nil {
		meta = nil
	}
	if era == mcpagg.Modern {
		if _, ok := fields["resultType"]; !ok {
			fields["resultType"] = json.RawMessage(`"complete"`)
		}
		if meta == nil {
			meta = map[string]json.RawMessage{}
		}
		meta[mcpagg.MetaServerInfo] = g.mcpServerInfo()
	} else {
		delete(fields, "resultType")
		delete(meta, mcpagg.MetaServerInfo)
	}
	if meta != nil {
		if len(meta) == 0 {
			delete(fields, "_meta")
		} else if b, err := json.Marshal(meta); err == nil {
			fields["_meta"] = b
		}
	}
	b, err := json.Marshal(fields)
	if err != nil {
		return result
	}
	return b
}

func (g *Gateway) mcpServerInfo() json.RawMessage {
	b, _ := json.Marshal(map[string]string{"name": "outpost", "title": g.cfg.PortalName(), "version": version.Get().Version}) // strings always encode
	return b
}

func (g *Gateway) mcpCapabilities() map[string]any {
	return map[string]any{"tools": map[string]any{"listChanged": false}}
}

func (g *Gateway) mcpInitialize(ctx context.Context, who mcpCaller, req mcpagg.Request) any {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(req.Params, &p) // a missing version is answered with the latest
	var info map[string]any
	_ = json.Unmarshal(g.mcpServerInfo(), &info) // built here; it decodes
	return map[string]any{
		"protocolVersion": mcpagg.NegotiateLegacy(p.ProtocolVersion),
		"capabilities":    g.mcpCapabilities(),
		"serverInfo":      info,
		"instructions":    g.mcpInstructions(ctx, who),
	}
}

func (g *Gateway) mcpDiscover(ctx context.Context, who mcpCaller) any {
	return map[string]any{
		"supportedVersions": append([]string{mcpagg.ModernVersion}, mcpagg.LegacyVersions...),
		"capabilities":      g.mcpCapabilities(),
		"instructions":      g.mcpInstructions(ctx, who),
		// What a token reaches is its own, and an app can change while
		// running, so a client keeps none of this for long.
		"ttlMs":      int64(mcpListTTL / time.Millisecond),
		"cacheScope": "private",
	}
}

// mcpInstructions tells a model which apps' tools it has. It names only apps
// the token reaches, so it says nothing a list of tools wouldn't.
func (g *Gateway) mcpInstructions(ctx context.Context, who mcpCaller) string {
	_, apps, missing := g.mcpGather(ctx, who)
	var b strings.Builder
	b.WriteString("Tools from the apps on this Outpost, named <app>__<tool>.")
	if g.cfg.MCP.Search() {
		b.WriteString(" They aren't listed: find them with find_tools, read one's definition with describe_tool, " +
			"and call it with call_read_tool, for a tool its app marks read-only, or call_tool.")
	}
	if len(apps) > 0 {
		fmt.Fprintf(&b, " Apps: %s.", strings.Join(apps, ", "))
	}
	if _, ok := g.mcpOwnAccess(who); ok {
		b.WriteString(" Tools named outpost__<tool> are Outpost's own: list_services says how each app is doing")
		if g.logs != nil {
			b.WriteString(", and read_logs and recent_errors read their logs")
		}
		if g.bus != nil {
			b.WriteString("; the bus_ tools look at the event bus")
		}
		b.WriteString(".")
	}
	if len(missing) > 0 {
		fmt.Fprintf(&b, " Not answering just now, so their tools are missing: %s.", strings.Join(missing, ", "))
	}
	return b.String()
}

// mcpApps are the apps who's token reaches, that who may open and that
// serve MCP, in name order.
func (g *Gateway) mcpApps(who mcpCaller) []route {
	var out []route
	for _, rt := range g.routes.all() {
		if g.mcpReaches(who, rt) {
			out = append(out, rt)
		}
	}
	slices.SortFunc(out, func(a, b route) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// mcpReaches is every check that decides whether who can see rt's tools
// here. Each failing one gives the same answer.
func (g *Gateway) mcpReaches(who mcpCaller, rt route) bool {
	return rt.MCPPath != "" && rt.Name != mcpOwnPrefix && rt.MCPGateway.Included() &&
		who.token.Reaches(rt.Name) && allowed(who.user, rt)
}

// mcpToolInfo is what the manifest's filters read of a tool's definition.
type mcpToolInfo struct {
	Name        string `json:"name"`
	Annotations struct {
		ReadOnlyHint bool `json:"readOnlyHint"`
	} `json:"annotations"`
}

// mcpOffered is whether rt's [mcp_gateway] lets /mcp offer the tool def
// defines.
func mcpOffered(rt route, def json.RawMessage) bool {
	var d mcpToolInfo
	if json.Unmarshal(def, &d) != nil {
		return false
	}
	return rt.MCPGateway.Offers(d.Name, d.Annotations.ReadOnlyHint)
}

func (g *Gateway) mcpList(ctx context.Context, who mcpCaller) any {
	if g.cfg.MCP.Search() {
		return map[string]any{"tools": mcpSearchTools(), "ttlMs": int64(mcpListMaxTTL / time.Millisecond), "cacheScope": "private"}
	}
	tools, _, _ := g.mcpGather(ctx, who)
	if tools == nil {
		tools = []json.RawMessage{}
	}
	return map[string]any{"tools": tools, "ttlMs": int64(mcpListTTL / time.Millisecond), "cacheScope": "private"}
}

var errMCPNotRunning = errors.New("not running")

// mcpGather lists every reachable app's tools at once, each under its own
// deadline, and merges them in app order. An app that doesn't answer is
// named in missing and left out; the rest are listed as usual.
func (g *Gateway) mcpGather(ctx context.Context, who mcpCaller) (tools []json.RawMessage, apps, missing []string) {
	routes := g.mcpApps(who)
	lists := make([][]json.RawMessage, len(routes))
	errs := make([]error, len(routes))
	var wg sync.WaitGroup
	for i, rt := range routes {
		if rt.Status != "running" {
			errs[i] = errMCPNotRunning
			continue
		}
		wg.Go(func() {
			lctx, cancel := context.WithTimeout(ctx, mcpListTimeout)
			defer cancel()
			lists[i], errs[i] = g.mcpAppTools(lctx, who, rt)
		})
	}
	wg.Wait()
	tools = g.mcpOwnTools(who)
	for i, rt := range routes {
		if errs[i] != nil {
			missing = append(missing, rt.Name)
			// A stopped app is the supervisor's to report, not a failure here.
			if ctx.Err() == nil && !errors.Is(errs[i], errMCPNotRunning) {
				g.lg("service", rt.Name, "err", errs[i]).Warnf("gateway: mcp: %s: listing tools: %v", rt.Name, errs[i])
			}
			continue
		}
		apps = append(apps, rt.Name)
		for _, def := range lists[i] {
			if !mcpOffered(rt, def) {
				continue
			}
			if merged, ok := g.mergedTool(rt.Name, def); ok {
				tools = append(tools, merged)
			}
		}
	}
	return tools, apps, missing
}

// mergedTool is an app's tool definition under its merged name, every other
// field as the app sent it. A tool whose name can't be merged is left out.
func (g *Gateway) mergedTool(service string, def json.RawMessage) (json.RawMessage, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(def, &fields) != nil {
		return nil, false
	}
	var name string
	if json.Unmarshal(fields["name"], &name) != nil {
		return nil, false
	}
	if err := mcpagg.Mergeable(service, name); err != nil {
		g.mcpLists.drop(service, name, func() {
			g.lg("service", service).Warnf("gateway: mcp: %v; it's left out of /mcp but works at /mcp/%s", err, service)
		})
		return nil, false
	}
	fields["name"], _ = json.Marshal(mcpagg.Join(service, name)) // a string always encodes
	b, err := json.Marshal(fields)
	if err != nil {
		return nil, false
	}
	return b, true
}

// mcpAppTools is one app's tools, from the cache or asked for.
func (g *Gateway) mcpAppTools(ctx context.Context, who mcpCaller, rt route) ([]json.RawMessage, error) {
	key := mcpListKey{service: rt.Name, run: mcpRun(rt), user: who.user.Username}
	if tools, ok := g.mcpLists.get(key, g.now()); ok {
		return tools, nil
	}
	var tools []json.RawMessage
	ttl := time.Duration(-1)
	cursor := ""
	for page := 0; page < mcpListPages; page++ {
		var params json.RawMessage
		if cursor != "" {
			params, _ = json.Marshal(map[string]string{"cursor": cursor}) // a string always encodes
		}
		resp, err := g.toApps.Request(ctx, mcpAggService(rt), who.session(), "tools/list", params, nil)
		if err != nil {
			return nil, err
		}
		if resp.Error != nil {
			return nil, resp.Error
		}
		var lr struct {
			Tools      []json.RawMessage `json:"tools"`
			NextCursor string            `json:"nextCursor"`
			TTLMs      *int64            `json:"ttlMs"`
			CacheScope string            `json:"cacheScope"`
		}
		if err := json.Unmarshal(resp.Result, &lr); err != nil {
			return nil, fmt.Errorf("its list of tools isn't what MCP sends: %w", err)
		}
		tools = append(tools, lr.Tools...)
		if lr.TTLMs != nil {
			if d := time.Duration(*lr.TTLMs) * time.Millisecond; ttl < 0 || d < ttl {
				ttl = d
			}
		}
		if cursor = lr.NextCursor; cursor == "" {
			break
		}
	}
	if ttl < 0 {
		ttl = mcpListTTL
	}
	g.mcpLists.put(key, tools, g.now().Add(min(ttl, mcpListMaxTTL)))
	return tools, nil
}

// mcpToolDef is one app tool's definition, by its own name.
func (g *Gateway) mcpToolDef(ctx context.Context, who mcpCaller, rt route, tool string) (json.RawMessage, bool) {
	tools, err := g.mcpAppTools(ctx, who, rt)
	if err != nil {
		return nil, false
	}
	def := findTool(tools, tool)
	return def, def != nil
}

// findTool is the definition named tool in tools, or nil.
func findTool(tools []json.RawMessage, tool string) json.RawMessage {
	for _, def := range tools {
		var d struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(def, &d) == nil && d.Name == tool {
			return def
		}
	}
	return nil
}

// unknownTool is the one answer for a tool that isn't there, whichever
// check found that: a missing app, one the token doesn't reach, one the user
// can't open, a name that can't be split.
func unknownTool(name string) *mcpagg.Error {
	return mcpagg.NewError(mcpagg.CodeInvalidParams, "unknown tool: %s", name)
}

// mcpToolError is a call's failure as MCP reports a tool's own: a result the
// model can read, not a protocol error.
func mcpToolError(format string, a ...any) any {
	return map[string]any{
		"content": []any{map[string]any{"type": "text", "text": fmt.Sprintf(format, a...)}},
		"isError": true,
	}
}

func (g *Gateway) mcpCall(ctx context.Context, r *http.Request, who mcpCaller, req mcpagg.Request, era mcpagg.Era) (any, *mcpagg.Error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(req.Params, &fields) != nil || fields == nil {
		return nil, mcpagg.NewError(mcpagg.CodeInvalidParams, "tools/call needs params")
	}
	var name string
	if json.Unmarshal(fields["name"], &name) != nil || name == "" {
		return nil, mcpagg.NewError(mcpagg.CodeInvalidParams, "tools/call needs a tool name")
	}
	noteMCP(r, req.Method, name)
	if g.cfg.MCP.Search() {
		return g.mcpSearchCall(ctx, r, who, era, name, fields)
	}
	return g.mcpDirectCall(ctx, r, who, era, name, fields)
}

// mcpDirectCall calls the app tool named name, by its merged name, with
// the client's params otherwise as they came.
func (g *Gateway) mcpDirectCall(ctx context.Context, r *http.Request, who mcpCaller, era mcpagg.Era, name string, fields map[string]json.RawMessage) (any, *mcpagg.Error) {
	service, tool, ok := mcpagg.Split(name)
	if !ok {
		return nil, unknownTool(name)
	}
	if service == mcpOwnPrefix {
		return g.mcpOwnCall(ctx, who, name, tool, fields)
	}
	rt, found := g.routes.get(service)
	if !found || !g.mcpReaches(who, rt) || !rt.MCPGateway.OffersName(tool) {
		return nil, unknownTool(name)
	}
	noteApp(r, rt.Name)
	if rt.Status != "running" {
		return mcpToolError("%s isn't running just now, so %s can't be called.", rt.Name, name), nil
	}
	// The definition, when something needs it: read_only is judged by it,
	// and a modern app's headers come from it.
	var def json.RawMessage
	if rt.MCPGateway.ReadOnly {
		tools, err := g.mcpAppTools(ctx, who, rt)
		if err != nil {
			if ctx.Err() == nil {
				g.lg("service", rt.Name, "err", err).Warnf("gateway: mcp: %s: listing tools: %v", rt.Name, err)
			}
			return mcpToolError("%s isn't answering just now, so %s couldn't be called.", rt.Name, name), nil
		}
		// Only a tool it lists and marks read-only: an unlisted one may be
		// anything.
		if def = findTool(tools, tool); def == nil || !mcpOffered(rt, def) {
			return nil, unknownTool(name)
		}
	}

	// The app is told its own name for the tool, and none of the client's
	// protocol _meta, which was for the gateway; anything else in _meta,
	// such as a progress token, goes on.
	fields["name"], _ = json.Marshal(tool) // a string always encodes
	if raw, ok := fields["_meta"]; ok {
		var meta map[string]json.RawMessage
		if json.Unmarshal(raw, &meta) == nil {
			for k := range meta {
				if strings.HasPrefix(k, "io.modelcontextprotocol/") {
					delete(meta, k)
				}
			}
			if len(meta) == 0 {
				delete(fields, "_meta")
			} else {
				fields["_meta"], _ = json.Marshal(meta) // decoded just now; it encodes
			}
		}
	}
	params, err := json.Marshal(fields)
	if err != nil {
		return nil, mcpagg.NewError(mcpagg.CodeInvalidParams, "invalid params")
	}

	svc := mcpAggService(rt)
	var extra http.Header
	if e, err := g.toApps.Era(ctx, svc); err == nil && e == mcpagg.Modern {
		// A modern app may ask for some arguments as headers too; they come
		// from its own definition, not the client's headers.
		if def == nil {
			def, _ = g.mcpToolDef(ctx, who, rt, tool)
		}
		if def != nil {
			var d struct {
				InputSchema json.RawMessage `json:"inputSchema"`
			}
			_ = json.Unmarshal(def, &d) // a definition without one asks for no headers
			if h, err := mcpagg.ParamHeaders(d.InputSchema, fields["arguments"]); err == nil {
				extra = h
			} else {
				return mcpToolError("%s can't be called with these arguments: %v", name, err), nil
			}
		}
	}

	resp, err := g.toApps.Request(ctx, svc, who.session(), "tools/call", params, extra)
	if err != nil {
		if ctx.Err() == nil {
			g.lg("service", rt.Name, "err", err).Warnf("gateway: mcp: %s: calling %s: %v", rt.Name, tool, err)
		}
		return mcpToolError("%s isn't answering just now, so %s couldn't be called.", rt.Name, name), nil
	}
	if resp.Error != nil {
		return nil, resp.Error
	}
	var rf struct {
		ResultType string `json:"resultType"`
	}
	_ = json.Unmarshal(resp.Result, &rf) // a result without one is complete
	if rf.ResultType != "" && rf.ResultType != "complete" {
		// Such as input_required: the app wants to ask the user something,
		// which the merged endpoint can't relay yet.
		return mcpToolError("%s needs to ask you something before %s can finish, which /mcp can't pass on yet. Use /mcp/%s for this tool.", rt.Name, name, rt.Name), nil
	}
	return resp.Result, nil
}

// mcpListKey is one user's list of one run of an app. Per user, since an app
// can list different tools for different people.
type mcpListKey struct {
	service, run, user string
}

type mcpListEntry struct {
	tools []json.RawMessage
	until time.Time
}

type mcpListCache struct {
	mu      sync.Mutex
	entries map[mcpListKey]mcpListEntry
	// dropped is each app's tools left out because their names can't be
	// merged, for its status. Forgotten with the app's lists, since a new
	// run may name them differently.
	dropped map[string]map[string]bool
}

func (c *mcpListCache) get(k mcpListKey, now time.Time) ([]json.RawMessage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[k]
	if !ok || !now.Before(e.until) {
		return nil, false
	}
	return e.tools, true
}

func (c *mcpListCache) put(k mcpListKey, tools []json.RawMessage, until time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[k] = mcpListEntry{tools: tools, until: until}
}

func (c *mcpListCache) forget(service string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.entries {
		if k.service == service {
			delete(c.entries, k)
		}
	}
	delete(c.dropped, service)
}

func (c *mcpListCache) sweep(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.entries {
		if !now.Before(e.until) {
			delete(c.entries, k)
		}
	}
}

// drop records that service's tool was left out, and runs warn the first
// time, so it's logged once and not on every list.
func (c *mcpListCache) drop(service, tool string, warn func()) {
	c.mu.Lock()
	if c.dropped == nil {
		c.dropped = map[string]map[string]bool{}
	}
	if c.dropped[service] == nil {
		c.dropped[service] = map[string]bool{}
	}
	seen := c.dropped[service][tool]
	c.dropped[service][tool] = true
	c.mu.Unlock()
	if !seen {
		warn()
	}
}

// droppedTools are service's tools left out so far, in name order.
func (c *mcpListCache) droppedTools(service string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.dropped[service]))
	for t := range c.dropped[service] {
		out = append(out, t)
	}
	slices.Sort(out)
	return out
}

// gatewayCaller carries mcpagg's requests to apps through the proxy, as the
// person the request to /mcp is from, exactly as /mcp/<name> would: the
// app's own host and mcp_path, an identity token for that app, and no access
// token, which never reaches this far.
type gatewayCaller struct{ g *Gateway }

func (c gatewayCaller) Call(ctx context.Context, service, method string, h http.Header, body []byte) (*mcpagg.Reply, error) {
	g := c.g
	who, ok := ctx.Value(mcpCallerKey{}).(mcpCaller)
	if !ok {
		return nil, errors.New("gateway: mcp: a call with no caller")
	}
	rt, found := g.routes.get(service)
	if !found || !g.mcpReaches(who, rt) {
		// Checked again here, for the sessions mcpagg opens and closes on
		// its own.
		return nil, fmt.Errorf("gateway: mcp: %s isn't reachable", service)
	}

	// A context of its own, ended with the client's: the client's carries
	// its request's log note, which calls made at once mustn't share, and
	// marks it as a server's, under which the proxy panics on a failed copy
	// instead of returning.
	sub, cancel := context.WithCancel(context.Background())
	stop := context.AfterFunc(ctx, cancel)
	sub = context.WithValue(sub, requestNoteKey{}, &requestNote{id: who.requestID})
	end := func() { stop(); cancel() }

	req, err := http.NewRequestWithContext(sub, method, g.portalOrigin+mcpPrefix+service, bytes.NewReader(body))
	if err != nil {
		end()
		return nil, err
	}
	req.Header = h.Clone()
	req.RemoteAddr = net.JoinHostPort(who.ip, "0")
	_, host, _ := strings.Cut(g.appOrigin(rt.Name), "://")

	pr, pw := io.Pipe()
	rw := &pipeResponse{h: http.Header{}, ready: make(chan struct{}), pw: pw}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if p := recover(); p != nil && p != http.ErrAbortHandler {
				g.lg("service", service).Errorf("gateway: mcp: %s: proxy panicked: %v", service, p)
				rw.WriteHeader(http.StatusBadGateway)
			}
			rw.WriteHeader(http.StatusOK) // a handler that wrote nothing answered 200 with no body
			_ = pw.Close()                // only ends the reader's stream
		}()
		g.proxyAsTo(rw, req, rt, who.user, target{host: host, path: rt.MCPPath, mcp: true, client: who.ip})
	}()

	select {
	case <-rw.ready:
	case <-done:
	}
	return &mcpagg.Reply{Status: rw.status, Header: rw.sent, Body: &pipeBody{PipeReader: pr, end: end}}, nil
}

// pipeResponse is a ResponseWriter whose body is read as the proxy writes
// it, so a stream can be answered while it's still open.
type pipeResponse struct {
	h      http.Header
	sent   http.Header
	status int
	once   sync.Once
	ready  chan struct{}
	pw     *io.PipeWriter
}

func (p *pipeResponse) Header() http.Header { return p.h }

func (p *pipeResponse) WriteHeader(status int) {
	p.once.Do(func() {
		p.status = status
		// A copy, handed over with ready, so the reader never touches the
		// map the handler writes.
		p.sent = p.h.Clone()
		close(p.ready)
	})
}

func (p *pipeResponse) Write(b []byte) (int, error) {
	p.WriteHeader(http.StatusOK)
	return p.pw.Write(b)
}

// Flush is there so the proxy, which flushes as it goes, has one to call;
// the pipe hands each write over as it is made.
func (p *pipeResponse) Flush() {}

// pipeBody ends the call's context when the reader is done with it, which
// also stops the proxy if the app is still sending.
type pipeBody struct {
	*io.PipeReader
	end func()
}

func (b *pipeBody) Close() error {
	b.end()
	return b.PipeReader.Close()
}
