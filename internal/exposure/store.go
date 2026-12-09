// Package exposure keeps what the portal has set about how an app is reached
// without a login: its public paths, and whether Tailscale Funnel answers
// them from the internet. A setting here wins over the manifest's funnel and
// public_paths; an app with none uses the manifest's. Whether its MCP
// endpoint is answered from the internet is kept apart, in mcp_settings, so
// either can be set, or go back to the manifest's, without the other. Who
// may open an app, over its manifest's allow, is kept apart again, in
// allow_settings.
//
// Like auth.db and secrets.db, exposure.db is authoritative: nothing can
// rebuild it, so it is kept apart from state.db, which is only a cache.
package exposure

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	_ "modernc.org/sqlite" // pure Go, so the binary stays cgo-free
)

const schema = `
CREATE TABLE IF NOT EXISTS settings (
    service      TEXT PRIMARY KEY,
    funnel       INTEGER NOT NULL,
    public_paths TEXT NOT NULL,
    updated_at   INTEGER NOT NULL,
    updated_by   TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS mcp_settings (
    service    TEXT PRIMARY KEY,
    mcp_funnel INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    updated_by TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS allow_settings (
    service    TEXT PRIMARY KEY,
    allow      TEXT NOT NULL,
    updated_at INTEGER NOT NULL,
    updated_by TEXT NOT NULL
);
`

// Setting is what the portal set for one app.
type Setting struct {
	Service     string
	Funnel      bool
	PublicPaths []string
	UpdatedAt   time.Time
	UpdatedBy   string
}

// Store is the settings database. It is safe for concurrent use, and keeps
// every setting in memory, since the supervisor reads them on each apply.
type Store struct {
	db  *sql.DB
	now func() time.Time

	mu    sync.RWMutex
	cache map[string]Setting
	// mcp is mcp_settings: whether each app the portal set answers its
	// mcp_path from the internet.
	mcp map[string]bool
	// allow is allow_settings: who may open each app the portal set it
	// for. An empty list is everyone, as in a manifest.
	allow map[string][]string
}

