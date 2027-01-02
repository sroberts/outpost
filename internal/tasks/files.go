package tasks

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/sroberts/outpost/internal/config"
)

// Draft is a new task, before it is a file.
type Draft struct {
	Owner     string    `json:"owner"`
	Prompt    string    `json:"prompt"`
	Apps      []string  `json:"apps"`
	Schedule  string    `json:"schedule,omitempty"`
	At        time.Time `json:"at,omitzero"`
	Off       bool      `json:"off,omitempty"`
	Write     bool      `json:"write,omitempty"` // read_only = false
	Tools     []string  `json:"tools,omitempty"`
	HideTools []string  `json:"hide_tools,omitempty"`
}

// render is the draft as a task file, laid out to be edited by hand later.
func (d Draft) render() string {
	var b strings.Builder
	fmt.Fprintf(&b, "owner = %s\n", quote(d.Owner))
	prompt := strings.TrimSpace(strings.ReplaceAll(d.Prompt, "\r\n", "\n"))
	if strings.Contains(prompt, "\n") {
		lines := strings.Split(prompt, "\n")
		for i, l := range lines {
			q := quote(l)
			// Only three quotes in a row end a multi-line string.
			lines[i] = strings.ReplaceAll(strings.ReplaceAll(q[1:len(q)-1], `\"`, `"`), `"""`, `""\"`)
		}
		fmt.Fprintf(&b, "prompt = \"\"\"\n%s\n\"\"\"\n", strings.Join(lines, "\n"))
	} else {
		fmt.Fprintf(&b, "prompt = %s\n", quote(prompt))
	}
	fmt.Fprintf(&b, "apps = %s\n", quoteAll(d.Apps))
	if d.Schedule != "" {
		fmt.Fprintf(&b, "schedule = %s\n", quote(d.Schedule))
	}
	if !d.At.IsZero() {
		fmt.Fprintf(&b, "at = %s\n", quote(d.At.Format(time.RFC3339)))
	}
	if d.Off {
		b.WriteString("enabled = false\n")
	}
	fmt.Fprintf(&b, "read_only = %t\n", !d.Write)
	if len(d.Tools) > 0 {
		fmt.Fprintf(&b, "tools = %s\n", quoteAll(d.Tools))
	}
	if len(d.HideTools) > 0 {
		fmt.Fprintf(&b, "hide_tools = %s\n", quoteAll(d.HideTools))
	}
	return b.String()
}

// quote is s as a TOML basic string. strconv.Quote won't do: it writes
// escapes, such as \x1b, that TOML doesn't have.
func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func quoteAll(list []string) string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = quote(s)
	}
	return "[" + strings.Join(out, ", ") + "]"
}

// Info is how a task stands.
type Info struct {
	Name     string   `json:"name"`
	File     string   `json:"file"`
	Owner    string   `json:"owner,omitempty"`
	Apps     []string `json:"apps,omitempty"`
	ReadOnly bool     `json:"read_only,omitempty"`
	On       bool     `json:"on,omitempty"`
	// Trigger is its schedule or its one time, as text; "" is only when
	// asked.
	Trigger string    `json:"trigger,omitempty"`
	Next    time.Time `json:"next,omitzero"`
	Running bool      `json:"running,omitempty"`
	// Last is its newest run, without its text or calls.
	Last *Run `json:"last,omitempty"`
	// Problem is why its file can't be used. Nothing else about it is known
	// then but Last.
	Problem string `json:"problem,omitempty"`
}

// When says in words when the task next runs.
func (i Info) When() string {
	switch {
	case i.Problem != "":
		return "its file can't be used"
	case i.Trigger == "":
		return "runs only when asked"
	case !i.On:
		return "is off, and runs only when asked"
	case i.Next.IsZero():
		return "won't run by itself again: its time has passed"
	}
	return "next runs " + i.Next.Format("Mon 2 Jan 2006 at 15:04 MST")
}

// path is name's file, if it can be a task's name.
func (r *Runner) path(name string) (string, error) {
	if !config.ValidLabel(name) { // it becomes a path
		return "", fmt.Errorf("%q isn't a task's name: use a-z, 0-9 and '-', up to 63 characters", name)
	}
	return filepath.Join(r.o.Dir, name+".toml"), nil
}

// existing is path for a task that has to be there. A link to nothing is
// there: it's listed, and can be removed.
func (r *Runner) existing(name string) (string, error) {
	file, err := r.path(name)
	if err != nil {
		return "", err
	}
	if _, err := os.Lstat(file); errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("there is no task %s: its file would be %s", name, file)
	} else if err != nil {
		return "", err
	}
	return file, nil
}

