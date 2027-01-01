package tasks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const good = `
owner    = "scott"
prompt   = "What changed?"
apps     = ["dossier", "span"]
`

func parse(t *testing.T, body string) *Task {
	t.Helper()
	task, err := Parse("morning-plan", []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func TestParse_Defaults(t *testing.T) {
	task := parse(t, good)
	if !task.On() || !task.ReadsOnly() {
		t.Errorf("enabled %v, read only %v; want both", task.On(), task.ReadsOnly())
	}
	if got := task.Budget.Limits(); got != defaultLimits {
		t.Errorf("limits %+v", got)
	}
	if task.Notify != (Notify{}) {
		t.Errorf("notify %+v", task.Notify)
	}
	if _, ok := task.Next(time.Now()); ok {
		t.Error("a task with no trigger is due")
	}
}

func TestParse_Everything(t *testing.T) {
	task := parse(t, good+`
schedule   = "0 7 * * 1-5"
read_only  = false
tools      = ["dossier__*", "span__get_day"]
hide_tools = ["*delete*"]
[budget]
turns      = 5
tool_calls = 6
tokens     = 1000000
timeout    = "90s"
[notify]
mail = true
`)
	if got, want := task.Budget.Limits(), (Limits{5, 6, 1_000_000, 90 * time.Second}); got != want {
		t.Errorf("limits %+v; want %+v", got, want)
	}
	if task.ReadsOnly() || !task.Notify.Mail {
		t.Errorf("%+v", task)
	}
	next, ok := task.Next(time.Date(2027, 1, 1, 8, 0, 0, 0, time.UTC))
	if want := time.Date(2027, 1, 4, 7, 0, 0, 0, time.UTC); !ok || !next.Equal(want) {
		t.Errorf("next %v, %v; want %v", next, ok, want)
	}
}

func TestParse_Refuses(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{`prompt = "x"` + "\n" + `apps = ["span"]`, "owner is required"},
		{`owner = "Not A User"` + "\n" + `prompt = "x"` + "\n" + `apps = ["span"]`, "owner"},
		{`owner = "scott"` + "\n" + `prompt = " "` + "\n" + `apps = ["span"]`, "prompt is required"},
		// Never every app, however it's left out.
		{`owner = "scott"` + "\n" + `prompt = "x"`, "apps is required"},
		{`owner = "scott"` + "\n" + `prompt = "x"` + "\n" + `apps = []`, "apps is empty"},
		{`owner = "scott"` + "\n" + `prompt = "x"` + "\n" + `apps = [""]`, "isn't an app's name"},
		{`owner = "scott"` + "\n" + `prompt = "x"` + "\n" + `apps = ["*"]`, "isn't an app's name"},
		{`owner = "scott"` + "\n" + `prompt = "x"` + "\n" + `apps = ["outpost"]`, "own tools"},
		{good + `readonly = true`, `unknown setting "readonly"`},
		{good + `name = "other"`, `unknown setting "name"`},
		{good + "[budget]\ntools = 4", `unknown setting "budget.tools"`},
		{good + `tools = []`, "tools is empty"},
		{good + `tools = ["span__["]`, "valid glob"},
		{good + `tools = ["sous__*"]`, "matches no tool"},
		{good + `hide_tools = ["delete_*"]`, "matches no tool"},
		{good + `hide_tools = [""]`, "matches no tool"},
		{good + `hide_tools = ["span"]`, "matches no tool"},
		{good + `schedule = "hourly"`, "five"},
		{good + `schedule = ""`, "schedule is empty"},
		{good + "schedule = \"0 7 * * *\"\nat = \"2027-01-04T09:00:00Z\"", "both set"},
		{good + `at = "tomorrow"`, "offset"},
		{good + `at = "2027-01-04T09:00:00"`, "offset"},
		{good + `at = 2027-01-04T09:00:00`, "no offset"},
		{good + `at = 2027-01-04`, "no offset"},
		{good + `at = 9`, "isn't a time"},
		{good + "[budget]\nturns = 0", "at least 1"},
		{good + "[budget]\nturns = 101", "most is 100"},
		{good + "[budget]\ntool_calls = 501", "most is 500"},
		{good + "[budget]\ntokens = -1", "at least 1"},
		{good + "[budget]\ntimeout = \"2h\"", "1s to 1h"},
		{good + "[budget]\ntimeout = \"5\"", "duration"},
	} {
		if _, err := Parse("t", []byte(c.body)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s\ngot %v; want an error with %q", c.body, err, c.want)
		}
	}
	if _, err := Parse("Morning Plan", []byte(good)); err == nil {
		t.Error("a name that isn't a label was taken")
	}
	// Every problem at once.
	_, err := Parse("t", []byte("nope = 1"))
	for _, want := range []string{"nope", "owner", "prompt", "apps"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v doesn't mention %s", err, want)
		}
	}
}

func TestValidate_NeedsAppsInCode(t *testing.T) {
	task := &Task{Name: "t", Owner: "scott", Prompt: "x"}
	if err := task.Validate(); err == nil || !strings.Contains(err.Error(), "apps is required") {
		t.Errorf("got %v", err)
	}
}

func TestTask_Offers(t *testing.T) {
	reader := parse(t, good)
	writer := parse(t, good+`
read_only  = false
tools      = ["dossier__*", "span__get_day", "span__propose_block"]
hide_tools = ["*delete*"]
`)
	for _, c := range []struct {
		task     *Task
		tool     string
		readOnly bool
		want     bool
	}{
		{reader, "span__get_day", true, true},
		{reader, "span__create_event", false, false},
		{reader, "sous__search", true, false}, // not one of its apps
		{reader, "outpost__read_logs", true, false},
		{reader, "span", true, false},
		{writer, "span__propose_block", false, true},
		{writer, "span__create_event", false, false},
		{writer, "dossier__append", false, true},
		{writer, "dossier__delete_page", false, false},
	} {
		if got := c.task.Offers(c.tool, c.readOnly); got != c.want {
			t.Errorf("%s (read-only %v): offered %v", c.tool, c.readOnly, got)
		}
	}
}

func TestTask_NextOnce(t *testing.T) {
	want := time.Date(2027, 1, 4, 14, 0, 0, 0, time.UTC)
	for _, at := range []string{`"2027-01-04T09:00:00-05:00"`, `2027-01-04T09:00:00-05:00`, `2027-01-04T14:00:00Z`} {
		task := parse(t, good+"at = "+at)
		if next, ok := task.Next(want.Add(-time.Hour)); !ok || !next.Equal(want) {
			t.Errorf("at = %s: next %v, %v", at, next, ok)
		}
		if _, ok := task.Next(want); ok {
			t.Errorf("at = %s: due again once it has come", at)
		}
	}
	off := parse(t, good+"at = 2027-01-04T14:00:00Z\nenabled = false")
	if _, ok := off.Next(want.Add(-time.Hour)); ok {
		t.Error("a disabled task is due")
	}
}

func TestLoadDir(t *testing.T) {
	dir := t.TempDir()
	if tasks, errs := LoadDir(filepath.Join(dir, "none")); tasks != nil || errs != nil {
		t.Errorf("no directory: %v, %v", tasks, errs)
	}
	for name, body := range map[string]string{
		"b.toml": good, "a.toml": good, "bad.toml": "owner = 3", "notes.txt": "x", ".#a.toml": "x",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tasks, errs := LoadDir(dir)
	if len(tasks) != 2 || tasks[0].Name != "a" || tasks[1].Name != "b" {
		t.Errorf("tasks %+v", tasks)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "bad.toml") {
		t.Errorf("errors %v", errs)
	}
}
