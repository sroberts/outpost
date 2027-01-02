package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/sroberts/outpost/internal/applog"
	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/mcpagg"
)

// A task calls apps' tools as its owner, through the same code as POST /mcp
// but in this process and with no access token: a token's secret would have
// to be kept somewhere to be presented, and would work from outside too. See
// docs/design/tasks.md.

// TaskCaller is one run of one task: who it calls apps as, and which.
type TaskCaller struct {
	Owner string
	// Apps are all it reaches. Never empty, which in a token's scope is
	// every app.
	Apps []string
	// Task and Run name it in the access log.
	Task, Run string
	// Allows is whether the owner may have tasks at all, asked again at
	// every call; nil is yes.
	Allows func(auth.User) bool
}

// TaskTools is the tools of one run's apps.
type TaskTools struct {
	g *Gateway
	c TaskCaller
}

// TaskTools readies a run's tools. It fails if the owner can't have them.
func (g *Gateway) TaskTools(c TaskCaller) (*TaskTools, error) {
	if len(c.Apps) == 0 || slices.Contains(c.Apps, "") {
		return nil, errors.New("a task has to name its apps")
	}
	if c.Task == "" || c.Run == "" {
		return nil, errors.New("a task's run has to be named") // it keys MCP sessions
	}
	t := &TaskTools{g: g, c: c}
	if _, err := t.caller(); err != nil {
		return nil, err
	}
	return t, nil
}

// caller is the owner as they are now. A task holds no session or token for
// endUserAccess to end, so this is what stops one when its owner is disabled
// or removed.
func (t *TaskTools) caller() (mcpCaller, error) {
	u, err := t.g.auth.GetUser(t.c.Owner)
	switch {
	case errors.Is(err, auth.ErrNoSuchUser):
		return mcpCaller{}, fmt.Errorf("its owner, %s, isn't a user here", t.c.Owner)
	case err != nil:
		return mcpCaller{}, fmt.Errorf("look up its owner: %w", err)
	case u.Disabled:
		return mcpCaller{}, fmt.Errorf("its owner, %s, is disabled", t.c.Owner)
	case t.g.mustEnrol(u):
		return mcpCaller{}, fmt.Errorf("its owner, %s, has to add a security key first", t.c.Owner)
	case t.c.Allows != nil && !t.c.Allows(u):
		return mcpCaller{}, fmt.Errorf("its owner, %s, may not have tasks: [tasks] users in config.toml limits them to admins", t.c.Owner)
	}
	return mcpCaller{
		user:      u,
		token:     auth.AccessToken{Username: u.Username, Apps: t.c.Apps},
		task:      t.session(),
		ip:        "127.0.0.1",
		requestID: requestID(),
	}, nil
}

// session keys the run's legacy MCP sessions, which mustn't be shared: an
// app may tie one to who opened it.
func (t *TaskTools) session() string { return "task:" + t.c.Task + ":" + t.c.Run }

// List is the apps' tools under their merged names, and the apps that
// didn't answer. An error means the run can't go on.
func (t *TaskTools) List(ctx context.Context) (tools []json.RawMessage, missing []string, err error) {
	who, err := t.caller()
	if err != nil {
		return nil, nil, err
	}
	tools, _, missing = t.g.mcpGather(context.WithValue(ctx, mcpCallerKey{}, who), who)
	return tools, missing, nil
}

// Call calls one tool by its merged name and returns its result as MCP has
// it. A refusal is a result too, for the model to read; an error means the
// run can't go on.
func (t *TaskTools) Call(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	who, err := t.caller()
	if err != nil {
		return nil, err
	}
	note := &requestNote{id: who.requestID, user: who.user.Username}
	ctx = context.WithValue(context.WithValue(ctx, mcpCallerKey{}, who), requestNoteKey{}, note)
	// Only for its note, where the call says which app it was for.
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, t.g.portalOrigin+mcpGatewayPath, nil)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	result, rerr := t.g.mcpDirectCall(ctx, r, who, mcpagg.Modern, name, map[string]json.RawMessage{"arguments": args})
	status := http.StatusOK
	if rerr != nil {
		result, status = mcpToolError("%s", rerr.Message), http.StatusBadRequest
	}
	if t.g.access != nil {
		// Not a request anyone made, so not dressed up as one.
		t.g.writeAccess(applog.AccessEntry{
			Time: start.UTC(), RequestID: note.id, Method: "TASK", Host: t.g.portalHost, Path: "/" + t.c.Task + "/" + t.c.Run,
			App: note.app, Status: status, Millis: float64(time.Since(start).Microseconds()) / 1000,
			IP: who.ip, User: note.user, MCPMethod: "tools/call", MCPTool: clip(name, maxLoggedPath),
		})
	}
	return json.Marshal(result)
}

// Close ends the run's MCP sessions.
func (t *TaskTools) Close() { t.g.toApps.ForgetCaller(t.session()) }
