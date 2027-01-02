package tasks

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// chat is one conversation in one provider's format. Each is written out
// here, not translated from the other: see docs/design/tasks.md.
type chat interface {
	// body is the next request, without the model, which internal/ai adds.
	body() map[string]any
	// read takes in the model's reply.
	read(raw []byte) (reply, error)
	// answer adds the results of the reply's calls, in their order.
	answer(results []result)
}

type reply struct {
	text    string
	calls   []toolCall
	in, out int64
	// cut says why the reply isn't whole, and "" if it is. Its calls can't
	// be trusted then: their arguments may be cut short.
	cut string
}

type toolCall struct {
	id, name string
	args     json.RawMessage
}

type result struct {
	id, text string
	failed   bool
}

// toolDef is a tool as the model is told of it. Its name is one every
// provider takes; see wireName.
type toolDef struct {
	name, description string
	schema            json.RawMessage
}

func newChat(anthropic bool, system, prompt string, tools []toolDef) chat {
	if anthropic {
		c := &anthropicChat{system: system}
		for _, t := range tools {
			c.tools = append(c.tools, map[string]any{"name": t.name, "description": t.description, "input_schema": t.schema})
		}
		c.messages = []map[string]any{{"role": "user", "content": []any{map[string]any{"type": "text", "text": prompt}}}}
		return c
	}
	c := &openAIChat{}
	for _, t := range tools {
		c.tools = append(c.tools, map[string]any{"type": "function", "function": map[string]any{
			"name": t.name, "description": t.description, "parameters": t.schema}})
	}
	c.messages = []any{
		map[string]any{"role": "system", "content": system},
		map[string]any{"role": "user", "content": prompt},
	}
	return c
}

// openAIChat is OpenAI Chat Completions, which Ollama and OpenRouter take.
type openAIChat struct {
	tools    []map[string]any
	messages []any
}

func (c *openAIChat) body() map[string]any {
	return map[string]any{"messages": c.messages, "tools": c.tools}
}

// openAIKeep are the fields of a reply that go back with the next request.
// The rest are the provider's to send and not all of them take them back;
// the reasoning ones some models need, to go on from where they were.
var openAIKeep = []string{"role", "content", "tool_calls", "reasoning", "reasoning_details"}

