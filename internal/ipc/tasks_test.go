package ipc

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/tasks"
)

type fakeTasks struct{ stopped chan struct{} }

func (f *fakeTasks) Run(ctx context.Context, name, trigger string, on func(tasks.Call)) (tasks.Run, error) {
	switch name {
	case "none":
		return tasks.Run{}, errors.New("there is no task none")
	case "slow":
		on(tasks.Call{Tool: "span__get_day"})
		<-ctx.Done()
		close(f.stopped)
		return tasks.Run{Outcome: tasks.Cancelled}, nil
	}
	c := tasks.Call{Tool: "span__get_day", Took: time.Second}
	on(c)
	return tasks.Run{ID: 3, Task: name, Trigger: trigger, Outcome: tasks.Completed, Text: "done", Calls: []tasks.Call{c}}, nil
}

func TestTaskRun(t *testing.T) {
	serve := func(f TaskRunner) *Client {
		sock := filepath.Join(shortDir(t), "t.sock")
		srv, err := Listen(sock, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if f != nil {
			srv.UseTasks(f)
		}
		done := make(chan struct{})
		go func() { defer close(done); _ = srv.Serve(context.Background()) }()
		t.Cleanup(func() { _ = srv.Close(); <-done })
		return NewClient(sock)
	}
	f := &fakeTasks{stopped: make(chan struct{})}
	c := serve(f)

	var calls []string
	run, err := c.TaskRun(context.Background(), "plan", func(c tasks.Call) { calls = append(calls, c.Tool) })
	if err != nil || run.ID != 3 || run.Text != "done" || run.Trigger != "asked" || len(calls) != 1 {
		t.Errorf("%+v, %v, calls %v", run, err, calls)
	}
	if _, err := c.TaskRun(context.Background(), "none", nil); err == nil || !strings.Contains(err.Error(), "no task none") {
		t.Errorf("got %v", err)
	}

	// A client that goes stops the run.
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := c.TaskRun(ctx, "slow", func(tasks.Call) { cancel() }); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	select {
	case <-f.stopped:
	case <-time.After(5 * taskHeartbeat):
		t.Error("the run went on without its client")
	}

	if _, err := serve(nil).TaskRun(context.Background(), "plan", nil); err == nil || !strings.Contains(err.Error(), "gateway") {
		t.Errorf("with the gateway off: %v", err)
	}
}
