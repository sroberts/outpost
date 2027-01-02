package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/log"

	"github.com/sroberts/outpost/internal/ai"
	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/config"
	"github.com/sroberts/outpost/internal/gateway"
	"github.com/sroberts/outpost/internal/ipc"
	"github.com/sroberts/outpost/internal/logging"
	"github.com/sroberts/outpost/internal/tasks"
)

const taskUsage = `usage:
  outpost task list                every task, when it next runs and how it last went
  outpost task show <name>         one task, and its file
  outpost task add <name> --app A... --prompt TEXT|--prompt-file F
                                   [--schedule CRON|--at TIME] [--owner U] [--write]
                                   [--tools GLOB]... [--hide-tools GLOB]... [--off]
  outpost task enable|disable <name>
  outpost task rm <name> [--yes]
  outpost task run <name>          run a task now, and wait for its result
  outpost task runs <name> [run]   its past runs, or what one did and said`

// cmdTask looks after tasks: prompts the LLM works through with apps' tools.
func (a *app) cmdTask(args []string) error {
	if len(args) == 0 {
		return errors.New(taskUsage)
	}
	sub, rest := args[0], args[1:]
	named := func(f func(name string) error) error {
		if len(rest) != 1 || strings.HasPrefix(rest[0], "-") {
			return fmt.Errorf("usage: outpost task %s <name>", sub)
		}
		return f(rest[0])
	}
	switch sub {
	case "list", "ls":
		if len(rest) > 0 {
			return fmt.Errorf("task list: unexpected argument %q", rest[0])
		}
		return a.taskList()
	case "show":
		return named(a.taskShow)
	case "add":
		return a.taskAdd(rest)
	case "enable", "disable":
		return named(func(name string) error {
			return a.secretDo(func(c *ipc.Client) (string, error) { return c.TaskEnable(name, sub == "enable") })
		})
	case "rm", "remove":
		return a.taskRemove(rest)
	case "run":
		return named(a.taskRun)
	case "runs":
		return a.taskRuns(rest)
	case "help", "-h", "--help":
		fmt.Fprintln(a.out, taskUsage)
		return nil
	}
	return fmt.Errorf("unknown task command %q\n%s", sub, taskUsage)
}

func (a *app) taskRun(name string) error {
	c, err := a.daemon()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	fmt.Fprintf(a.err, "Running %s; Ctrl-C stops it…\n", tasks.Plain(name))
	run, err := c.TaskRun(ctx, name, func(c tasks.Call) {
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
		return fmt.Errorf("%s: %s", name, tasks.Plain(run.Detail))
	}
	return nil
}

func (a *app) taskList() error {
	c, err := a.daemon()
	if err != nil {
		return err
	}
	list, err := c.TaskList()
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Fprintf(a.out, "No tasks. Add one with `outpost task add`, or write a file in %s.\n", a.tasksDir())
		return nil
	}
	tw := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tOWNER\tAPPS\tTRIGGER\tNEXT RUN\tLAST RUN")
	for _, t := range list {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", esc(t.Name), orDash(esc(t.Owner)), orDash(esc(strings.Join(t.Apps, ", "))),
			orDash(t.Trigger), taskNext(t), taskLast(t))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, t := range list {
		if t.Problem != "" {
			fmt.Fprintf(a.out, "\n%s\n", tasks.Plain(t.Problem))
		}
	}
	return nil
}

const taskTime = "2006-01-02 15:04"

func taskNext(t tasks.Info) string {
	switch {
	case t.Problem != "":
		return "its file has an error"
	case t.Trigger != "" && !t.On:
		return "off"
	case t.Next.IsZero():
		return "-"
	}
	return t.Next.Local().Format(taskTime)
}

func taskLast(t tasks.Info) string {
	switch {
	case t.Running:
		return "running now"
	case t.Last == nil:
		return "-"
	}
	return string(t.Last.Outcome) + " " + t.Last.Started.Local().Format(taskTime)
}

func (a *app) taskShow(name string) error {
	c, err := a.daemon()
	if err != nil {
		return err
	}
	t, file, warning, err := c.TaskShow(name)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "%s %s.\n", t.Name, t.When())
	if t.Running || t.Last != nil {
		fmt.Fprintf(a.out, "Last run: %s\n", taskLast(t))
	}
	if t.Problem != "" {
		fmt.Fprintln(a.out, tasks.Plain(t.Problem))
	}
	if warning != "" {
		fmt.Fprintln(a.out, warning)
	}
	fmt.Fprintf(a.out, "\n# %s\n%s", t.File, tasks.Plain(file))
	if !strings.HasSuffix(file, "\n") {
		fmt.Fprintln(a.out)
	}
	return nil
}

