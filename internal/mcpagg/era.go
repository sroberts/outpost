package mcpagg

import (
	"encoding/json"
	"net/http"
	"slices"
)

// Era is which shape of MCP a peer speaks.
type Era int

const (
	// EraUnknown is a service not yet asked.
	EraUnknown Era = iota
	// Legacy is every version with the initialize handshake, up to and
	// including 2025-11-25.
	Legacy
	// Modern is 2026-07-28: no handshake, _meta on every request.
	Modern
)

func (e Era) String() string {
	switch e {
	case Legacy:
		return "legacy"
	case Modern:
		return "modern"
	}
	return "unknown"
}

// ModernVersion is the one modern version this package speaks.
const ModernVersion = "2026-07-28"

// LegacyVersions are the handshake versions this package speaks, newest
// first. Their tools/list and tools/call differ only by fields added over
// time, which pass through untouched.
var LegacyVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// LatestLegacy is offered to a legacy peer that asks for a version not in
// LegacyVersions, as the spec has a server answer with its own latest.
var LatestLegacy = LegacyVersions[0]

// NegotiateLegacy is the version to answer a client's initialize in.
func NegotiateLegacy(requested string) string {
	if slices.Contains(LegacyVersions, requested) {
		return requested
	}
	return LatestLegacy
}

// The _meta keys a modern request carries.
const (
	MetaProtocolVersion    = "io.modelcontextprotocol/protocolVersion"
	MetaClientCapabilities = "io.modelcontextprotocol/clientCapabilities"
	MetaClientInfo         = "io.modelcontextprotocol/clientInfo"
	MetaServerInfo         = "io.modelcontextprotocol/serverInfo"
)

// Headers of Streamable HTTP.
const (
	HeaderProtocolVersion = "MCP-Protocol-Version"
	HeaderSessionID       = "Mcp-Session-Id"
	HeaderMethod          = "Mcp-Method"
	HeaderName            = "Mcp-Name"
	HeaderParamPrefix     = "Mcp-Param-"
)

// namedMethods are those whose request must carry Mcp-Name, and the param
// it is taken from.
var namedMethods = map[string]string{
	"tools/call":     "name",
	"prompts/get":    "name",
	"resources/read": "uri",
}

// requestMeta is a request's params._meta, raw by key.
func requestMeta(params json.RawMessage) map[string]json.RawMessage {
	fields, err := objectFields(params)
	if err != nil {
		return nil
	}
	meta, err := objectFields(fields["_meta"])
	if err != nil {
		return nil
	}
	return meta
}

// ClientEra is the era a client's request is in. A modern request says its
// version in _meta, which no legacy request has reason to; anything else,
// initialize included, is legacy.
func ClientEra(req Request) Era {
	if _, ok := requestMeta(req.Params)[MetaProtocolVersion]; ok {
		return Modern
	}
	return Legacy
}

// CheckModern applies the 2026-07-28 rules to a modern client's request and
// its headers: the _meta every request must carry, a version this package
// speaks, and headers that agree with the body. The error is the one to
// answer with; each is sent with HTTP 400.
func CheckModern(h http.Header, req Request) *Error {
	meta := requestMeta(req.Params)
	var version string
	if json.Unmarshal(meta[MetaProtocolVersion], &version) != nil || version == "" {
		return NewError(CodeInvalidParams, "_meta needs %s", MetaProtocolVersion)
	}
	if !isObject(meta[MetaClientCapabilities]) {
		return NewError(CodeInvalidParams, "_meta needs %s", MetaClientCapabilities)
	}
	if version != ModernVersion {
		e := NewError(CodeUnsupportedProtocolVersion, "unsupported protocol version %q", version)
		e.Data = mustMarshal(map[string]any{"supported": []string{ModernVersion}, "requested": version})
		return e
	}
	if h.Get(HeaderProtocolVersion) != version {
		return NewError(CodeHeaderMismatch, "%s doesn't match _meta", HeaderProtocolVersion)
	}
	if h.Get(HeaderMethod) != req.Method {
		return NewError(CodeHeaderMismatch, "%s doesn't match the method", HeaderMethod)
	}
	if param, ok := namedMethods[req.Method]; ok {
		want, err := stringParam(req.Params, param)
		if err != nil {
			return NewError(CodeInvalidParams, "params.%s must be a string", param)
		}
		vals := h.Values(HeaderName)
		if len(vals) != 1 {
			return NewError(CodeHeaderMismatch, "%s is needed once for %s", HeaderName, req.Method)
		}
		got, err := DecodeHeaderValue(vals[0])
		if err != nil || got != want {
			return NewError(CodeHeaderMismatch, "%s doesn't match params.%s", HeaderName, param)
		}
	}
	return nil
}

// stringParam is one string field of a request's params.
func stringParam(params json.RawMessage, name string) (string, error) {
	fields, err := objectFields(params)
	if err != nil {
		return "", err
	}
	var s string
	if err := json.Unmarshal(fields[name], &s); err != nil {
		return "", err
	}
	return s, nil
}

// withMeta is params with the given _meta keys set, every other field, and
// every other _meta key, kept as it was.
func withMeta(params json.RawMessage, set map[string]any) (json.RawMessage, error) {
	fields, err := objectFields(params)
	if err != nil {
		return nil, err
	}
	meta, err := objectFields(fields["_meta"])
	if err != nil {
		return nil, err
	}
	for k, v := range set {
		meta[k] = mustMarshal(v)
	}
	fields["_meta"] = mustMarshal(meta)
	return mustMarshal(fields), nil
}
