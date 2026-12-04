package tui

import (
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/bus"
)

func TestTUI_BusDLQPaneShowsWhyAnAppRefused(t *testing.T) {
	c := newBusFakeClient()
	c.dlq = []bus.DLQEntry{
		{ID: "dlq-1", App: "span", OriginalSubject: "outpost.domestique.workout.moved", Deliveries: 1, Reason: "unknown workout"},
		{ID: "dlq-2", App: "span", OriginalSubject: "outpost.domestique.workout.moved", Deliveries: 5},
	}
	m := New(c, nil)
	m.width, m.height = 160, 40
	m = drain(t, m, m.fetchServices())
	cmd := m.fetchBus()
	m, _ = m.enterView(viewBus)
	m = drain(t, m, cmd)

	view := m.View()
	for _, want := range []string{"REASON", "unknown workout"} {
		if !strings.Contains(view, want) {
			t.Errorf("Bus view missing %q:\n%s", want, view)
		}
	}
}
