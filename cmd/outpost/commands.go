package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/sroberts/outpost/internal/ipc"
	"github.com/sroberts/outpost/internal/manifest"
	"github.com/sroberts/outpost/internal/supervisor"
)

// client returns an IPC client for this Outpost root.
func (a *app) client() *ipc.Client { return ipc.NewClient(a.socketPath()) }

// errNoDaemon explains how to get one running.
func errNoDaemon() error {
	return errors.New("no outpost daemon is running; start one with `outpost serve` (or `outpost install` to run it under launchd)")
}

// cmdApply reconciles running state to the manifests (§12).
//
// Manifest validation is a pure function of the files on disk, so it runs
// locally either way; everything about *running* state goes through the daemon.
func (a *app) cmdApply(args []string) error {
	fs := flag.NewFlagSet("apply", flag.ContinueOnError)
	fs.SetOutput(a.err)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := a.ensureLayout(); err != nil {
		return err
	}

	services, err := a.validateManifests()
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "%d service(s) valid:\n", len(services))
	for _, svc := range services {
		fmt.Fprintf(a.out, "  %-20s %-9s port %d\n", svc.Name, svc.Runtime, svc.Port)
	}
	for _, w := range manifest.Warnings(services, a.manifestOptions(a.config.TailscaleEnabled())) {
		fmt.Fprintf(a.err, "warning: %v\n", w)
	}

	c := a.client()
	if !c.Available() {
		fmt.Fprintln(a.out, "\nNo daemon is running: nothing is being supervised.")
		fmt.Fprintln(a.out, "Start one with `outpost serve`.")
		return nil
	}

	applied, err := c.Apply()
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "\nreconciled %d service(s):\n", len(applied))
	return writeTable(a.out, applied)
}

// validateManifests loads and checks the manifest set, failing loudly rather
// than half-applying (§5).
func (a *app) validateManifests() ([]*manifest.Service, error) {
	services, err := manifest.LoadDir(a.servicesDir())
	if err != nil {
		return nil, err
	}
	opts := a.manifestOptions(a.config.TailscaleEnabled())
	if errs := manifest.ValidateWith(services, opts); len(errs) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "%d manifest error(s):", len(errs))
		for _, e := range errs {
			fmt.Fprintf(&b, "\n  - %v", e)
		}
		return nil, errors.New(b.String())
	}
	for _, svc := range services {
		if svc.Runtime == "container" {
			return nil, fmt.Errorf("%s: runtime = \"container\" is not implemented yet (spec §9)", svc.Name)
		}
		if err := svc.EnsureStorage(); err != nil {
			return nil, err
		}
	}
	return services, nil
}

// cmdList prints the status table.
func (a *app) cmdList(args []string) error {
	c := a.client()
	if !c.Available() {
		// No daemon means no running state to report. Show what is declared so
		// the command is still useful, clearly marked as not-observed.
		services, err := manifest.LoadDir(a.servicesDir())
		if err != nil {
			return err
		}
		if len(services) == 0 {
			fmt.Fprintf(a.out, "No services declared in %s\n", a.servicesDir())
			return nil
		}
		fmt.Fprintln(a.err, "warning: no daemon running; showing declared services only")
		rows := make([]supervisor.ServiceStatus, 0, len(services))
		for _, svc := range services {
			rows = append(rows, supervisor.ServiceStatus{
				Name: svc.Name, Runtime: svc.Runtime, Status: "unknown",
				Port: svc.Port, TailscaleName: svc.TailscaleName, Visibility: svc.VisibilityOrDefault(),
			})
		}
		return writeTable(a.out, rows)
	}

	services, err := c.List()
	if err != nil {
		return err
	}
	a.warnConfigChanged(c)
	if len(services) == 0 {
		fmt.Fprintf(a.out, "No services declared in %s\n", a.servicesDir())
		return nil
	}
	return writeTable(a.out, services)
}

