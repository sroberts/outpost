package main

import (
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/bus"
)

// An event that isn't JSON comes back raw, escapes and all; printed as it
// is it could set the reader's clipboard or clear their screen.
func TestBusCLI_PayloadEscapesAreEscaped(t *testing.T) {
	evil := "\x1b]52;c;cHduZWQ=\x07\x1b[2J"
	for _, r := range []bus.EventRecord{
		{Raw: evil},
		{Raw: evil + strings.Repeat("x", 200)},
	} {
		if got := compactPayload(r); strings.ContainsAny(got, "\x1b\x07") {
			t.Fatalf("compactPayload passed an escape through: %q", got)
		}
	}
	if got := esc("bob" + evil); strings.ContainsAny(got, "\x1b\x07") {
		t.Fatalf("esc passed an escape through: %q", got)
	}
}
