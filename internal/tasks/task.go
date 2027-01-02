// Package tasks is prompts that Outpost's LLM runs against apps' tools, once
// or on a schedule. A task is a file, ~/.outpost/tasks/<name>.toml, and the
// file is the source of truth for it. See docs/design/tasks.md.
package tasks

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/config"
)

// Dir is where task files are, under the Outpost home.
const Dir = "tasks"

// maxPrompt bounds a prompt, which is sent again on every turn.
const maxPrompt = 64 << 10

// ownTools is the prefix of Outpost's own tools at /mcp. No app has the
// name, and tasks aren't given those tools.
const ownTools = "outpost"

// Task is one task file.
type Task struct {
	// Name is the file's, without .toml.
	Name string `toml:"-"`
	// Owner is the user it runs as. It reaches what they can, and no more.
	Owner string `toml:"owner"`
	// Prompt is what the model is asked.
	Prompt string `toml:"prompt"`
	// Apps are the apps whose tools it gets. Never empty: in an access
	// token's scope that means every app the user can reach, which a task
	// mustn't get by leaving a line out.
	Apps []string `toml:"apps"`
	// Schedule is when it runs, in cron's five fields, and At the one time
	// it does. With neither it runs only when asked.
	Schedule string `toml:"schedule"`
	At       When   `toml:"at"`
	// Enabled is whether its trigger fires. Unset is true.
	Enabled *bool `toml:"enabled"`
	// ReadOnly offers only the tools their app marks readOnlyHint. Unset is
	// true, since nobody is watching a task run.
	ReadOnly *bool `toml:"read_only"`
	// Tools are globs (path.Match) for the tools offered, by their merged
	// names, such as span__get_day. Empty is every tool of Apps.
	Tools []string `toml:"tools"`
	// HideTools are globs for tools left out, applied after Tools.
	HideTools []string `toml:"hide_tools"`
	Budget    Budget   `toml:"budget"`
	Notify    Notify   `toml:"notify"`

	schedule Schedule // Schedule, once Validate has read it
}

// Notify is who hears that a run ended.
type Notify struct {
	Mail bool `toml:"mail"`
	Push bool `toml:"push"`
	Bus  bool `toml:"bus"`
}

// When is a time in a task file: RFC 3339 with an offset, in quotes or as a
// TOML date and time. One with no offset is refused, not guessed at.
type When struct{ time.Time }

const wantWhen = "want a date, time and offset, like \"2027-01-04T09:00:00-05:00\""

// UnmarshalTOML reads either form.
func (w *When) UnmarshalTOML(v any) error {
	switch v := v.(type) {
	case string:
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return fmt.Errorf("at = %q: %s", v, wantWhen)
		}
		w.Time = t
	case time.Time:
		// The TOML package marks a time written without an offset by
		// naming its zone, and there's no other sign of it.
		if strings.HasSuffix(v.Location().String(), "-local") {
			return fmt.Errorf("at has no offset: %s", wantWhen)
		}
		w.Time = v
	default:
		return fmt.Errorf("at isn't a time: %s", wantWhen)
	}
	return nil
}

// Budget is what one run may use. What is unset has a default; see Limits.
type Budget struct {
	Turns     *int   `toml:"turns"`
	ToolCalls *int   `toml:"tool_calls"`
	Tokens    *int   `toml:"tokens"`
	Timeout   string `toml:"timeout"`
}

// Limits is a Budget with the defaults filled in.
type Limits struct {
	Turns, ToolCalls, Tokens int
	Timeout                  time.Duration
}

// The defaults, and the most a file can ask for. Tokens have no most: what
// they cost is the operator's to judge.
var (
	defaultLimits = Limits{Turns: 20, ToolCalls: 40, Tokens: 200_000, Timeout: 5 * time.Minute}
	maxLimits     = Limits{Turns: 100, ToolCalls: 500, Timeout: time.Hour}
)

// Limits is what the budget comes to. It is only right for a task that
// Validate has passed.
func (b Budget) Limits() Limits {
	l := defaultLimits
	if b.Turns != nil {
		l.Turns = *b.Turns
	}
	if b.ToolCalls != nil {
		l.ToolCalls = *b.ToolCalls
	}
	if b.Tokens != nil {
		l.Tokens = *b.Tokens
	}
	if d, err := time.ParseDuration(b.Timeout); err == nil {
		l.Timeout = d
	}
	return l
}

