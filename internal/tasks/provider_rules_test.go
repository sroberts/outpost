package tasks

import (
	"encoding/json"
	"strings"
	"testing"
)

// OpenAI refuses an object schema with no properties, which MCP allows.
func TestInputSchema_AlwaysHasProperties(t *testing.T) {
	for in, want := range map[string]string{
		``:                                    `{"type":"object","properties":{}}`,
		`null`:                                `{"type":"object","properties":{}}`,
		`{"type":"object"}`:                   `{"properties":{},"type":"object"}`,
		`{"type":"object","properties":null}`: `{"properties":{},"type":"object"}`,
		`{"type":"object","properties":{"q":{"type":"string"}}}`: `{"type":"object","properties":{"q":{"type":"string"}}}`,
	} {
		if got := string(inputSchema(json.RawMessage(in))); got != want {
			t.Errorf("%s: got %s", in, got)
		}
	}
}

func TestResultText_Blank(t *testing.T) {
	for in, want := range map[string]string{
		`{"content":[{"type":"text","text":""}],"isError":true}`:                 "(nothing)",
		`{"content":[{"type":"text","text":""}],"structuredContent":{"n":1}}`:    `{"n":1}`,
		`{"content":[{"type":"text","text":" "},{"type":"text","text":"two "}]}`: "two ",
	} {
		if got, _ := resultText(json.RawMessage(in)); got != want {
			t.Errorf("%s: got %q", in, got)
		}
	}
}

// Anthropic can send a blank text block, and refuses it back.
func TestAnthropic_BlankTextIsntSentBack(t *testing.T) {
	c := newChat(true, "s", "p", nil)
	rep, err := c.read([]byte(`{"stop_reason":"tool_use","content":[{"type":"thinking","thinking":"","signature":"sig"},{"type":"text","text":""},{"type":"tool_use","id":"1","name":"a__b","input":{}}]}`))
	if err != nil || len(rep.calls) != 1 {
		t.Fatalf("%+v, %v", rep, err)
	}
	c.answer([]result{{id: "1", text: "ok"}})
	sent := asJSON(t, c.body()["messages"])
	if strings.Contains(sent, `"text":""`) || !strings.Contains(sent, `"signature":"sig"`) || !strings.Contains(sent, `"tool_use"`) {
		t.Errorf("sent back %s", sent)
	}
}
