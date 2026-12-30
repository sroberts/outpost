package main

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/sroberts/outpost/internal/manifest"
)

// cmdAdd writes a new service manifest (§1: "CLI to add/remove/... services").
//
// It generates the file the operator would otherwise hand-write, picking a free
// port and sensible defaults, and validates the result against the rest of the
// declared set before writing anything.
func (a *app) cmdAdd(args []string) error {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	fs.SetOutput(a.err)
	binary := fs.String("binary", "", "path to the service executable (required)")
	port := fs.Int("port", 0, "port the service listens on (default: a free one)")
	storage := fs.String("storage", "", "storage directory (default: <home>/data/<name>)")
	tsName := fs.String("tailscale-name", "", "tailnet hostname (default: the service name)")
	health := fs.String("healthcheck", "/up", "healthcheck path")
	policy := fs.String("restart", "on-failure", `restart policy: on-failure, always or never`)
	argList := fs.String("args", "", "comma-separated arguments passed to the binary")
	envList := fs.String("env", "", "comma-separated KEY=VALUE pairs")
	mcp := fs.Bool("mcp", false, "the service exposes an MCP endpoint at /mcp")
	force := fs.Bool("force", false, "overwrite an existing manifest")
	dryRun := fs.Bool("print", false, "print the manifest instead of writing it")
	asName := fs.String("name", "", "service name (default: the repository name, when adding from a URL)")

	name, err := parseServiceCommand(fs, "add", args)
	if err != nil {
		return err
	}

	// A reference containing a slash is a repository, never a service name.
	if isRepoRef(name) {
		// Silently ignoring --binary here would install the release asset
		// while the operator believed their local build was being declared.
		if *binary != "" {
			return fmt.Errorf("add: --binary cannot be combined with a repository reference; "+
				"use `outpost add <name> --binary %s` to declare a local build", *binary)
		}
		return a.addFromRepo(name, addOptions{
			set:     flagsSet(fs),
			name:    *asName,
			port:    *port,
			storage: *storage,
			tsName:  *tsName,
			health:  *health,
			policy:  *policy,
			argList: *argList,
			envList: *envList,
			mcp:     *mcp,
			force:   *force,
			dryRun:  *dryRun,
		})
	}

	// --name only means anything when the name has to be derived from a
	// repository; accepting and ignoring it here would write a manifest under
	// the positional name while the operator believed they had renamed it.
	if flagsSet(fs)["name"] {
		return fmt.Errorf("add: --name applies to a repository reference; `outpost add %s` already names the service", name)
	}
	if *binary == "" {
		return fmt.Errorf("add: --binary is required, or give a GitHub repository URL instead")
	}
	if err := a.ensureLayout(); err != nil {
		return err
	}

	path := filepath.Join(a.servicesDir(), name+".toml")
	if _, err := os.Stat(path); err == nil && !*force && !*dryRun {
		return fmt.Errorf("%s already exists (use --force to overwrite)", path)
	}

	svc, err := a.buildService(name, *binary, *port, *storage, *tsName, *health, *policy, *argList, *envList, *mcp)
	if err != nil {
		return err
	}

	// Validate against everything else already declared, so a collision is
	// caught before the file lands rather than at the next apply.
	if err := a.validateAgainstExisting(svc, name); err != nil {
		return err
	}

	body := renderManifest(svc)
	if *dryRun {
		fmt.Fprint(a.out, body)
		return nil
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := svc.EnsureStorage(); err != nil {
		return err
	}

	fmt.Fprintf(a.out, "wrote %s\n", path)
	fmt.Fprintf(a.out, "  port %d · storage %s\n", svc.Port, svc.ExpandStorage())
	if c := a.client(); c.Available() {
		fmt.Fprintln(a.out, "\nThe running daemon will pick it up within one interval.")
	} else {
		fmt.Fprintln(a.out, "\nStart it with `outpost serve`.")
	}
	return nil
}

// buildService assembles the manifest from flags and defaults.
// defaultMCPPath is where a service added with --mcp, or from a descriptor
// with mcp = true, serves MCP: both are documented as /mcp. Writing it into
// the manifest is what lets the gateway route /mcp/<name>; mcp alone doesn't.
func defaultMCPPath(mcp bool) string {
	if mcp {
		return "/mcp"
	}
	return ""
}

func (a *app) buildService(name, binary string, port int, storage, tsName, health, policy, argList, envList string, mcp bool) (*manifest.Service, error) {
	if binary != "" {
		if resolved, err := exec.LookPath(binary); err == nil {
			binary = resolved
		} else {
			return nil, fmt.Errorf("binary %s: %w", binary, err)
		}
		if abs, err := filepath.Abs(binary); err == nil {
			binary = abs
		}
	}

	env, err := parseEnv(splitList(envList))
	if err != nil {
		return nil, err
	}
	if port == 0 {
		// OUTPOST_PORT is how a service is told its port, so an operator who
		// pins it has named the port. Allocating a different one instead would
		// guarantee the validation error that mismatch exists to raise.
		if pinned, ok := manifest.PortInEnv(env); ok {
			port = pinned
		}
	}
	if port == 0 {
		free, err := allocatePort()
		if err != nil {
			return nil, err
		}
		port = free
	}
	if storage == "" {
		storage = filepath.Join(a.home, "data", name)
	}
	// Only default a tailnet name when Tailscale is actually in use.
	if tsName == "" && a.config.TailscaleEnabled() {
		tsName = name
	}

	svc := &manifest.Service{
		Name:          name,
		Runtime:       "process",
		Binary:        binary,
		Port:          port,
		Storage:       storage,
		TailscaleName: tsName,
		Healthcheck:   health,
		RestartPolicy: policy,
		MCP:           mcp,
		MCPPath:       defaultMCPPath(mcp),
	}
	// A hand-written --storage may be relative; anchor it to the Outpost root
	// so it means the same thing here as it will once the daemon loads it.
	svc.SetRoot(a.home)
	if argList != "" {
		svc.Args = splitList(argList)
	}
	svc.Env = withOutpostPort(env, port)
	return svc, nil
}

// withOutpostPort adds OUTPOST_PORT to a generated manifest. The service spec
// has told service authors to support it since §1 was written; until now
// nothing set it, so a service that took the advice got nothing.
//
// An explicit value already in env is left alone rather than overwritten, so
// that a disagreement with the chosen port surfaces as a validation error
// naming both numbers instead of being silently papered over.
func withOutpostPort(env map[string]string, port int) map[string]string {
	if _, ok := env["OUTPOST_PORT"]; ok {
		return env
	}
	if env == nil {
		env = map[string]string{}
	}
	env["OUTPOST_PORT"] = strconv.Itoa(port)
	return env
}

// parseEnv turns KEY=VALUE pairs into a map.
func parseEnv(pairs []string) (map[string]string, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	env := map[string]string{}
	for _, pair := range pairs {
		k, v, ok := strings.Cut(pair, "=")
		if !ok {
			return nil, fmt.Errorf("--env %q is not KEY=VALUE", pair)
		}
		env[k] = v
	}
	return env, nil
}

// validateAgainstExisting checks the new service against the declared set.
func (a *app) validateAgainstExisting(svc *manifest.Service, name string) error {
	existing, err := manifest.LoadDir(a.servicesDir())
	if err != nil {
		return err
	}
	set := []*manifest.Service{svc}
	for _, other := range existing {
		if other.Name == name {
			continue // being replaced
		}
		set = append(set, other)
	}

	opts := a.manifestOptions(a.config.TailscaleEnabled())
	if errs := manifest.ValidateWith(set, opts); len(errs) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "the resulting manifest set would be invalid:")
		for _, e := range errs {
			fmt.Fprintf(&b, "\n  - %v", e)
		}
		return fmt.Errorf("%s", b.String())
	}
	return nil
}