func (c *openAIChat) read(raw []byte) (reply, error) {
	var r struct {
		Choices []struct {
			FinishReason string                     `json:"finish_reason"`
			Message      map[string]json.RawMessage `json:"message"`
		} `json:"choices"`
		Usage struct {
			In  int64 `json:"prompt_tokens"`
			Out int64 `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return reply{}, fmt.Errorf("the LLM's reply isn't what Outpost expects: %w", err)
	}
	if len(r.Choices) == 0 {
		return reply{}, errors.New("the LLM's reply had nothing in it")
	}
	msg := r.Choices[0].Message
	out := reply{in: r.Usage.In, out: r.Usage.Out}
	_ = json.Unmarshal(msg["content"], &out.text) // null beside tool calls
	var calls []struct {
		ID       string `json:"id"`
		Function struct {
			Name string `json:"name"`
			Args string `json:"arguments"`
		} `json:"function"`
	}
	if m := msg["tool_calls"]; m != nil {
		if err := json.Unmarshal(m, &calls); err != nil {
			return reply{}, fmt.Errorf("the LLM's tool calls aren't what Outpost expects: %w", err)
		}
	}
	for _, t := range calls {
		out.calls = append(out.calls, toolCall{id: t.ID, name: t.Function.Name, args: json.RawMessage(t.Function.Args)})
	}
	switch why := r.Choices[0].FinishReason; why {
	case "", "stop", "tool_calls":
	case "length":
		out.cut = "the LLM ran out of room"
	default:
		out.cut = fmt.Sprintf("the LLM stopped early (%s)", why)
	}
	kept := map[string]json.RawMessage{}
	for _, k := range openAIKeep {
		if v, ok := msg[k]; ok {
			kept[k] = v
		}
	}
	c.messages = append(c.messages, kept)
	return out, nil
}

func (c *openAIChat) answer(results []result) {
	for _, r := range results {
		text := r.text
		if r.failed {
			text = "Error: " + text // this API has no field for it
		}
		c.messages = append(c.messages, map[string]any{"role": "tool", "tool_call_id": r.id, "content": text})
	}
}

// anthropicMaxTokens bounds one reply, which the Messages API requires.
const anthropicMaxTokens = 8192

// anthropicChat is Anthropic Messages.
type anthropicChat struct {
	system   string
	tools    []map[string]any
	messages []map[string]any
}

// body marks two places to cache up to: the tools and system text, which
// never change in a run, and the newest message, so the next turn pays in
// full only for what it adds.
func (c *anthropicChat) body() map[string]any {
	cache := map[string]string{"type": "ephemeral"}
	msgs := append([]map[string]any(nil), c.messages...)
	last := msgs[len(msgs)-1]
	if blocks, ok := last["content"].([]any); ok && len(blocks) > 0 {
		marked := append([]any(nil), blocks...)
		block := map[string]any{"cache_control": cache}
		for k, v := range marked[len(marked)-1].(map[string]any) {
			block[k] = v
		}
		marked[len(marked)-1] = block
		msgs[len(msgs)-1] = map[string]any{"role": last["role"], "content": marked}
	}
	return map[string]any{
		"max_tokens": anthropicMaxTokens,
		"system":     []any{map[string]any{"type": "text", "text": c.system, "cache_control": cache}},
		"tools":      c.tools,
		"messages":   msgs,
	}
}

func (c *anthropicChat) read(raw []byte) (reply, error) {
	var r struct {
		StopReason string          `json:"stop_reason"`
		Content    json.RawMessage `json:"content"`
		Usage      struct {
			In          int64 `json:"input_tokens"`
			CacheRead   int64 `json:"cache_read_input_tokens"`
			CacheCreate int64 `json:"cache_creation_input_tokens"`
			Out         int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return reply{}, fmt.Errorf("the LLM's reply isn't what Outpost expects: %w", err)
	}
	var whole []json.RawMessage
	var blocks []struct {
		Type  string          `json:"type"`
		Text  string          `json:"text"`
		ID    string          `json:"id"`
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
	}
	if err := errors.Join(json.Unmarshal(r.Content, &blocks), json.Unmarshal(r.Content, &whole)); err != nil {
		return reply{}, fmt.Errorf("the LLM's reply isn't what Outpost expects: %w", err)
	}
	out := reply{in: r.Usage.In + r.Usage.CacheRead + r.Usage.CacheCreate, out: r.Usage.Out}
	var text []string
	kept := []json.RawMessage{}
	for i, b := range blocks {
		// The API can send a blank text block, but refuses one sent back.
		if b.Type == "text" && strings.TrimSpace(b.Text) == "" {
			continue
		}
		kept = append(kept, whole[i])
		switch b.Type {
		case "text":
			text = append(text, b.Text)
		case "tool_use":
			out.calls = append(out.calls, toolCall{id: b.ID, name: b.Name, args: b.Input})
		}
	}
	out.text = strings.Join(text, "")
	switch r.StopReason {
	case "", "end_turn", "stop_sequence", "tool_use":
	case "max_tokens", "model_context_window_exceeded":
		out.cut = "the LLM ran out of room"
	default:
		out.cut = fmt.Sprintf("the LLM stopped early (%s)", r.StopReason)
	}
	// Each block whole and unchanged: thinking blocks are signed, and have to go back
	// as they came.
	c.messages = append(c.messages, map[string]any{"role": "assistant", "content": kept})
	return out, nil
}

func (c *anthropicChat) answer(results []result) {
	var blocks []any
	for _, r := range results {
		b := map[string]any{"type": "tool_result", "tool_use_id": r.id, "content": r.text}
		if r.failed {
			b["is_error"] = true
		}
		blocks = append(blocks, b)
	}
	c.messages = append(c.messages, map[string]any{"role": "user", "content": blocks})
}
