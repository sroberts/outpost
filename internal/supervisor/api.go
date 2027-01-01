package supervisor

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/sroberts/outpost/internal/manifest"
	"github.com/sroberts/outpost/internal/runtime"
)

// This file is the Supervisor's public API — the one code path the CLI, the
// TUI and any future integration go through (§12).
//
// The Supervisor's state is single-threaded by design, so every method here
// hands a closure to the reconcile loop rather than touching state directly.
// That keeps the daemon's socket handlers, which run on their own goroutines,
// from racing the loop.

// ServiceStatus is the observed state of one service, as reported to clients.
type ServiceStatus struct {
	Name          string    `json:"name"`
	Runtime       string    `json:"runtime"`
	Status        string    `json:"status"`
	Desired       string    `json:"desired"`
	Halted        bool      `json:"halted"`
	InstanceID    string    `json:"instance_id"`
	RestartCount  int       `json:"restart_count"`
	LastStartedAt time.Time `json:"last_started_at"`
	Port          int       `json:"port"`
	TailscaleName string    `json:"tailscale_name"`
	Visibility    string    `json:"visibility,omitempty"` // the manifest's, default filled in; "" from an older daemon
	Healthcheck   string    `json:"healthcheck"`
	Storage       string    `json:"storage"`
	RestartPolicy string    `json:"restart_policy"`
	Backoff       int       `json:"backoff_seconds"`
	// NextAttempt is set while a service is waiting out its restart backoff.
	NextAttempt time.Time `json:"next_attempt,omitempty"`
	// Tailnet is the observed state of the service's node, where
	// TailscaleName is only what the manifest asks for. Nil for a service
	// with no tailscale_name, and from a daemon too old to say.
	Tailnet *TailnetStatus `json:"tailnet,omitempty"`

	// Catalog fields from the manifest, for the gateway.
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Subdomain   string   `json:"subdomain,omitempty"`
	Hostname    string   `json:"hostname,omitempty"`
	Allow       []string `json:"allow,omitempty"`
	Hidden      bool     `json:"hidden,omitempty"`
	PublicPaths []string `json:"public_paths,omitempty"`
	MCPPath     string   `json:"mcp_path,omitempty"`
	// MCP is the manifest's mcp: the app says it serves MCP, whether or not
	// MCPPath says where, so the portal can explain one that doesn't.
	MCP bool `json:"mcp,omitempty"`
	// MCPGateway is the manifest's [mcp_gateway]: what the gateway's merged
	// endpoint, /mcp, offers of the app.
	MCPGateway *manifest.MCPGateway `json:"mcp_gateway,omitempty"`
	// Funnel is the manifest's funnel: whether public_paths are meant to be
	// answered from the internet. Tailnet.Funnel says whether they are.
	Funnel bool `json:"funnel,omitempty"`
	// MCPFunnel is whether the app's mcp_path is meant to be answered from
	// the internet too, for access tokens made for it.
	MCPFunnel bool `json:"mcp_funnel,omitempty"`
	// MCPFromPortal says MCPFunnel is the portal's setting, which wins over
	// the manifest's, ManifestMCPFunnel.
	MCPFromPortal     bool `json:"mcp_from_portal,omitempty"`
	ManifestMCPFunnel bool `json:"manifest_mcp_funnel,omitempty"`
	// FromPortal says Funnel and PublicPaths are the portal's setting, which
	// wins over the manifest; ManifestFunnel and ManifestPublicPaths are what
	// the manifest says instead.
	FromPortal          bool     `json:"from_portal,omitempty"`
	ManifestFunnel      bool     `json:"manifest_funnel,omitempty"`
	ManifestPublicPaths []string `json:"manifest_public_paths,omitempty"`
	// AllowFromPortal says Allow is the portal's setting, which wins over
	// the manifest's, ManifestAllow (empty: everyone).
	AllowFromPortal bool     `json:"allow_from_portal,omitempty"`
	ManifestAllow   []string `json:"manifest_allow,omitempty"`

	// Where the binary came from, for the gateway's update page.
	Source  string `json:"source,omitempty"`
	Release string `json:"release,omitempty"`

	// What the daemon last learned about the latest release, for what's
	// installed now. All empty until a check has answered for that release.
	LatestRelease    string    `json:"latest_release,omitempty"`
	UpdateAvailable  bool      `json:"update_available,omitempty"`
	ReleaseNote      string    `json:"release_note,omitempty"`
	ReleaseCheckedAt time.Time `json:"release_checked_at,omitempty"`
	// ReleaseCheckError is why the most recent check failed. Any answer above
	// is from the check before it.
	ReleaseCheckError string `json:"release_check_error,omitempty"`

	// LastBackup is when the service's newest backup was made, zero with
	// none, and LastBackupSize its size. Backups and BackupsSize count all
	// of them. Up to a minute behind a backup made outside the daemon.
	LastBackup     time.Time `json:"last_backup,omitzero"`
	LastBackupSize int64     `json:"last_backup_size,omitempty"`
	Backups        int       `json:"backups,omitempty"`
	BackupsSize    int64     `json:"backups_size,omitempty"`
	// BackupOverdue says, in words, that scheduled backups of the service
	// don't seem to be happening: none yet, or none in twice the schedule's
	// interval. Empty with no schedule installed.
	BackupOverdue string `json:"backup_overdue,omitempty"`
}

