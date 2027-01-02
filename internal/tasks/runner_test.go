package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeLLM answers each request with the next of replies, in either format,
// and keeps what it was sent.
type fakeLLM struct {
	anthropic bool
	replies   []any // a said, or an error
	noModel   error

	mu   sync.Mutex
	sent []map[string]any
}

// said is one reply of the model's.
type said struct {
	text  string
	calls []toolCall
	stop  string // instead of the usual one
	in    int64
}

type busy struct{}

func (busy) Error() string { return "busy" }
func (busy) Passing() bool { return true }

func (f *fakeLLM) Model(context.Context) (Model, error) {
	return Model{Provider: "fake", Name: "m1", Anthropic: f.anthropic}, f.noModel
}

func (f *fakeLLM) Send(ctx context.Context, as string, m Model, body map[string]any) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// Through JSON, as it would go.
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	var sent map[string]any
	if err := json.Unmarshal(b, &sent); err != nil {
		return nil, err
	}
	f.sent = append(f.sent, sent)
	if as != "task:t" {
		return nil, fmt.Errorf("counted under %q", as)
	}
	if len(f.replies) == 0 {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	next := f.replies[0]
	if len(f.replies) > 1 || !isLoop(next) {
		f.replies = f.replies[1:]
	}
	if err, ok := next.(error); ok {
		return nil, err
	}
	return f.encode(next.(said)), nil
}

// isLoop marks a reply to be given for ever.
func isLoop(v any) bool { s, ok := v.(said); return ok && s.text == "loop" }

func (f *fakeLLM) encode(s said) []byte {
	in := max(s.in, 10)
	stop := s.stop
	var v any
	if f.anthropic {
		blocks := []any{map[string]any{"type": "thinking", "thinking": "hm", "signature": "sig"}}
		if s.text != "" {
			blocks = append(blocks, map[string]any{"type": "text", "text": s.text})
		}
		for _, c := range s.calls {
			blocks = append(blocks, map[string]any{"type": "tool_use", "id": c.id, "name": c.name, "input": c.args})
		}
		if stop == "" {
			stop = "end_turn"
			if len(s.calls) > 0 {
				stop = "tool_use"
			}
		}
		v = map[string]any{"content": blocks, "stop_reason": stop,
			"usage": map[string]any{"input_tokens": in - 4, "cache_read_input_tokens": 3, "cache_creation_input_tokens": 1, "output_tokens": 5}}
	} else {
		msg := map[string]any{"role": "assistant", "content": nil, "annotations": []any{}}
		if s.text != "" {
			msg["content"] = s.text
		}
		var calls []any
		for _, c := range s.calls {
			calls = append(calls, map[string]any{"id": c.id, "type": "function", "function": map[string]any{"name": c.name, "arguments": string(c.args)}})
		}
		if calls != nil {
			msg["tool_calls"] = calls
		}
		if stop == "" {
			stop = "stop"
			if calls != nil {
				stop = "tool_calls"
			}
		}
		v = map[string]any{"choices": []any{map[string]any{"message": msg, "finish_reason": stop}},
			"usage": map[string]any{"prompt_tokens": in, "completion_tokens": 5}}
	}
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// fakeTools is span's tools and dossier's.
type fakeTools struct {
	tools   []string // definitions, over the usual ones
	missing []string
	result  string
	fail    error // from Call
	onCall  func()

	mu     sync.Mutex
	called []string
	closed bool
}

func (f *fakeTools) List(context.Context) ([]json.RawMessage, []string, error) {
	defs := f.tools
	if defs == nil {
		defs = []string{
			`{"name":"span__get_day","description":"a day","inputSchema":{"type":"object","properties":{"date":{"type":"string"}}},"annotations":{"readOnlyHint":true}}`,
			`{"name":"span__create_event","description":"adds one"}`,
			`{"name":"dossier__read","annotations":{"readOnlyHint":true}}`,
		}
	}
	var out []json.RawMessage
	for _, d := range defs {
		out = append(out, json.RawMessage(d))
	}
	return out, f.missing, nil
}

func (f *fakeTools) Call(_ context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	f.mu.Lock()
	f.called = append(f.called, name+string(args))
	f.mu.Unlock()
	if f.onCall != nil {
		f.onCall()
	}
	if f.fail != nil {
		return nil, f.fail
	}
	if f.result != "" {
		return json.RawMessage(f.result), nil
	}
	return json.RawMessage(`{"content":[{"type":"text","text":"10:00 Dentist"}]}`), nil
}

func (f *fakeTools) Close() { f.closed = true }

const spanTask = `
owner  = "scott"
prompt = "What's on today?"
apps   = ["span", "dossier"]
`

func newRunner(t *testing.T, body string, llm *fakeLLM, tools *fakeTools) *Runner {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "t.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	r := NewRunner(Options{Dir: dir, Store: store, LLM: llm, Daemon: context.Background(),
		Open:    func(*Task, string) (Tools, error) { return tools, nil },
		Problem: func(err error) { t.Error(err) }})
	r.pause = func(context.Context, time.Duration) {}
	return r
}

