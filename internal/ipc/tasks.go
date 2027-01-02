package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"github.com/sroberts/outpost/internal/tasks"
)

// TaskRequest is the argument to a task.* command.
type TaskRequest struct {
	Name string `json:"name"`
}

// TaskRunner is the part of the task runner the socket uses.
type TaskRunner interface {
	Run(ctx context.Context, name, trigger string, on func(tasks.Call)) (tasks.Run, error)
}

// UseTasks enables the task.* commands. Call it before Serve; a daemon with
// the gateway off doesn't, since the gateway is what reaches apps' tools.
func (s *Server) UseTasks(t TaskRunner) { s.tasks = t }

// The frames of a task.run stream, by their Message.
const (
	taskCalled = "task-called"
	taskEnded  = "task-ended"
)

// taskHeartbeat is how often a run's stream carries something. Shorter than a
// watch's: it's also how a client that has gone is noticed, and until then
// the run goes on.
const taskHeartbeat = 2 * time.Second

// taskRun runs a task and streams each call it makes, then how it ended. The
// run stops if its client goes: whoever asked for it is watching it.
func (s *Server) taskRun(ctx context.Context, conn net.Conn, req Request) {
	if s.tasks == nil {
		writeResponse(conn, errorResponse(errors.New("tasks reach apps through the gateway, which is off; turn it on with [gateway] enabled = true in config.toml, then run `outpost daemon restart`")))
		return
	}
	if req.Task == nil || req.Task.Name == "" {
		writeResponse(conn, errorResponse(errors.New("the request is missing the task's name")))
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-s.closing:
			cancel()
		case <-ctx.Done():
		}
	}()
	_ = conn.SetDeadline(time.Time{})

	var mu sync.Mutex
	send := func(resp Response) {
		mu.Lock()
		defer mu.Unlock()
		if err := s.writeFrame(conn, resp); err != nil {
			cancel()
		}
	}
	beatDone := make(chan struct{})
	go func() {
		defer close(beatDone)
		t := time.NewTicker(taskHeartbeat)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				send(Response{OK: true, Message: watchHeartbeatMsg})
			}
		}
	}()

	run, err := s.tasks.Run(ctx, req.Task.Name, "asked", func(c tasks.Call) {
		send(Response{OK: true, Message: taskCalled, TaskCall: &c})
	})
	cancel()
	<-beatDone
	if err != nil {
		send(errorResponse(err))
		return
	}
	run.Calls = nil // each has been sent already
	send(Response{OK: true, Message: taskEnded, TaskRun: &run})
}

// TaskRun runs a task and waits for it, telling on of each call as it's
// made. Ending ctx stops the run.
func (c *Client) TaskRun(ctx context.Context, name string, on func(tasks.Call)) (tasks.Run, error) {
	conn, err := net.DialTimeout("unix", c.path, 2*time.Second)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || isConnRefused(err) {
			return tasks.Run{}, ErrNoDaemon
		}
		return tasks.Run{}, fmt.Errorf("connect to %s: %w", c.path, err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	body, err := json.Marshal(Request{Command: CmdTaskRun, Task: &TaskRequest{Name: name}})
	if err != nil {
		return tasks.Run{}, err
	}
	if _, err := conn.Write(body); err != nil {
		return tasks.Run{}, fmt.Errorf("send request: %w", err)
	}
	if uc, ok := conn.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}
	dec := json.NewDecoder(conn)
	for {
		// The heartbeat says the daemon is still there, however long the
		// model takes.
		_ = conn.SetReadDeadline(time.Now().Add(RequestTimeout))
		var resp Response
		if err := dec.Decode(&resp); err != nil {
			if ctx.Err() != nil {
				return tasks.Run{}, ctx.Err()
			}
			return tasks.Run{}, fmt.Errorf("the daemon stopped answering partway through the run: %w", err)
		}
		switch {
		case !resp.OK:
			return tasks.Run{}, errors.New(resp.Error)
		case resp.Message == taskCalled && resp.TaskCall != nil && on != nil:
			on(*resp.TaskCall)
		case resp.Message == taskEnded && resp.TaskRun != nil:
			return *resp.TaskRun, nil
		}
	}
}