// ErrNotRunning is returned when the reconcile loop is not draining commands.
var ErrNotRunning = errors.New("supervisor is not running")

// command is a closure for the reconcile loop to run between ticks.
type command struct {
	fn   func(*Supervisor) (any, error)
	resp chan commandResult
}

type commandResult struct {
	value any
	err   error
}

// submit hands fn to the reconcile loop and waits for its result.
//
// With no loop running there is nothing to drain s.cmds — the buffered channel
// would accept the command and the caller would then block until its context
// expired — so run fn inline instead. That keeps every API method usable
// against a supervisor that has not been started, and closes the window in
// serve.go between binding the socket and entering Run.
func (s *Supervisor) submit(ctx context.Context, fn func(*Supervisor) (any, error)) (any, error) {
	if !s.loopRunning.Load() {
		// Re-check under the lock: the loop may have started between the check
		// above and here, in which case the work belongs on the queue.
		s.loopMu.Lock()
		if !s.loopRunning.Load() {
			defer s.loopMu.Unlock()
			return fn(s)
		}
		s.loopMu.Unlock()
	}

	cmd := command{fn: fn, resp: make(chan commandResult, 1)}

	select {
	case s.cmds <- cmd:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.stopped:
		return nil, ErrNotRunning
	}

	select {
	case res := <-cmd.resp:
		return res.value, res.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.stopped:
		return nil, ErrNotRunning
	}
}

// List reports every declared service, plus anything still recorded in the
// state store but no longer declared.
func (s *Supervisor) List(ctx context.Context) ([]ServiceStatus, error) {
	v, err := s.submit(ctx, func(s *Supervisor) (any, error) {
		return s.listLocked(), nil
	})
	if err != nil {
		return nil, err
	}
	return v.([]ServiceStatus), nil
}

// StatusRemoved is a service whose manifest is gone but whose record, and
// history, the store still holds (#32). Nothing supervises it: `outpost
// remove` clears it, and restoring the manifest brings it back. It covers a
// manifest deleted while the daemon was down too, which the loop never saw
// go; an instance ID such a row still carries may be a process that outlived
// that daemon, so it is reported rather than hidden.
const StatusRemoved = "removed"

// listLocked builds the status list. Reconcile-loop goroutine only.
func (s *Supervisor) listLocked() []ServiceStatus {
	var out []ServiceStatus
	declared := map[string]bool{}

	for _, svc := range s.servicesLocked() {
		declared[svc.Name] = true
		out = append(out, s.statusOf(svc.Name))
	}

	// Surface stale rows so a service removed from the manifest but still
	// recorded is visible rather than silently missing.
	records, err := s.store.ListServices()
	if err != nil {
		return out
	}
	for _, rec := range records {
		if rec.Name == "" || declared[rec.Name] {
			continue
		}
		out = append(out, ServiceStatus{
			Name:         rec.Name,
			Runtime:      rec.Runtime,
			Status:       StatusRemoved,
			Desired:      rec.Desired,
			Halted:       rec.Halted,
			InstanceID:   rec.InstanceID,
			RestartCount: rec.RestartCount,
		})
	}
	return out
}

