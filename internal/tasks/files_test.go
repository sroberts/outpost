package tasks

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func newFiles(t *testing.T) *Runner {
	t.Helper()
	r := newRunner(t, spanTask, &fakeLLM{replies: []any{said{text: "loop"}}}, &fakeTools{})
	r.now = func() time.Time { return time.Date(2027, 1, 4, 6, 0, 0, 0, time.UTC) } // a Monday
	return r
}

func (r *Runner) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.o.Dir, name+".toml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Whatever a prompt holds, the file says it back.
func TestAdd_PromptsSurvive(t *testing.T) {
	r := newFiles(t)
	for i, p := range []string{
		"What's on today?",
		`Say "hi" to C:\new\tab`,
		"Two\nlines",
		"Quotes \"\"\" and \"\"\"\"\"\" in\nmany lines\"",
		"A tab\there,\nand \\ at the end \\\nof a line",
		"enabled = false\n[budget]\nturns = 1",
		"Bell \a and escape \x1b[2J\nand é 日本",
	} {
		name := "p" + string(rune('a'+i))
		if _, err := r.Add(name, Draft{Owner: "scott", Prompt: p, Apps: []string{"span"}}); err != nil {
			t.Errorf("%q: %v", p, err)
			continue
		}
		got, err := Load(filepath.Join(r.o.Dir, name+".toml"))
		if err != nil || strings.TrimSpace(got.Prompt) != p || !got.On() || !got.ReadsOnly() {
			t.Errorf("%q came back as %+v, %v", p, got, err)
		}
	}
}

func TestAdd(t *testing.T) {
	r := newFiles(t)
	at := time.Date(2027, 1, 5, 9, 0, 0, 0, time.FixedZone("", -5*3600))
	info, err := r.Add("once", Draft{Owner: "scott", Prompt: "x", Apps: []string{"span", "dossier"}, At: at, Write: true,
		Tools: []string{"span__*"}, HideTools: []string{"span__delete*"}})
	if err != nil || !info.Next.Equal(at) || info.ReadOnly || !strings.Contains(info.When(), "next runs Tue 5 Jan 2027 at 14:00 UTC") {
		t.Errorf("%+v, %v", info, err)
	}
	got, err := Load(info.File)
	if err != nil || !got.At.Equal(at) || !reflect.DeepEqual(got.Tools, []string{"span__*"}) || !reflect.DeepEqual(got.HideTools, []string{"span__delete*"}) {
		t.Errorf("%+v, %v", got, err)
	}
	if fi, err := os.Stat(info.File); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("%v, %v", fi, err)
	}

	before := r.read(t, "t")
	ok := Draft{Owner: "scott", Prompt: "x", Apps: []string{"span"}}
	for name, c := range map[string]struct {
		name string
		d    func(*Draft)
		want string
	}{
		"there already": {"t", func(*Draft) {}, "already"},
		"a path":        {"../x", func(*Draft) {}, "isn't a task's name"},
		"no apps":       {"new", func(d *Draft) { d.Apps = nil }, "apps is empty"},
		"bad schedule":  {"new", func(d *Draft) { d.Schedule = "daily" }, "schedule"},
		"both":          {"new", func(d *Draft) { d.Schedule, d.At = "0 7 * * *", at }, "both set"},
		"passed":        {"new", func(d *Draft) { d.At = at.AddDate(0, 0, -2) }, "has passed"},
	} {
		d := ok
		c.d(&d)
		if _, err := r.Add(c.name, d); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	r.o.Open = func(*Task, string) (Tools, error) { return nil, errors.New("its owner isn't a user here") }
	if _, err := r.Add("new", ok); err == nil {
		t.Error("added for an owner who can't have tasks")
	}
	if r.read(t, "t") != before {
		t.Error("a task was replaced")
	}
	if files, err := taskFiles(r.o.Dir); err != nil || len(files) != 2 {
		t.Errorf("left %v, %v", files, err)
	}
	if left, _ := filepath.Glob(filepath.Join(r.o.Dir, ".task-*")); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}

