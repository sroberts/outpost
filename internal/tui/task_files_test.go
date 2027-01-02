package tui

import (
	"strings"
	"testing"
)

func TestTaskAddArgs(t *testing.T) {
	got := strings.Join(taskAddArgs(vals{"name": "plan", "prompt": "-v is a flag", "apps": "span, dossier", "at": "tomorrow 09:00", "write": "yes"}), "|")
	if want := "task|add|plan|--prompt=-v is a flag|--app=span|--app=dossier|--at=tomorrow 09:00|--write"; got != want {
		t.Errorf("got %s", got)
	}
	if got := taskAddArgs(vals{"name": "plan", "prompt": "x", "apps": "span", "write": "no"}); len(got) != 5 {
		t.Errorf("got %q", got)
	}
}