// Tailnet states. The first three are the node's own; the last two say why
// a service has none.
const (
	TailnetOn         = "on"
	TailnetStarting   = "starting"
	TailnetNeedsLogin = "needs-login"
	// TailnetNone is a service with no node right now: one that isn't
	// running, or that the daemon couldn't put on the tailnet.
	TailnetNone = "none"
	// TailnetOff is Tailscale turned off in config.toml.
	TailnetOff = "off"
)

// TailnetStatus is how a service's Tailscale node is doing.
type TailnetStatus struct {
	State string `json:"state"`
	// Host is the node's DNS name once it is on, which can differ from the
	// tailscale_name asked for when that name was taken.
	Host string `json:"host,omitempty"`
	// LoginURL is where to authorise a node that needs a login.
	LoginURL string `json:"login_url,omitempty"`
	// Error is why the last attempt to bring the node up failed.
	Error string `json:"error,omitempty"`
	// Funnel is how the node's Funnel listener is doing, for a service
	// with funnel = true: FunnelOn, FunnelStarting or FunnelUnavailable,
	// with FunnelError saying why it's unavailable. "" otherwise.
	Funnel      string `json:"funnel,omitempty"`
	FunnelError string `json:"funnel_error,omitempty"`
}

// Funnel states, as TailnetStatus reports them.
const (
	FunnelStarting    = "starting"
	FunnelOn          = "on"
	FunnelUnavailable = "unavailable"
)

// TailnetSummary says how s is doing on the tailnet, in a few words for a
// table: the name it has there, or what its node is doing. "" when it has
// no node, which tables show as "-".
func (s ServiceStatus) TailnetSummary() string {
	t := s.Tailnet
	if t == nil {
		// No tailscale_name, or a daemon too old to say more.
		return s.TailscaleName
	}
	switch t.State {
	case TailnetOn:
		// The node's own name, which is tailscale_name with -1 appended if
		// that was taken.
		if host, _, _ := strings.Cut(t.Host, "."); host != "" {
			return host
		}
		return s.TailscaleName
	case TailnetNeedsLogin:
		return "needs login"
	case TailnetStarting:
		if t.Error != "" {
			return "retrying"
		}
		return "starting"
	}
	return ""
}

// TailnetDetail says the same at more length, for a detail view.
func (s ServiceStatus) TailnetDetail() string {
	t, name := s.Tailnet, s.TailscaleName
	if t == nil {
		return name
	}
	switch t.State {
	case TailnetOn:
		if t.Host != "" {
			return t.Host
		}
		return name
	case TailnetNeedsLogin:
		return name + " (needs login)"
	case TailnetStarting:
		if t.Error != "" {
			return name + " (starting; last attempt: " + t.Error + ")"
		}
		return name + " (starting)"
	case TailnetOff:
		return name + " (Tailscale is off in config.toml)"
	}
	// No node: the service isn't running, or attaching it failed, which
	// the recent events say.
	return name + " (not on the tailnet)"
}

// Status reports one service's detail.
func (s *Supervisor) Status(ctx context.Context, name string) (ServiceStatus, error) {
	v, err := s.submit(ctx, func(s *Supervisor) (any, error) {
		if _, ok := s.desired[name]; !ok {
			if _, found, _ := s.store.GetService(name); !found {
				return nil, fmt.Errorf("no such service %q", name)
			}
		}
		return s.statusOf(name), nil
	})
	if err != nil {
		return ServiceStatus{}, err
	}
	return v.(ServiceStatus), nil
}

// tailnetOf asks the router how svc's node is doing. A router that can't
// say leaves it nil, as for a service with no node to ask about.
func (s *Supervisor) tailnetOf(svc *manifest.Service) *TailnetStatus {
	if svc.TailscaleName == "" {
		return nil
	}
	if s.tailnet == nil {
		return &TailnetStatus{State: TailnetOff}
	}
	r, ok := s.tailnet.(TailnetReporter)
	if !ok {
		return nil
	}
	if ts, ok := r.TailnetStatus(svc.Name); ok {
		return &ts
	}
	return &TailnetStatus{State: TailnetNone}
}

