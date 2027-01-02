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
	return []action{
		{id: "task-run", group: "AI", title: "run task", about: "run ~/.outpost/tasks/<name>.toml now; its result opens when it ends",
			fields: []formField{text("name", "task", "name")}, needs: hasTaskOps,
			run: func(m Model, v vals) (Model, tea.Cmd) {
				x, _ := m.client.(TaskOps)
				m.notice, m.noticeIsErr = "running "+v["name"]+"; quitting the dashboard stops it…", false
				return m, func() tea.Msg { return runTask(x, v["name"]) }
			}, covers: []string{"ipc:TaskRun", "cli:task run"}},
	}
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
