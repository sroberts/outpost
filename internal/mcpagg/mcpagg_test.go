package mcpagg

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestSplit(t *testing.T) {
	cases := []struct {
		in, service, tool string
		ok                bool
	}{
		{"sous__search_recipes", "sous", "search_recipes", true},
		{"sous__a__b", "sous", "a__b", true},
		{"my-app__x", "my-app", "x", true},
		{"sous___x", "sous", "_x", true},
		{"sous__", "", "", false},
		{"__x", "", "", false},
		{"Sous__x", "", "", false},
		{"so_us__x", "", "", false},
		{"sous_x", "", "", false},
		{"-sous__x", "", "", false},
	}
	for _, c := range cases {
		s, tl, ok := Split(c.in)
		if s != c.service || tl != c.tool || ok != c.ok {
			t.Errorf("Split(%q) = %q, %q, %v", c.in, s, tl, ok)
		}
		if ok && Join(s, tl) != c.in {
			t.Errorf("Join(Split(%q)) = %q", c.in, Join(s, tl))
		}
	}
}

func TestMergeable(t *testing.T) {
	if err := Mergeable("sous", "search.recipes-v2_x"); err != nil {
		t.Errorf("a good name: %v", err)
	}
	for _, tool := range []string{"", "has space", "slash/y", "é"} {
		if Mergeable("sous", tool) == nil {
			t.Errorf("%q was accepted", tool)
		}
	}
	long := strings.Repeat("a", 63)
	if Mergeable(long, strings.Repeat("b", 128-63-2)) != nil {
		t.Error("exactly 128 was refused")
	}
	if Mergeable(long, strings.Repeat("b", 128-63-1)) == nil {
		t.Error("129 was accepted")
	}
}