func mustRun(t *testing.T, r *Runner, want Outcome) Run {
	t.Helper()
	run, err := r.Run(context.Background(), "t", "asked", nil)
	if err != nil {
		t.Fatal(err)
	}
	if run.Outcome != want {
		t.Fatalf("outcome %s (%s); want %s", run.Outcome, run.Detail, want)
	}
	return run
}

func use(name, args string) toolCall {
	return toolCall{id: "id-" + name, name: name, args: json.RawMessage(args)}
}

func TestRun_BothFormats(t *testing.T) {
	for _, anthropic := range []bool{false, true} {
		llm := &fakeLLM{anthropic: anthropic, replies: []any{
			said{calls: []toolCall{use("span__get_day", `{"date":"2027-01-04"}`), use("dossier__read", `{}`)}},
			said{text: "A dentist at ten."},
		}}
		tools := &fakeTools{}
		r := newRunner(t, spanTask, llm, tools)
		var heard []string
		run, err := r.Run(context.Background(), "t", "asked", func(c Call) { heard = append(heard, c.Tool) })
		if err != nil || run.Outcome != Completed {
			t.Fatalf("anthropic %v: %+v, %v", anthropic, run, err)
		}
		if run.Text != "A dentist at ten." || run.Turns != 2 || run.TokensIn != 20 || run.TokensOut != 10 || run.Model != "m1" {
			t.Errorf("anthropic %v: %+v", anthropic, run)
		}
		if want := []string{`span__get_day{"date":"2027-01-04"}`, `dossier__read{}`}; !slices.Equal(tools.called, want) {
			t.Errorf("called %q", tools.called)
		}
		if !slices.Equal(heard, []string{"span__get_day", "dossier__read"}) || !tools.closed {
			t.Errorf("heard %q, closed %v", heard, tools.closed)
		}

		// read_only is the default, so the write isn't offered.
		first, second := asJSON(t, llm.sent[0]), asJSON(t, llm.sent[1])
		if !strings.Contains(first, "span__get_day") || strings.Contains(first, "create_event") {
			t.Errorf("offered: %s", first)
		}
		// The results go back with the calls they answer.
		if strings.Count(second, "10:00 Dentist") != 2 || !strings.Contains(second, "id-dossier__read") {
			t.Errorf("second request: %s", second)
		}
		if anthropic {
			if !strings.Contains(second, `"signature":"sig"`) {
				t.Error("the thinking block didn't go back whole")
			}
			if n := strings.Count(second, "cache_control"); n != 2 {
				t.Errorf("%d cache marks; want 2", n)
			}
			if msgs := llm.sent[1]["messages"].([]any); len(msgs) != 3 {
				t.Errorf("%d messages; the results have to be one", len(msgs))
			}
		} else if strings.Contains(second, "annotations") {
			t.Error("a field the provider only sends went back")
		}

		kept, err := r.o.Store.Run(run.ID)
		if err != nil || len(kept.Calls) != 2 || kept.Text != run.Text || kept.Outcome != Completed || kept.Calls[0].Bytes != len("10:00 Dentist") {
			t.Errorf("kept %+v, %v", kept, err)
		}
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Each of these is a mistake of the model's, told to it and not to the app.
func TestRun_BadCallsGoBackToTheModel(t *testing.T) {
	for _, c := range []struct{ name, args, want string }{
		{"span__create_event", `{}`, "There is no tool"}, // a write, under read_only
		{"sous__search", `{}`, "There is no tool"},
		{"span__get_day", `{"date":`, "JSON object"},
		{"span__get_day", `[]`, "JSON object"},
		{"span__get_day", `null`, "JSON object"},
	} {
		llm := &fakeLLM{replies: []any{said{calls: []toolCall{use(c.name, c.args)}}, said{text: "sorry"}}}
		tools := &fakeTools{}
		run := mustRun(t, newRunner(t, spanTask, llm, tools), Completed)
		if len(tools.called) != 0 {
			t.Errorf("%s %s reached the app", c.name, c.args)
		}
		if !run.Calls[0].Failed || !strings.Contains(asJSON(t, llm.sent[1]), c.want) {
			t.Errorf("%s %s: %+v", c.name, c.args, run.Calls)
		}
	}
	// No arguments at all is how some models say none.
	llm := &fakeLLM{replies: []any{said{calls: []toolCall{use("span__get_day", ``)}}, said{text: "ok"}}}
	tools := &fakeTools{}
	mustRun(t, newRunner(t, spanTask, llm, tools), Completed)
	if !slices.Equal(tools.called, []string{"span__get_day{}"}) {
		t.Errorf("called %q", tools.called)
	}
}

func TestRun_Results(t *testing.T) {
	for _, c := range []struct{ result, want string }{
		{`{"content":[{"type":"text","text":"no such day"}],"isError":true}`, "Error: no such day"},
		{`{"content":[],"structuredContent":{"n":1}}`, `{\"n\":1}`},
		{`{"content":[{"type":"image","data":"xx"}]}`, "[image, which a task can't see]"},
		{`{"content":[]}`, "(nothing)"},
		{`{"content":[{"type":"text","text":"` + strings.Repeat("é", maxResult) + `"}]}`, "[Cut here: this is the first 65536 of 131072 bytes"},
	} {
		llm := &fakeLLM{replies: []any{said{calls: []toolCall{use("span__get_day", `{}`)}}, said{text: "ok"}}}
		mustRun(t, newRunner(t, spanTask, llm, &fakeTools{result: c.result}), Completed)
		msgs := llm.sent[1]["messages"].([]any)
		if got := asJSON(t, msgs[len(msgs)-1]); !strings.Contains(got, c.want) || len(got) > maxResult+500 {
			t.Errorf("sent back %.200s; want %s", got, c.want)
		}
	}
}

func TestRun_Budgets(t *testing.T) {
	again := said{text: "loop", calls: []toolCall{use("span__get_day", `{}`)}}
	for _, c := range []struct {
		budget, want string
		calls        int
	}{
		{"turns = 3", "3 turns", 3},
		{"tool_calls = 2", "2 tool calls", 2},
		{"tokens = 40", "45 tokens", 2},
	} {
		run := mustRun(t, newRunner(t, spanTask+"[budget]\n"+c.budget, &fakeLLM{replies: []any{again}}, &fakeTools{}), BudgetExceeded)
		if len(run.Calls) != c.calls || !strings.Contains(run.Detail, c.want) {
			t.Errorf("%s: %d calls, %q", c.budget, len(run.Calls), run.Detail)
		}
	}
	// One that ends as it passes the limit has still ended.
	mustRun(t, newRunner(t, spanTask+"[budget]\ntokens = 1", &fakeLLM{replies: []any{said{text: "done"}}}, &fakeTools{}), Completed)
	run := mustRun(t, newRunner(t, spanTask+"[budget]\ntimeout = \"1s\"", &fakeLLM{}, &fakeTools{}), BudgetExceeded)
	if !strings.Contains(run.Detail, "1s") {
		t.Errorf("timeout: %q", run.Detail)
	}
}

func TestRun_Stopped(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := newRunner(t, spanTask, &fakeLLM{replies: []any{said{calls: []toolCall{use("span__get_day", `{}`)}}}}, &fakeTools{onCall: cancel})
	run, err := r.Run(ctx, "t", "asked", nil)
	if err != nil || run.Outcome != Cancelled || len(run.Calls) != 1 {
		t.Errorf("stopped: %+v, %v", run, err)
	}

	daemon, stop := context.WithCancel(context.Background())
	r = newRunner(t, spanTask, &fakeLLM{replies: []any{said{calls: []toolCall{use("span__get_day", `{}`)}}}}, &fakeTools{onCall: stop})
	r.o.Daemon = daemon
	if run := mustRun(t, r, Interrupted); run.Detail == "" {
		t.Error("no reason given")
	}
}

func TestRun_Retries(t *testing.T) {
	run := mustRun(t, newRunner(t, spanTask, &fakeLLM{replies: []any{busy{}, busy{}, said{text: "ok"}}}, &fakeTools{}), Completed)
	if run.Turns != 1 {
		t.Errorf("%d turns; a failed try isn't one", run.Turns)
	}
	mustRun(t, newRunner(t, spanTask, &fakeLLM{replies: []any{busy{}, busy{}, busy{}, said{text: "ok"}}}, &fakeTools{}), Failed)
	// One that won't pass is final, and so is any once a tool has been called.
	mustRun(t, newRunner(t, spanTask, &fakeLLM{replies: []any{errors.New("bad key"), said{text: "ok"}}}, &fakeTools{}), Failed)
	mustRun(t, newRunner(t, spanTask, &fakeLLM{replies: []any{said{calls: []toolCall{use("span__get_day", `{}`)}}, busy{}, said{text: "ok"}}}, &fakeTools{}), Failed)
}

func TestRun_Failures(t *testing.T) {
	ok := []any{said{text: "ok"}}
	for name, c := range map[string]struct {
		task  string
		llm   *fakeLLM
		tools *fakeTools
		want  string
	}{
		"no model":        {spanTask, &fakeLLM{noModel: errors.New("no LLM")}, &fakeTools{}, "no LLM"},
		"owner gone":      {spanTask, &fakeLLM{replies: []any{said{calls: []toolCall{use("span__get_day", `{}`)}}}}, &fakeTools{fail: errors.New("is disabled")}, "is disabled"},
		"cut short":       {spanTask, &fakeLLM{replies: []any{said{text: "I", stop: "length"}}}, &fakeTools{}, "ran out of room"},
		"cut mid-call":    {spanTask, &fakeLLM{anthropic: true, replies: []any{said{calls: []toolCall{use("span__get_day", `{}`)}, stop: "max_tokens"}}}, &fakeTools{}, "ran out of room"},
		"refused":         {spanTask, &fakeLLM{anthropic: true, replies: []any{said{text: "no", stop: "refusal"}}}, &fakeTools{}, "refusal"},
		"nothing to use":  {spanTask, &fakeLLM{replies: ok}, &fakeTools{tools: []string{`{"name":"span__create_event"}`, `{"name":"dossier__append"}`}}, "read_only is on"},
		"nothing answers": {spanTask, &fakeLLM{replies: ok}, &fakeTools{tools: []string{}, missing: []string{"span"}}, "span isn't answering; dossier has none"},
	} {
		run := mustRun(t, newRunner(t, c.task, c.llm, c.tools), Failed)
		if !strings.Contains(run.Detail, c.want) {
			t.Errorf("%s: %q; want %q", name, run.Detail, c.want)
		}
		if name == "cut mid-call" && len(c.tools.called) != 0 {
			t.Error("a call that may be cut short was made")
		}
	}
}

func TestRun_NoSuchTask(t *testing.T) {
	r := newRunner(t, spanTask, &fakeLLM{}, &fakeTools{})
	for _, name := range []string{"none", "../t", "", "T"} {
		if _, err := r.Run(context.Background(), name, "asked", nil); err == nil {
			t.Errorf("%q ran", name)
		}
	}
	if runs, err := r.o.Store.Runs("none"); err != nil || len(runs) != 0 {
		t.Errorf("recorded %v, %v", runs, err)
	}
}

func TestRun_OneAtATime(t *testing.T) {
	started, finish := make(chan struct{}), make(chan struct{})
	tools := &fakeTools{onCall: func() { close(started); <-finish }}
	r := newRunner(t, spanTask, &fakeLLM{replies: []any{said{calls: []toolCall{use("span__get_day", `{}`)}}, said{text: "ok"}, said{text: "ok"}}}, tools)
	done := make(chan struct{})
	go func() { defer close(done); _, _ = r.Run(context.Background(), "t", "asked", nil) }()
	<-started
	if _, err := r.Run(context.Background(), "t", "asked", nil); !errors.Is(err, ErrRunning) {
		t.Errorf("a second run: %v", err)
	}
	close(finish)
	<-done
	mustRun(t, r, Completed)
}

// A name OpenAI wouldn't take is changed for the model and back for the app.
func TestRun_LongNames(t *testing.T) {
	long := "span__" + strings.Repeat("x", 90)
	defs := []string{
		`{"name":"span__day.get","annotations":{"readOnlyHint":true}}`,
		`{"name":"` + long + `a","annotations":{"readOnlyHint":true}}`,
		`{"name":"` + long + `b","annotations":{"readOnlyHint":true}}`,
	}
	llm := &fakeLLM{replies: []any{said{calls: []toolCall{use(wireName("span__day.get"), `{}`), use(wireName(long+"b"), `{}`)}}, said{text: "ok"}}}
	tools := &fakeTools{tools: defs}
	mustRun(t, newRunner(t, spanTask, llm, tools), Completed)
	if !slices.Equal(tools.called, []string{"span__day.get{}", long + "b{}"}) {
		t.Errorf("called %q", tools.called)
	}
	for _, d := range llm.sent[0]["tools"].([]any) {
		if n := d.(map[string]any)["function"].(map[string]any)["name"].(string); !plainName.MatchString(n) {
			t.Errorf("offered as %q", n)
		}
	}
}

func TestWithoutThinking(t *testing.T) {
	for in, want := range map[string]string{
		"hello":                          "hello",
		"<think>\nhm\n</think>\n\nhello": "hello",
		"hm\n</think>\nhello":            "hello",
		"<think>never done":              "",
		"use <think> and </think> tags":  "use <think> and </think> tags",
	} {
		if got := withoutThinking(in); got != want {
			t.Errorf("%q: got %q", in, got)
		}
	}
}

func TestStore_KeepsTheNewest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	add := func(task string, started time.Time, end bool) int64 {
		r := Run{Task: task, Owner: "scott", Trigger: "asked", Started: started, Outcome: Running}
		if err := s.begin(&r); err != nil {
			t.Fatal(err)
		}
		r.Calls = []Call{{Tool: "a__b", Args: "{}"}}
		if err := s.addCall(&r); err != nil {
			t.Fatal(err)
		}
		if end {
			r.Outcome, r.Ended = Completed, started
			if err := s.finish(&r); err != nil {
				t.Fatal(err)
			}
		}
		return r.ID
	}
	now := time.Now()
	old := add("other", now.Add(-keepFor-time.Hour), true)
	going := add("t", now, false)
	for range keepRuns + 5 {
		add("t", now, true)
	}
	runs, err := s.Runs("t")
	if err != nil || len(runs) != keepRuns+1 {
		t.Errorf("%d runs, %v; want %d and the one going", len(runs), err, keepRuns)
	}
	if _, err := s.Run(old); !errors.Is(err, ErrNoRun) {
		t.Errorf("one from too long ago: %v", err)
	}
	var orphans int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM calls WHERE run_id NOT IN (SELECT id FROM runs)`).Scan(&orphans); err != nil || orphans != 0 {
		t.Errorf("%d calls outlived their runs, %v", orphans, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// The next daemon finds the one that was going, and says what became of it.
	if s, err = OpenStore(path); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if r, err := s.Run(going); err != nil || r.Outcome != Interrupted || r.Ended.IsZero() || len(r.Calls) != 1 {
		t.Errorf("cut off: %+v, %v", r, err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v", fi.Mode(), err)
	}
}
