package gateway

import (
	"testing"

	"github.com/sroberts/outpost/internal/bus"
)

func TestBusMCP_DLQLineCarriesTheReason(t *testing.T) {
	e := bus.DLQEntry{ID: "dlq-1", App: "span", OriginalSubject: "outpost.domestique.workout.moved", Deliveries: 1, Event: bus.Event{ID: "ev-1"}}
	if got, want := busDLQLine(e), "dlq-1 app=span subject=outpost.domestique.workout.moved deliveries=1 event_id=ev-1"; got != want {
		t.Errorf("no reason:\n got %q\nwant %q", got, want)
	}
	e.Reason = `unknown workout, id="7"`
	if got, want := busDLQLine(e), `dlq-1 app=span subject=outpost.domestique.workout.moved deliveries=1 event_id=ev-1 reason="unknown workout, id=\"7\""`; got != want {
		t.Errorf("with reason:\n got %q\nwant %q", got, want)
	}
}
