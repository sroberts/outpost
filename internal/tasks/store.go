package tasks

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // the driver, pure Go
)

// Outcome is how a run ended.
type Outcome string

const (
	Running        Outcome = "running"
	Completed      Outcome = "completed"
	Failed         Outcome = "failed"
	BudgetExceeded Outcome = "budget_exceeded"
	Cancelled      Outcome = "cancelled"   // someone stopped it
	Interrupted    Outcome = "interrupted" // the daemon stopped
	Skipped        Outcome = "skipped"     // it was due while it was running
	Missed         Outcome = "missed"      // it was due too long ago to run
)

// Run is one run of a task.
type Run struct {
	ID      int64     `json:"id"`
	Task    string    `json:"task"`
	Owner   string    `json:"owner"`
	Trigger string    `json:"trigger"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"`
	Outcome Outcome   `json:"outcome"`
	// Detail is why, for any outcome but completed.
	Detail    string `json:"detail,omitempty"`
	Provider  string `json:"provider,omitempty"`
	Model     string `json:"model,omitempty"`
	Turns     int    `json:"turns"`
	TokensIn  int64  `json:"tokens_in"`
	TokensOut int64  `json:"tokens_out"`
	// Text is the model's last message.
	Text  string `json:"text,omitempty"`
	Calls []Call `json:"calls,omitempty"`
}

// Call is one tool call. What came back isn't kept, only its size: it is a
// copy of someone's mail or notes.
type Call struct {
	Tool   string        `json:"tool"`
	Args   string        `json:"args"`
	Failed bool          `json:"failed,omitempty"`
	Bytes  int           `json:"bytes"`
	Took   time.Duration `json:"took"`
}

// How much history is kept: the newest runs of each task, for so long.
const (
	keepRuns = 50
	keepFor  = 90 * 24 * time.Hour
)

const schema = `
CREATE TABLE IF NOT EXISTS runs (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	task       TEXT NOT NULL,
	owner      TEXT NOT NULL,
	trigger    TEXT NOT NULL,
	started    INTEGER NOT NULL,
	ended      INTEGER NOT NULL DEFAULT 0,
	outcome    TEXT NOT NULL,
	detail     TEXT NOT NULL DEFAULT '',
	provider   TEXT NOT NULL DEFAULT '',
	model      TEXT NOT NULL DEFAULT '',
	turns      INTEGER NOT NULL DEFAULT 0,
	tokens_in  INTEGER NOT NULL DEFAULT 0,
	tokens_out INTEGER NOT NULL DEFAULT 0,
	text       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS runs_task ON runs (task, id);
CREATE TABLE IF NOT EXISTS calls (
	run_id INTEGER NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
	n      INTEGER NOT NULL,
	tool   TEXT NOT NULL,
	args   TEXT NOT NULL,
	failed INTEGER NOT NULL,
	bytes  INTEGER NOT NULL,
	took   INTEGER NOT NULL,
	PRIMARY KEY (run_id, n)
);
CREATE TABLE IF NOT EXISTS marks (
	task  TEXT PRIMARY KEY,
	spec  TEXT NOT NULL,
	is_on INTEGER NOT NULL,
	since INTEGER NOT NULL
);`

