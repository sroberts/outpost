package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/bus"
)

// An event's subject and user are the publishing app's to write, escape
// sequences included; the dashboard must not pass them to the terminal.
func TestTUI_BusPanesDropAppsEscapes(t *testing.T) {
	m := New(newBusFakeClient(), nil)
	evil := "\x1b]52;c;cHduZWQ=\x07\x1b[2J"
	m.bs.events = []bus.EventRecord{{
		Subject:     "outpost.evil." + evil + ".x",
		PublishedAt: time.Now(),
		Event:       bus.Event{ID: "e", OutpostUser: "bob" + evil},
		Raw:         evil,
	}}
	m.bs.dlq = []bus.DLQEntry{{ID: "d" + evil, App: "evil" + evil, OriginalSubject: "outpost.evil." + evil + ".x"}}
	for name, lines := range map[string][]string{"events": m.busEventsPane(), "dlq": m.busDLQPane()} {
		for _, l := range lines {
			if strings.Contains(l, "\x1b]") || strings.Contains(l, "\x07") || strings.Contains(l, "\x1b[2J") {
				t.Fatalf("%s pane passed an app's escape through: %q", name, l)
			}
		}
	}
}