// statusOf merges the manifest, the in-memory supervision state and the store.
// Reconcile-loop goroutine only.
func (s *Supervisor) statusOf(name string) ServiceStatus {
	st := ServiceStatus{Name: name}

	if svc, ok := s.desired[name]; ok {
		st.Runtime = svc.Runtime
		st.Port = svc.Port
		st.TailscaleName = svc.TailscaleName
		st.Visibility = svc.VisibilityOrDefault()
		st.Tailnet = s.tailnetOf(svc)
		st.Healthcheck = svc.Healthcheck
		st.Storage = svc.ExpandStorage()
		st.RestartPolicy = svc.RestartPolicy
		st.Backoff = int(svc.BackoffSeconds)
		st.Title = svc.Title
		st.Description = svc.Description
		st.Subdomain = svc.Subdomain
		st.Hostname = svc.Hostname
		st.Allow = svc.Allow
		st.Hidden = svc.Hidden
		st.Source = svc.Source
		st.Release = svc.Release
		st.PublicPaths = svc.PublicPaths
		st.MCPPath = svc.MCPPath
		st.MCP = svc.MCP
		if svc.MCPGateway.IsSet() {
			m := svc.MCPGateway
			st.MCPGateway = &m
		}
		st.Funnel = svc.Funnel
		st.MCPFunnel = svc.MCPFunnel
		if m, ok := s.fromManifest[name]; ok {
			st.FromPortal, st.ManifestFunnel, st.ManifestPublicPaths = true, m.funnel, m.publicPaths
		}
		if m, ok := s.fromManifestMCP[name]; ok {
			st.MCPFromPortal, st.ManifestMCPFunnel = true, m
		}
		if m, ok := s.fromManifestAllow[name]; ok {
			st.AllowFromPortal, st.ManifestAllow = true, m
		}
		s.addRelease(&st, svc)
		s.addBackups(&st)
	}
	if rec, found, err := s.store.GetService(name); err == nil && found {
		st.Status = rec.Status
		st.Desired = rec.Desired
		st.Halted = rec.Halted
		st.InstanceID = rec.InstanceID
		st.RestartCount = rec.RestartCount
		st.LastStartedAt = rec.LastStartedAt
	}
	if tracked, ok := s.tracked[name]; ok {
		st.NextAttempt = tracked.nextAttempt
	}
	if _, declared := s.desired[name]; !declared {
		st.Status = StatusRemoved
	} else if st.Status == StatusRemoved {
		// Its manifest is back, and the next reconcile will record what it
		// is really doing; until then it is not running.
		st.Status = string(runtime.StatusStopped)
	}
	if st.Status == "" {
		st.Status = "unknown"
	}
	if st.Desired == "" {
		st.Desired = "running"
	}
	return st
}

// StartService clears any halt and reconciles the service up.
func (s *Supervisor) StartService(ctx context.Context, name string) error {
	return s.mutate(ctx, name, func(s *Supervisor) error {
		return s.store.SetDesired(name, desiredRunning)
	})
}

// StopService stops a service and records that it should stay stopped.
func (s *Supervisor) StopService(ctx context.Context, name string) error {
	return s.mutate(ctx, name, func(s *Supervisor) error {
		return s.store.SetDesired(name, desiredStopped)
	})
}

// RestartService stops and starts a service.
func (s *Supervisor) RestartService(ctx context.Context, name string) error {
	return s.mutate(ctx, name, func(s *Supervisor) error {
		return s.store.RequestRestart(name)
	})
}

// mutate records intent for a declared service, then reconciles immediately so
// the caller sees the effect rather than waiting out a tick.
func (s *Supervisor) mutate(ctx context.Context, name string, fn func(*Supervisor) error) error {
	_, err := s.submit(ctx, func(s *Supervisor) (any, error) {
		if _, ok := s.desired[name]; !ok {
			return nil, s.undeclared(name)
		}
		if err := fn(s); err != nil {
			return nil, err
		}
		// What was asked for is in the list too, whether or not the
		// reconcile below gets as far as persisting anything.
		defer s.changes.notify()
		s.reconcileService(ctx, s.desired[name])
		return nil, nil
	})
	return err
}