// Store is tasks.db, the record of runs. The task files are the source of
// truth for the tasks themselves.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// OpenStore opens tasks.db. A run it has as still going was cut off when the
// last daemon stopped, and is recorded as that.
func OpenStore(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create tasks dir: %w", err)
	}
	// Owner-only before SQLite sees it, so its -wal and -shm files are too.
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create tasks db: %w", err)
	}
	_ = f.Close() // only created here; SQLite opens it properly below
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, fmt.Errorf("chmod tasks db: %w", err)
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, fmt.Errorf("open tasks db: %w", err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, now: time.Now}
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close() // failing anyway
		return nil, fmt.Errorf("apply tasks schema: %w", err)
	}
	if _, err := db.Exec(`UPDATE runs SET outcome = ?, detail = 'the daemon stopped', ended = ? WHERE outcome = ?`,
		Interrupted, s.now().UnixMilli(), Running); err != nil {
		_ = db.Close() // failing anyway
		return nil, fmt.Errorf("close off old runs: %w", err)
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// begin records that r has started, and gives it its ID.
func (s *Store) begin(r *Run) error {
	res, err := s.db.Exec(`INSERT INTO runs (task, owner, trigger, started, outcome) VALUES (?, ?, ?, ?, ?)`,
		r.Task, r.Owner, r.Trigger, r.Started.UnixMilli(), r.Outcome)
	if err != nil {
		return fmt.Errorf("record the run: %w", err)
	}
	r.ID, err = res.LastInsertId()
	return err
}

// addCall records r's newest call as it's made, so one cut off still shows
// what it did.
func (s *Store) addCall(r *Run) error {
	n := len(r.Calls)
	c := r.Calls[n-1]
	_, err := s.db.Exec(`INSERT INTO calls (run_id, n, tool, args, failed, bytes, took) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		r.ID, n, c.Tool, c.Args, c.Failed, c.Bytes, c.Took.Milliseconds())
	if err != nil {
		return fmt.Errorf("record the call: %w", err)
	}
	return nil
}

// finish records how r ended, and drops history past what is kept.
func (s *Store) finish(r *Run) error {
	_, err := s.db.Exec(`UPDATE runs SET started = ?, ended = ?, outcome = ?, detail = ?, provider = ?, model = ?, turns = ?, tokens_in = ?, tokens_out = ?, text = ? WHERE id = ?`,
		r.Started.UnixMilli(), r.Ended.UnixMilli(), r.Outcome, r.Detail, r.Provider, r.Model, r.Turns, r.TokensIn, r.TokensOut, r.Text, r.ID)
	if err != nil {
		return fmt.Errorf("record how the run ended: %w", err)
	}
	_, err = s.db.Exec(`DELETE FROM runs WHERE outcome != ? AND (started < ? OR
		(task = ? AND id NOT IN (SELECT id FROM runs WHERE task = ? ORDER BY id DESC LIMIT ?)))`,
		Running, s.now().Add(-keepFor).UnixMilli(), r.Task, r.Task, keepRuns)
	if err != nil {
		return fmt.Errorf("drop old runs: %w", err)
	}
	return nil
}

// mark is how far a task's trigger has been dealt with: every time up to
// since is done with, for the trigger spec describes.
type mark struct {
	spec  string
	on    bool // whether the task was enabled
	since time.Time
}

// marks are every task's.
func (s *Store) marks() (map[string]mark, error) {
	rows, err := s.db.Query(`SELECT task, spec, is_on, since FROM marks`)
	if err != nil {
		return nil, fmt.Errorf("read when tasks last ran: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only
	out := map[string]mark{}
	for rows.Next() {
		var name string
		var m mark
		var since int64
		if err := rows.Scan(&name, &m.spec, &m.on, &since); err != nil {
			return nil, fmt.Errorf("read when tasks last ran: %w", err)
		}
		m.since = time.UnixMilli(since)
		out[name] = m
	}
	return out, rows.Err()
}

func (s *Store) mark(task string, m mark) error {
	_, err := s.db.Exec(`INSERT INTO marks (task, spec, is_on, since) VALUES (?, ?, ?, ?)
		ON CONFLICT (task) DO UPDATE SET spec = excluded.spec, is_on = excluded.is_on, since = excluded.since`,
		task, m.spec, m.on, m.since.UnixMilli())
	if err != nil {
		return fmt.Errorf("record when it last ran: %w", err)
	}
	return nil
}

func (s *Store) unmark(task string) error {
	if _, err := s.db.Exec(`DELETE FROM marks WHERE task = ?`, task); err != nil {
		return fmt.Errorf("forget when %s last ran: %w", task, err)
	}
	return nil
}

// Runs are a task's runs, newest first, without their calls.
func (s *Store) Runs(task string) ([]Run, error) {
	return s.query(selectRuns+` WHERE task = ? ORDER BY id DESC`, task)
}

// last is each task's newest run, without its text or calls.
func (s *Store) last() (map[string]Run, error) {
	runs, err := s.query(selectRuns + ` WHERE id IN (SELECT MAX(id) FROM runs GROUP BY task)`)
	out := map[string]Run{}
	for _, r := range runs {
		r.Text = ""
		out[r.Task] = r
	}
	return out, err
}

func (s *Store) query(q string, args ...any) ([]Run, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, fmt.Errorf("read runs: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ErrNoRun is a run there's no record of.
var ErrNoRun = errors.New("no such run")

// Run is one run, with its calls.
func (s *Store) Run(id int64) (Run, error) {
	r, err := scanRun(s.db.QueryRow(selectRuns+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, ErrNoRun
	}
	if err != nil {
		return Run{}, err
	}
	rows, err := s.db.Query(`SELECT tool, args, failed, bytes, took FROM calls WHERE run_id = ? ORDER BY n`, id)
	if err != nil {
		return Run{}, fmt.Errorf("read calls: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only
	for rows.Next() {
		var c Call
		var ms int64
		if err := rows.Scan(&c.Tool, &c.Args, &c.Failed, &c.Bytes, &ms); err != nil {
			return Run{}, fmt.Errorf("read calls: %w", err)
		}
		c.Took = time.Duration(ms) * time.Millisecond
		r.Calls = append(r.Calls, c)
	}
	return r, rows.Err()
}

const selectRuns = `SELECT id, task, owner, trigger, started, ended, outcome, detail, provider, model, turns, tokens_in, tokens_out, text FROM runs`

func scanRun(row interface{ Scan(...any) error }) (Run, error) {
	var r Run
	var started, ended int64
	if err := row.Scan(&r.ID, &r.Task, &r.Owner, &r.Trigger, &started, &ended, &r.Outcome, &r.Detail,
		&r.Provider, &r.Model, &r.Turns, &r.TokensIn, &r.TokensOut, &r.Text); err != nil {
		return Run{}, fmt.Errorf("read a run: %w", err)
	}
	r.Started = time.UnixMilli(started)
	if ended > 0 {
		r.Ended = time.UnixMilli(ended)
	}
	return r, nil
}