// cmdRemove deletes a service manifest, and optionally its data.
func (a *app) cmdRemove(args []string) error {
	fs := flag.NewFlagSet("remove", flag.ContinueOnError)
	fs.SetOutput(a.err)
	purge := fs.Bool("purge", false, "also delete the service's storage directory and backups")
	yes := fs.Bool("yes", false, "do not ask for confirmation when purging")

	name, err := parseServiceCommand(fs, "remove", args)
	if err != nil {
		return err
	}

	path := filepath.Join(a.servicesDir(), name+".toml")
	svc, err := manifest.Load(path)
	// Load wraps the error, which os.IsNotExist does not see through.
	if errors.Is(err, os.ErrNotExist) {
		return a.removeUndeclared(name, *purge, *yes)
	}
	if err != nil {
		return err
	}

	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	fmt.Fprintf(a.out, "removed %s\n", path)

	// Left to the reconcile loop, the service would be stopped but its row
	// kept, marked removed (#32); removing it on purpose clears that too.
	// The daemon knows the service by the name the manifest declares, which
	// can differ from its filename (spec §5).
	if c := a.client(); c.Available() {
		if _, err := c.Forget(svc.Name); err != nil {
			fmt.Fprintf(a.err, "outpost: the daemon could not clear %s yet: %v\n", svc.Name, err)
			fmt.Fprintf(a.out, "Once that is sorted out, `outpost remove %s` clears its record.\n", svc.Name)
		} else {
			fmt.Fprintf(a.out, "The daemon stopped %s and cleared its record.\n", svc.Name)
		}
	} else {
		fmt.Fprintf(a.out, "No daemon is running; once one is, `outpost list` shows %s as removed until `outpost remove %s` clears it.\n", svc.Name, svc.Name)
	}

	if !*purge {
		fmt.Fprintf(a.out, "\nIts data is still at %s\n", svc.ExpandStorage())
		// Not "run remove --purge": the manifest that says where the data is
		// has just gone, so that command can no longer find it.
		fmt.Fprintln(a.out, "With its manifest gone, --purge can't find it now; delete it by hand if you want it gone.")
		return nil
	}
	// Backups are kept under the name the manifest declares, which can differ
	// from the filename this command was given.
	return a.purge(name, []string{svc.ExpandStorage(), filepath.Join(a.backupsDir(), svc.Name)}, *yes)
}