func (b Budget) validate() []error {
	var errs []error
	for _, n := range []struct {
		key  string
		v    *int
		most int
	}{
		{"turns", b.Turns, maxLimits.Turns}, {"tool_calls", b.ToolCalls, maxLimits.ToolCalls}, {"tokens", b.Tokens, 0},
	} {
		switch {
		case n.v == nil:
		case *n.v < 1:
			errs = append(errs, fmt.Errorf("budget.%s = %d: it has to be at least 1", n.key, *n.v))
		case n.most > 0 && *n.v > n.most:
			errs = append(errs, fmt.Errorf("budget.%s = %d: the most is %d", n.key, *n.v, n.most))
		}
	}
	if b.Timeout != "" {
		d, err := time.ParseDuration(b.Timeout)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("budget.timeout = %q: want a duration, like \"5m\"", b.Timeout))
		case d < time.Second || d > maxLimits.Timeout:
			errs = append(errs, fmt.Errorf("budget.timeout = %q: it has to be from 1s to 1h", b.Timeout))
		}
	}
	return errs
}

// On is whether the task's trigger fires.
func (t *Task) On() bool { return t.Enabled == nil || *t.Enabled }

// ReadsOnly is whether the task gets only tools marked readOnlyHint.
func (t *Task) ReadsOnly() bool { return t.ReadOnly == nil || *t.ReadOnly }

// Offers is whether the task gets a tool, by its merged name, which its app
// does or doesn't mark readOnlyHint. It is asked when the tools are listed
// and again at every call, since a model can name a tool it wasn't given.
func (t *Task) Offers(merged string, readOnly bool) bool {
	app, _, ok := strings.Cut(merged, "__")
	if !ok || !slices.Contains(t.Apps, app) {
		return false
	}
	if len(t.Tools) > 0 && !matchAny(t.Tools, merged) {
		return false
	}
	return !matchAny(t.HideTools, merged) && (readOnly || !t.ReadsOnly())
}

func matchAny(globs []string, name string) bool {
	for _, g := range globs {
		if ok, err := path.Match(g, name); err == nil && ok {
			return true
		}
	}
	return false
}

// Next is when the task's trigger next fires after after, on the clock of
// after's time zone, and false if it won't: it's disabled, has no trigger,
// or its one time has passed.
func (t *Task) Next(after time.Time) (time.Time, bool) {
	switch {
	case !t.On():
		return time.Time{}, false
	case !t.At.IsZero():
		return t.At.In(after.Location()), t.At.After(after)
	case t.Schedule != "":
		next := t.schedule.Next(after)
		return next, !next.IsZero()
	}
	return time.Time{}, false
}

