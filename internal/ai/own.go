package ai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
)

// capTools is Ollama's capability for a model that can call tools.
const capTools = "tools"

// passing is a failure that may not be there next time: the provider
// couldn't be reached, was busy, or broke.
type passing struct{ error }

func (p passing) Unwrap() error { return p.error }

// Passing says another try might work. Callers look for the method.
func (passing) Passing() bool { return true }

// mayPass is whether a provider's error status is one that may pass.
func mayPass(status int) bool {
	return status >= http.StatusInternalServerError || status == http.StatusTooManyRequests
}

// ToolLLM is the LLM in force, for Outpost's own use of it with tools. It
// fails if there is none, or if Ollama says it isn't there or can't call
// tools; the hosted providers' lists don't say, so theirs is found out by
// asking.
func (s *Service) ToolLLM(ctx context.Context) (Choice, error) {
	c := s.Choice(LLM)
	if c.Model == "" {
		return c, errors.New("no LLM is configured in Outpost; an admin chooses one on the portal's AI models page")
	}
	if c.Provider != ProviderOllama {
		return c, nil
	}
	models, err := s.ollama.models(ctx)
	if err != nil {
		return c, err
	}
	m, ok := find(models, c.Model, c.Provider)
	if !ok {
		return c, fmt.Errorf("the LLM is %s, which Ollama doesn't have; pull it, or choose another on the portal's AI models page", c.Model)
	}
	if !slices.Contains(m.Capabilities, capTools) {
		return c, fmt.Errorf("the LLM is %s, which can't call tools; choose one that can on the portal's AI models page", c.Model)
	}
	return c, nil
}

// SendLLM sends one of Outpost's own requests to c, in the provider's own
// chat API (Anthropic Messages for Anthropic, OpenAI Chat Completions for
// the rest), and returns the reply. It is counted under as, which mustn't be
// an app's name. Which apps may use the LLM doesn't come into it.
func (s *Service) SendLLM(ctx context.Context, as string, c Choice, body map[string]any) ([]byte, error) {
	proto := protoOpenAI
	if c.Provider == ProviderAnthropic {
		proto = protoAnthropic
	}
	start := s.now()
	b, err := s.call(ctx, c, proto, body)
	if err != nil {
		s.count(as, LLM, 0, 0, err.Error())
		return nil, err
	}
	in, out := tokens(b)
	s.count(as, LLM, in, out, "")
	s.lg("service", as, "kind", LLM, "provider", c.Provider, "model", c.Model, "took", s.since(start), "tokens_in", in, "tokens_out", out).
		Debugf("ai: %s %s %s %s in %s (%d in, %d out)", as, LLM, c.Provider, c.Model, s.since(start), in, out)
	return b, nil
}