// removeUndeclared clears a service whose manifest is already gone, which the
// daemon keeps listing as removed (#32). Without the manifest Outpost cannot
// know where its storage was, so --purge can only take its backups.
func (a *app) removeUndeclared(name string, purge, yes bool) error {
	c := a.client()
	if !c.Available() {
		return fmt.Errorf("no service %q declared in %s (if its manifest was deleted by hand, the daemon still has its record: start the daemon and run this again)", name, a.servicesDir())
	}
	if _, err := c.Forget(name); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "cleared %s: its manifest was already gone, and the daemon no longer lists it\n", name)
	if !purge {
		return nil
	}
	fmt.Fprintln(a.out, "Its storage directory was named in the manifest, so Outpost cannot tell where it is; delete it by hand if you want it gone.")
	return a.purge(name, []string{filepath.Join(a.backupsDir(), name)}, yes)
}

// purge deletes a removed service's data. Backups may be the only other copy,
// so it confirms unless told not to.
func (a *app) purge(name string, dirs []string, yes bool) error {
	if !yes {
		fmt.Fprintf(a.out, "\nThis will permanently delete:\n  %s\n", strings.Join(dirs, "\n  "))
		fmt.Fprint(a.out, "Type the service name to confirm: ")
		var typed string
		// A read error leaves typed empty, which fails the comparison below —
		// a non-interactive stdin must not count as confirmation.
		_, _ = fmt.Fscanln(os.Stdin, &typed)
		if typed != name {
			return fmt.Errorf("not confirmed; data left in place")
		}
	}

	for _, dir := range dirs {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("remove %s: %w", dir, err)
		}
		fmt.Fprintf(a.out, "deleted %s\n", dir)
	}
	return nil
}

