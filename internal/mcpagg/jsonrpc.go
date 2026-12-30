package mcpagg

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// JSON-RPC and MCP error codes.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603

	// The 2026-07-28 transport's own.
	CodeHeaderMismatch             = -32020
	CodeMissingClientCapability    = -32021
	CodeUnsupportedProtocolVersion = -32022
)

// Request is one JSON-RPC request or notification. Params stays raw, so a
// field this package doesn't know about reaches the service as it was sent.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// IsNotification reports whether the request expects no answer.
func (r Request) IsNotification() bool { return len(r.ID) == 0 }

// Error is a JSON-RPC error object.
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *Error) Error() string { return fmt.Sprintf("JSON-RPC error %d: %s", e.Code, e.Message) }

// NewError is an Error with no data.
func NewError(code int, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

// Response is one JSON-RPC response. Exactly one of Result and Error is set.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// Result is a successful response to id.
func Result(id, result json.RawMessage) Response {
	return Response{JSONRPC: "2.0", ID: id, Result: result}
}

// Failure is an error response to id; a nil id is written as null, as
// JSON-RPC asks when the request's own couldn't be read.
func Failure(id json.RawMessage, e *Error) Response {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return Response{JSONRPC: "2.0", ID: id, Error: e}
}

// ParseRequest reads one message a client sent. A batch is refused, as
// 2025-06-18 took batches out of the protocol and no later version put them
// back. The returned error is the one to answer with.
func ParseRequest(body []byte) (Request, *Error) {
	body = bytes.TrimSpace(body)
	if len(body) > 0 && body[0] == '[' {
		return Request{}, NewError(CodeInvalidRequest, "batches aren't supported")
	}
	var probe json.RawMessage
	if err := json.Unmarshal(body, &probe); err != nil {
		return Request{}, NewError(CodeParseError, "parse error")
	}
	var req Request
	if err := json.Unmarshal(body, &req); err != nil {
		return Request{}, NewError(CodeInvalidRequest, "invalid request")
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		return Request{}, NewError(CodeInvalidRequest, "invalid request")
	}
	if !req.IsNotification() && !ValidID(req.ID) {
		return Request{}, NewError(CodeInvalidRequest, "invalid request")
	}
	if len(req.Params) > 0 && !isObject(req.Params) {
		// MCP's params are always an object; positional params would have
		// nowhere to put _meta.
		return Request{}, NewError(CodeInvalidRequest, "params must be an object")
	}
	return req, nil
}

// ValidID is a string or a number, the ids this package will answer. Null is
// left out on purpose: a response with a null id means "I couldn't read yours".
func ValidID(id json.RawMessage) bool {
	id = bytes.TrimSpace(id)
	if len(id) == 0 {
		return false
	}
	var v any
	if json.Unmarshal(id, &v) != nil {
		return false
	}
	switch v.(type) {
	case string, float64:
		return true
	}
	return false
}

// SameID reports whether two raw ids are the same id. JSON lets one number be
// written more than one way, so they are compared as values, not bytes.
func SameID(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	switch x := x.(type) {
	case string:
		y, ok := y.(string)
		return ok && x == y
	case float64:
		y, ok := y.(float64)
		return ok && x == y
	}
	return false
}

// message is any JSON-RPC message, as read from a service's reply, where a
// response can arrive among notifications and requests of the service's own.
type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

func (m message) isResponse() bool { return m.Method == "" && (m.Result != nil || m.Error != nil) }
func (m message) isRequest() bool  { return m.Method != "" && len(m.ID) > 0 }

func isObject(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '{'
}

// objectFields decodes a JSON object into its fields, raw. An absent or
// null object is an empty one.
func objectFields(raw json.RawMessage) (map[string]json.RawMessage, error) {
	fields := map[string]json.RawMessage{}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return fields, nil
	}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		fields = map[string]json.RawMessage{}
	}
	return fields, nil
}

// mustMarshal encodes what this package builds itself: maps and slices of
// strings, numbers and raw JSON that was already valid, none of which fails.
func mustMarshal(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic("mcpagg: encoding a value built here: " + err.Error())
	}
	return b
}
