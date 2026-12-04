package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/bus"
)

func TestBusCLI_DLQListShowsWhyAnAppRefused(t *testing.T) {
	var out bytes.Buffer
	err := writeBusDLQ(&out, []bus.DLQEntry{
		{ID: "dlq-1", App: "span", OriginalSubject: "outpost.domestique.workout.moved", Deliveries: 1, FailedAt: time.Now(), Event: bus.Event{ID: "ev-1"}, Reason: "unknown workout"},
		{ID: "dlq-2", App: "span", OriginalSubject: "outpost.domestique.workout.moved", Deliveries: 5, FailedAt: time.Now(), Event: bus.Event{ID: "ev-2"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 || !strings.HasSuffix(strings.TrimSpace(lines[0]), "REASON") {
		t.Fatalf("want a REASON column and two rows:\n%s", out.String())
	}
	if !strings.HasSuffix(lines[1], "unknown workout") {
		t.Errorf("refused row should end with its reason: %q", lines[1])
	}
	if !strings.HasSuffix(strings.TrimSpace(lines[2]), "-") {
		t.Errorf("a row that ran out of tries has no reason, shown as -: %q", lines[2])
	}
}

func TestBusCLI_DLQReasonIsEscaped(t *testing.T) {
	var out bytes.Buffer
	if err := writeBusDLQ(&out, []bus.DLQEntry{{ID: "dlq-1", App: "span", Reason: "bad\x1b[2Jthing"}}); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(out.String(), 0x1b) {
		t.Fatalf("an app's reason reached the terminal raw: %q", out.String())
	}
}