// Load reads and checks one task file. Every problem with it is in the
// error, not only the first.
func Load(file string) (*Task, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	t, err := Parse(strings.TrimSuffix(filepath.Base(file), ".toml"), b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return t, nil
}

// Parse is Load for a file's contents, before they are a file.
func Parse(name string, body []byte) (*Task, error) {
	t := &Task{Name: name}
	md, err := toml.Decode(string(body), t)
	if err != nil {
		return nil, err
	}
	var errs []error
	// Refused, where a manifest's are only warned about: a misspelt
	// read_only or hide_tools would leave a task with more than it was
	// meant to have.
	for _, k := range md.Undecoded() {
		errs = append(errs, fmt.Errorf("unknown setting %q", k.String()))
	}
	if md.IsDefined("apps") && len(t.Apps) == 0 {
		errs = append(errs, errors.New("apps is empty: name the apps it can use; there is no way to say all of them"))
	}
	if md.IsDefined("tools") && len(t.Tools) == 0 {
		errs = append(errs, errors.New("tools is empty, which reads as none but would mean every tool; name some, or leave it out"))
	}
	if md.IsDefined("schedule") && strings.TrimSpace(t.Schedule) == "" {
		errs = append(errs, errors.New("schedule is empty; leave it out for a task that runs only when asked"))
	}
	if err := t.validate(!md.IsDefined("apps")); err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return t, nil
}

// Validate checks a task, and reads its schedule for Next. Parse has done it
// already; it's for one built or changed in code.
func (t *Task) Validate() error { return t.validate(true) }

func (t *Task) validate(needApps bool) error {
	var errs []error
	if !config.ValidLabel(t.Name) {
		errs = append(errs, fmt.Errorf("name %q: a task's file is named with a-z, 0-9 and '-', up to 63 characters", t.Name))
	}
	if t.Owner == "" {
		errs = append(errs, errors.New("owner is required: the user it runs as"))
	} else if err := auth.ValidUsername(t.Owner); err != nil {
		errs = append(errs, fmt.Errorf("owner: %w", err))
	}
	switch {
	case strings.TrimSpace(t.Prompt) == "":
		errs = append(errs, errors.New("prompt is required"))
	case len(t.Prompt) > maxPrompt:
		errs = append(errs, fmt.Errorf("prompt is %d bytes; the most is %d", len(t.Prompt), maxPrompt))
	case !utf8.ValidString(t.Prompt):
		errs = append(errs, errors.New("prompt is not valid UTF-8"))
	}
	if len(t.Apps) == 0 && needApps {
		errs = append(errs, errors.New("apps is required: the apps whose tools it can use, by name"))
	}
	for _, a := range t.Apps {
		switch {
		case a == ownTools:
			errs = append(errs, errors.New("apps: Outpost's own tools aren't given to tasks"))
		case !config.ValidLabel(a):
			errs = append(errs, fmt.Errorf("apps: %q isn't an app's name; each has to be named, with no patterns", a))
		}
	}
	errs = append(errs, t.validateGlobs("tools", t.Tools)...)
	errs = append(errs, t.validateGlobs("hide_tools", t.HideTools)...)
	if t.Schedule != "" {
		s, err := ParseSchedule(t.Schedule)
		if err != nil {
			errs = append(errs, err)
		}
		t.schedule = s
		if !t.At.IsZero() {
			errs = append(errs, errors.New("schedule and at are both set; a task runs on a schedule or once"))
		}
	}
	errs = append(errs, t.Budget.validate()...)
	return errors.Join(errs...)
}

// validateGlobs refuses a pattern that doesn't parse, and one that can't
// match a tool of any of the task's apps. The likely one is hide_tools =
// ["delete_*"], which is right in a manifest and would hide nothing here,
// where names begin with the app's.
func (t *Task) validateGlobs(key string, globs []string) []error {
	var errs []error
	for _, g := range globs {
		if _, err := path.Match(g, ""); err != nil {
			errs = append(errs, fmt.Errorf("%s pattern %q isn't a valid glob: %v", key, g, err))
			continue
		}
		start, wild := g, false
		if i := strings.IndexAny(g, `*?[\`); i >= 0 {
			start, wild = g[:i], true
		}
		if len(t.Apps) > 0 && !slices.ContainsFunc(t.Apps, func(app string) bool {
			prefix := app + "__"
			return strings.HasPrefix(start, prefix) || (wild && strings.HasPrefix(prefix, start))
		}) {
			errs = append(errs, fmt.Errorf("%s pattern %q matches no tool of %s: tools are named <app>__<tool>, like \"%s__*\"",
				key, g, strings.Join(t.Apps, ", "), t.Apps[0]))
		}
	}
	return errs
}

// LoadDir reads every task in dir, by name. A file that can't be used is
// left out with its error, and the rest are still read: one task's mistake
// mustn't stop the others. No directory is no tasks.
func LoadDir(dir string) ([]*Task, []error) {
	files, err := taskFiles(dir)
	if err != nil {
		return nil, []error{err}
	}
	var tasks []*Task
	var errs []error
	for _, file := range files {
		t, err := Load(file)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		tasks = append(tasks, t)
	}
	return tasks, errs
}

// taskFiles are the paths of dir's task files, by name.
func taskFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var files []string
	for _, e := range entries {
		// An editor's temporary files begin with a dot.
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".toml") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		files = append(files, filepath.Join(dir, e.Name()))
	}
	return files, nil
}