func writeTable(w io.Writer, services []supervisor.ServiceStatus) error {
	// The UPDATE column only appears with something to say, and goes last, so
	// anything reading the other columns by position keeps working.
	updates := false
	for _, s := range services {
		updates = updates || s.UpdateAvailable
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprint(tw, "NAME\tRUNTIME\tSTATUS\tUPTIME\tRESTARTS\tTAILSCALE\tVISIBILITY")
	if updates {
		fmt.Fprint(tw, "\tUPDATE")
	}
	fmt.Fprintln(tw)
	for _, s := range services {
		status := s.Status
		if s.Halted {
			status += " (halted)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\t%s",
			s.Name, orDash(s.Runtime), status, uptime(s), s.RestartCount, orDash(s.TailnetSummary()), orDash(s.Visibility))
		switch {
		case s.UpdateAvailable:
			fmt.Fprintf(tw, "\t%s available", s.LatestRelease)
		case updates:
			fmt.Fprint(tw, "\t-")
		}
		fmt.Fprintln(tw)
	}
	return tw.Flush()
}

// cmdStatus prints the detail view for one service.
func (a *app) cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(a.err)
	limit := fs.Int("events", 10, "number of recent events to show")
	name, err := parseServiceCommand(fs, "status", args)
	if err != nil {
		return err
	}

	c := a.client()
	if !c.Available() {
		return errNoDaemon()
	}
	st, err := c.Status(name)
	if err != nil {
		return err
	}
	a.warnConfigChanged(c)

	fmt.Fprintf(a.out, "%s\n", st.Name)
	fmt.Fprintf(a.out, "  status:        %s\n", st.Status)
	if st.Halted {
		fmt.Fprintf(a.out, "  halted:        yes (not being restarted; `outpost start %s` resumes it)\n", name)
	}
	if st.Desired != "" && st.Desired != "running" {
		fmt.Fprintf(a.out, "  desired:       %s\n", st.Desired)
	}
	if st.Runtime != "" {
		fmt.Fprintf(a.out, "  runtime:       %s\n", st.Runtime)
		fmt.Fprintf(a.out, "  port:          %d\n", st.Port)
		fmt.Fprintf(a.out, "  healthcheck:   %s\n", st.Healthcheck)
		fmt.Fprintf(a.out, "  storage:       %s\n", st.Storage)
		if st.TailscaleName != "" {
			fmt.Fprintf(a.out, "  tailscale:     %s\n", st.TailnetDetail())
		}
		if st.Visibility != "" {
			fmt.Fprintf(a.out, "  visibility:    %s\n", st.Visibility)
		}
		if t := st.Tailnet; t != nil && t.LoginURL != "" {
			fmt.Fprintf(a.out, "  login:         %s\n", t.LoginURL)
			fmt.Fprintln(a.out, "                 open it to add this node to your tailnet, or set an auth key with `outpost config --authkey`")
		}
		if len(st.PublicPaths) > 0 || st.Funnel {
			from := ""
			if st.FromPortal {
				from = " (set on the portal's Internet access page, over the manifest)"
			}
			fmt.Fprintf(a.out, "  public paths:  %s%s\n", strings.Join(st.PublicPaths, ", "), from)
			fmt.Fprintf(a.out, "  funnel:        %s\n", funnelLine(st))
		}
		if st.MCPFunnel || st.MCPFromPortal {
			from := ""
			if st.MCPFromPortal {
				from = " (set on the portal's Internet access page, over the manifest)"
			}
			fmt.Fprintf(a.out, "  mcp funnel:    %s%s\n", mcpFunnelLine(st), from)
		}
		if st.MCPPath != "" || st.MCP {
			// Only the gateway knows the portal's addresses and /mcp; with
			// it off there's nothing to add to the manifest's own fields.
			if gw, err := c.GatewayStatus(); err == nil {
				if line := mcpLine(st.Name, &gw); line != "" {
					fmt.Fprintf(a.out, "  mcp:           %s\n", line)
				}
			}
		}
		fmt.Fprintf(a.out, "  restart:       %s (backoff %ds)\n", st.RestartPolicy, st.Backoff)
		if st.Source != "" {
			fmt.Fprintf(a.out, "  installed:     %s from %s\n", orDash(st.Release), st.Source)
			fmt.Fprintf(a.out, "  available:     %s\n", availableLine(st))
		}
	} else {
		fmt.Fprintln(a.out, "  (no manifest: this service is no longer declared)")
	}
	if st.InstanceID != "" {
		fmt.Fprintf(a.out, "  instance:      %s\n", st.InstanceID)
	}
	fmt.Fprintf(a.out, "  restarts:      %d\n", st.RestartCount)
	if !st.LastStartedAt.IsZero() {
		fmt.Fprintf(a.out, "  last started:  %s (%s ago)\n",
			st.LastStartedAt.Format(time.RFC3339), truncateDur(time.Since(st.LastStartedAt)))
	}
	if !st.NextAttempt.IsZero() && st.NextAttempt.After(time.Now()) {
		fmt.Fprintf(a.out, "  next attempt:  in %s\n", truncateDur(time.Until(st.NextAttempt)))
	}
	if st.Runtime != "" {
		for _, line := range a.backupLines(st) {
			fmt.Fprintln(a.out, line)
		}
	}

	events, err := c.Events(name, *limit)
	if err != nil {
		return err
	}
	if len(events) > 0 {
		fmt.Fprintln(a.out, "\n  recent events:")
		for _, e := range events {
			fmt.Fprintf(a.out, "    %s  %-12s %s\n", e.At.Format("15:04:05"), e.Kind, e.Message)
		}
	}
	return nil
}