// undeclared is the error for acting on a service with no manifest: a removed
// one gets told how to bring it back or clear it, rather than "no such
// service" for something `outpost list` is showing. Reconcile-loop goroutine
// only.
func (s *Supervisor) undeclared(name string) error {
	if _, found, _ := s.store.GetService(name); found {
		return fmt.Errorf("%s was removed: its manifest is gone. Restore the manifest to run it again, or clear it with `outpost remove %s`", name, name)
	}
	return fmt.Errorf("no such service %q", name)
}

// Forget clears what the daemon remembers of a service whose manifest is gone:
// its row and its events. It re-reads the manifests first, so one deleted a
// moment ago counts as gone and its service is stopped before it is forgotten.
// A service that is still declared is refused, since deleting the manifest is
// what removes it.
func (s *Supervisor) Forget(ctx context.Context, name string) error {
	_, err := s.submit(ctx, func(s *Supervisor) (any, error) {
		if _, err := s.reloadLocked(ctx); err != nil {
			return nil, fmt.Errorf("the manifests could not be reloaded, so %s cannot be cleared yet: %w", name, err)
		}
		if _, ok := s.desired[name]; ok {
			return nil, fmt.Errorf("%s is still declared; delete its manifest to remove it", name)
		}
		st, tracked := s.tracked[name]
		rec, found, err := s.store.GetService(name)
		if err != nil {
			return nil, err
		}
		if !found && !tracked {
			return nil, fmt.Errorf("no such service %q", name)
		}
		// A row this daemon never ran, left by one that died, may name a
		// process that outlived it. ReclaimOrphans won't kill on a PID alone
		// without the manifest's binary to match, so the row is the only
		// trace of it: keep it until the operator has looked.
		if pid, err := strconv.Atoi(rec.InstanceID); !tracked && err == nil && pid > 1 && pidAlive(pid) {
			return nil, fmt.Errorf("%s was last recorded running as pid %d, and that process is still alive. "+
				"Without its manifest Outpost cannot tell whether it is the old service; stop it yourself if it is, then run `outpost remove %s` again",
				name, pid, name)
		}
		// Only stop it: an event and a removed row written here would be
		// deleted on the next line.
		if tracked {
			s.stopUndeclaredLocked(ctx, name, st)
		}
		// The row leaving the list is a change, though nothing is persisted.
		defer s.changes.notify()
		if err := s.store.DeleteService(name); err != nil {
			return nil, err
		}
		if s.onForget != nil {
			s.onForget(name)
		}
		return nil, nil
	})
	return err
}

// ApplyNow reloads the manifests and reconciles, reporting the resulting set.
func (s *Supervisor) ApplyNow(ctx context.Context) ([]ServiceStatus, error) {
	v, err := s.submit(ctx, func(s *Supervisor) (any, error) {
		if err := s.applyLocked(ctx); err != nil {
			return nil, err
		}
		s.tickLocked(ctx)
		return s.listLocked(), nil
	})
	if err != nil {
		return nil, err
	}
	return v.([]ServiceStatus), nil
}

// Events returns recent activity, newest first. An empty service means all.
func (s *Supervisor) Events(ctx context.Context, service string, limit int) ([]EventRecord, error) {
	v, err := s.submit(ctx, func(s *Supervisor) (any, error) {
		events, err := s.store.Events(service, limit)
		if err != nil {
			return nil, err
		}
		out := make([]EventRecord, 0, len(events))
		for _, e := range events {
			out = append(out, EventRecord{Service: e.Service, Kind: e.Kind, Message: e.Message, At: e.At})
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	return v.([]EventRecord), nil
}

// RecordEvent adds an entry to the activity feed from outside the loop, as
// the gateway does for sign-ins. Like every write here, it runs on the loop,
// and a failed write is logged there rather than returned.
func (s *Supervisor) RecordEvent(ctx context.Context, service, kind, message string) error {
	_, err := s.submit(ctx, func(s *Supervisor) (any, error) {
		s.event(service, kind, message)
		return nil, nil
	})
	return err
}

// EventRecord is one activity-feed entry as reported to clients.
type EventRecord struct {
	Service string    `json:"service"`
	Kind    string    `json:"kind"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
}