// renderManifest writes a service out as commented TOML.
func renderManifest(s *manifest.Service) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s — generated by `outpost add`\n", s.Name)
	fmt.Fprintf(&b, "name           = %s\n", tomlString(s.Name))
	fmt.Fprintf(&b, "runtime        = %s\n", tomlString(s.Runtime))
	fmt.Fprintf(&b, "binary         = %s\n", tomlString(s.Binary))
	if s.Source != "" {
		fmt.Fprintf(&b, "source         = %s\n", tomlString(s.Source))
	}
	if s.Release != "" {
		fmt.Fprintf(&b, "release        = %s\n", tomlString(s.Release))
	}
	if s.Verified {
		b.WriteString("verified       = true\n")
	}
	if len(s.Args) > 0 {
		fmt.Fprintf(&b, "args           = %s\n", tomlStrings(s.Args))
	}
	if len(s.Env) > 0 {
		fmt.Fprintf(&b, "env            = %s\n", tomlTable(s.Env))
	}
	fmt.Fprintf(&b, "port           = %d\n", s.Port)
	fmt.Fprintf(&b, "storage        = %s\n", tomlString(s.Storage))
	if s.TailscaleName != "" {
		fmt.Fprintf(&b, "tailscale_name = %s\n", tomlString(s.TailscaleName))
	}
	fmt.Fprintf(&b, "healthcheck    = %s\n", tomlString(s.Healthcheck))
	fmt.Fprintf(&b, "restart_policy = %s\n", tomlString(s.RestartPolicy))
	if s.MCP {
		b.WriteString("mcp            = true\n")
	}
	if s.MCPPath != "" {
		fmt.Fprintf(&b, "mcp_path       = %s\n", tomlString(s.MCPPath))
	}
	// Only written when set, so a generated manifest stays as short as the
	// service actually needs. start_grace_seconds is what a descriptor can
	// declare today; backoff_seconds has no flag and no descriptor field yet,
	// and is rendered here so it survives a round-trip if one ever sets it.
	if s.BackoffSeconds > 0 {
		fmt.Fprintf(&b, "backoff_seconds = %d\n", s.BackoffSeconds)
	}
	if s.StartGraceSeconds > 0 {
		fmt.Fprintf(&b, "start_grace_seconds = %d\n", s.StartGraceSeconds)
	}
	// What the gateway's catalog shows; a release's outpost.toml can set the
	// first three.
	if s.Title != "" {
		fmt.Fprintf(&b, "title          = %s\n", tomlString(s.Title))
	}
	if s.Description != "" {
		fmt.Fprintf(&b, "description    = %s\n", tomlString(s.Description))
	}
	if len(s.PublicPaths) > 0 {
		fmt.Fprintf(&b, "public_paths   = %s\n", tomlStrings(s.PublicPaths))
	}
	if s.Subdomain != "" {
		fmt.Fprintf(&b, "subdomain      = %s\n", tomlString(s.Subdomain))
	}
	if s.Hostname != "" {
		fmt.Fprintf(&b, "hostname       = %s\n", tomlString(s.Hostname))
	}
	if len(s.Allow) > 0 {
		fmt.Fprintf(&b, "allow          = %s\n", tomlStrings(s.Allow))
	}
	if s.Hidden {
		b.WriteString("hidden         = true\n")
	}
	// A table, so after every top-level key.
	b.WriteString(renderBus(s))
	return b.String()
}

// renderBus is the manifest's [bus] table, or "" when it declares none.
func renderBus(s *manifest.Service) string {
	if len(s.Bus.Publishes) == 0 && len(s.Bus.Subscribes) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n[bus]\n")
	if len(s.Bus.Publishes) > 0 {
		fmt.Fprintf(&b, "publishes  = %s\n", tomlStrings(s.Bus.Publishes))
	}
	if len(s.Bus.Subscribes) > 0 {
		fmt.Fprintf(&b, "subscribes = %s\n", tomlStrings(s.Bus.Subscribes))
	}
	return b.String()
}

func tomlStrings(items []string) string {
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = tomlString(s)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func tomlTable(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, tomlKey(k)+" = "+tomlString(m[k]))
	}
	return "{ " + strings.Join(pairs, ", ") + " }"
}

// bareKey is a TOML key that needs no quoting.
var bareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// tomlKey quotes a key that is not a bare one. Env keys can come from a
// repository's outpost.toml, so a key holding a quote or a brace would
// otherwise close the inline table and let the descriptor write whatever it
// liked into the generated manifest — or, at best, produce a file that no
// longer parses.
func tomlKey(k string) string {
	if bareKey.MatchString(k) {
		return k
	}
	return tomlString(k)
}

// tomlString renders a string as a TOML basic string.
//
// fmt's %q is Go quoting, not TOML's: it spells a control character as \a,
// \v or \x07, none of which TOML defines. Args and env values reach `add`
// from a repository's outpost.toml, so one holding a control character would
// otherwise write a manifest that no longer parses — and it would be written
// after the binary was installed, leaving every later `list`, `apply` and
// `serve` failing on the services directory.
func tomlString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			// The escapes above are the only short ones TOML has; everything
			// else non-printable has to go out as \uXXXX.
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
				continue
			}
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// splitList splits a comma-separated flag value, ignoring empty entries.
func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// allocatePort asks the kernel for an unused port.
func allocatePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("find a free port: %w", err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}