func (a *app) taskAdd(args []string) error {
	fs := flag.NewFlagSet("task add", flag.ContinueOnError)
	fs.SetOutput(a.err)
	var apps, tools, hide repeated
	fs.Var(&apps, "app", "an app whose tools it gets (repeatable)")
	fs.Var(&tools, "tools", "offer only tools matching this, like span__* (repeatable)")
	fs.Var(&hide, "hide-tools", "leave out tools matching this (repeatable)")
	prompt := fs.String("prompt", "", "what the LLM is asked to do")
	promptFile := fs.String("prompt-file", "", "read the prompt from this file, or - for stdin")
	schedule := fs.String("schedule", "", "run on this cron schedule, like \"0 7 * * 1-5\"")
	at := fs.String("at", "", "run once at this time, like \"tomorrow 09:00\"")
	owner := fs.String("owner", "", "the user it runs as; default is the only user, if there is one")
	write := fs.Bool("write", false, "offer tools that change things too, not only read-only ones")
	off := fs.Bool("off", false, "don't let its schedule or time start it yet")
	pos, err := parseOptionalService(fs, "task add", args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("task add: give it one name, like: outpost task add morning --app span --prompt \"What's on today?\"")
	}
	if (*prompt == "") == (*promptFile == "") {
		return errors.New("task add: give it a prompt, with --prompt or --prompt-file")
	}
	d := tasks.Draft{Owner: *owner, Prompt: *prompt, Apps: apps, Schedule: *schedule, Off: *off, Write: *write, Tools: tools, HideTools: hide}
	if *promptFile != "" {
		if d.Prompt, err = readPrompt(*promptFile); err != nil {
			return err
		}
	}
	if !utf8.ValidString(d.Prompt) {
		// Checked here because JSON would quietly put U+FFFD in its place.
		return errors.New("task add: the prompt is not valid UTF-8")
	}
	if *at != "" {
		if d.At, err = tasks.ParseWhen(*at, time.Now()); err != nil {
			return fmt.Errorf("--at: %w", err)
		}
	}
	c, err := a.daemon()
	if err != nil {
		return err
	}
	if d.Owner == "" {
		users, err := c.UserList()
		if err != nil {
			return err
		}
		if len(users) != 1 {
			return errors.New("task add: say whose it is with --owner: it runs as them, with what they can reach")
		}
		d.Owner = users[0].Username
	}
	msg, err := c.TaskAdd(pos[0], d)
	if err != nil {
		return err
	}
	fmt.Fprintln(a.out, msg)
	return nil
}

// readPrompt reads a prompt from file, or from stdin for "-".
func readPrompt(file string) (string, error) {
	in := stdin
	if file != "-" {
		f, err := os.Open(file)
		if err != nil {
			return "", err
		}
		defer f.Close()
		in = f
	}
	// More than a task can have, so one too long is refused and not cut.
	b, err := io.ReadAll(io.LimitReader(in, 128<<10))
	if err != nil {
		return "", fmt.Errorf("read the prompt: %w", err)
	}
	return string(b), nil
}

func (a *app) taskRemove(args []string) error {
	fs := flag.NewFlagSet("task rm", flag.ContinueOnError)
	fs.SetOutput(a.err)
	yes := fs.Bool("yes", false, "don't ask")
	pos, err := parseOptionalService(fs, "task rm", args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: outpost task rm <name> [--yes]")
	}
	c, err := a.daemon()
	if err != nil {
		return err
	}
	if !*yes {
		if !answerIsTerminal() {
			return errors.New("nothing was removed: run it again with --yes to go ahead")
		}
		t, _, _, err := c.TaskShow(pos[0]) // so a wrong name isn't asked about
		if err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Delete %s, with its prompt? [y/N] ", t.File)
		line, _ := bufio.NewReader(answerIn).ReadString('\n') // no answer is a no
		if s := strings.ToLower(strings.TrimSpace(line)); s != "y" && s != "yes" {
			return errors.New("nothing was removed")
		}
	}
	msg, err := c.TaskRemove(pos[0])
	if err != nil {
		return err
	}
	fmt.Fprintln(a.out, msg)
	return nil
}

func (a *app) taskRuns(args []string) error {
	if len(args) < 1 || len(args) > 2 {
		return errors.New("usage: outpost task runs <name> [run]")
	}
	var id int64
	if len(args) == 2 {
		var err error
		if id, err = strconv.ParseInt(args[1], 10, 64); err != nil {
			return fmt.Errorf("%q isn't a run's number; `outpost task runs %s` lists them", args[1], args[0])
		}
	}
	c, err := a.daemon()
	if err != nil {
		return err
	}
	if len(args) == 2 {
		run, err := c.TaskPast(args[0], id)
		if err != nil {
			return err
		}
		a.writeRun(run)
		return nil
	}
	runs, err := c.TaskRuns(args[0])
	if err != nil {
		return err
	}
	if len(runs) == 0 {
		fmt.Fprintf(a.out, "%s hasn't run yet.\n", args[0])
		return nil
	}
	tw := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "RUN\tSTARTED\tSTARTED BY\tOUTCOME\tTOOK\tTOKENS\tWHY")
	for _, r := range runs {
		took := "-"
		if !r.Ended.IsZero() {
			took = r.Ended.Sub(r.Started).Round(100 * time.Millisecond).String()
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%d\t%s\n", r.ID, r.Started.Local().Format(taskTime), r.Trigger, r.Outcome,
			took, r.TokensIn+r.TokensOut, orDash(esc(r.Detail)))
	}
	return tw.Flush()
}

// writeRun prints what a run did and said. What its tools returned isn't
// kept, so only their sizes are here.
func (a *app) writeRun(r tasks.Run) {
	fmt.Fprintf(a.out, "%s, started %s by %s, as %s\n", r.Task, r.Started.Local().Format(taskTime), r.Trigger, r.Owner)
	if r.Ended.IsZero() {
		fmt.Fprintln(a.out, "It's still running.")
	} else {
		fmt.Fprintln(a.out, r.Summary())
	}
	if r.Detail != "" {
		fmt.Fprintln(a.out, tasks.Plain(r.Detail))
	}
	if len(r.Calls) > 0 {
		fmt.Fprintln(a.out, "\nTool calls:")
	}
	for i, c := range r.Calls {
		fmt.Fprintf(a.out, "  %d. %s, %s\n     %s\n", i+1, c.Line(), formatBytes(uint64(c.Bytes)), esc(c.Args))
	}
	if r.Text != "" {
		fmt.Fprintf(a.out, "\n%s\n", tasks.Plain(r.Text))
	}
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