// Open opens, creating if needed, the database at path.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create exposure dir: %w", err)
	}
	// Owner-only before SQLite sees it, so its -wal and -shm files are too.
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create exposure db: %w", err)
	}
	_ = f.Close() // only created here; SQLite opens it properly below
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, fmt.Errorf("chmod exposure db: %w", err)
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("open exposure db: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close() // failing anyway
		return nil, fmt.Errorf("apply exposure schema: %w", err)
	}
	s := &Store{db: db, now: time.Now}
	if err := s.reload(); err != nil {
		_ = db.Close() // failing anyway
		return nil, err
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) reload() error {
	rows, err := s.db.Query(`SELECT service, funnel, public_paths, updated_at, updated_by FROM settings`)
	if err != nil {
		return fmt.Errorf("read exposure settings: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only
	cache := map[string]Setting{}
	for rows.Next() {
		var st Setting
		var funnel int
		var paths string
		var at int64
		if err := rows.Scan(&st.Service, &funnel, &paths, &at, &st.UpdatedBy); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(paths), &st.PublicPaths); err != nil {
			return fmt.Errorf("exposure setting for %s: %w", st.Service, err)
		}
		st.Funnel, st.UpdatedAt = funnel != 0, time.Unix(at, 0)
		cache[st.Service] = st
	}
	if err := rows.Err(); err != nil {
		return err
	}
	mcp, err := s.readMCP()
	if err != nil {
		return err
	}
	allow, err := s.readAllow()
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cache, s.mcp, s.allow = cache, mcp, allow
	s.mu.Unlock()
	return nil
}

func (s *Store) readAllow() (map[string][]string, error) {
	rows, err := s.db.Query(`SELECT service, allow FROM allow_settings`)
	if err != nil {
		return nil, fmt.Errorf("read allow settings: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only
	out := map[string][]string{}
	for rows.Next() {
		var service, list string
		if err := rows.Scan(&service, &list); err != nil {
			return nil, err
		}
		var allow []string
		if err := json.Unmarshal([]byte(list), &allow); err != nil {
			return nil, fmt.Errorf("allow setting for %s: %w", service, err)
		}
		out[service] = allow
	}
	return out, rows.Err()
}

// AllowOverride is who the portal lets open service, and false for ok if
// the portal hasn't said, so the manifest's allow applies. An empty list is
// everyone.
func (s *Store) AllowOverride(service string) (allow []string, ok bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	allow, ok = s.allow[service]
	return slices.Clone(allow), ok
}

// SetAllow records who may open service, over its manifest's allow: user
// names and "group:<name>", or none for everyone. The caller has checked
// it against the manifest's rules.
func (s *Store) SetAllow(service string, allow []string, by string) error {
	if service == "" {
		return fmt.Errorf("a service is required")
	}
	if allow == nil {
		allow = []string{}
	}
	list, err := json.Marshal(allow)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`INSERT INTO allow_settings (service, allow, updated_at, updated_by) VALUES (?, ?, ?, ?)
		ON CONFLICT(service) DO UPDATE SET allow = excluded.allow,
		updated_at = excluded.updated_at, updated_by = excluded.updated_by`,
		service, string(list), s.now().Unix(), by); err != nil {
		return fmt.Errorf("save allow setting: %w", err)
	}
	return s.reload()
}

// ResetAllow forgets the portal's allow for service, so the manifest's
// applies again.
func (s *Store) ResetAllow(service string) error {
	if _, err := s.db.Exec(`DELETE FROM allow_settings WHERE service = ?`, service); err != nil {
		return fmt.Errorf("reset allow setting: %w", err)
	}
	return s.reload()
}

// Forget drops every setting the portal made for service, for when it is
// removed: one left behind would be laid over the next app given its name.
func (s *Store) Forget(service string) error {
	return errors.Join(s.Reset(service), s.ResetMCPFunnel(service), s.ResetAllow(service))
}

func (s *Store) readMCP() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT service, mcp_funnel FROM mcp_settings`)
	if err != nil {
		return nil, fmt.Errorf("read MCP exposure settings: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only
	mcp := map[string]bool{}
	for rows.Next() {
		var service string
		var on int
		if err := rows.Scan(&service, &on); err != nil {
			return nil, err
		}
		mcp[service] = on != 0
	}
	return mcp, rows.Err()
}

// Get returns the setting for service, and false if the portal has set none.
func (s *Store) Get(service string) (Setting, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.cache[service]
	st.PublicPaths = append([]string(nil), st.PublicPaths...)
	return st, ok
}

// Override is Get as the supervisor reads it.
func (s *Store) Override(service string) (funnel bool, publicPaths []string, ok bool) {
	st, ok := s.Get(service)
	return st.Funnel, st.PublicPaths, ok
}

// List returns every setting, by service.
func (s *Store) List() []Setting {
	s.mu.RLock()
	out := make([]Setting, 0, len(s.cache))
	for _, st := range s.cache {
		st.PublicPaths = append([]string(nil), st.PublicPaths...)
		out = append(out, st)
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Service < out[j].Service })
	return out
}

// Set records the portal's setting for service, replacing any before it.
// The caller has checked it against the manifest's rules.
func (s *Store) Set(service string, funnel bool, publicPaths []string, by string) error {
	if service == "" {
		return fmt.Errorf("a service is required")
	}
	if publicPaths == nil {
		publicPaths = []string{}
	}
	paths, err := json.Marshal(publicPaths)
	if err != nil {
		return err
	}
	f := 0
	if funnel {
		f = 1
	}
	if _, err := s.db.Exec(`INSERT INTO settings (service, funnel, public_paths, updated_at, updated_by) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(service) DO UPDATE SET funnel = excluded.funnel, public_paths = excluded.public_paths,
		updated_at = excluded.updated_at, updated_by = excluded.updated_by`,
		service, f, string(paths), s.now().Unix(), by); err != nil {
		return fmt.Errorf("save exposure setting: %w", err)
	}
	return s.reload()
}

// Reset forgets the portal's setting for service, so the manifest's applies
// again.
func (s *Store) Reset(service string) error {
	if _, err := s.db.Exec(`DELETE FROM settings WHERE service = ?`, service); err != nil {
		return fmt.Errorf("reset exposure setting: %w", err)
	}
	return s.reload()
}

// MCPOverride is whether the portal has the internet reach service's
// mcp_path, and false for ok if the portal hasn't said, so the manifest's
// mcp_funnel applies.
func (s *Store) MCPOverride(service string) (on, ok bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	on, ok = s.mcp[service]
	return on, ok
}

// SetMCPFunnel records whether the internet reaches service's mcp_path,
// over the manifest's mcp_funnel. The caller has checked it against the
// manifest's rules.
func (s *Store) SetMCPFunnel(service string, on bool, by string) error {
	if service == "" {
		return fmt.Errorf("a service is required")
	}
	v := 0
	if on {
		v = 1
	}
	if _, err := s.db.Exec(`INSERT INTO mcp_settings (service, mcp_funnel, updated_at, updated_by) VALUES (?, ?, ?, ?)
		ON CONFLICT(service) DO UPDATE SET mcp_funnel = excluded.mcp_funnel,
		updated_at = excluded.updated_at, updated_by = excluded.updated_by`,
		service, v, s.now().Unix(), by); err != nil {
		return fmt.Errorf("save MCP exposure setting: %w", err)
	}
	return s.reload()
}

// ResetMCPFunnel forgets the portal's MCP setting for service, so the
// manifest's mcp_funnel applies again. Its public paths and Funnel are left
// as they are.
func (s *Store) ResetMCPFunnel(service string) error {
	if _, err := s.db.Exec(`DELETE FROM mcp_settings WHERE service = ?`, service); err != nil {
		return fmt.Errorf("reset MCP exposure setting: %w", err)
	}
	return s.reload()
}
