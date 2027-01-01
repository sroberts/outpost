package gateway

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sroberts/outpost/internal/config"
	"github.com/sroberts/outpost/internal/manifest"
)

// routeRefresh is how often the route table is rebuilt from the supervisor.
// Requests read the table and never wait on the reconcile loop, so a new
// service is reachable within this long of being applied.
const routeRefresh = 2 * time.Second

// route is one service the gateway can send traffic to.
type route struct {
	Name   string
	Port   int
	Status string
	// Host is the service's own address on the tailnet, when it has one;
	// the app is then served there rather than at Addr.
	Host string
	// Addr is the host name the gateway serves the app at: the manifest's
	// hostname, or <subdomain>.<domain> with the subdomain defaulting to
	// the service name.
	Addr string

	// What the catalog shows and checks, from the manifest.
	Title       string
	Description string
	Hidden      bool
	Allow       []string
	PublicPaths []string
	Source      string
	Release     string
	MCPPath     string // where the app serves MCP; "" if it doesn't say
	// MCP is whether the manifest says the app serves MCP at all.
	MCP bool
	// MCPGateway is the manifest's [mcp_gateway]: what /mcp offers of the
	// app. The zero value offers everything.
	MCPGateway manifest.MCPGateway
	// Funnel is whether PublicPaths are meant to be answered from the
	// internet, and FunnelState whether the node says they are.
	Funnel      bool
	FunnelState string
	FunnelError string
	// MCPFunnel is whether the public listener answers MCPPath, for internet
	// access tokens scoped to this app.
	MCPFunnel bool
	// MCPFromPortal says MCPFunnel was set on the portal's Internet access
	// page, over the manifest's ManifestMCPFunnel.
	MCPFromPortal, ManifestMCPFunnel bool
	// AllowFromPortal says Allow was set under the app's Manage menu, over
	// the manifest's ManifestAllow (empty: everyone).
	AllowFromPortal bool
	ManifestAllow   []string
	// FromPortal says Funnel and PublicPaths were set on the portal's
	// Internet access page, over the manifest's ManifestFunnel and
	// ManifestPublicPaths.
	FromPortal          bool
	ManifestFunnel      bool
	ManifestPublicPaths []string
	TailscaleName       string
	// GatewayOnly says the app has no tailnet node, by its manifest's
	// visibility, so it's served at Addr alone.
	GatewayOnly bool

	// What the supervisor says, for explaining a service that isn't up.
	Desired      string
	Halted       bool
	RestartCount int
	NextAttempt  time.Time

	// The newest backup, for an admin's Back up prompt, and why scheduled
	// backups look overdue, if they do.
	LastBackup     time.Time
	LastBackupSize int64
	BackupOverdue  string
}

type routeTable struct {
	mu     sync.RWMutex
	byName map[string]route
	byHost map[string]string // tailnet host to service name
	sorted []route
	// skipped names services that can't be routed, so each is logged once.
	skipped map[string]bool
}

func (t *routeTable) get(name string) (route, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	r, ok := t.byName[name]
	return r, ok
}

// forHost is the service whose tailnet address host is.
func (t *routeTable) forHost(host string) (route, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	name, ok := t.byHost[host]
	if !ok {
		return route{}, false
	}
	r, ok := t.byName[name]
	return r, ok
}

func (t *routeTable) all() []route {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return append([]route(nil), t.sorted...)
}

