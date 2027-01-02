package ai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func isPassing(err error) bool {
	var p interface{ Passing() bool }
	return errors.As(err, &p) && p.Passing()
}

func TestToolLLM_SaysWhatMayPass(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	if _, err := ownService(t, Options{OllamaURL: srv.URL, LLM: "m"}).ToolLLM(context.Background()); err == nil || isPassing(err) {
		t.Errorf("a 404: %v", err)
	}
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	if _, err := ownService(t, Options{OllamaURL: gone.URL, LLM: "m"}).ToolLLM(context.Background()); !isPassing(err) {
		t.Errorf("Ollama not running: %v", err)
	}
}

func TestSendLLM_ReplyCutOffMayPass(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte(`{"choices":`)) // and then the connection closes
	}))
	defer srv.Close()
	s := ownService(t, Options{LLM: "m", LLMProvider: ProviderOpenAI, Keys: &memKeys{vals: map[string]string{"openai-api-key": "k"}},
		Providers: map[string]ProviderConfig{ProviderOpenAI: {BaseURL: srv.URL}}})
	if _, err := s.SendLLM(context.Background(), "task:plan", s.Choice(LLM), map[string]any{}); !isPassing(err) {
		t.Errorf("got %v", err)
	}
}
