package tui

import (
	"context"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/sroberts/outpost/internal/tasks"
)

// TaskOps runs tasks. *ipc.Client satisfies it; a client without it has no
// task actions.
type TaskOps interface {
	TaskRun(ctx context.Context, name string, on func(tasks.Call)) (tasks.Run, error)
}

func hasTaskOps(m Model) bool { _, ok := m.client.(TaskOps); return ok }

func taskActions() []action {
	name := text("name", "task", "name")
	return []action{
		{id: "tasks", group: "AI", title: "tasks", about: "every task, when it next runs and how it last went", needs: hasRunner,
			run: func(m Model, _ vals) (Model, tea.Cmd) {
				return m, m.cli("tasks", "task", "list")
			}, covers: []string{"ipc:TaskList", "cli:task list"}},
		{id: "task-show", group: "AI", title: "show task", about: "one task, and its file",
			fields: []formField{name}, needs: hasRunner,
			run: func(m Model, v vals) (Model, tea.Cmd) {
				return m, m.cli("task "+v["name"], "task", "show", v["name"])
			}, covers: []string{"ipc:TaskShow", "cli:task show"}},
		{id: "task-add", group: "AI", title: "add task", about: "a prompt the LLM works through with apps' tools; with no schedule or time it runs only when asked",
			fields: []formField{name, text("prompt", "prompt", "what to do"), text("apps", "apps", "comma separated"),
				optional("schedule", "schedule", "0 7 * * 1-5"), optional("at", "or once at", "tomorrow 09:00"),
				optional("owner", "owner", "the only user"), choice("write", "may change things", "no", "yes")},
			needs: hasRunner,
			run: func(m Model, v vals) (Model, tea.Cmd) {
				return m, m.cli("add task "+v["name"], taskAddArgs(v)...)
			}, covers: []string{"ipc:TaskAdd", "cli:task add"}},
		{id: "task-enable", group: "AI", title: "task on/off", about: "whether its schedule or time starts it; it runs when asked either way",
			fields: []formField{name, choice("on", "on", "on", "off")}, needs: hasRunner,
			run: func(m Model, v vals) (Model, tea.Cmd) {
				verb := "enable"
				if v["on"] == "off" {
					verb = "disable"
				}
				return m, m.cli("task "+v["name"], "task", verb, v["name"])
			}, covers: []string{"ipc:TaskEnable", "cli:task enable", "cli:task disable"}},
		{id: "task-rm", group: "AI", title: "delete task", about: "delete its file; its past runs are kept",
			fields: []formField{name}, needs: hasRunner,
			confirm: func(v vals) string { return "Delete task " + v["name"] + ", with its prompt?" },
			run: func(m Model, v vals) (Model, tea.Cmd) {
				// Asked just now; the command would ask on the dashboard's
				// own keyboard.
				return m, m.cli("delete task "+v["name"], "task", "rm", "--yes", v["name"])
			}, covers: []string{"ipc:TaskRemove", "cli:task rm"}},
		{id: "task-runs", group: "AI", title: "task runs", about: "a task's past runs, or what one of them did and said",
			fields: []formField{name, optional("run", "run", "its number, for one of them")}, needs: hasRunner,
			run: func(m Model, v vals) (Model, tea.Cmd) {
				args := []string{"task", "runs", v["name"]}
				if v["run"] != "" {
					args = append(args, v["run"])
				}
				return m, m.cli("runs of "+v["name"], args...)
			}, covers: []string{"ipc:TaskRuns", "ipc:TaskPast", "cli:task runs"}},
		{id: "task-run", group: "AI", title: "run task", about: "run ~/.outpost/tasks/<name>.toml now; its result opens when it ends",
			fields: []formField{text("name", "task", "name")}, needs: hasTaskOps,
			run: func(m Model, v vals) (Model, tea.Cmd) {
				x, _ := m.client.(TaskOps)
				m.notice, m.noticeIsErr = "running "+v["name"]+"; quitting the dashboard stops it…", false
				return m, func() tea.Msg { return runTask(x, v["name"]) }
			}, covers: []string{"ipc:TaskRun", "cli:task run"}},
	}
}

// taskAddArgs is the form as `outpost task add` takes it. Each value is
// joined to its flag, so one beginning with a dash is still a value.
func taskAddArgs(v vals) []string {
	args := []string{"task", "add", v["name"], "--prompt=" + v["prompt"]}
	for _, app := range list(v["apps"]) {
		args = append(args, "--app="+app)
	}
	for _, f := range []string{"schedule", "at", "owner"} {
		if v[f] != "" {
			args = append(args, "--"+f+"="+v[f])
		}
	}
	if v["write"] == "yes" {
		args = append(args, "--write")
	}
	return args
}

// runTask runs the named task and shows what `outpost task run` would.
func runTask(x TaskOps, name string) tea.Msg {
	var b strings.Builder
	run, err := x.TaskRun(context.Background(), name, func(c tasks.Call) { b.WriteString(c.Line() + "\n") })
	msg := outputMsg{title: "task " + name}
	if err != nil {
		msg.text, msg.err = b.String(), err
		return msg
	}
	if b.Len() > 0 {
		b.WriteString("\n")
	}
	if run.Text != "" {
		b.WriteString(tasks.Plain(run.Text) + "\n\n")
	}
	if run.Outcome != tasks.Completed {
		b.WriteString(tasks.Plain(run.Detail) + "\n")
	}
	b.WriteString(run.Summary())
	msg.text = b.String()
	return msg
}