func (r *Runner) info(name, file string, t *Task, err error) Info {
	i := Info{Name: name, File: file}
	r.mu.Lock()
	i.Running = r.running[name]
	r.mu.Unlock()
	if err != nil {
		i.Problem = err.Error()
		return i
	}
	i.Owner, i.Apps, i.ReadOnly, i.On, i.Trigger = t.Owner, t.Apps, t.ReadsOnly(), t.On(), t.Schedule
	now := r.now()
	if !t.At.IsZero() {
		i.Trigger = clock(t.At.In(now.Location()))
	}
	if next, ok := t.Next(now); ok {
		i.Next = next
	}
	return i
}

// List is every task, by name, including those whose files can't be used.
func (r *Runner) List() ([]Info, error) {
	files, err := taskFiles(r.o.Dir)
	if err != nil {
		return nil, err
	}
	last, err := r.o.Store.last()
	if err != nil {
		return nil, err
	}
	out := []Info{}
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".toml")
		t, err := Load(file)
		i := r.info(name, file, t, err)
		if run, ok := last[name]; ok {
			i.Last = &run
		}
		out = append(out, i)
	}
	return out, nil
}

// Show is how one task stands, and its file as it is. One that can't be read
// has that as its Problem, as in List.
func (r *Runner) Show(name string) (Info, string, error) {
	file, err := r.existing(name)
	if err != nil {
		return Info{}, "", err
	}
	last, err := r.o.Store.last()
	if err != nil {
		return Info{}, "", err
	}
	var t *Task
	body, err := os.ReadFile(file)
	if err == nil {
		t, err = Parse(name, body)
	}
	i := r.info(name, file, t, err)
	if run, ok := last[name]; ok {
		i.Last = &run
	}
	return i, string(body), nil
}

// Add writes a new task's file. It never replaces one.
func (r *Runner) Add(name string, d Draft) (Info, error) {
	file, err := r.path(name)
	if err != nil {
		return Info{}, err
	}
	body := d.render()
	t, err := Parse(name, []byte(body))
	if err != nil {
		return Info{}, err
	}
	now := r.now()
	if !t.At.IsZero() && !t.At.After(now) {
		return Info{}, fmt.Errorf("%s has passed", clock(t.At.In(now.Location())))
	}
	// As a run would, so an owner who can't have tasks is told now.
	tools, err := r.o.Open(t, "check")
	if err != nil {
		return Info{}, err
	}
	tools.Close()

	r.files.Lock()
	defer r.files.Unlock()
	if _, err := os.Lstat(file); err == nil {
		return Info{}, fmt.Errorf("there is a task %s already: edit %s, or remove it first", name, file)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Info{}, err
	}
	if err := os.MkdirAll(r.o.Dir, 0o700); err != nil {
		return Info{}, err
	}
	if err := r.startFrom(t, now); err != nil {
		return Info{}, err
	}
	if err := replaceFile(file, []byte(body), 0o600); err != nil {
		return Info{}, err
	}
	return r.info(name, file, t, nil), nil
}

// startFrom has t's trigger count from now, and not from when the scheduler
// next looks: a time that came in between would be passed over. It goes before
// the file is written, since after it a run could already have been made. If
// the write then fails, the next poll puts the mark right.
func (r *Runner) startFrom(t *Task, now time.Time) error {
	if _, spec := t.trigger(); spec != "" {
		return r.o.Store.mark(t.Name, mark{spec: spec, on: t.On(), since: now})
	}
	return nil
}

// enabledLine is a line that may set enabled. It may also be a line of the
// prompt, so what comes of changing one is always checked.
var enabledLine = regexp.MustCompile(`(?m)^([ \t]*enabled[ \t]*=[ \t]*)(true|false)\b`)

// Enable turns a task's trigger on or off, leaving the rest of its file as
// it was written, comments too.
func (r *Runner) Enable(name string, on bool) (Info, error) {
	r.files.Lock()
	defer r.files.Unlock()
	file, err := r.existing(name)
	if err != nil {
		return Info{}, err
	}
	// Through a link, so that it stays one.
	if file, err = filepath.EvalSymlinks(file); err != nil {
		return Info{}, err
	}
	fi, err := os.Stat(file)
	if err != nil {
		return Info{}, err
	}
	body, err := os.ReadFile(file)
	if err != nil {
		return Info{}, err
	}
	t, err := Parse(name, body)
	if err != nil {
		return Info{}, fmt.Errorf("%s: %w", file, err)
	}
	if t.On() != on {
		edited, now, ok := setEnabled(t, string(body), on)
		if !ok {
			return Info{}, fmt.Errorf("couldn't change only that in %s; set enabled = %t there by hand", file, on)
		}
		if on {
			if err := r.startFrom(now, r.now()); err != nil {
				return Info{}, err
			}
		}
		if err := replaceFile(file, []byte(edited), fi.Mode().Perm()); err != nil {
			return Info{}, err
		}
		t = now
	}
	return r.info(name, file, t, nil), nil
}

