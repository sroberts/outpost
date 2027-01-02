package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/sroberts/outpost/internal/tasks"
)

// TaskRequest is the argument to a task.* command.
type TaskRequest struct {
	Name string `json:"name"`
	// Draft is task.add's new task, On task.enable's setting and Run the
	// run task.past is after.
	Draft *tasks.Draft `json:"draft,omitempty"`
	On    bool         `json:"on,omitempty"`
	Run   int64        `json:"run,omitempty"`
}

// TaskRunner is the part of the task runner the socket uses.
type TaskRunner interface {
	Run(ctx context.Context, name, trigger string, on func(tasks.Call)) (tasks.Run, error)
}

// UseTasks enables the task.* commands. Call it before Serve; a daemon with
// the gateway off doesn't, since the gateway is what reaches apps' tools.
func (s *Server) UseTasks(t TaskRunner) { s.tasks = t }

// TaskFiles is the part of the task runner that looks after the files, and
// the record of runs.
type TaskFiles interface {
	List() ([]tasks.Info, error)
	Show(name string) (tasks.Info, string, error)
	Add(name string, d tasks.Draft) (tasks.Info, error)
	Enable(name string, on bool) (tasks.Info, error)
	Remove(name string) (running bool, err error)
	Runs(name string) ([]tasks.Run, error)
	Past(name string, run int64) (tasks.Run, error)
}

// UseTaskFiles enables the other task.* commands, as UseTasks does task.run.
func (s *Server) UseTaskFiles(t TaskFiles) { s.files = t }

var errNoTasks = errors.New("tasks reach apps through the gateway, which is off; turn it on with [gateway] enabled = true in config.toml, then run `outpost daemon restart`")

// dispatchTask serves every task.* command but task.run.
func (s *Server) dispatchTask(ctx context.Context, req Request) Response {
	if s.files == nil {
		return errorResponse(errNoTasks)
	}
	if req.Command == CmdTaskList {
		list, err := s.files.List()
		if err != nil {
			return errorResponse(err)
		}
		return Response{OK: true, Tasks: list}
	}
	r := req.Task
	if r == nil || r.Name == "" {
		return errorResponse(errors.New("the request is missing the task's name"))
	}
	var resp Response
	var info tasks.Info
	var err error
	switch req.Command {
	case CmdTaskShow:
		info, resp.TaskFile, err = s.files.Show(r.Name)
		resp.Message = s.notInstalled(ctx, info)
	case CmdTaskAdd:
		if r.Draft == nil {
			return errorResponse(errors.New("the request is missing the task"))
		}
		if info, err = s.files.Add(r.Name, *r.Draft); err == nil {
			resp.Message = fmt.Sprintf("task %s added; it %s", r.Name, info.When())
			if w := s.notInstalled(ctx, info); w != "" {
				resp.Message += "\n" + w
			}
		}
	case CmdTaskEnable:
		if info, err = s.files.Enable(r.Name, r.On); err == nil {
			resp.Message = fmt.Sprintf("task %s %s", r.Name, info.When())
		}
	case CmdTaskRemove:
		var running bool
		if running, err = s.files.Remove(r.Name); err == nil {
			resp.Message = fmt.Sprintf("task %s removed", r.Name)
			if running {
				resp.Message += "; the run it's in the middle of goes on"
			}
		}
	case CmdTaskRuns:
		resp.TaskRuns, err = s.files.Runs(r.Name)
	case CmdTaskPast:
		var run tasks.Run
		run, err = s.files.Past(r.Name, r.Run)
		resp.TaskRun = &run
	default:
		err = fmt.Errorf("unknown command %q", req.Command)
	}
	if err != nil {
		return errorResponse(err)
	}
	if info.Name != "" {
		resp.Tasks = []tasks.Info{info}
	}
	switch req.Command {
	case CmdTaskAdd, CmdTaskEnable, CmdTaskRemove:
		s.lg("task", r.Name).Infof("%s, from the CLI", strings.ReplaceAll(resp.Message, "\n", "; "))
	}
	resp.OK = true
	return resp
}

// notInstalled warns of the task's apps that aren't here. It runs with the
// others, so it's no more than a warning.
func (s *Server) notInstalled(ctx context.Context, t tasks.Info) string {
	if s.sup == nil || len(t.Apps) == 0 {
		return ""
	}
	gone := without(t.Apps, s.serviceNames(ctx))
	if len(gone) == 0 {
		return ""
	}
	return "warning: not installed, so it runs without: " + strings.Join(gone, ", ")
}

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
		writeResponse(conn, errorResponse(errNoTasks))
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

// TaskList is every task.
func (c *Client) TaskList() ([]tasks.Info, error) {
	resp, err := c.do(Request{Command: CmdTaskList})
	return resp.Tasks, err
}

// TaskShow is one task, its file as it is, and a warning about it if there
// is one.
func (c *Client) TaskShow(name string) (t tasks.Info, file, warning string, err error) {
	resp, err := c.do(Request{Command: CmdTaskShow, Task: &TaskRequest{Name: name}})
	if err == nil && len(resp.Tasks) == 1 {
		t = resp.Tasks[0]
	}
	return t, resp.TaskFile, resp.Message, err
}

// TaskAdd writes a new task.
func (c *Client) TaskAdd(name string, d tasks.Draft) (string, error) {
	resp, err := c.do(Request{Command: CmdTaskAdd, Task: &TaskRequest{Name: name, Draft: &d}})
	return resp.Message, err
}

// TaskEnable turns a task's trigger on or off.
func (c *Client) TaskEnable(name string, on bool) (string, error) {
	resp, err := c.do(Request{Command: CmdTaskEnable, Task: &TaskRequest{Name: name, On: on}})
	return resp.Message, err
}

// TaskRemove deletes a task's file.
func (c *Client) TaskRemove(name string) (string, error) {
	resp, err := c.do(Request{Command: CmdTaskRemove, Task: &TaskRequest{Name: name}})
	return resp.Message, err
}

// TaskRuns are a task's runs, newest first, without their text or calls.
func (c *Client) TaskRuns(name string) ([]tasks.Run, error) {
	resp, err := c.do(Request{Command: CmdTaskRuns, Task: &TaskRequest{Name: name}})
	return resp.TaskRuns, err
}

// TaskPast is one past run of a task, with its text and calls.
func (c *Client) TaskPast(name string, run int64) (tasks.Run, error) {
	resp, err := c.do(Request{Command: CmdTaskPast, Task: &TaskRequest{Name: name, Run: run}})
	if err != nil || resp.TaskRun == nil {
		return tasks.Run{}, err
	}
	return *resp.TaskRun, nil
}
