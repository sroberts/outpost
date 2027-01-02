package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/ipc"
	"github.com/sroberts/outpost/internal/tasks"
)

type cliTools struct{}

func (cliTools) List(context.Context) ([]json.RawMessage, []string, error) {
	return []json.RawMessage{json.RawMessage(`{"name":"span__get_day","annotations":{"readOnlyHint":true}}`)}, nil, nil
}
func (cliTools) Call(context.Context, string, json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(`{"content":[{"type":"text","text":"nothing"}]}`), nil
}
func (cliTools) Close() {}

// cliLLM calls a tool, and then answers.
type cliLLM struct{ asked bool }

func (l *cliLLM) Model(context.Context) (tasks.Model, error) { return tasks.Model{Name: "m1"}, nil }
func (l *cliLLM) Send(context.Context, string, tasks.Model, map[string]any) ([]byte, error) {
	if l.asked = !l.asked; l.asked {
		return []byte(`{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"1","type":"function","function":{"name":"span__get_day","arguments":"{\"day\":\"today\"}"}}]},"finish_reason":"tool_calls"}]}`), nil
	}
	return []byte(`{"choices":[{"message":{"role":"assistant","content":"A free day."},"finish_reason":"stop"}]}`), nil
}

// Every task command, through a real socket and real files.
func TestTaskCommands(t *testing.T) {
	home, err := os.MkdirTemp("", "optask") // a socket's path has to be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	users, err := auth.Open(filepath.Join(home, "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = users.Close() })
	if err := users.AddUser(auth.User{Username: "scott"}, ""); err != nil {
		t.Fatal(err)
	}
	store, err := tasks.OpenStore(filepath.Join(home, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	runner := tasks.NewRunner(tasks.Options{Dir: filepath.Join(home, "tasks"), Store: store, LLM: &cliLLM{}, Daemon: context.Background(),
		Open: func(*tasks.Task, string) (tasks.Tools, error) { return cliTools{}, nil }})
	srv, err := ipc.Listen(filepath.Join(home, "outpost.sock"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv.UseAuth(users)
	srv.UseTasks(runner)
	srv.UseTaskFiles(runner)
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(context.Background()) }()
	t.Cleanup(func() { _ = srv.Close(); <-done })

	ok := func(want []string, args ...string) {
		t.Helper()
		out, _, err := runCLI(t, home, append([]string{"task"}, args...)...)
		if err != nil {
			t.Errorf("task %v: %v", args, err)
		}
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("task %v: no %q in:\n%s", args, w, out)
			}
		}
	}
	fails := func(want string, args ...string) {
		t.Helper()
		if _, _, err := runCLI(t, home, append([]string{"task"}, args...)...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("task %v: %v; want %q", args, err, want)
		}
	}

	ok([]string{"No tasks"}, "list")
	ok([]string{"task plan added; it next runs"}, "add", "plan", "--app", "span", "--prompt", "What's on?", "--schedule", "0 7 * * *")
	withStdin(t, "Line one\nLine two\n")
	ok([]string{"runs only when asked"}, "add", "piped", "--app=span", "--prompt-file=-")
	fails("already", "add", "plan", "--app", "span", "--prompt", "x")
	fails("apps", "add", "new", "--prompt", "x")
	fails("a prompt", "add", "new", "--app", "span")
	fails("--at", "add", "new", "--app", "span", "--prompt", "x", "--at", "soon")
	ok([]string{"NAME", "plan", "scott", "0 7 * * *", "piped"}, "list")
	ok([]string{"is off"}, "disable", "plan")
	ok([]string{"is off", "enabled = false", `prompt = "What's on?"`}, "show", "plan")
	ok([]string{"next runs"}, "enable", "plan")
	ok([]string{"hasn't run yet"}, "runs", "plan")
	ok([]string{"A free day."}, "run", "plan")
	ok([]string{"RUN", "1", "asked", "completed"}, "runs", "plan")
	ok([]string{"span__get_day", `{"day":"today"}`, "A free day.", "as scott"}, "runs", "plan", "1")
	fails("no run 9", "runs", "plan", "9")
	fails("isn't a run's number", "runs", "plan", "x")
	fails("usage", "show")
	fails("unknown task command", "stop", "plan")

	prev := answerIsTerminal
	answerIsTerminal = func() bool { return false }
	t.Cleanup(func() { answerIsTerminal = prev })
	fails("--yes", "rm", "plan")
	ok([]string{"removed"}, "rm", "plan", "--yes")
	fails("no task plan", "show", "plan")

	// With a second user, it has to be said whose a task is.
	if err := users.AddUser(auth.User{Username: "alice"}, ""); err != nil {
		t.Fatal(err)
	}
	fails("--owner", "add", "new", "--app", "span", "--prompt", "x")
	ok([]string{"added"}, "add", "new", "--app", "span", "--prompt", "x", "--owner", "alice")
}

// Sent as JSON, a prompt in another encoding would be changed on the way.
func TestTaskAdd_RefusesInvalidUTF8(t *testing.T) {
	withStdin(t, "caf\xe9")
	_, _, err := runCLI(t, newHome(t), "task", "add", "new", "--app", "span", "--prompt-file", "-")
	if err == nil || !strings.Contains(err.Error(), "UTF-8") {
		t.Errorf("%v", err)
	}
}
