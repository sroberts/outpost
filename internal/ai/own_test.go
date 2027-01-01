package ai

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func ownService(t *testing.T, o Options) *Service {
	t.Helper()
	o.Path, o.Listen = filepath.Join(t.TempDir(), "ai.db"), "127.0.0.1:1"
	if o.OllamaURL == "" {
		o.OllamaURL = newFakeOllama(t).srv.URL
	}
	s, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestToolLLM(t *testing.T) {
	f := newFakeOllama(t)
	f.models["plain:latest"] = []string{"completion"}
	for model, want := range map[string]string{
		"":             "no LLM is configured",
		"gone:latest":  "doesn't have",
		"plain:latest": "can't call tools",
		"qwen3:4b":     "",
	} {
		_, err := ownService(t, Options{OllamaURL: f.srv.URL, LLM: model}).ToolLLM(context.Background())
		if (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: got %v; want %q", model, err, want)
		}
	}
	// A hosted model's abilities aren't listed, so it's taken as it is.
	if _, err := ownService(t, Options{LLM: "gpt-6", LLMProvider: ProviderOpenAI}).ToolLLM(context.Background()); err != nil {
		t.Error(err)
	}
}

// Each provider is sent its own API, no app has to be given the LLM, and
// what is used is counted under the name given.
func TestSendLLM(t *testing.T) {
	keys := &memKeys{vals: map[string]string{"openai-api-key": "sk-openai", "anthropic-api-key": "sk-ant"}}
	for _, c := range []struct {
		provider, path string
		fake           *hosted
		in             int64
	}{
		{ProviderOpenAI, "/v1/chat/completions", fakeOpenAI(t), 5},
		{ProviderAnthropic, "/v1/messages", fakeAnthropic(t), 7},
	} {
		s := ownService(t, Options{LLM: "m", LLMProvider: c.provider, LLMApps: []string{}, Keys: keys,
			Providers: map[string]ProviderConfig{c.provider: {BaseURL: c.fake.srv.URL}}})
		if _, err := s.SendLLM(context.Background(), "task:plan", s.Choice(LLM), map[string]any{"messages": []any{}}); err != nil {
			t.Fatalf("%s: %v", c.provider, err)
		}
		if path, body, _ := c.fake.last(); path != c.path || body["model"] != "m" {
			t.Errorf("%s: sent %v to %s", c.provider, body, path)
		}
		if u := s.Usage(); len(u) != 1 || u[0].Service != "task:plan" || u[0].InputTokens != c.in {
			t.Errorf("%s: usage %+v", c.provider, u)
		}
	}
}

func TestSendLLM_SaysWhatMayPass(t *testing.T) {
	for status, want := range map[int]bool{429: true, 500: true, 529: true, 400: false, 401: false} {
		h := newHosted(t, func(_ *hosted, w http.ResponseWriter, _ *http.Request, _ map[string]any) {
			w.WriteHeader(status)
			writeJSON(w, `{"error":{"message":"no"}}`)
		})
		s := ownService(t, Options{LLM: "m", LLMProvider: ProviderOpenAI, Keys: &memKeys{vals: map[string]string{"openai-api-key": "k"}},
			Providers: map[string]ProviderConfig{ProviderOpenAI: {BaseURL: h.srv.URL}}})
		_, err := s.SendLLM(context.Background(), "task:plan", s.Choice(LLM), map[string]any{})
		var p interface{ Passing() bool }
		if got := errors.As(err, &p) && p.Passing(); err == nil || got != want {
			t.Errorf("%d: %v, passing %v", status, err, got)
		}
	}
}
