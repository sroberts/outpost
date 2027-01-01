// Package mcpagg is the part of the MCP gateway (#254) that knows MCP: merged
// tool names, JSON-RPC messages kept as raw JSON, the two eras of the
// protocol and the headers each requires, replies that are JSON or an event
// stream, and a client that reaches services in whichever era they speak.
//
// It serves nothing over HTTP and knows nothing about tokens or users. The
// gateway hands it a Caller that carries each request to a service as the
// right person, so every identity rule stays in the gateway's proxy. See
// docs/design/mcp-gateway.md.
package mcpagg

import (
	"fmt"
	"strings"

	"github.com/sroberts/outpost/internal/config"
)

// Sep joins a service's name to one of its tools. A service name is a DNS
// label, which never contains '_', so the first Sep in a merged name is
// always the join, whatever the tool's own name holds.
const Sep = "__"

// MaxNameLen is the longest tool name the spec asks clients to accept.
const MaxNameLen = 128

// Join is the merged name of a service's tool.
func Join(service, tool string) string { return service + Sep + tool }

// Split undoes Join. It reports false for a name that no service's tool could
// have, so the caller can answer it as an unknown tool without looking further.
func Split(name string) (service, tool string, ok bool) {
	service, tool, ok = strings.Cut(name, Sep)
	if !ok || tool == "" || !config.ValidLabel(service) {
		return "", "", false
	}
	return service, tool, true
}

// Mergeable says why a service's tool can't be offered under a merged name,
// or returns nil. Such a tool is left out of the merged list rather than
// renamed: a shortened or cleaned-up name is one the service doesn't know.
func Mergeable(service, tool string) error {
	if tool == "" {
		return fmt.Errorf("a tool of %s has no name", service)
	}
	for _, c := range tool {
		if !toolNameRune(c) {
			return fmt.Errorf("tool %q of %s has a character MCP clients may refuse (%q)", tool, service, c)
		}
	}
	if n := len(Join(service, tool)); n > MaxNameLen {
		return fmt.Errorf("tool %q of %s would be %d characters with its app's name, over MCP's %d", tool, service, n, MaxNameLen)
	}
	return nil
}

// toolNameRune is one of the characters the spec recommends tool names keep to.
func toolNameRune(c rune) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-'
}