// setEnabled is body with enabled set to on, and the task it then is. ok is
// false if no edit changes that and nothing else.
func setEnabled(t *Task, body string, on bool) (edited string, now *Task, ok bool) {
	want := *t
	want.Enabled = &on
	try := func(s string) bool {
		got, err := Parse(t.Name, []byte(s))
		if err != nil || !reflect.DeepEqual(*got, want) {
			return false
		}
		edited, now = s, got
		return true
	}
	for _, m := range enabledLine.FindAllStringSubmatchIndex(body, -1) {
		if try(fmt.Sprintf("%s%t%s", body[:m[4]], on, body[m[5]:])) {
			return edited, now, true
		}
	}
	// It isn't set: put it before the first setting, where no table has
	// begun, and after any comment the file opens with.
	at := 0
	for _, line := range strings.SplitAfter(body, "\n") {
		if s := strings.TrimSpace(line); s != "" && !strings.HasPrefix(s, "#") {
			break
		}
		at += len(line)
	}
	ok = try(fmt.Sprintf("%senabled = %t\n%s", body[:at], on, body[at:]))
	return edited, now, ok
}

// Remove deletes a task's file, whether or not it can be used. A run under
// way goes on, which running reports, and the record of its runs is kept as
// long as any other.
func (r *Runner) Remove(name string) (running bool, err error) {
	r.files.Lock()
	defer r.files.Unlock()
	file, err := r.existing(name)
	if err != nil {
		return false, err
	}
	if err := os.Remove(file); err != nil {
		return false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running[name], nil
}

// Runs are a task's runs, newest first, without their text or calls. One
// that's gone may still have some.
func (r *Runner) Runs(name string) ([]Run, error) {
	runs, err := r.o.Store.Runs(name)
	if err != nil {
		return nil, err
	}
	if len(runs) == 0 {
		_, err = r.existing(name)
	}
	for i := range runs {
		runs[i].Text = ""
	}
	return runs, err
}

// Past is one run of a task, whole.
func (r *Runner) Past(name string, id int64) (Run, error) {
	run, err := r.o.Store.Run(id)
	if errors.Is(err, ErrNoRun) || (err == nil && run.Task != name) {
		return Run{}, fmt.Errorf("%s has no run %d: only its last %d are kept, for %d days", name, id, keepRuns, int(keepFor.Hours()/24))
	}
	return run, err
}

// replaceFile writes a file whole or not at all, since the scheduler may
// read it at any moment. Its temporary name begins with a dot, which
// taskFiles passes over.
func replaceFile(file string, body []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(file), ".task-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(body)
	err = errors.Join(err, tmp.Chmod(mode), tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), file)
	}
	if err != nil {
		_ = os.Remove(tmp.Name()) // failing anyway
	}
	return err
}

const wantTime = "want a time like \"tomorrow 09:00\", \"fri 17:30\", \"2027-01-04 09:00\" or \"2027-01-04T09:00:00-05:00\""

// ParseWhen reads a time as a person would write it, on the clock of now's
// time zone. A time alone is today's, and a day of the week is the next
// time it comes round.
func ParseWhen(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	for _, layout := range []string{"2006-01-02 15:04", "2006-01-02T15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			return onClock(t, now.Location()), nil
		}
	}
	words := strings.Fields(strings.ToLower(s))
	if len(words) == 1 {
		words = []string{"today", words[0]}
	}
	if len(words) != 2 {
		return time.Time{}, fmt.Errorf("%q: %s", s, wantTime)
	}
	tod, err := time.Parse("15:04", words[1])
	if err != nil {
		return time.Time{}, fmt.Errorf("%q: %s", s, wantTime)
	}
	on := func(days int) time.Time {
		y, m, d := now.Date()
		return onClock(time.Date(y, m, d+days, tod.Hour(), tod.Minute(), 0, 0, time.UTC), now.Location())
	}
	switch words[0] {
	case "today":
		return on(0), nil
	case "tomorrow":
		return on(1), nil
	}
	for d := time.Sunday; d <= time.Saturday; d++ {
		if full := strings.ToLower(d.String()); words[0] != full && words[0] != full[:3] {
			continue
		}
		days := (int(d-now.Weekday()) + 7) % 7
		if t := on(days); t.After(now) {
			return t, nil
		}
		return on(days + 7), nil
	}
	return time.Time{}, fmt.Errorf("%q: %s", s, wantTime)
}