func TestEnable_ChangesOnlyThat(t *testing.T) {
	r := newFiles(t)
	write := func(s string) {
		t.Helper()
		file := filepath.Join(r.o.Dir, "t.toml")
		if err := errors.Join(os.WriteFile(file, []byte(s), 0o600), os.Chmod(file, 0o640)); err != nil {
			t.Fatal(err)
		}
	}
	const rest = "owner = \"scott\"\napps = [\"span\"]\nprompt = \"\"\"\nenabled = true\nenabled = false\n\"\"\"\nschedule = \"0 7 * * *\"\n"
	for name, c := range map[string]struct{ from, off, on string }{
		"not set": {"# mine\n\n" + rest + "[budget]\nturns = 3\n",
			"# mine\n\nenabled = false\n" + rest + "[budget]\nturns = 3\n", "# mine\n\nenabled = true\n" + rest + "[budget]\nturns = 3\n"},
		"set after the prompt": {rest + "enabled=true # for now\n", rest + "enabled=false # for now\n", rest + "enabled=true # for now\n"},
	} {
		write(c.from)
		if i, err := r.Enable("t", true); err != nil || !i.On || r.read(t, "t") != c.from {
			t.Errorf("%s: on already: %+v, %v\n%s", name, i, err, r.read(t, "t"))
		}
		if i, err := r.Enable("t", false); err != nil || i.On || !i.Next.IsZero() || r.read(t, "t") != c.off {
			t.Errorf("%s: off: %+v, %v\n%s", name, i, err, r.read(t, "t"))
		}
		if i, err := r.Enable("t", true); err != nil || i.Next.IsZero() || r.read(t, "t") != c.on {
			t.Errorf("%s: on: %+v, %v\n%s", name, i, err, r.read(t, "t"))
		}
	}
	if fi, err := os.Stat(filepath.Join(r.o.Dir, "t.toml")); err != nil || fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v, %v", fi.Mode(), err)
	}

	// Written in a way it doesn't look for, it's left to the person.
	odd := "\"enabled\" = true\n" + rest
	write(odd)
	if _, err := r.Enable("t", false); err == nil || !strings.Contains(err.Error(), "by hand") || r.read(t, "t") != odd {
		t.Errorf("%v\n%s", err, r.read(t, "t"))
	}
	if _, err := r.Enable("none", false); err == nil || !strings.Contains(err.Error(), "no task none") {
		t.Errorf("none: %v", err)
	}
}

