package supervisor

import (
	"context"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/manifest"
)

func TestReconcile_BusChangeRestartsAndRunsOnApply(t *testing.T) {
	h := newHarness(t)
	var applied [][]string
	h.sup.onApply = func(_ context.Context, services []*manifest.Service) error {
		var subs []string
		for _, svc := range services {
			subs = append(subs, svc.Bus.Subscribes...)
		}
		applied = append(applied, subs)
		return nil
	}

	h.writeManifest("span", "[bus]\nsubscribes = [\"outpost.domestique.workout.moved\"]\n")
	h.apply()
	h.tick()

	if len(applied) != 1 || len(applied[0]) != 1 || applied[0][0] != "outpost.domestique.workout.moved" {
		t.Fatalf("OnApply saw %v", applied)
	}
	if got := h.rt.startCount("span"); got != 1 {
		t.Fatalf("start count = %d; want 1", got)
	}

	// Updating [bus].subscribes must invoke OnApply again and restart the service.
	h.writeManifest("span", "[bus]\nsubscribes = [\"outpost.domestique.workout.moved\", \"outpost.tasking.task.deleted\"]\n")
	h.apply()
	h.tick()
	h.clock.Advance(10 * time.Second)
	h.tick()

	if len(applied) != 2 || len(applied[1]) != 2 {
		t.Fatalf("OnApply after update saw %v", applied)
	}
	if got := h.rt.startCount("span"); got != 2 {
		t.Errorf("start count = %d; want 2 after [bus] change", got)
	}
}
