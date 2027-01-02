package tasks

import (
	"context"
	"testing"
)

// slowStart is an LLM that isn't there for the first few times it's looked
// for, as Ollama isn't while it starts.
type slowStart struct {
	*fakeLLM
	down int
}

func (s *slowStart) Model(ctx context.Context) (Model, error) {
	if s.down > 0 {
		s.down--
		return Model{}, busy{}
	}
	return s.fakeLLM.Model(ctx)
}

func TestRun_RetriesFindingTheModel(t *testing.T) {
	for down, want := range map[int]Outcome{2: Completed, 3: Failed} {
		r := newRunner(t, spanTask, &fakeLLM{}, &fakeTools{})
		r.o.LLM = &slowStart{fakeLLM: &fakeLLM{replies: []any{said{text: "ok"}}}, down: down}
		mustRun(t, r, want)
	}
}

// A time that comes as the daemon stops is left for the next one.
func TestSchedule_StartsNothingWhileStopping(t *testing.T) {
	h := newSched(t, "2027-01-04 06:00", daily)
	h.at("2027-01-04 07:00", false)
	ctx, stop := context.WithCancel(context.Background())
	stop()
	h.s.poll(ctx)
	h.s.runs.Wait()
	h.want()
	h.restart("2027-01-04 07:01")
	h.want(Completed)
}