// availableLine is what `status` says about a newer release: what the daemon
// last found, how old that is, and whether it has since failed to ask again.
func availableLine(st supervisor.ServiceStatus) string {
	var line string
	switch {
	case st.ReleaseCheckedAt.IsZero() && st.ReleaseCheckError == "":
		return "not checked yet"
	case st.ReleaseCheckedAt.IsZero():
		return "unknown; the check failed: " + st.ReleaseCheckError
	case st.UpdateAvailable:
		line = fmt.Sprintf("%s; `outpost update %s` installs it", st.LatestRelease, st.Name)
	case st.ReleaseNote != "":
		line = "nothing to install. " + st.ReleaseNote
	default:
		line = "nothing newer"
	}
	line += fmt.Sprintf(" (checked %s ago)", truncateDur(time.Since(st.ReleaseCheckedAt)))
	if st.ReleaseCheckError != "" {
		line += "; the latest check failed: " + st.ReleaseCheckError
	}
	return line
}

// cmdStart, cmdStop and cmdRestart act on the running daemon.
func (a *app) cmdStart(args []string) error {
	return a.control("start", args, (*ipc.Client).Start)
}

func (a *app) cmdStop(args []string) error {
	return a.control("stop", args, (*ipc.Client).Stop)
}

func (a *app) cmdRestart(args []string) error {
	return a.control("restart", args, (*ipc.Client).Restart)
}

func (a *app) control(verb string, args []string, fn func(*ipc.Client, string) (string, error)) error {
	fs := flag.NewFlagSet(verb, flag.ContinueOnError)
	fs.SetOutput(a.err)
	name, err := parseServiceCommand(fs, verb, args)
	if err != nil {
		return err
	}

	c := a.client()
	if !c.Available() {
		return errNoDaemon()
	}
	msg, err := fn(c, name)
	if err != nil {
		return err
	}
	fmt.Fprintln(a.out, msg)
	return nil
}

// --- helpers ---

// parseServiceCommand parses a command that takes one service name, allowing
// flags on either side of it.
//
// Go's flag package stops at the first non-flag argument, and simply taking the
// first argument that does not start with "-" would swallow a flag's value
// ("status --events 20 web" would treat 20 as the service). Parsing in rounds
// handles both orders correctly.
func parseServiceCommand(fs *flag.FlagSet, verb string, args []string) (string, error) {
	var positional []string
	rest := args

	for {
		if err := fs.Parse(rest); err != nil {
			return "", err
		}
		if fs.NArg() == 0 {
			break
		}
		positional = append(positional, fs.Arg(0))
		rest = fs.Args()[1:]
	}

	switch len(positional) {
	case 0:
		return "", fmt.Errorf("%s: a service name is required", verb)
	case 1:
		return positional[0], nil
	default:
		return "", fmt.Errorf("%s: unexpected argument %q", verb, positional[1])
	}
}

// parseOptionalService is parseServiceCommand for commands where the service
// name may be omitted to mean "all services".
func parseOptionalService(fs *flag.FlagSet, verb string, args []string) ([]string, error) {
	var positional []string
	rest := args

	for {
		if err := fs.Parse(rest); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			break
		}
		positional = append(positional, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	return positional, nil
}

func uptime(s supervisor.ServiceStatus) string {
	if s.Status != "running" || s.LastStartedAt.IsZero() {
		return "-"
	}
	return truncateDur(time.Since(s.LastStartedAt))
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func truncateDur(d time.Duration) string {
	if d < time.Minute {
		return d.Truncate(time.Second).String()
	}
	if d < time.Hour {
		return d.Truncate(time.Minute).String()
	}
	return d.Truncate(time.Hour).String()
}

// mcpFunnelLine says whether the internet reaches a service's MCP endpoint,
// and at what address. Only an internet access token for the service gets in,
// so the line says that too.
func mcpFunnelLine(st supervisor.ServiceStatus) string {
	if !st.MCPFunnel {
		return "off (only the tailnet reaches its MCP endpoint)"
	}
	t := st.Tailnet
	switch {
	case t == nil || t.Funnel == "":
		return "on, once its node is up"
	case t.Funnel == supervisor.FunnelOn && t.Host != "":
		return "on: https://" + t.Host + st.MCPPath + " (internet access tokens only; `outpost token create <user> --internet --app " + st.Name + " --expires 90d`)"
	case t.Funnel == supervisor.FunnelUnavailable:
		return "unavailable: " + t.FunnelError
	}
	return "starting"
}

// funnelLine says whether the internet reaches a service's public paths, and
// at what addresses.
func funnelLine(st supervisor.ServiceStatus) string {
	if !st.Funnel {
		return "off (only the tailnet reaches the public paths)"
	}
	t := st.Tailnet
	switch {
	case t == nil || t.Funnel == "":
		return "on, once its node is up"
	case t.Funnel == supervisor.FunnelOn && t.Host != "":
		urls := make([]string, len(st.PublicPaths))
		for i, p := range st.PublicPaths {
			urls[i] = "https://" + t.Host + p
		}
		return "on: " + strings.Join(urls, ", ")
	case t.Funnel == supervisor.FunnelUnavailable:
		return "unavailable: " + t.FunnelError
	}
	return "starting"
}
