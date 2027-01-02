package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/tasks"
)

type taskClient struct {
	*extrasClient
	run tasks.Run
	err error
}

func (c *taskClient) TaskRun(_ context.Context, _ string, on func(tasks.Call)) (tasks.Run, error) {
	on(tasks.Call{Tool: "span__get_day", Took: 20 * time.Millisecond})
	return c.run, c.err
}

func TestRunTask_ShowsTheResult(t *testing.T) {
	c := &taskClient{extrasClient: newExtras(), run: tasks.Run{ID: 4, Outcome: tasks.Completed, Text: "All \x1b[2Jclear.", Model: "m1"}}
	msg := runTask(c, "plan").(outputMsg)
	for _, want := range []string{"span__get_day (20ms)", "All [2Jclear.", "Run 4: completed", "on m1"} {
		if !strings.Contains(msg.text, want) {
			t.Errorf("no %q in %q", want, msg.text)
		}
	}
	if strings.Contains(msg.text, "\x1b") || msg.err != nil {
		t.Errorf("%q, %v", msg.text, msg.err)
	}

	c.run = tasks.Run{ID: 5, Outcome: tasks.Failed, Detail: "its owner is disabled"}
	if msg := runTask(c, "plan").(outputMsg); !strings.Contains(msg.text, "its owner is disabled") || !strings.Contains(msg.text, "failed") {
		t.Errorf("a failed run: %q", msg.text)
	}
	c.err = errors.New("there is no task plan")
	if msg := runTask(c, "plan").(outputMsg); msg.err == nil {
		t.Error("the error was dropped")
	}
}
