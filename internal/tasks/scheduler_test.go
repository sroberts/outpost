package tasks

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// schedTest is a scheduler on a clock the test sets. Its tasks end at once,
// since the model only answers.
type schedTest struct {
	*testing.T
	r   *Runner
	s   *scheduler
	now time.Time
}

const daily = spanTask + `schedule = "0 7 * * *"`

func newSched(t *testing.T, now, body string) *schedTest {
	t.Helper()
	h := &schedTest{T: t, r: newRunner(t, body, &fakeLLM{replies: []any{said{text: "loop"}}}, &fakeTools{})}
	h.r.now = func() time.Time { return h.now }
	h.restart(now)
	return h
}

// restart is the daemon down until now, and then up long enough to settle.
func (h *schedTest) restart(now string) {
	h.Helper()
	h.at(now, false)
	h.s = &scheduler{r: h.r}
	h.s.poll(context.Background())
	h.s.runs.Wait()
}

func (h *schedTest) at(now string, poll bool) {
	h.Helper()
	var err error
	if h.now, err = time.ParseInLocation("2006-01-02 15:04", now, time.UTC); err != nil {
		h.Fatal(err)
	}
	if poll {
		h.s.poll(context.Background())
		h.s.runs.Wait()
	}
}

func (h *schedTest) write(body string) {
	h.Helper()
	if err := os.WriteFile(filepath.Join(h.r.o.Dir, "t.toml"), []byte(body), 0o600); err != nil {
		h.Fatal(err)
	}
}

// want is every run so far, oldest first.
func (h *schedTest) want(outcomes ...Outcome) {
	h.Helper()
	runs, err := h.r.o.Store.Runs("t")
	if err != nil {
		h.Fatal(err)
	}
	var got, want []string
	for _, r := range runs {
		got = append([]string{string(r.Outcome)}, got...)
	}
	for _, o := range outcomes {
		want = append(want, string(o))
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		h.Errorf("at %s: runs %v; want %v", h.now.Format("2006-01-02 15:04"), got, want)
	}
}

func TestSchedule_RunsWhenDueAndOnce(t *testing.T) {
	h := newSched(t, "2027-01-04 06:00", daily)
	h.at("2027-01-04 06:59", true)
	h.want()
	h.at("2027-01-04 07:00", true)
	h.want(Completed)
	h.at("2027-01-04 07:00", true)
	h.restart("2027-01-04 07:01")
	h.want(Completed)
	h.at("2027-01-05 07:00", true)
	h.want(Completed, Completed)
	if runs, err := h.r.o.Store.Runs("t"); err != nil || runs[0].Trigger != "schedule" {
		t.Errorf("trigger %+v, %v", runs, err)
	}
}

func TestSchedule_MissedTimes(t *testing.T) {
	// Down over three of them, the last one recent: one run.
	h := newSched(t, "2027-01-04 06:00", daily)
	h.restart("2027-01-06 20:00")
	h.want(Completed)
	h.at("2027-01-06 21:00", true)
	h.want(Completed)

	// Down past the only one, for longer than is worth making up.
	h = newSched(t, "2027-01-04 06:00", spanTask+`schedule = "0 7 4 * *"`)
	h.restart("2027-01-05 07:01")
	h.want(Missed)
	h.at("2027-01-05 08:00", true)
	h.want(Missed)
}

func TestSchedule_WaitsForAppsToStart(t *testing.T) {
	h := newSched(t, "2027-01-04 06:00", daily)
	h.at("2027-01-04 08:00", false)
	h.s = &scheduler{r: h.r, settled: h.now.Add(time.Minute)}
	h.at("2027-01-04 08:00", true)
	h.want()
	h.at("2027-01-04 08:01", true)
	h.want(Completed)
}

func TestSchedule_ChangesStartFromNow(t *testing.T) {
	h := newSched(t, "2027-01-04 06:00", daily)
	h.at("2027-01-04 09:00", false)
	h.write(spanTask + `schedule = "0 8 * * *"`) // an hour ago
	h.at("2027-01-04 09:00", true)
	h.want()
	h.at("2027-01-05 08:00", true)
	h.want(Completed)

	// Off over a time, and on again after it.
	h.write(spanTask + "schedule = \"0 8 * * *\"\nenabled = false")
	h.at("2027-01-05 09:00", true)
	h.at("2027-01-06 08:00", true)
	h.write(spanTask + `schedule = "0 8 * * *"`)
	h.at("2027-01-06 09:00", true)
	h.want(Completed)
	h.at("2027-01-07 08:00", true)
	h.want(Completed, Completed)

	// Gone, and back after a time it would have run at.
	if err := os.Remove(filepath.Join(h.r.o.Dir, "t.toml")); err != nil {
		t.Fatal(err)
	}
	h.at("2027-01-07 09:00", true)
	h.write(spanTask + `schedule = "0 8 * * *"`)
	h.at("2027-01-08 09:00", true)
	h.want(Completed, Completed)
}

