package mcpagg

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// Header values in 2026-07-28 are plain visible ASCII, or else wrapped as
// =?base64?…?=. The markers are lowercase in the spec.
const (
	b64Open  = "=?base64?"
	b64Close = "?="
)

// maxSafeInt is the largest integer a parameter header may carry, the most a
// JSON number holds exactly.
const maxSafeInt = 1<<53 - 1

// EncodeHeaderValue renders s as an Mcp-Name or Mcp-Param-* value: as it is
// when that is safe in a header, and wrapped in base64 when it has anything
// else, leading or trailing white space, or already looks wrapped.
func EncodeHeaderValue(s string) string {
	if plainHeaderValue(s) {
		return s
	}
	return b64Open + base64.StdEncoding.EncodeToString([]byte(s)) + b64Close
}

func plainHeaderValue(s string) bool {
	if s == "" {
		return true
	}
	if s != strings.TrimSpace(s) || looksWrapped(s) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 0x21 || c > 0x7e) && c != ' ' && c != '\t' {
			return false
		}
	}
	return true
}

func looksWrapped(s string) bool {
	return strings.HasPrefix(s, b64Open) && strings.HasSuffix(s, b64Close) && len(s) >= len(b64Open)+len(b64Close)
}

// DecodeHeaderValue undoes EncodeHeaderValue.
func DecodeHeaderValue(v string) (string, error) {
	if !looksWrapped(v) {
		return v, nil
	}
	inner := v[len(b64Open) : len(v)-len(b64Close)]
	b, err := base64.StdEncoding.DecodeString(inner)
	if err != nil {
		// The spec's examples are padded, but a peer that drops the padding
		// means the same value.
		if b, err = base64.RawStdEncoding.DecodeString(inner); err != nil {
			return "", fmt.Errorf("header value isn't valid base64: %w", err)
		}
	}
	return string(b), nil
}

// ErrBadParamHeader is a tool whose input schema asks for a header MCP
// doesn't allow, or arguments that can't be rendered into one.
var ErrBadParamHeader = errors.New("bad parameter header")

// ParamHeaders are the Mcp-Param-* headers a modern service expects with a
// call to the tool whose input schema is given, rendered from the call's
// arguments. A property asks for one with "x-mcp-header": "<name>", and is
// found through "properties" alone, as the spec allows nowhere else. A
// missing or null argument sends no header.
//
// The gateway computes these itself, from the service's own definition,
// rather than passing on a client's: the client's were rendered against the
// merged definition and say nothing the service can rely on.
func ParamHeaders(inputSchema, arguments json.RawMessage) (http.Header, error) {
	h := http.Header{}
	seen := map[string]bool{}
	if err := paramHeaders(h, seen, inputSchema, arguments); err != nil {
		return nil, err
	}
	return h, nil
}

func paramHeaders(h http.Header, seen map[string]bool, schema, args json.RawMessage) error {
	s, err := objectFields(schema)
	if err != nil {
		return fmt.Errorf("%w: input schema isn't an object", ErrBadParamHeader)
	}
	props, err := objectFields(s["properties"])
	if err != nil {
		return fmt.Errorf("%w: properties isn't an object", ErrBadParamHeader)
	}
	a, err := objectFields(args)
	if err != nil {
		// Arguments that aren't an object are the service's to refuse; there
		// is nothing here to take headers from.
		a = map[string]json.RawMessage{}
	}
	for key, prop := range props {
		p, err := objectFields(prop)
		if err != nil {
			continue
		}
		if raw, ok := p["x-mcp-header"]; ok {
			var name string
			if json.Unmarshal(raw, &name) != nil || !headerToken(name) {
				return fmt.Errorf("%w: property %q has an x-mcp-header that isn't a header name", ErrBadParamHeader, key)
			}
			if seen[strings.ToLower(name)] {
				return fmt.Errorf("%w: x-mcp-header %q is used twice", ErrBadParamHeader, name)
			}
			seen[strings.ToLower(name)] = true
			v, present, err := renderParam(a[key])
			if err != nil {
				return fmt.Errorf("%w: argument %q: %v", ErrBadParamHeader, key, err)
			}
			if present {
				h.Set(HeaderParamPrefix+name, EncodeHeaderValue(v))
			}
		}
		if _, nested := p["properties"]; nested {
			if err := paramHeaders(h, seen, prop, a[key]); err != nil {
				return err
			}
		}
	}
	return nil
}

// renderParam is an argument as a header carries it: a string as it is, an
// integer in decimal, a boolean as true or false. Other types aren't allowed
// a header.
func renderParam(raw json.RawMessage) (string, bool, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return "", false, nil
	}
	switch raw[0] {
	case '"':
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", false, err
		}
		return s, true, nil
	case 't', 'f':
		var b bool
		if err := json.Unmarshal(raw, &b); err != nil {
			return "", false, err
		}
		return strconv.FormatBool(b), true, nil
	}
	n, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil {
		return "", false, errors.New("only strings, integers and booleans can be sent as a header")
	}
	if n > maxSafeInt || n < -maxSafeInt {
		return "", false, errors.New("integer is too large to send as a header")
	}
	return strconv.FormatInt(n, 10), true, nil
}

// headerToken is a header name RFC 9110 allows.
func headerToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0:
		default:
			return false
		}
	}
	return true
}