// refreshRoutes rebuilds the table through the supervisor's public API. On
// an error the old table stays: a slow tick shouldn't take every app down.
func (g *Gateway) refreshRoutes(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	list, err := g.services.List(ctx)
	if err != nil {
		if ctx.Err() == nil {
			g.lg("err", err).Warnf("gateway: refresh routes: %v", err)
		}
		return
	}
	// Before the table's lock: waiting takes these two the other way round.
	g.updateState.takeDaemonChecks(list)

	var hosts map[string]string
	if g.tailnetHosts != nil {
		hosts = g.tailnetHosts()
	}

	byName := make(map[string]route, len(list))
	byHost := map[string]string{}
	var sorted []route
	g.routes.mu.Lock()
	defer g.routes.mu.Unlock()
	if g.routes.skipped == nil {
		g.routes.skipped = map[string]bool{}
	}
	for _, s := range list {
		// Port 0 is a row the state store remembers for a service that is
		// no longer declared.
		if s.Port == 0 {
			continue
		}
		if !config.ValidLabel(s.Name) {
			if !g.routes.skipped[s.Name] {
				g.routes.skipped[s.Name] = true
				g.lg("service", s.Name).Warnf("gateway: %q isn't a valid DNS label (a-z, 0-9, '-', at most 63), so it has no address on the gateway; rename the service to route it", s.Name)
			}
			continue
		}
		r := route{
			Name: s.Name, Port: s.Port, Status: s.Status,
			Title: s.Title, Description: s.Description, Hidden: s.Hidden,
			Allow: s.Allow, PublicPaths: s.PublicPaths, MCPPath: s.MCPPath, MCP: s.MCP, Source: s.Source, Release: s.Release,
			Desired: s.Desired, Halted: s.Halted, RestartCount: s.RestartCount, NextAttempt: s.NextAttempt,
			Funnel: s.Funnel, MCPFunnel: s.MCPFunnel, FromPortal: s.FromPortal, ManifestFunnel: s.ManifestFunnel,
			ManifestPublicPaths: s.ManifestPublicPaths, TailscaleName: s.TailscaleName,
			MCPFromPortal: s.MCPFromPortal, ManifestMCPFunnel: s.ManifestMCPFunnel,
			AllowFromPortal: s.AllowFromPortal, ManifestAllow: s.ManifestAllow,
			GatewayOnly: s.Visibility == manifest.VisibilityGateway,
			LastBackup:  s.LastBackup, LastBackupSize: s.LastBackupSize, BackupOverdue: s.BackupOverdue,
		}
		if s.MCPGateway != nil {
			r.MCPGateway = *s.MCPGateway
		}
		if t := s.Tailnet; t != nil {
			r.FunnelState, r.FunnelError = t.Funnel, t.FunnelError
		}
		r.Addr = s.Hostname
		if r.Addr == "" {
			sub := s.Subdomain
			if sub == "" {
				sub = s.Name
			}
			r.Addr = sub + "." + g.domain
		}
		if other, taken := byHost[r.Addr]; taken {
			// Validation catches two manifests naming one address, but not a
			// hostname that happens to equal another app's subdomain address.
			key := "addr:" + s.Name
			if !g.routes.skipped[key] {
				g.routes.skipped[key] = true
				g.lg("service", s.Name).Warnf("gateway: %s and %s both want %s; only %s is served there", other, s.Name, r.Addr, other)
			}
			continue
		}
		byHost[r.Addr] = s.Name
		// A gateway-only app never takes a tailnet host, even one a stale
		// node still reports: that would be a way in it was declared without.
		if h := strings.ToLower(hosts[s.Name]); h != "" && !r.GatewayOnly {
			// A node's name comes from Tailscale, not the manifests, so
			// nothing has checked it against the addresses already taken;
			// overwriting one would hand another app's traffic to this one.
			if other, taken := byHost[h]; taken && other != s.Name {
				key := "host:" + s.Name
				if !g.routes.skipped[key] {
					g.routes.skipped[key] = true
					g.lg("service", s.Name).Warnf("gateway: %s and %s both want %s; only %s is served there", other, s.Name, h, other)
				}
			} else {
				r.Host = h
				byHost[h] = s.Name
			}
		}
		g.warnUnknownAllow(s.Name, s.Allow)
		byName[s.Name] = r
		sorted = append(sorted, r)
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	g.routes.byName = byName
	g.routes.byHost = byHost
	g.routes.sorted = sorted
}

func (g *Gateway) keepRoutesFresh(ctx context.Context) {
	t := time.NewTicker(routeRefresh)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			g.refreshRoutes(ctx)
			g.noteSelfUpdate()
		}
	}
}

// Status is what `outpost gateway status` shows. Tailnet is whether
// services on the tailnet are served at their own tailnet address rather
// than <name>.<domain>.
type Status struct {
	Listen    string        `json:"listen"`
	PublicURL string        `json:"public_url"`
	Domain    string        `json:"domain"`
	TLS       bool          `json:"tls"`
	Routes    []RouteStatus `json:"routes"`
	Tailnet   bool          `json:"tailnet,omitempty"`
	// Node is the portal's own tailnet node, when it has one.
	Node *PortalNode `json:"node,omitempty"`
	// Require2FA is [gateway] require_2fa: everyone needs a security key.
	Require2FA bool `json:"require_2fa,omitempty"`
	// Portal is the portal's name, which emailed links are signed with.
	Portal string `json:"portal,omitempty"`
	// MCP is the merged MCP endpoint, /mcp; nil with it off.
	MCP *MCPGatewayStatus `json:"mcp,omitempty"`
}

// RouteStatus is one routed service.
type RouteStatus struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Port   int    `json:"port"`
	Status string `json:"status"`
	// MCP is the app's MCP endpoints and its place in /mcp; nil for an app
	// that says nothing about MCP.
	MCP *RouteMCP `json:"mcp,omitempty"`
}

// Status reports the gateway's addresses and the services it routes.
func (g *Gateway) Status() Status {
	st := Status{
		Listen:    g.Addr(),
		PublicURL: g.portalOrigin,
		Domain:    g.domain,
		TLS:       g.cfg.TLSCert != "",
		Tailnet:   g.tailnetHosts != nil,
		Routes:    []RouteStatus{},
		Node:      g.portalNode(),

		Require2FA: g.cfg.Require2FA,
		Portal:     g.cfg.PortalName(),
		MCP:        g.mcpStatus(),
	}
	for _, rt := range g.routes.all() {
		st.Routes = append(st.Routes, RouteStatus{
			Name:   rt.Name,
			URL:    g.appOrigin(rt.Name),
			Port:   rt.Port,
			Status: rt.Status,
			MCP:    g.routeMCP(rt),
		})
	}
	return st
}