func TestSchedule_Once(t *testing.T) {
	once := spanTask + `at = "2027-01-04T09:00:00Z"`
	h := newSched(t, "2027-01-04 06:00", once)
	h.at("2027-01-04 09:00", true)
	h.want(Completed)
	h.restart("2027-01-04 10:00")
	// Off and on again isn't a new time.
	h.write(once + "\nenabled = false")
	h.at("2027-01-04 10:01", true)
	h.write(once)
	h.at("2027-01-04 10:02", true)
	h.want(Completed)

	// With tasks.db lost after it ran, it's missed, not run again.
	if _, err := h.r.o.Store.db.Exec(`DELETE FROM marks; DELETE FROM runs`); err != nil {
		t.Fatal(err)
	}
	h.restart("2027-01-04 11:00")
	h.at("2027-01-04 11:01", true)
	h.want(Missed)

	// Lost before its time, it still runs.
	h = newSched(t, "2027-01-04 06:00", once)
	if _, err := h.r.o.Store.db.Exec(`DELETE FROM marks`); err != nil {
		t.Fatal(err)
	}
	h.restart("2027-01-04 08:00")
	h.at("2027-01-04 09:00", true)
	h.want(Completed)
}

// A file that's broken for a while is said so once, and keeps its place.
func TestSchedule_BrokenFile(t *testing.T) {
	h := newSched(t, "2027-01-04 06:00", daily)
	var said []string
	h.r.o.Problem = func(err error) { said = append(said, err.Error()) }
	h.write(daily + "\nread_onyl = false")
	h.at("2027-01-04 06:30", true)
	h.at("2027-01-04 07:00", true)
	h.want()
	if len(said) != 1 || !strings.Contains(said[0], "read_onyl") {
		t.Errorf("said %q", said)
	}
	h.write(daily)
	h.at("2027-01-04 07:10", true)
	h.want(Completed)
}

func TestSchedule_SkipsWhileRunning(t *testing.T) {
	h := newSched(t, "2027-01-04 06:00", daily)
	h.r.running["t"] = true
	h.at("2027-01-04 07:00", true)
	h.want(Skipped)
	delete(h.r.running, "t")
	h.at("2027-01-04 07:01", true)
	h.want(Skipped) // not made up
}

// Only so many run at once, and one that never got its turn says why.
func TestRun_WaitsItsTurn(t *testing.T) {
	r := newRunner(t, spanTask, &fakeLLM{}, &fakeTools{})
	for _, n := range []string{"a", "b"} {
		if err := os.WriteFile(filepath.Join(r.o.Dir, n+".toml"), []byte(spanTask), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	daemon, stop := context.WithCancel(context.Background())
	defer stop()
	r.o.Daemon = daemon
	opened, finish := make(chan string, 3), make(chan struct{})
	r.o.Open = func(t *Task, _ string) (Tools, error) {
		opened <- t.Name
		<-finish
		return nil, errors.New("enough")
	}
	ended := make(chan Run, 3)
	start := func(name string) {
		go func() { run, _ := r.Run(context.Background(), name, "asked", nil); ended <- run }()
	}
	start("a")
	start("b")
	<-opened
	<-opened
	start("t")
	for { // until it's recorded, and so waiting
		if runs, err := r.o.Store.Runs("t"); err != nil {
			t.Fatal(err)
		} else if len(runs) == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	stop()
	if run := <-ended; run.Task != "t" || run.Outcome != Interrupted {
		t.Errorf("the one waiting: %+v", run)
	}
	if len(opened) != 0 {
		t.Error("a third ran")
	}
	close(finish)
	<-ended
	<-ended
}

// Schedule ends with the daemon, and not before its runs do.
func TestSchedule_StopsWithItsRuns(t *testing.T) {
	h := newSched(t, "2027-01-04 06:00", daily)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.r.o.Daemon = ctx
	var over atomic.Bool
	h.r.o.Log = func(Run) { over.Store(true) }
	h.r.o.Open = func(*Task, string) (Tools, error) {
		cancel()
		time.Sleep(20 * time.Millisecond)
		return &fakeTools{}, nil
	}
	h.at("2027-01-04 07:00", false)
	h.r.now = func() func() time.Time { // past settling after the first look
		first := true
		return func() time.Time {
			if first {
				first = false
				return h.now.Add(-time.Hour)
			}
			return h.now
		}
	}()
	h.r.Schedule(ctx)
	if !over.Load() {
		t.Error("it returned with a run still going")
	}
	h.want(Interrupted)
}
