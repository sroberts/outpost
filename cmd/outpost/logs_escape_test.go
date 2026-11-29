package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/applog"
)

// What `outpost logs` prints is largely chosen by others, down to request
// paths from the internet in the access log, so none of it may reach the
// terminal as an escape sequence. --raw is the one way to ask for the bytes.
func TestLogPrinter_EscapesControlCharacters(t *testing.T) {
	recs := []applog.Record{
		applog.ParseAccess(`{"time":"2026-11-28T10:00:00Z","method":"GET","host":"tasking.tail.ts.net","path":"/x\u001b]52;c;ZXZpbA==\u0007","status":404,"user":"\u001b[2Jroot"}`),
		{Time: time.Now(), Source: applog.SourceApp, Service: "yarr", Message: "fake\x1b[1A\x1b[2Kline\x9b",
			Fields: map[string]string{"k\x1b": "v\x07"}},
	}
	var out bytes.Buffer
	p := logPrinter{out: &out, all: true, style: newLogStyles(&out)}
	for _, r := range recs {
		p.print(r)
	}
	got := out.String()
	if strings.ContainsAny(got, "\x1b\x07") || strings.Contains(got, "\x9b") {
		t.Fatalf("printed a control character: %q", got)
	}
	for _, want := range []string{`/x\x1b]52;c;ZXZpbA==\x07`, `user=\x1b[2Jroot`, `fake\x1b[1A\x1b[2Kline\x9b`, `k\x1b=v\x07`} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q: %q", want, got)
		}
	}
}
