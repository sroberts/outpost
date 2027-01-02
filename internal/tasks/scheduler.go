package tasks

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	// pollEvery is how often the files are read and the clock looked at.
	pollEvery = 5 * time.Second
	// settle is how long after the daemon starts nothing is run, while the
	// apps a task needs are starting too.
	settle = time.Minute
	// tooLate is how long after its time a run is still worth making.
	tooLate = 24 * time.Hour
)

// What started a run, besides someone asking.
const (
	bySchedule = "schedule"
	byAt       = "at"
)

// trigger is what sets the task off, in a form that changes when it does,
// or "" if nothing does.
func (t *Task) trigger() (kind, spec string) {
	switch {
	case !t.At.IsZero():
		return byAt, byAt + " " + t.At.UTC().Format(time.RFC3339Nano)
	case t.Schedule != "":
		return bySchedule, bySchedule + " " + t.schedule.String()
	}
	return "", ""
}

// scheduler is what Schedule keeps between polls. What has to outlive the
// daemon is in tasks.db.
type scheduler struct {
	r       *Runner
	settled time.Time
	told    map[string]bool // the problems of the last poll
	runs    sync.WaitGroup
}

// Schedule runs tasks when they're due, until ctx ends, and returns once
// every run it started is over. It is no part of the reconcile loop, which a
// run of minutes would hold up.
func (r *Runner) Schedule(ctx context.Context) {
	s := &scheduler{r: r, settled: r.now().Add(settle)}
	defer s.runs.Wait()
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for {
		s.poll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// poll reads the task files and starts what is due.
func (s *scheduler) poll(ctx context.Context) {
	if ctx.Err() != nil {
		// Stopping, perhaps as the ticker fired. A run started now would only
		// be cut off, and its time marked as dealt with; the next daemon
		// makes it instead.
		return
	}
	now, told := s.r.now(), map[string]bool{}
	problem := func(err error) {
		if told[err.Error()] = true; !s.told[err.Error()] { // once, not at every poll
			s.r.problem(err)
		}
	}
	defer func() { s.told = told }()

	marks, err := s.r.o.Store.marks()
	if err != nil {
		problem(err)
		return
	}
	loaded, errs := LoadDir(s.r.o.Dir)
	for _, err := range errs {
		problem(err)
	}
	triggered := map[string]bool{}
	for _, t := range loaded {
		if _, spec := t.trigger(); spec != "" {
			triggered[t.Name] = true
			if err := s.look(ctx, t, marks[t.Name], now); err != nil {
				problem(fmt.Errorf("%s: %w", t.Name, err))
			}
		}
	}
	for name := range marks {
		if triggered[name] || !s.untriggered(name, loaded) {
			continue
		}
		if err := s.r.o.Store.unmark(name); err != nil {
			problem(err)
		}
	}
}

// untriggered is whether a task is known to have no trigger now: it's gone,
// or says so. A file that can't be read just now says neither.
func (s *scheduler) untriggered(name string, loaded []*Task) bool {
	for _, t := range loaded {
		if t.Name == name {
			return true
		}
	}
	_, err := os.Stat(filepath.Join(s.r.o.Dir, name+".toml"))
	return errors.Is(err, os.ErrNotExist)
}

// look starts t if it's due. m is how far its trigger has been dealt with,
// and is moved on before the run starts: a crash between the two skips a
// run, where the other order could make one twice.
func (s *scheduler) look(ctx context.Context, t *Task, m mark, now time.Time) error {
	kind, spec := t.trigger()
	next := mark{spec: spec, on: t.On(), since: now}
	if m.spec != spec {
		if err := s.r.o.Store.mark(t.Name, next); err != nil {
			return err
		}
		// Perhaps it ran, and the record of that was lost with tasks.db.
		if kind == byAt && t.On() && !t.At.After(now) {
			return s.r.note(t, kind, Missed, fmt.Sprintf("its time, %s, had passed when Outpost first saw it", clock(t.At.In(now.Location()))))
		}
		return nil
	}
	if m.on != t.On() {
		// Turned on, it starts from now: it was off on purpose until then.
		return s.r.o.Store.mark(t.Name, next)
	}
	due, ok := t.Next(m.since.In(now.Location()))
	if !ok || due.After(now) || now.Before(s.settled) {
		return nil
	}
	if err := s.r.o.Store.mark(t.Name, next); err != nil {
		return err
	}
	// However many times went by, it runs once, if any was recent enough.
	if cutoff := now.Add(-tooLate); due.Before(cutoff) {
		if recent, ok := t.Next(cutoff); !ok || recent.After(now) {
			return s.r.note(t, kind, Missed, fmt.Sprintf("it was due at %s, more than %d hours before it could run", clock(due), int(tooLate.Hours())))
		}
	}
	s.runs.Go(func() {
		_, err := s.r.Run(ctx, t.Name, kind, nil)
		switch {
		case errors.Is(err, ErrRunning):
			err = s.r.note(t, kind, Skipped, "its last run was still going")
		case err != nil: // there was no run, so nothing says why yet
			err = s.r.note(t, kind, Failed, err.Error())
		}
		if err != nil {
			s.r.problem(err)
		}
	})
	return nil
}

func clock(t time.Time) string { return t.Format("2006-01-02 15:04 MST") }

// note records a run that wasn't made.
func (r *Runner) note(t *Task, trigger string, o Outcome, why string) error {
	now := r.now()
	run := Run{Task: t.Name, Owner: t.Owner, Trigger: trigger, Started: now, Ended: now, Outcome: o, Detail: why}
	if err := r.o.Store.begin(&run); err != nil {
		return err
	}
	if r.o.Log != nil {
		r.o.Log(run)
	}
	return r.o.Store.finish(&run)
}
