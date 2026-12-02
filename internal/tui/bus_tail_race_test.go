package tui

import "testing"

// A tail that connects only after the Bus view was left must be closed, not
// adopted: enterView has already run, so nothing else would ever stop it.
func TestTUI_BusTailStartedAfterLeavingViewIsClosed(t *testing.T) {
	c := newBusFakeClient()
	m := New(c, nil)
	m.width, m.height = 120, 36
	m = drain(t, m, m.fetchServices())
	m, _ = m.enterView(viewBus)

	start := m.startBusTail("outpost.>")
	m, _ = m.enterView(viewServices)

	msg := start().(busTailStartMsg)
	cancelled := false
	inner := msg.cancel
	msg.cancel = func() { cancelled = true; inner() }
	next, cmd := m.updateBusTailStart(msg)
	if !cancelled {
		t.Fatal("a tail that arrived after leaving the Bus view was left open")
	}
	if next.bs.tailing || cmd != nil {
		t.Fatalf("tail adopted outside the Bus view: tailing=%v cmd=%v", next.bs.tailing, cmd != nil)
	}
}