func TestParseRequest(t *testing.T) {
	bad := map[string]int{
		`[{"jsonrpc":"2.0","id":1,"method":"x"}]`: CodeInvalidRequest,
		`{`:                                     CodeParseError,
		`{"jsonrpc":"1.0","id":1,"method":"x"}`: CodeInvalidRequest,
		`{"jsonrpc":"2.0","id":1}`:              CodeInvalidRequest,
		`{"jsonrpc":"2.0","id":null,"method":"x"}`:           CodeInvalidRequest,
		`{"jsonrpc":"2.0","id":{},"method":"x"}`:             CodeInvalidRequest,
		`{"jsonrpc":"2.0","id":1,"method":"x","params":[1]}`: CodeInvalidRequest,
	}
	for in, code := range bad {
		if _, e := ParseRequest([]byte(in)); e == nil || e.Code != code {
			t.Errorf("ParseRequest(%s) = %v; want code %d", in, e, code)
		}
	}
	r, e := ParseRequest([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	if e != nil || !r.IsNotification() {
		t.Errorf("notification: %v %v", r, e)
	}
	r, e = ParseRequest([]byte(`{"jsonrpc":"2.0","id":"a","method":"tools/list","params":{"x":{"unknown":true}}}`))
	if e != nil || string(r.Params) != `{"x":{"unknown":true}}` {
		t.Errorf("params not kept raw: %s %v", r.Params, e)
	}
}

func TestSameID(t *testing.T) {
	if !SameID(json.RawMessage("1"), json.RawMessage("1.0")) || !SameID(json.RawMessage(`"a"`), json.RawMessage(` "a" `)) {
		t.Error("equal ids differ")
	}
	if SameID(json.RawMessage("1"), json.RawMessage(`"1"`)) || SameID(json.RawMessage("null"), json.RawMessage("null")) {
		t.Error("different ids match")
	}
}

func modernRequest(t *testing.T, method, params string) (Request, http.Header) {
	t.Helper()
	r, e := ParseRequest([]byte(`{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":` + params + `}`))
	if e != nil {
		t.Fatal(e)
	}
	h := http.Header{}
	h.Set(HeaderProtocolVersion, ModernVersion)
	h.Set(HeaderMethod, method)
	return r, h
}

const goodMeta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`

func TestCheckModern(t *testing.T) {
	r, h := modernRequest(t, "tools/call", `{"name":"sous__x",`+goodMeta+`}`)
	if ClientEra(r) != Modern {
		t.Fatal("not read as modern")
	}
	h.Set(HeaderName, "sous__x")
	if e := CheckModern(h, r); e != nil {
		t.Fatalf("a good request: %v", e)
	}

	check := func(name string, code int, mutate func(http.Header) (Request, http.Header)) {
		t.Helper()
		r, h := mutate(h.Clone())
		if e := CheckModern(h, r); e == nil || e.Code != code {
			t.Errorf("%s: %v; want %d", name, e, code)
		}
	}
	check("name mismatch", CodeHeaderMismatch, func(h http.Header) (Request, http.Header) { h.Set(HeaderName, "sous__y"); return r, h })
	check("name missing", CodeHeaderMismatch, func(h http.Header) (Request, http.Header) { h.Del(HeaderName); return r, h })
	check("name twice", CodeHeaderMismatch, func(h http.Header) (Request, http.Header) { h.Add(HeaderName, "sous__x"); return r, h })
	check("method mismatch", CodeHeaderMismatch, func(h http.Header) (Request, http.Header) { h.Set(HeaderMethod, "tools/list"); return r, h })
	check("version header", CodeHeaderMismatch, func(h http.Header) (Request, http.Header) { h.Set(HeaderProtocolVersion, "2025-06-18"); return r, h })
	check("no capabilities", CodeInvalidParams, func(h http.Header) (Request, http.Header) {
		r, _ := modernRequest(t, "tools/call", `{"name":"sous__x","_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}`)
		return r, h
	})
	r2, h2 := modernRequest(t, "tools/list", `{"_meta":{"io.modelcontextprotocol/protocolVersion":"2027-01-01","io.modelcontextprotocol/clientCapabilities":{}}}`)
	e := CheckModern(h2, r2)
	if e == nil || e.Code != CodeUnsupportedProtocolVersion || !strings.Contains(string(e.Data), `"supported":["2026-07-28"]`) || !strings.Contains(string(e.Data), `"requested":"2027-01-01"`) {
		t.Errorf("unsupported version: %v %s", e, e.Data)
	}

	// An encoded name matches once decoded.
	r3, h3 := modernRequest(t, "tools/call", `{"name":" spaced",`+goodMeta+`}`)
	h3.Set(HeaderName, EncodeHeaderValue(" spaced"))
	if e := CheckModern(h3, r3); e != nil {
		t.Errorf("encoded name: %v", e)
	}

	legacy, _ := ParseRequest([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`))
	if ClientEra(legacy) != Legacy {
		t.Error("initialize read as modern")
	}
}

func TestHeaderValues(t *testing.T) {
	for _, s := range []string{"plain", "with space", "", " lead", "trail ", "é", "line\nbreak", "=?base64?abc?="} {
		enc := EncodeHeaderValue(s)
		for i := 0; i < len(enc); i++ {
			if enc[i] < 0x20 || enc[i] > 0x7e {
				t.Errorf("%q encoded with byte %#x", s, enc[i])
			}
		}
		if dec, err := DecodeHeaderValue(enc); err != nil || dec != s {
			t.Errorf("%q → %q → %q, %v", s, enc, dec, err)
		}
	}
	if EncodeHeaderValue("plain") != "plain" || !strings.HasPrefix(EncodeHeaderValue("é"), "=?base64?") {
		t.Error("encoded when it needn't be, or not when it must")
	}
	if dec, err := DecodeHeaderValue("=?base64?w6k?="); err != nil || dec != "é" {
		t.Errorf("unpadded: %q %v", dec, err)
	}
	if _, err := DecodeHeaderValue("=?base64?!!!?="); err == nil {
		t.Error("bad base64 decoded")
	}
}

func TestParamHeaders(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{
		"region":{"type":"string","x-mcp-header":"Region"},
		"count":{"type":"integer","x-mcp-header":"Count"},
		"dry":{"type":"boolean","x-mcp-header":"Dry"},
		"absent":{"type":"string","x-mcp-header":"Absent"},
		"nested":{"type":"object","properties":{"zone":{"type":"string","x-mcp-header":"Zone"}}},
		"plain":{"type":"string"}}}`)
	h, err := ParamHeaders(schema, json.RawMessage(`{"region":"ünï","count":42,"dry":false,"absent":null,"nested":{"zone":"z1"},"plain":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"Mcp-Param-Region": EncodeHeaderValue("ünï"), "Mcp-Param-Count": "42", "Mcp-Param-Dry": "false", "Mcp-Param-Zone": "z1"}
	if len(h) != len(want) {
		t.Errorf("headers = %v", h)
	}
	for k, v := range want {
		if h.Get(k) != v {
			t.Errorf("%s = %q; want %q", k, h.Get(k), v)
		}
	}

	for name, c := range map[string][2]string{
		"a float":      {`{"properties":{"n":{"x-mcp-header":"N"}}}`, `{"n":1.5}`},
		"too large":    {`{"properties":{"n":{"x-mcp-header":"N"}}}`, `{"n":9007199254740992}`},
		"an object":    {`{"properties":{"n":{"x-mcp-header":"N"}}}`, `{"n":{}}`},
		"bad name":     {`{"properties":{"n":{"x-mcp-header":"a b"}}}`, `{}`},
		"used twice":   {`{"properties":{"a":{"x-mcp-header":"N"},"b":{"x-mcp-header":"n"}}}`, `{}`},
		"empty header": {`{"properties":{"n":{"x-mcp-header":""}}}`, `{}`},
	} {
		if _, err := ParamHeaders(json.RawMessage(c[0]), json.RawMessage(c[1])); !errors.Is(err, ErrBadParamHeader) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if h, err := ParamHeaders(json.RawMessage(`{"type":"object"}`), nil); err != nil || len(h) != 0 {
		t.Errorf("no properties: %v %v", h, err)
	}
}

func TestReadReply(t *testing.T) {
	id := json.RawMessage("7")
	stream := ": comment\n\n" +
		"event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\n" +
		"data: {\"jsonrpc\":\"2.0\",\"id\":\"s1\",\"method\":\"roots/list\"}\n\n" +
		"data: {\"jsonrpc\":\"2.0\",\"id\":6,\"result\":{\"other\":true}}\n\n" +
		"data: {\"jsonrpc\":\"2.0\",\n" +
		"data: \"id\":7,\"result\":{\"ok\":true}}\n\n"
	var asked []string
	resp, err := readReply("text/event-stream; charset=utf-8", strings.NewReader(stream), 1<<20, id, func(m message) { asked = append(asked, m.Method) })
	if err != nil || string(resp.Result) != `{"ok":true}` {
		t.Fatalf("stream: %s %v", resp.Result, err)
	}
	if len(asked) != 1 || asked[0] != "roots/list" {
		t.Errorf("requests seen: %v", asked)
	}

	// The last event, with no blank line after it.
	if resp, err := readReply("text/event-stream", strings.NewReader("data: {\"jsonrpc\":\"2.0\",\"id\":7,\"result\":{}}"), 1<<20, id, nil); err != nil || resp.Result == nil {
		t.Errorf("unterminated: %v", err)
	}
	if _, err := readReply("text/event-stream", strings.NewReader("data: {\"jsonrpc\":\"2.0\",\"id\":8,\"result\":{}}\n\n"), 1<<20, id, nil); !errors.Is(err, ErrNoAnswer) {
		t.Errorf("no answer: %v", err)
	}
	if _, err := readReply("text/event-stream", strings.NewReader(strings.Repeat("data: x\n", 100)), 64, id, nil); !errors.Is(err, ErrTooLarge) {
		t.Errorf("stream over limit: %v", err)
	}

	if resp, err := readReply("application/json", strings.NewReader(`{"jsonrpc":"2.0","id":7,"error":{"code":-32601,"message":"no"}}`), 1<<20, id, nil); err != nil || resp.Error == nil || resp.Error.Code != -32601 {
		t.Errorf("json error: %v %v", resp, err)
	}
	if resp, err := readReply("application/json", strings.NewReader(`{"jsonrpc":"2.0","id":null,"error":{"code":-32000,"message":"no session"}}`), 1<<20, id, nil); err != nil || resp.Error == nil {
		t.Errorf("null id: %v %v", resp, err)
	}
	if _, err := readReply("application/json", strings.NewReader(`{"jsonrpc":"2.0","id":7,"result":{"big":"`+strings.Repeat("x", 100)+`"}}`), 64, id, nil); !errors.Is(err, ErrTooLarge) {
		t.Errorf("json over limit: %v", err)
	}
	if _, err := readReply("text/html", strings.NewReader("<html>"), 1<<20, id, nil); err == nil {
		t.Error("html read as an answer")
	}
}
