package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/supervisor"
)

func (h *mcpGatewayHarness) taskTools(owner, run string, apps ...string) *TaskTools {
	h.t.Helper()
	tt, err := h.g.TaskTools(TaskCaller{Owner: owner, Apps: apps, Task: "plan", Run: run})
	if err != nil {
		h.t.Fatal(err)
	}
	return tt
}

func taskNames(t *testing.T, tt *TaskTools) string {
	t.Helper()
	tools, _, err := tt.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, raw := range tools {
		var d struct{ Name string }
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		names = append(names, d.Name)
	}
	return strings.Join(names, ",")
}

func taskCall(t *testing.T, tt *TaskTools, name string) string {
	t.Helper()
	res, err := tt.Call(context.Background(), name, json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	return string(res)
}

func TestTaskTools_AsTheOwnerWithinItsApps(t *testing.T) {
	h := newMCPGatewayHarness(t)
	var log bytes.Buffer
	h.g.access = &log
	tt := h.taskTools("alice", "7", "sous")
	if got := taskNames(t, tt); got != "sous__search_recipes,sous__delete_recipe" {
		t.Errorf("listed %s", got)
	}
	if got := taskCall(t, tt, "sous__search_recipes"); !strings.Contains(got, "search_recipes as alice") {
		t.Errorf("called: %s", got)
	}
	hdr := h.sous.lastHeader()
	if hdr.Get("X-Outpost-Identity") == "" || hdr.Get("Authorization") != "" || hdr.Get("Outpost-Token") != "" {
		t.Errorf("the app was sent %v", hdr)
	}
	for _, want := range []string{`"method":"TASK"`, `"path":"/plan/7"`, `"user":"alice"`, `"app":"sous"`, `"mcp_tool":"sous__search_recipes"`} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("the access log has no %s: %s", want, log.String())
		}
	}
	// An app it doesn't name reads as one that isn't there.
	if got := taskCall(t, tt, "span__get_day"); !strings.Contains(got, "unknown tool") || h.span.reached() != 0 {
		t.Errorf("span: %s, reached %d times", got, h.span.reached())
	}
}

// Tasks work with /mcp off, and don't turn it on.
func TestTaskTools_WithTheEndpointOff(t *testing.T) {
	h := newHarness(t)
	app := &mcpApp{t: t, tools: []map[string]any{tool("search")}}
	h.withServices(supervisor.ServiceStatus{Name: "sous", Status: "running", MCPPath: "/mcp", Port: serveOn(t, app)})
	h.addUser(auth.User{Username: "alice"})
	m := &mcpGatewayHarness{harness: h, sous: app}
	if got := taskNames(t, m.taskTools("alice", "1", "sous")); got != "sous__search" {
		t.Errorf("listed %s", got)
	}
	tok := h.pat("alice")
	if status, _, _ := m.rpc(bearer(tok), listMsg); status != 401 {
		t.Errorf("/mcp answered %d while off", status)
	}
	if h.g.mcpStatus() != nil {
		t.Error("/mcp is reported as on")
	}
}

func TestTaskTools_OwnerRules(t *testing.T) {
	h := newMCPGatewayHarness(t, supervisor.ServiceStatus{Name: "vault", Status: "running", MCPPath: "/mcp", Allow: []string{"bob"}})
	h.addUser(auth.User{Username: "root", Admin: true})
	for name, c := range map[string]TaskCaller{
		"no apps":   {Owner: "alice", Task: "t", Run: "1"},
		"empty app": {Owner: "alice", Apps: []string{""}, Task: "t", Run: "1"},
		"no run":    {Owner: "alice", Apps: []string{"sous"}, Task: "t"},
		"no user":   {Owner: "nobody", Apps: []string{"sous"}, Task: "t", Run: "1"},
		"not let":   {Owner: "alice", Apps: []string{"sous"}, Task: "t", Run: "1", Allows: func(u auth.User) bool { return u.Admin }},
	} {
		if _, err := h.g.TaskTools(c); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	// allow holds: vault is bob's.
	if got := taskNames(t, h.taskTools("alice", "1", "vault", "span")); got != "span__get_day" {
		t.Errorf("listed %s", got)
	}
	// An admin's task isn't given Outpost's own tools, by list or by name.
	h.g.logs = &fakeLogs{dir: t.TempDir()}
	_, resp, _ := h.rpc(bearer(h.pat("root")), listMsg)
	if got := strings.Join(listNames(t, resp), ","); !strings.Contains(got, "outpost__") {
		t.Fatalf("an admin at /mcp has none to leave out: %s", got)
	}
	tt := h.taskTools("root", "2", "span")
	if got := taskNames(t, tt); got != "span__get_day" {
		t.Errorf("an admin's: listed %s", got)
	}
	if got := taskCall(t, tt, "outpost__list_services"); !strings.Contains(got, "unknown tool") {
		t.Errorf("an own tool: %s", got)
	}
}

// Shutting the owner out stops a run at its next call.
func TestTaskTools_OwnerDisabledPartway(t *testing.T) {
	h := newMCPGatewayHarness(t)
	tt := h.taskTools("alice", "1", "sous")
	taskCall(t, tt, "sous__search_recipes")
	before := h.sous.reached()
	if err := h.store.SetDisabled("alice", true); err != nil {
		t.Fatal(err)
	}
	if _, err := tt.Call(context.Background(), "sous__search_recipes", nil); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Errorf("got %v", err)
	}
	if h.sous.reached() != before {
		t.Error("the app was still reached")
	}
}

func TestTaskTools_OwnerMustEnrol(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	if err := h.store.SetRequire2FA("alice", true); err != nil {
		t.Fatal(err)
	}
	if _, err := h.g.TaskTools(TaskCaller{Owner: "alice", Apps: []string{"sous"}, Task: "t", Run: "1"}); err == nil || !strings.Contains(err.Error(), "security key") {
		t.Errorf("got %v", err)
	}
}

func TestTaskTools_SessionsAreNeverShared(t *testing.T) {
	h := newMCPGatewayHarness(t)
	h.addUser(auth.User{Username: "bob"})
	seen := map[string]bool{}
	for _, tt := range []*TaskTools{h.taskTools("alice", "1", "sous"), h.taskTools("alice", "2", "sous"), h.taskTools("bob", "3", "sous")} {
		who, err := tt.caller()
		if err != nil {
			t.Fatal(err)
		}
		if s := who.session(); seen[s] || strings.HasPrefix(s, "token:") {
			t.Errorf("session %q", s)
		} else {
			seen[s] = true
		}
		tt.Close()
	}
}