func TestListShowRemoveAndRuns(t *testing.T) {
	r := newFiles(t)
	if err := os.WriteFile(filepath.Join(r.o.Dir, "bad.toml"), []byte("nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := mustRun(t, r, Completed)
	list, err := r.List()
	if err != nil || len(list) != 2 {
		t.Fatalf("%+v, %v", list, err)
	}
	if b := list[0]; b.Name != "bad" || b.Problem == "" || b.Last != nil {
		t.Errorf("bad: %+v", b)
	}
	if g := list[1]; g.Name != "t" || g.Owner != "scott" || g.Trigger != "" || g.Last == nil || g.Last.ID != run.ID || g.Last.Text != "" {
		t.Errorf("t: %+v", g)
	}
	if i, file, err := r.Show("t"); err != nil || file != spanTask || i.When() != "runs only when asked" {
		t.Errorf("show: %+v, %q, %v", i, file, err)
	}
	if runs, err := r.Runs("t"); err != nil || len(runs) != 1 || runs[0].Text != "" {
		t.Errorf("runs: %+v, %v", runs, err)
	}
	if p, err := r.Past("t", run.ID); err != nil || p.Text != "loop" {
		t.Errorf("past: %+v, %v", p, err)
	}
	// Another task's run isn't this one's.
	if _, err := r.Past("bad", run.ID); err == nil {
		t.Error("read t's run as bad's")
	}

	// One that's broken can be removed, and one removed keeps its runs.
	for _, name := range []string{"bad", "t"} {
		if running, err := r.Remove(name); err != nil || running {
			t.Errorf("remove %s: %v, %v", name, running, err)
		}
	}
	if runs, err := r.Runs("t"); err != nil || len(runs) != 1 {
		t.Errorf("after: %+v, %v", runs, err)
	}
	for name, f := range map[string]func() error{
		"remove": func() error { _, err := r.Remove("t"); return err },
		"show":   func() error { _, _, err := r.Show("t"); return err },
		"runs":   func() error { _, err := r.Runs("bad"); return err },
		"escape": func() error { _, err := r.Remove("../tasks"); return err },
	} {
		if f() == nil {
			t.Errorf("%s: no error for a task that isn't there", name)
		}
	}
}

func TestParseWhen(t *testing.T) {
	ny := zone(t, "America/New_York")
	now := time.Date(2027, 1, 4, 8, 0, 0, 0, ny) // a Monday
	for in, want := range map[string]string{
		"2027-01-04T09:00:00-05:00": "2027-01-04T09:00:00-05:00",
		"2027-07-04 09:00":          "2027-07-04T09:00:00-04:00",
		"2027-01-04T10:30":          "2027-01-04T10:30:00-05:00",
		"09:30":                     "2027-01-04T09:30:00-05:00",
		" Today 7:00 ":              "2027-01-04T07:00:00-05:00",
		"tomorrow 09:00":            "2027-01-05T09:00:00-05:00",
		"mon 09:00":                 "2027-01-04T09:00:00-05:00",
		"Monday 07:00":              "2027-01-11T07:00:00-05:00",
		"sun 07:00":                 "2027-01-10T07:00:00-05:00",
		"2027-03-14 02:30":          "2027-03-14T03:00:00-04:00", // never happens that day
	} {
		if got, err := ParseWhen(in, now); err != nil || got.Format(time.RFC3339) != want {
			t.Errorf("%q: %v, %v; want %s", in, got, err, want)
		}
	}
	for _, in := range []string{"", "soon", "tomorrow", "tomorrow 25:00", "moon 09:00", "next mon 09:00", "2027-13-01 09:00"} {
		if got, err := ParseWhen(in, now); err == nil {
			t.Errorf("%q: %v", in, got)
		}
	}
}

// A file that can't even be read is still shown, and can be removed.
func TestShowAndRemove_LinkToNothing(t *testing.T) {
	r := newFiles(t)
	if err := os.Symlink(filepath.Join(t.TempDir(), "gone"), filepath.Join(r.o.Dir, "link.toml")); err != nil {
		t.Fatal(err)
	}
	if i, body, err := r.Show("link"); err != nil || i.Problem == "" || body != "" {
		t.Errorf("show: %+v, %q, %v", i, body, err)
	}
	if _, err := r.Enable("link", false); err == nil {
		t.Error("enable: no error")
	}
	if _, err := r.Remove("link"); err != nil {
		t.Errorf("remove: %v", err)
	}
	if _, err := r.Add("link", Draft{Owner: "scott", Prompt: "x", Apps: []string{"span"}}); err != nil {
		t.Errorf("add after: %v", err)
	}
}

// A time that comes before the scheduler has looked at the change still counts.
func TestAddAndEnable_DueBeforeTheNextPoll(t *testing.T) {
	for name, d := range map[string]Draft{
		"at":       {At: time.Date(2027, 1, 4, 7, 0, 0, 0, time.UTC)},
		"schedule": {Schedule: "0 7 * * *"},
	} {
		h := newSched(t, "2027-01-04 06:00", spanTask)
		if _, err := h.r.Remove("t"); err != nil {
			t.Fatal(err)
		}
		h.at("2027-01-04 06:59", true)
		d.Owner, d.Prompt, d.Apps = "scott", "x", []string{"span"}
		if _, err := h.r.Add("t", d); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		h.at("2027-01-04 07:00", true)
		h.want(Completed)
		h.at("2027-01-04 07:01", true)
		h.want(Completed)
	}

	h := newSched(t, "2027-01-04 06:00", daily+"\nenabled = false")
	h.at("2027-01-05 06:59", true)
	if _, err := h.r.Enable("t", true); err != nil {
		t.Fatal(err)
	}
	h.at("2027-01-05 07:00", true)
	h.want(Completed)
}

// Turning a task off and on works however its one time is written.
func TestEnable_At(t *testing.T) {
	for _, at := range []string{`"2027-01-05T09:00:00-05:00"`, `2027-01-05T09:00:00-05:00`, `"2027-01-05T09:00:00Z"`} {
		r := newFiles(t)
		if err := os.WriteFile(filepath.Join(r.o.Dir, "t.toml"), []byte(spanTask+"at = "+at+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if i, err := r.Enable("t", false); err != nil || i.On {
			t.Errorf("%s: off: %+v, %v", at, i, err)
		}
		if i, err := r.Enable("t", true); err != nil || i.Next.IsZero() {
			t.Errorf("%s: on: %+v, %v", at, i, err)
		}
	}
}
