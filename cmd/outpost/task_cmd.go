package main

import (
	"context"
	"errors"
	"fmt"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/charmbracelet/log"

	"github.com/sroberts/outpost/internal/ai"
	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/config"
	"github.com/sroberts/outpost/internal/gateway"
	"github.com/sroberts/outpost/internal/logging"
	"github.com/sroberts/outpost/internal/tasks"
)

const taskUsage = `usage:
  outpost task run <name>   run a task now, and wait for its result`

// cmdTask runs tasks: prompts the LLM works through with apps' tools.
func (a *app) cmdTask(args []string) error {
	if len(args) != 2 || args[0] != "run" {
		return errors.New(taskUsage)
	}
	c, err := a.daemon()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	fmt.Fprintf(a.err, "Running %s; Ctrl-C stops it…\n", tasks.Plain(args[1]))
	run, err := c.TaskRun(ctx, args[1], func(c tasks.Call) {
		fmt.Fprintf(a.err, "  %s\n", c.Line())
	})
	if errors.Is(err, context.Canceled) {
		return errors.New("stopped; anything it had already done stays done")
	}
	if err != nil {
		return err
	}
	// The result alone goes to stdout, so it can be piped.
	if run.Text != "" {
		fmt.Fprintln(a.out, tasks.Plain(run.Text))
	}
	fmt.Fprintln(a.err, run.Summary())
	if run.Outcome != tasks.Completed {
		return fmt.Errorf("%s: %s", args[1], tasks.Plain(run.Detail))
	}
	return nil
}

func (a *app) tasksDir() string  { return filepath.Join(a.home, tasks.Dir) }
func (a *app) tasksPath() string { return filepath.Join(a.home, "tasks.db") }

// newTaskRunner joins the task runner to the LLM and the gateway. daemon
// ends when the daemon is stopping.
func newTaskRunner(daemon context.Context, dir string, store *tasks.Store, models *ai.Service, gw *gateway.Gateway, who config.Tasks, l *log.Logger) *tasks.Runner {
	return tasks.NewRunner(tasks.Options{
		Dir: dir, Store: store, LLM: taskLLM{models}, Daemon: daemon,
		Open: func(t *tasks.Task, run string) (tasks.Tools, error) {
			tools, err := gw.TaskTools(gateway.TaskCaller{
				Owner: t.Owner, Apps: t.Apps, Task: t.Name, Run: run,
				Allows: func(u auth.User) bool { return who.Allows(u.Admin) },
			})
			if err != nil {
				return nil, err // not tools, which as an interface wouldn't be nil
			}
			return tools, nil
		},
		// Neither the prompt nor the answer: they can hold anything.
		Log: func(r tasks.Run) {
			line := logging.To(l, nil, "task", r.Task, "run", r.ID, "user", r.Owner, "outcome", string(r.Outcome), "calls", len(r.Calls),
				"turns", r.Turns, "tokens_in", r.TokensIn, "tokens_out", r.TokensOut, "took", r.Ended.Sub(r.Started).Round(time.Millisecond))
			if r.Outcome == tasks.Completed {
				line.Infof("task %s: %s", r.Task, r.Outcome)
				return
			}
			line.Warnf("task %s: %s: %s", r.Task, r.Outcome, r.Detail)
		},
		Problem: func(err error) { logging.To(l, nil, "err", err).Errorf("tasks: %v", err) },
	})
}

// taskLLM is the AI service as a task uses it.
type taskLLM struct{ s *ai.Service }

func (l taskLLM) Model(ctx context.Context) (tasks.Model, error) {
	c, err := l.s.ToolLLM(ctx)
	if err != nil {
		return tasks.Model{}, err
	}
	return tasks.Model{Provider: c.Provider, Name: c.Model, Anthropic: c.Provider == ai.ProviderAnthropic}, nil
}

func (l taskLLM) Send(ctx context.Context, as string, m tasks.Model, body map[string]any) ([]byte, error) {
	return l.s.SendLLM(ctx, as, ai.Choice{Kind: ai.LLM, Provider: m.Provider, Model: m.Name}, body)
}
